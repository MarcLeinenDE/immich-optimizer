// Package downloadalias implements bounded, caller-authorized hints for exact
// compatible download derivatives. Hints are not backup or deletion authority.
package downloadalias

import (
	"context"
	"crypto/sha1" // Matches Immich's file identity, not authentication.
	"crypto/sha256"
	"sync"
)

// Asset is a fresh, caller-authorized snapshot. Its flags must be established
// by the adapter, never by client-supplied metadata or upload form fields.
type Asset struct {
	Owner, ID string
	// Name and MIME are native snapshot fields, not metadata hints.
	Name, MIME                  string
	Stored                      [sha1.Size]byte
	Active, OwnUpload, Ordinary bool
}

func (a Asset) eligible() bool {
	return a.Owner != "" && a.ID != "" && a.Stored != [sha1.Size]byte{} && a.Active && a.OwnUpload && a.Ordinary
}

type key struct {
	owner  string
	digest [sha256.Size]byte
}

type record struct {
	source    Asset
	ambiguous bool
}

// Registry is a process-local proof of concept. Exhaustion and restart cause
// misses, not upload rejection. It stores no image bytes or credentials.
type Registry struct {
	mu      sync.RWMutex
	max     int
	entries map[key]record
}

func New(max int) *Registry {
	return &Registry{max: max, entries: make(map[key]record)}
}

// Observe registers a derivative only after the caller has verified the
// original download is an ordinary, owned, active upload-library asset.
// stored and emitted must be the actual server and finalized download bytes.
// A conflicting association poisons the key rather than guessing an asset.
func (r *Registry) Observe(a Asset, stored, emitted []byte) bool {
	if !a.eligible() || len(stored) == 0 || len(emitted) == 0 || sha1.Sum(stored) != a.Stored || sha1.Sum(emitted) == a.Stored {
		return false
	}
	k := key{a.Owner, sha256.Sum256(emitted)}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.entries[k]; ok {
		if old.ambiguous || old.source != a {
			r.entries[k] = record{ambiguous: true}
			return false
		}
		return true
	}
	if len(r.entries) >= r.max {
		return false
	}
	r.entries[k] = record{source: a}
	return true
}

// Verify returns a current authorized snapshot of the requested asset under
// the current caller's credentials. Any doubt must become an error or an
// ineligible snapshot. The registry cannot itself establish authorization.
type Verify func(context.Context, string, string) (Asset, error)

// Resolve is only a candidate lookup, NOT a backup or deletion authorization.
// ordinary and nativeMiss must be established by the adapter. Requests with
// special semantics (shared links, sidecars, Live Photos, etc.) must bypass
// this path. A true native duplicate always takes precedence. Full uploaded
// bytes, not a supplied SHA1 header, are hashed here.
func (r *Registry) Resolve(ctx context.Context, owner string, uploaded []byte, ordinary, nativeMiss bool, verify Verify) (string, bool) {
	if owner == "" || len(uploaded) == 0 || !ordinary || !nativeMiss || verify == nil || ctx.Err() != nil {
		return "", false
	}
	k := key{owner, sha256.Sum256(uploaded)}
	r.mu.RLock()
	rec, ok := r.entries[k]
	r.mu.RUnlock()
	if !ok || rec.ambiguous {
		return "", false
	}
	current, err := verify(ctx, owner, rec.source.ID)
	if err != nil || current != rec.source || !current.eligible() || ctx.Err() != nil {
		return "", false
	}
	// Recheck local ambiguity after the potentially slow upstream call. The
	// returned candidate still needs a final native integration safety review.
	r.mu.RLock()
	defer r.mu.RUnlock()
	if latest, ok := r.entries[k]; !ok || latest != rec {
		return "", false
	}
	return current.ID, true
}
