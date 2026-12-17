package downloadalias

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestNativeImageSnapshotGeneric(t *testing.T) {
	f := false
	sum := sha1.Sum([]byte("synthetic original"))
	base := assetResponse{ID: "11111111-1111-4111-8111-111111111111", Owner: "22222222-2222-4222-8222-222222222222", Library: json.RawMessage("null"), Checksum: base64.StdEncoding.EncodeToString(sum[:]), Type: "IMAGE", Visibility: "timeline", Trashed: &f, Offline: &f, Edited: &f, Live: json.RawMessage("null"), Duration: json.RawMessage("null")}
	for _, tt := range []struct {
		name, mime string
		want       bool
	}{
		{"stored.jxl", "image/jxl", true}, {"stored.webp", "image/webp", true},
		{"stored.png", "image/png", true}, {"stored.avif", "image/avif", true},
		{"stored.jpeg", "image/jpeg", true}, {"stored.HEIC", "image/heic", true},
		{"stored", "image/jpeg", false}, {"stored.abcdefghijklmnopq", "image/png", false},
		{"stored.x*", "image/png", false}, {"stored.mp4", "video/mp4", false},
		{"stored.bin", "application/octet-stream", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := base
			a.Name = tt.name
			a.MIME = tt.mime
			got, err := a.snapshot(a.Owner)
			if (err == nil) != tt.want {
				t.Fatalf("snapshot: %v", err)
			}
			if tt.want && (got.Name != tt.name || got.MIME != tt.mime || got.Stored != sum) {
				t.Fatal("snapshot lost native fields")
			}
		})
	}
}
