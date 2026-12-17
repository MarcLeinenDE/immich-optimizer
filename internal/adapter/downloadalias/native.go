package downloadalias

import (
	"bytes"
	"context"
	"crypto/sha1" // Immich file checksum, not authorization.
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const prefix = "immich-optimizer-download-"
const maxJSON = 4 << 20

var safeExt = regexp.MustCompile(`^\.[A-Za-z0-9]{1,16}$`)

// SafeExtension is only a spool-path safety check, not a codec allowlist.
func SafeExtension(ext string) bool { return safeExt.MatchString(ext) }

var uuid = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var ErrIneligible = errors.New("ineligible or unverified download source")

// Digests are computed from streams, never from client-provided headers.
type Digests struct {
	SHA1   string
	SHA256 string
	Size   int64
}

func HashStream(r io.Reader, limit int64) (Digests, error) {
	if r == nil || limit <= 0 || limit > 1<<40 {
		return Digests{}, errors.New("invalid hash input or limit")
	}
	h1, h256 := sha1.New(), sha256.New()
	n, err := io.Copy(io.MultiWriter(h1, h256), io.LimitReader(r, limit+1))
	if err != nil {
		return Digests{}, err
	}
	if n == 0 || n > limit {
		return Digests{}, errors.New("empty or oversized stream")
	}
	return Digests{hex.EncodeToString(h1.Sum(nil)), hex.EncodeToString(h256.Sum(nil)), n}, nil
}

// Metadata is a search hint, NOT trusted evidence of the bytes being backed up.
type Metadata struct {
	V          int    `json:"v"`
	SHA256     string `json:"sha256"`
	SHA1       string `json:"sha1"`
	StoredSHA1 string `json:"storedSha1"`
	Size       int64  `json:"size"`
}

func validHex(s string, n int) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == n && hex.EncodeToString(b) == s
}
func (m Metadata) valid(k string) bool {
	return m.V == 1 && m.Size > 0 && m.Size <= 1<<40 && validHex(m.SHA256, 32) && validHex(m.SHA1, 20) && validHex(m.StoredSHA1, 20) && m.SHA1 != m.StoredSHA1 && k == prefix+m.SHA256
}

type assetResponse struct {
	ID         string          `json:"id"`
	Owner      string          `json:"ownerId"`
	Library    json.RawMessage `json:"libraryId"`
	Checksum   string          `json:"checksum"`
	Type       string          `json:"type"`
	MIME       string          `json:"originalMimeType"`
	Name       string          `json:"originalFileName"`
	Visibility string          `json:"visibility"`
	Trashed    *bool           `json:"isTrashed"`
	Offline    *bool           `json:"isOffline"`
	Edited     *bool           `json:"isEdited"`
	Live       json.RawMessage `json:"livePhotoVideoId"`
	Duration   json.RawMessage `json:"duration"`
}

func (a assetResponse) snapshot(owner string) (Asset, error) {
	b, err := base64.StdEncoding.DecodeString(a.Checksum)
	if err != nil || len(b) != sha1.Size || !uuid.MatchString(a.ID) || a.Owner != owner ||
		string(a.Library) != "null" || a.Type != "IMAGE" || !strings.HasPrefix(a.MIME, "image/") || !SafeExtension(filepath.Ext(a.Name)) ||
		a.Visibility != "timeline" || a.Trashed == nil || *a.Trashed ||
		a.Offline == nil || *a.Offline || a.Edited == nil || *a.Edited ||
		(string(a.Live) != "null" && string(a.Live) != "\"\"") || string(a.Duration) != "null" {
		return Asset{}, ErrIneligible
	}
	var sum [sha1.Size]byte
	copy(sum[:], b)
	out := Asset{Owner: owner, ID: a.ID, Name: a.Name, MIME: a.MIME, Stored: sum, Active: true, OwnUpload: true, Ordinary: true}
	if !out.eligible() {
		return Asset{}, ErrIneligible
	}
	return out, nil
}

// Native uses only caller credentials and documented REST endpoints. It never
// follows redirects, accepts query auth, or changes the existing stock marker.
// A client is scoped to one upstream and caller; do not share indexes across it.
type Native struct {
	base string
	auth http.Header
	hc   *http.Client
}

