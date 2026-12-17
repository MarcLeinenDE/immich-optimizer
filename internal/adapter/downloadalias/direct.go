package downloadalias

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// DirectIndex is a disposable local cache of native metadata hints. It contains
// no credentials or media. Native metadata and current byte proof are still
// authoritative. The Linux flock protects local shared-volume writers; no
// distributed filesystem or multi-host consistency is assumed.
type DirectIndex struct {
	root     string
	perShard int
}

type directRecord struct {
	Owner     string   `json:"owner"`
	ID        string   `json:"id"`
	Metadata  Metadata `json:"metadata"`
	Ambiguous bool     `json:"ambiguous,omitempty"`
}

const maxHintBytes = 2048

func NewDirectIndex(root string) *DirectIndex { return &DirectIndex{root: root, perShard: 512} }

func (i *DirectIndex) location(owner, digest string) (string, string, bool) {
	if i == nil || i.root == "" || !uuid.MatchString(owner) || !validHex(digest, 32) {
		return "", "", false
	}
	key := sha256.Sum256([]byte(owner + ":" + digest))
	h := hex.EncodeToString(key[:])
	dir := filepath.Join(i.root, h[:2])
	return dir, filepath.Join(dir, h+".json"), true
}

func readDirect(path string) (directRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return directRecord{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxHintBytes {
		return directRecord{}, ErrIneligible
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxHintBytes+1))
	if err != nil || len(raw) > maxHintBytes {
		return directRecord{}, ErrIneligible
	}
	var r directRecord
	if json.Unmarshal(raw, &r) != nil || !uuid.MatchString(r.Owner) || !uuid.MatchString(r.ID) || !r.Metadata.valid(prefix+r.Metadata.SHA256) {
		return directRecord{}, ErrIneligible
	}
	return r, nil
}

// Remember is called only after successful native registration. A same-key
// conflict poisons the hint rather than choosing an asset. No automatic
// eviction of conflicts. Saturation is a cache miss, not an upload error.
func (i *DirectIndex) Remember(ctx context.Context, c Candidate) error {
	return i.remember(ctx, c, false)
}

func (i *DirectIndex) remember(ctx context.Context, c Candidate, ambiguous bool) error {
	if ctx.Err() != nil || !c.Asset.eligible() || !uuid.MatchString(c.Asset.ID) || !c.Metadata.valid(prefix+c.Metadata.SHA256) || c.Metadata.StoredSHA1 != hex.EncodeToString(c.Asset.Stored[:]) {
		return ErrIneligible
	}
	dir, path, ok := i.location(c.Asset.Owner, c.Metadata.SHA256)
	if !ok {
		return ErrIneligible
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	unlock, err := lockShard(ctx, dir)
	if err != nil {
		return err
	}
	defer unlock()
	next := directRecord{Owner: c.Asset.Owner, ID: c.Asset.ID, Metadata: c.Metadata, Ambiguous: ambiguous}
	old, err := readDirect(path)
	if err == nil {
		if old.Owner != next.Owner || old.Metadata.SHA256 != next.Metadata.SHA256 {
			return ErrIneligible
		}
		if old.Ambiguous || old == next {
			return nil
		}
		next = old
		next.Ambiguous = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else {
		// At most 512 keys per shard, 131072 globally; check only this
		// shard on new downloads, never list files on upload.
		f, err := os.Open(dir)
		if err != nil {
			return err
		}
		names, err := f.Readdirnames(i.perShard + 2)
		_ = f.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		count := 0
		for _, name := range names {
			if name != ".lock" {
				count++
			}
		}
		if count >= i.perShard {
			return errors.New("download hint shard full")
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	raw, err := json.Marshal(next)
	if err != nil || len(raw) > maxHintBytes {
		return ErrIneligible
	}
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return os.Rename(f.Name(), path)
}

// Lookup uses exactly one owner-bound digest path and caller-authorized native
// reads. No library search, no retained credentials, no trust in cache data.
func (i *DirectIndex) Lookup(ctx context.Context, n *Native, uploaded io.Reader, limit int64) (Candidate, bool) {
	if i == nil || n == nil || ctx.Err() != nil {
		return Candidate{}, false
	}
	d, err := HashStream(uploaded, limit)
	if err != nil {
		return Candidate{}, false
	}
	owner, err := n.owner(ctx)
	if err != nil {
		return Candidate{}, false
	}
	_, path, ok := i.location(owner, d.SHA256)
	if !ok {
		return Candidate{}, false
	}
	r, err := readDirect(path)
	if err != nil || r.Ambiguous || r.Owner != owner || r.Metadata.SHA256 != d.SHA256 || r.Metadata.SHA1 != d.SHA1 || r.Metadata.Size != d.Size {
		return Candidate{}, false
	}
	a, err := n.asset(ctx, owner, r.ID)
	if err != nil || hex.EncodeToString(a.Stored[:]) != r.Metadata.StoredSHA1 {
		return Candidate{}, false
	}
	var row item
	m := r.Metadata
	if err := n.call(ctx, "GET", "/assets/"+a.ID+"/metadata/"+prefix+m.SHA256, nil, &row); err != nil {
		return Candidate{}, false
	}
	var actual Metadata
	if row.Key != prefix+m.SHA256 || json.Unmarshal(row.Value, &actual) != nil || actual != m || ctx.Err() != nil {
		return Candidate{}, false
	}
	current, err := readDirect(path)
	if err != nil || current != r {
		return Candidate{}, false
	}
	return Candidate{a, m}, true
}

func lockShard(ctx context.Context, dir string) (func(), error) {
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	deadline := time.NewTimer(100 * time.Millisecond)
	defer deadline.Stop()
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = lock.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = lock.Close()
			return nil, ctx.Err()
		case <-deadline.C:
			_ = lock.Close()
			return nil, err
		case <-time.After(2 * time.Millisecond):
		}
	}
	return func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); _ = lock.Close() }, nil
}
