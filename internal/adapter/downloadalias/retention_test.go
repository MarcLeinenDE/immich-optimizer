package downloadalias

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDirectIndexRetention(t *testing.T) {
	ctx := context.Background()
	idx := NewDirectIndex(t.TempDir())
	sum := sha1.Sum([]byte("stored fixture"))
	a := Asset{Owner: "11111111-1111-4111-8111-111111111111", ID: "33333333-3333-4333-8333-333333333333", Stored: sum, Active: true, OwnUpload: true, Ordinary: true}
	add := func(input string, age time.Duration, ambiguous bool) string {
		t.Helper()
		d, err := HashStream(strings.NewReader(input), 1024)
		if err != nil {
			t.Fatal(err)
		}
		c := Candidate{a, Metadata{1, d.SHA256, d.SHA1, hex.EncodeToString(sum[:]), d.Size}}
		if err := idx.remember(ctx, c, ambiguous); err != nil {
			t.Fatal(err)
		}
		_, p, _ := idx.location(a.Owner, d.SHA256)
		ts := time.Now().Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := add("old unique", 48*time.Hour, false)
	recent := add("recent unique", time.Hour, false)
	poison := add("old ambiguous", 48*time.Hour, true)
	invalid := filepath.Join(filepath.Dir(old), strings.Repeat("a", 64)+".json")
	if err := os.WriteFile(invalid, []byte("not JSON"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "untouched")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(old), strings.Repeat("b", 64)+".json")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().Add(-24 * time.Hour)
	r, err := idx.PruneBefore(ctx, cutoff, false)
	if err != nil || r.Eligible != 1 || r.Removed != 0 || r.Ambiguous != 1 || r.Skipped != 2 {
		t.Fatalf("preview: %+v %v", r, err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal("preview removed record")
	}
	r, err = idx.PruneBefore(ctx, cutoff, true)
	if err != nil || r.Eligible != 1 || r.Removed != 1 || r.Ambiguous != 1 || r.Skipped != 2 {
		t.Fatalf("apply: %+v %v", r, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old unique record retained")
	}
	for _, p := range []string{recent, poison, invalid, link, outside} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatal("protected file removed")
		}
	}
	if v, err := readDirect(poison); err != nil || !v.Ambiguous {
		t.Fatal("ambiguity changed")
	}
	if r, err := idx.PruneBefore(ctx, cutoff, true); err != nil || r.Removed != 0 {
		t.Fatal("repeat prune not idempotent")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := idx.PruneBefore(cancelled, cutoff, true); err == nil {
		t.Fatal("cancellation ignored")
	}
}
