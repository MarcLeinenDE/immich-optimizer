package downloadalias

import (
	"context"
	"crypto/sha1"
	"errors"
	"sync"
	"testing"
)

func TestResolve(t *testing.T) {
	b := []byte("synthetic stored B")
	c := []byte("synthetic emitted C")
	source := Asset{Owner: "alice", ID: "asset-b", Stored: sha1.Sum(b), Active: true, OwnUpload: true, Ordinary: true}
	good := func(_ context.Context, owner, id string) (Asset, error) {
		if owner != source.Owner || id != source.ID {
			return Asset{}, errors.New("wrong scope")
		}
		return source, nil
	}
	r := New(2)
	if !r.Observe(source, b, c) {
		t.Fatal("valid registration rejected")
	}
	if !r.Observe(source, b, c) {
		t.Fatal("valid registration not idempotent")
	}
	change := func(f func(*Asset)) Verify {
		return func(context.Context, string, string) (Asset, error) { a := source; f(&a); return a, nil }
	}
	tests := []struct {
		name, owner          string
		bytes                []byte
		ordinary, nativeMiss bool
		verify               Verify
		want                 bool
	}{
		{"exact download", "alice", c, true, true, good, true},
		{"edited download", "alice", append(append([]byte{}, c...), 1), true, true, good, false},
		{"other account", "bob", c, true, true, good, false},
		{"unknown account", "", c, true, true, good, false},
		{"native duplicate priority", "alice", c, true, false, good, false},
		{"special upload bypass", "alice", c, false, true, good, false},
		{"trash", "alice", c, true, true, change(func(a *Asset) { a.Active = false }), false},
		{"external library", "alice", c, true, true, change(func(a *Asset) { a.OwnUpload = false }), false},
		{"edited source", "alice", c, true, true, change(func(a *Asset) { a.Ordinary = false }), false},
		{"changed source checksum", "alice", c, true, true, change(func(a *Asset) { a.Stored = sha1.Sum([]byte("new")) }), false},
		{"changed owner", "alice", c, true, true, change(func(a *Asset) { a.Owner = "bob" }), false},
		{"different asset", "alice", c, true, true, change(func(a *Asset) { a.ID = "other" }), false},
		{"missing source", "alice", c, true, true, func(context.Context, string, string) (Asset, error) { return Asset{}, nil }, false},
		{"authorization or upstream error", "alice", c, true, true, func(context.Context, string, string) (Asset, error) { return Asset{}, errors.New("denied") }, false},
		{"no verifier", "alice", c, true, true, nil, false},
		{"empty upload", "alice", nil, true, true, good, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, ok := r.Resolve(context.Background(), tt.owner, tt.bytes, tt.ordinary, tt.nativeMiss, tt.verify)
			if ok != tt.want || (ok && id != source.ID) || (!ok && id != "") {
				t.Fatalf("got %q %v, want match %v", id, ok, tt.want)
			}
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, ok := r.Resolve(ctx, "alice", c, true, true, good); ok {
			t.Fatal("cancelled matched")
		}
	})
	t.Run("restart loses only optimization", func(t *testing.T) {
		if _, ok := New(2).Resolve(context.Background(), "alice", c, true, true, good); ok {
			t.Fatal("empty registry matched")
		}
	})
	t.Run("capacity", func(t *testing.T) {
		if !r.Observe(source, b, []byte("another download")) || r.Observe(source, b, []byte("over capacity")) {
			t.Fatal("capacity not respected")
		}
	})
	t.Run("bad registration", func(t *testing.T) {
		invalid := source
		invalid.Active = false
		for _, ok := range []bool{r.Observe(invalid, b, c), r.Observe(source, []byte("not B"), c), r.Observe(source, b, b), r.Observe(source, b, nil)} {
			if ok {
				t.Fatal("bad registration accepted")
			}
		}
	})
	t.Run("ambiguous during verification", func(t *testing.T) {
		other := source
		other.ID = "other"
		entered, release := make(chan struct{}), make(chan struct{})
		done := make(chan bool, 1)
		go func() {
			_, ok := r.Resolve(context.Background(), "alice", c, true, true, func(context.Context, string, string) (Asset, error) { close(entered); <-release; return source, nil })
			done <- ok
		}()
		<-entered
		if r.Observe(other, b, c) {
			t.Error("ambiguous association accepted")
		}
		close(release)
		if <-done {
			t.Fatal("ambiguous concurrent lookup matched")
		}
		if _, ok := r.Resolve(context.Background(), "alice", c, true, true, good); ok {
			t.Fatal("poisoned key matched")
		}
	})
}

func TestConcurrentObservation(t *testing.T) {
	b, c := []byte("B"), []byte("C")
	a := Asset{Owner: "alice", ID: "asset", Stored: sha1.Sum(b), Active: true, OwnUpload: true, Ordinary: true}
	r := New(1)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !r.Observe(a, b, c) {
				t.Error("same observation rejected")
			}
			if _, ok := r.Resolve(context.Background(), a.Owner, c, true, true, func(context.Context, string, string) (Asset, error) { return a, nil }); !ok {
				t.Error("same observation not resolved")
			}
		}()
	}
	wg.Wait()
}