func NewNative(base string, auth http.Header, transport http.RoundTripper) (*Native, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("invalid upstream base")
	}
	h := make(http.Header)
	for _, name := range []string{"Authorization", "X-Api-Key", "Cookie"} {
		if values := auth.Values(name); len(values) > 0 {
			h[name] = append([]string(nil), values...)
		}
	}
	if len(h) != 1 {
		return nil, errors.New("one caller credential required")
	}
	for _, values := range h {
		if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
			return nil, errors.New("invalid caller credential")
		}
	}
	return &Native{strings.TrimRight(base, "/"), h, &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (n *Native) call(ctx context.Context, method, path string, body, out any) error {
	var input io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		input = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, n.base+"/api"+path, input)
	if err != nil {
		return err
	}
	req.Header = n.auth.Clone()
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := n.hc.Do(req)
	if err != nil {
		return errors.New("native request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("native HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSON+1))
	if err != nil || len(data) > maxJSON {
		return errors.New("native response too large or unreadable")
	}
	if out != nil && json.Unmarshal(data, out) != nil {
		return errors.New("invalid native JSON")
	}
	return nil
}
func (n *Native) owner(ctx context.Context) (string, error) {
	var v struct {
		ID string `json:"id"`
	}
	if err := n.call(ctx, http.MethodGet, "/users/me", nil, &v); err != nil {
		return "", err
	}
	if !uuid.MatchString(v.ID) {
		return "", ErrIneligible
	}
	return v.ID, nil
}
func (n *Native) asset(ctx context.Context, owner, id string) (Asset, error) {
	if !uuid.MatchString(id) {
		return Asset{}, ErrIneligible
	}
	var a assetResponse
	if err := n.call(ctx, http.MethodGet, "/assets/"+id, nil, &a); err != nil {
		return Asset{}, err
	}
	if a.ID != id {
		return Asset{}, ErrIneligible
	}
	return a.snapshot(owner)
}

type item struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// Register records a completed conversion observation. The caller must pass
// the exact input and output streams from a trusted converter. No upload is
// suppressed by this operation. A fresh source snapshot brackets the hashes.
func (n *Native) Register(ctx context.Context, id string, stored, emitted io.Reader, limit int64) (Metadata, error) {
	c, err := n.RegisterCandidate(ctx, id, stored, emitted, limit)
	return c.Metadata, err
}

func (n *Native) RegisterCandidate(ctx context.Context, id string, stored, emitted io.Reader, limit int64) (Candidate, error) {
	owner, err := n.owner(ctx)
	if err != nil {
		return Candidate{}, err
	}
	a, err := n.asset(ctx, owner, id)
	if err != nil {
		return Candidate{}, err
	}
	b, err := HashStream(stored, limit)
	if err != nil {
		return Candidate{}, err
	}
	c, err := HashStream(emitted, limit)
	if err != nil {
		return Candidate{}, err
	}
	if b.SHA1 != hex.EncodeToString(a.Stored[:]) || b.SHA1 == c.SHA1 {
		return Candidate{}, ErrIneligible
	}
	m := Metadata{1, c.SHA256, c.SHA1, b.SHA1, c.Size}
	current, err := n.asset(ctx, owner, id)
	if err != nil || current != a {
		return Candidate{}, ErrIneligible
	}
	payload := map[string]any{"items": []map[string]any{{"key": prefix + m.SHA256, "value": m}}}
	if err := n.call(ctx, http.MethodPut, "/assets/"+id+"/metadata", payload, nil); err != nil {
		return Candidate{}, err
	}
	return Candidate{a, m}, nil
}

type Candidate struct {
	Asset    Asset
	Metadata Metadata
}
type indexEntry struct {
	c         Candidate
	ambiguous bool
}

// Index is an optional cache of untrusted hints. A rebuild publishes only a
// complete bounded scan; a failed refresh invalidates the previous generation.
// Each index must be bound to exactly one Native instance.
type Index struct {
	n       *Native
	mu      sync.RWMutex
	rebuild sync.Mutex
	owner   string
	entries map[string]indexEntry
}

