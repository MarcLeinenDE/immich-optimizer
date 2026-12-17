package downloadalias

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDirectIndex(t *testing.T) {
	ctx := context.Background()
	const owner = "11111111-1111-4111-8111-111111111111"
	const other = "22222222-2222-4222-8222-222222222222"
	const id = "33333333-3333-4333-8333-333333333333"
	const id2 = "44444444-4444-4444-8444-444444444444"
	b, c := []byte("stored fixture"), []byte("download fixture")
	sum := sha1.Sum(b)
	d, err := HashStream(bytes.NewReader(c), 1024)
	if err != nil {
		t.Fatal(err)
	}
	a := Asset{Owner: owner, ID: id, Name: "test.webp", MIME: "image/webp", Stored: sum, Active: true, OwnUpload: true, Ordinary: true}
	m := Metadata{1, d.SHA256, d.SHA1, hex.EncodeToString(sum[:]), d.Size}
	candidate := Candidate{a, m}
	var calls, search atomic.Int32
	var trash, remove, denied atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if denied.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/users/me":
			o := owner
			if r.Header.Get("X-Api-Key") == "other" {
				o = other
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": o})
		case "/api/assets/" + id:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "ownerId": owner, "libraryId": nil, "checksum": base64.StdEncoding.EncodeToString(sum[:]), "type": "IMAGE", "originalMimeType": "image/webp", "originalFileName": "test.webp", "visibility": "timeline", "isTrashed": trash.Load(), "isOffline": false, "isEdited": false, "livePhotoVideoId": nil, "duration": nil})
		case "/api/assets/" + id + "/metadata/" + prefix + m.SHA256:
			if remove.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"key": prefix + m.SHA256, "value": m})
		default:
			search.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer s.Close()
	makeNative := func(key string) *Native {
		h := http.Header{}
		h.Set("X-Api-Key", key)
		n, err := NewNative(s.URL, h, nil)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	n := makeNative("owner")
	dir := t.TempDir()
	idx := NewDirectIndex(dir)
	if err := idx.Remember(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	// Simulate a new process: all state is disposable on-disk hints.
	idx = NewDirectIndex(dir)
	lookup := func(n *Native, input []byte) (Candidate, bool) {
		return idx.Lookup(ctx, n, bytes.NewReader(input), 1024)
	}
	if got, ok := lookup(n, c); !ok || got != candidate || calls.Load() != 3 {
		t.Fatalf("direct lookup failed: calls=%d", calls.Load())
	}
	// Exercise the real persistent write path with 10,000 synthetic hints.
	// Only the target is served by the native fixture. No scans are allowed.
	start := time.Now()
	for j := 0; j < 10000; j++ {
		data := []byte(fmt.Sprintf("synthetic hint %d", j))
		dig, err := HashStream(bytes.NewReader(data), 1024)
		if err != nil {
			t.Fatal(err)
		}
		x := candidate
		x.Metadata.SHA256, x.Metadata.SHA1, x.Metadata.Size = dig.SHA256, dig.SHA1, dig.Size
		if err := idx.Remember(ctx, x); err != nil {
			t.Fatalf("populate %d: %v", j, err)
		}
	}
	t.Logf("10000 synthetic hints populated in %s", time.Since(start))
	idx = NewDirectIndex(dir)
	before := calls.Load()
	start = time.Now()
	for j := 0; j < 100; j++ {
		if got, ok := lookup(n, c); !ok || got != candidate {
			t.Fatal("scaled lookup failed")
		}
	}
	if calls.Load()-before != 300 {
		t.Fatalf("unexpected scaled API calls: %d", calls.Load()-before)
	}
	t.Logf("100 scaled lookups in %s; exactly 3 native requests per hit; 0 library searches", time.Since(start))
	if _, ok := lookup(makeNative("other"), c); ok {
		t.Fatal("cross owner")
	}
	if _, ok := lookup(n, append(append([]byte(nil), c...), 1)); ok {
		t.Fatal("changed input")
	}
	trash.Store(true)
	if _, ok := lookup(n, c); ok {
		t.Fatal("trash hit")
	}
	trash.Store(false)
	remove.Store(true)
	if _, ok := lookup(n, c); ok {
		t.Fatal("removed metadata hit")
	}
	remove.Store(false)
	denied.Store(true)
	if _, ok := lookup(n, c); ok {
		t.Fatal("denied hit")
	}
	denied.Store(false)
	if err := idx.Remember(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	conflict := candidate
	conflict.Asset.ID = id2
	if err := idx.Remember(ctx, conflict); err != nil {
		t.Fatal(err)
	}
	if _, ok := lookup(n, c); ok {
		t.Fatal("ambiguous hit")
	}
	if err := idx.Remember(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	if _, ok := lookup(n, c); ok {
		t.Fatal("ambiguity resurrected")
	}
	_, path, _ := idx.location(owner, d.SHA256)
	if err := os.WriteFile(path, []byte(strings.Repeat("x", maxHintBytes+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := lookup(n, c); ok {
		t.Fatal("corrupt hint hit")
	}
	if search.Load() != 0 {
		t.Fatal("library search used")
	}
}

func TestDirectIndexCapacityAndConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	const owner = "11111111-1111-4111-8111-111111111111"
	const id = "33333333-3333-4333-8333-333333333333"
	const other = "44444444-4444-4444-8444-444444444444"
	sum := sha1.Sum([]byte("stored fixture"))
	a := Asset{Owner: owner, ID: id, Stored: sum, Active: true, OwnUpload: true, Ordinary: true}
	makeCandidate := func(j int) Candidate {
		d, err := HashStream(strings.NewReader(fmt.Sprintf("capacity fixture %d", j)), 1024)
		if err != nil {
			t.Fatal(err)
		}
		return Candidate{a, Metadata{1, d.SHA256, d.SHA1, hex.EncodeToString(sum[:]), d.Size}}
	}
	t.Run("capacity and conflict", func(t *testing.T) {
		idx := NewDirectIndex(t.TempDir())
		idx.perShard = 2
		first := makeCandidate(0)
		shard, path, _ := idx.location(owner, first.Metadata.SHA256)
		var matches []Candidate
		for j := 1; j < 10000 && len(matches) < 2; j++ {
			c := makeCandidate(j)
			d, _, _ := idx.location(owner, c.Metadata.SHA256)
			if d == shard {
				matches = append(matches, c)
			}
		}
		if len(matches) != 2 {
			t.Fatal("fixture shards")
		}
		for _, c := range []Candidate{first, matches[0]} {
			if err := idx.Remember(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
		if err := idx.Remember(ctx, matches[1]); err == nil {
			t.Fatal("capacity exceeded")
		}
		if err := idx.Remember(ctx, first); err != nil {
			t.Fatal("existing entry blocked")
		}
		conflict := first
		conflict.Asset.ID = other
		if err := idx.Remember(ctx, conflict); err != nil {
			t.Fatal("conflict blocked by capacity")
		}
		if r, err := readDirect(path); err != nil || !r.Ambiguous {
			t.Fatal("conflict lost")
		}
		entries, err := os.ReadDir(shard)
		if err != nil || len(entries) != 3 {
			t.Fatal("unexpected shard contents")
		}
	})
	t.Run("concurrent conflicting writers", func(t *testing.T) {
		root := t.TempDir()
		first := makeCandidate(0)
		second := first
		second.Asset.ID = other
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for _, c := range []Candidate{first, second} {
			wg.Add(1)
			go func(c Candidate) { defer wg.Done(); <-start; errs <- NewDirectIndex(root).Remember(ctx, c) }(c)
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		idx := NewDirectIndex(root)
		dir, path, _ := idx.location(owner, first.Metadata.SHA256)
		r, err := readDirect(path)
		if err != nil || !r.Ambiguous {
			t.Fatal("conflict lost")
		}
		if files, err := filepath.Glob(filepath.Join(dir, ".pending-*")); err != nil || len(files) != 0 {
			t.Fatal("temporary files remain")
		}
	})
}
