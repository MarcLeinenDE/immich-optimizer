package downloadalias

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
)

func TestRestoreFromNative(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	const foreign = "22222222-2222-4222-8222-222222222222"
	const id = "33333333-3333-4333-8333-333333333333"
	const id2 = "44444444-4444-4444-8444-444444444444"
	const id3 = "55555555-5555-4555-8555-555555555555"
	ctx := context.Background()
	b := sha1.Sum([]byte("stored fixture"))
	c := []byte("download fixture")
	d, err := HashStream(bytes.NewReader(c), 1024)
	if err != nil {
		t.Fatal(err)
	}
	m := Metadata{1, d.SHA256, d.SHA1, hex.EncodeToString(b[:]), d.Size}
	asset := func(id, who string) map[string]any {
		return map[string]any{"id": id, "ownerId": who, "libraryId": nil, "checksum": base64.StdEncoding.EncodeToString(b[:]), "type": "IMAGE", "originalMimeType": "image/webp", "originalFileName": "test.webp", "visibility": "timeline", "isTrashed": false, "isOffline": false, "isEdited": false, "livePhotoVideoId": nil, "duration": nil}
	}
	var conflict, denied atomic.Bool
	var writes, foreignReads atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet && !(r.Method == http.MethodPost && r.URL.Path == "/api/search/metadata") {
			writes.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if denied.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/users/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": owner})
		case "/api/search/metadata":
			items := []map[string]any{asset(id, owner), asset(id3, foreign)}
			if conflict.Load() {
				items = append(items, asset(id2, owner))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"assets": map[string]any{"items": items, "nextCursor": nil}})
		case "/api/assets/" + id:
			_ = json.NewEncoder(w).Encode(asset(id, owner))
		case "/api/assets/" + id + "/metadata", "/api/assets/" + id2 + "/metadata":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"key": prefix + m.SHA256, "value": m}})
		case "/api/assets/" + id + "/metadata/" + prefix + m.SHA256:
			_ = json.NewEncoder(w).Encode(map[string]any{"key": prefix + m.SHA256, "value": m})
		case "/api/assets/" + id3 + "/metadata":
			foreignReads.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer s.Close()
	h := http.Header{}
	h.Set("X-Api-Key", "fixture")
	n, err := NewNative(s.URL, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("scan cap and denied publish nothing", func(t *testing.T) {
		root := t.TempDir()
		idx := NewDirectIndex(root)
		if r, err := idx.RestoreFromNative(ctx, n, 1, 100); err == nil || r.Hints != 0 {
			t.Fatal("scan cap")
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			t.Fatal("partial scan published")
		}
		denied.Store(true)
		defer denied.Store(false)
		if r, err := idx.RestoreFromNative(ctx, n, 100, 100); err == nil || r.Hints != 0 {
			t.Fatal("denied")
		}
	})
	t.Run("empty cache restored", func(t *testing.T) {
		root := t.TempDir()
		idx := NewDirectIndex(root)
		if _, ok := idx.Lookup(ctx, n, bytes.NewReader(c), 1024); ok {
			t.Fatal("empty cache hit")
		}
		r, err := idx.RestoreFromNative(ctx, n, 100, 100)
		if err != nil || r.Hints != 1 || r.Ambiguous != 0 {
			t.Fatalf("restore: %+v %v", r, err)
		}
		if got, ok := NewDirectIndex(root).Lookup(ctx, n, bytes.NewReader(c), 1024); !ok || got.Asset.ID != id || got.Metadata != m {
			t.Fatal("restored hint missing")
		}
	})
	t.Run("conflicts never become unique", func(t *testing.T) {
		root := t.TempDir()
		idx := NewDirectIndex(root)
		conflict.Store(true)
		r, err := idx.RestoreFromNative(ctx, n, 100, 100)
		if err != nil || r.Hints != 1 || r.Ambiguous != 1 {
			t.Fatalf("restore conflict: %+v %v", r, err)
		}
		_, path, _ := idx.location(owner, d.SHA256)
		if v, err := readDirect(path); err != nil || !v.Ambiguous {
			t.Fatal("ambiguity not persisted")
		}
		conflict.Store(false)
		if _, err := idx.RestoreFromNative(ctx, n, 100, 100); err != nil {
			t.Fatal(err)
		}
		if _, ok := idx.Lookup(ctx, n, bytes.NewReader(c), 1024); ok {
			t.Fatal("ambiguity revived")
		}
	})
	if writes.Load() != 0 || foreignReads.Load() != 0 {
		t.Fatal("unexpected native writes or foreign metadata access")
	}
}