func NewIndex(n *Native) *Index { return &Index{n: n} }
func (i *Index) Rebuild(ctx context.Context, maxAssets, maxRecords int) error {
	i.rebuild.Lock()
	defer i.rebuild.Unlock()
	i.mu.Lock()
	i.entries = nil
	i.owner = ""
	i.mu.Unlock()
	if i.n == nil || maxAssets <= 0 || maxRecords <= 0 || maxAssets > 100000 || maxRecords > 100000 {
		return errors.New("invalid rebuild limits")
	}
	owner, err := i.n.owner(ctx)
	if err != nil {
		return err
	}
	entries := map[string]indexEntry{}
	seen := map[string]bool{}
	cursors := map[string]bool{}
	cursor := ""
	count, records := 0, 0
	for {
		body := map[string]any{"size": 100, "filter": map[string]any{"libraryId": map[string]any{"eq": nil}, "type": map[string]any{"eq": "IMAGE"}, "visibility": map[string]any{"eq": "timeline"}}}
		if cursor != "" {
			body["cursor"] = cursor
		}
		var page struct {
			Assets struct {
				Items []assetResponse `json:"items"`
				Next  json.RawMessage `json:"nextCursor"`
			} `json:"assets"`
		}
		if err := i.n.call(ctx, http.MethodPost, "/search/metadata", body, &page); err != nil {
			return err
		}
		if len(page.Assets.Next) == 0 || len(page.Assets.Items) > 100 {
			return errors.New("invalid search page")
		}
		for _, raw := range page.Assets.Items {
			count++
			if count > maxAssets || seen[raw.ID] || !uuid.MatchString(raw.ID) {
				return errors.New("scan limit or duplicate asset")
			}
			seen[raw.ID] = true
			a, err := raw.snapshot(owner)
			if err != nil {
				continue
			}
			var items []item
			if err := i.n.call(ctx, http.MethodGet, "/assets/"+a.ID+"/metadata", nil, &items); err != nil {
				return err
			}
			for _, row := range items {
				if !strings.HasPrefix(row.Key, prefix) {
					continue
				}
				records++
				if records > maxRecords {
					return errors.New("record limit")
				}
				var m Metadata
				if json.Unmarshal(row.Value, &m) != nil || !m.valid(row.Key) || m.StoredSHA1 != hex.EncodeToString(a.Stored[:]) {
					continue
				}
				c := Candidate{a, m}
				if old, ok := entries[m.SHA256]; ok && (old.ambiguous || old.c != c) {
					entries[m.SHA256] = indexEntry{c: old.c, ambiguous: true}
				} else {
					entries[m.SHA256] = indexEntry{c: c}
				}
			}
		}
		if string(page.Assets.Next) == "null" {
			break
		}
		if json.Unmarshal(page.Assets.Next, &cursor) != nil || cursor == "" || cursors[cursor] || len(page.Assets.Items) == 0 {
			return errors.New("invalid search cursor")
		}
		cursors[cursor] = true
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	i.mu.Lock()
	i.owner = owner
	i.entries = entries
	i.mu.Unlock()
	return nil
}

// Lookup returns a candidate from the actual upload stream, not a duplicate
// response. Cold metadata may be forged. Recompute the derivative before use.
func (i *Index) Lookup(ctx context.Context, uploaded io.Reader, limit int64) (Candidate, bool) {
	if i.n == nil {
		return Candidate{}, false
	}
	d, err := HashStream(uploaded, limit)
	if err != nil {
		return Candidate{}, false
	}
	i.mu.RLock()
	entry, ok := i.entries[d.SHA256]
	owner := i.owner
	i.mu.RUnlock()
	if !ok || entry.ambiguous || entry.c.Metadata.SHA1 != d.SHA1 || entry.c.Metadata.Size != d.Size {
		return Candidate{}, false
	}
	actual, err := i.n.owner(ctx)
	if err != nil || actual != owner {
		return Candidate{}, false
	}
	a, err := i.n.asset(ctx, owner, entry.c.Asset.ID)
	if err != nil || a != entry.c.Asset {
		return Candidate{}, false
	}
	var row item
	m := entry.c.Metadata
	if err := i.n.call(ctx, http.MethodGet, "/assets/"+a.ID+"/metadata/"+prefix+m.SHA256, nil, &row); err != nil {
		return Candidate{}, false
	}
	var read Metadata
	if row.Key != prefix+m.SHA256 || json.Unmarshal(row.Value, &read) != nil || read != m || ctx.Err() != nil {
		return Candidate{}, false
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	if i.owner != owner || i.entries[d.SHA256] != entry {
		return Candidate{}, false
	}
	return entry.c, true
}

// Proof compares a fresh converter observation with the cached hint. Both
// digests must originate from the same trusted conversion of the exact source
// stream. This function never authorizes backup status or local deletion.
func (c Candidate) Proof(stored, emitted Digests) bool {
	m := c.Metadata
	return c.Asset.eligible() && m.valid(prefix+m.SHA256) && stored.Size > 0 &&
		stored.SHA1 == hex.EncodeToString(c.Asset.Stored[:]) && stored.SHA1 == m.StoredSHA1 &&
		emitted.SHA256 == m.SHA256 && emitted.SHA1 == m.SHA1 && emitted.Size == m.Size
}
