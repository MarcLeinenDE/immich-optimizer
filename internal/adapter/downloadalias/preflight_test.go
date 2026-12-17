package downloadalias

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativePreflight(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	const other = "22222222-2222-4222-8222-222222222222"
	b, c := []byte("stored fixture"), []byte("download fixture")
	bs, cs, cd := sha1.Sum(b), sha1.Sum(c), sha256.Sum256(c)
	candidate := Candidate{Asset: Asset{Owner: other, ID: id, Stored: bs, Active: true, OwnUpload: true, Ordinary: true}, Metadata: Metadata{1, hex.EncodeToString(cd[:]), hex.EncodeToString(cs[:]), hex.EncodeToString(bs[:]), int64(len(c))}}
	accept := `{"id":"uploaded","action":"accept"}`
	hit := `{"id":"stored","action":"reject","reason":"duplicate","assetId":"` + id + `","isTrashed":false}`
	cHit := `{"id":"uploaded","action":"reject","reason":"duplicate","assetId":"` + other + `","isTrashed":false}`
	for _, tt := range []struct {
		name, body string
		status     int
		want       bool
	}{
		{"valid", accept + "," + hit, 200, true},
		{"reordered", hit + "," + accept, 200, true},
		{"C already native", cHit + "," + hit, 200, false},
		{"C in trash", strings.ReplaceAll(cHit, "false", "true") + "," + hit, 200, false},
		{"B in trash", accept + "," + strings.ReplaceAll(hit, "false", "true"), 200, false},
		{"B other ID", accept + "," + strings.ReplaceAll(hit, id, other), 200, false},
		{"B missing", accept + `,{"id":"stored","action":"accept"}`, 200, false},
		{"missing flag", accept + "," + strings.ReplaceAll(hit, `,"isTrashed":false`, ""), 200, false},
		{"duplicate echo", accept + "," + accept, 200, false},
		{"extra echo", accept + "," + hit + "," + accept, 200, false},
		{"unknown echo", accept + "," + strings.ReplaceAll(hit, "stored", "unexpected"), 200, false},
		{"unknown action", accept + "," + strings.ReplaceAll(hit, "reject", "other"), 200, false},
		{"wrong reason", accept + "," + strings.ReplaceAll(hit, "duplicate", "other"), 200, false},
		{"malformed", accept + ",", 200, false},
		{"permission denied", accept + "," + hit, 403, false},
		{"server error", accept + "," + hit, 500, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/api/assets/bulk-upload-check" || r.Header.Get("X-Api-Key") != "fixture-key" {
					t.Error("wrong request")
				}
				var got struct {
					Assets []uploadCheckItem `json:"assets"`
				}
				if json.NewDecoder(r.Body).Decode(&got) != nil || len(got.Assets) != 2 || got.Assets[0].Checksum != candidate.Metadata.SHA1 || got.Assets[1].Checksum != candidate.Metadata.StoredSHA1 {
					t.Error("wrong actual hashes")
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(`{"results":[` + tt.body + `]}`))
			}))
			defer s.Close()
			h := http.Header{}
			h.Set("X-Api-Key", "fixture-key")
			n, err := NewNative(s.URL, h, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := n.ReusePreflight(context.Background(), candidate); got != tt.want {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}
