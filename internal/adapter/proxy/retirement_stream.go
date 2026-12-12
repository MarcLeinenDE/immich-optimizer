package proxy

// EXPERIMENT: opt-in, verified completed library replacements only.
// Terminal chains and restore/retrash intent remain restricted.
import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/immich"
)

func (s *Server) retirementIndexSnapshot() retirementIndex {
	if s.cfg.Audit == nil {
		return nil
	}
	f, err := os.Open(s.cfg.Audit.Path())
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() > 64<<20 {
		return nil
	}
	idx, err := readRetirementIndex(io.NewSectionReader(f, 0, st.Size()))
	if err != nil {
		return nil
	}
	return idx
}

func (s *Server) retirementDecisionFor(ctx context.Context, h http.Header, owner, id string) retirementDecision {
	idx := s.retirementIndexSnapshot()
	if idx == nil {
		return retirementUnresolved
	}
	return idx.decide(owner, id, func(assetID string) (retirementAssetSnapshot, error) {
		return s.retirementSnapshot(ctx, h, assetID)
	})
}

func (s *Server) retirementTerminalSuccessor(ctx context.Context, h http.Header, owner, id string) string {
	idx := s.retirementIndexSnapshot()
	return idx.terminalSuccessor(owner, id, func(assetID string) (retirementAssetSnapshot, error) {
		return s.retirementSnapshot(ctx, h, assetID)
	})
}
func (s *Server) retirementSnapshot(ctx context.Context, h http.Header, id string) (retirementAssetSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	auth := immich.AuthHeaders(h)
	base := strings.TrimRight(s.cfg.UpstreamURL.String(), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/assets/"+url.PathEscape(id), nil)
	if err != nil {
		return retirementAssetSnapshot{}, err
	}
	req.Header = auth
	resp, err := s.client.Do(req)
	if err != nil {
		return retirementAssetSnapshot{}, err
	}
	defer resp.Body.Close()
	// Immich v3.4.2 reports absent or inaccessible as 400/404.
	// The independently verified owner of the successor and audit scope
	// are still required; broader auth and missing-history cases are open.
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusNotFound {
		return retirementAssetSnapshot{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return retirementAssetSnapshot{}, fmt.Errorf("asset status %d", resp.StatusCode)
	}
	var a struct {
		ID       string `json:"id"`
		Owner    string `json:"ownerId"`
		Checksum string `json:"checksum"`
		Trashed  *bool  `json:"isTrashed"`
		Offline  *bool  `json:"isOffline"`
		LibraryID json.RawMessage `json:"libraryId"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&a); err != nil {
		return retirementAssetSnapshot{}, err
	}
	if a.ID != id || a.Owner == "" || a.Trashed == nil || a.Offline == nil || *a.Offline {
		return retirementAssetSnapshot{}, fmt.Errorf("invalid or offline asset snapshot")
	}
	// Explicit null is the managed-library identity in the pinned API.
	// Missing or external identity cannot authorize a retirement rewrite.
	if string(a.LibraryID) != "null" {
		return retirementAssetSnapshot{}, fmt.Errorf("non-managed or unknown library identity")
	}
	hash, err := base64.StdEncoding.DecodeString(a.Checksum)
	if err != nil || len(hash) != 20 {
		return retirementAssetSnapshot{}, fmt.Errorf("invalid checksum")
	}
	m, err := immich.GetMarker(ctx, s.client, base, auth, id)
	if err != nil {
		return retirementAssetSnapshot{}, err
	}
	return retirementAssetSnapshot{exists: true, trashed: *a.Trashed, owner: a.Owner, checksum: hex.EncodeToString(hash), marker: m}, nil
}

type retirementStreamWriter struct {
	owner                   string
	resolve                 func(string, string) retirementDecision
	terminal                func(string, string) string
	lastType, lastNamespace string
	pending                 []retirementBufferedEvent
	pendingNext             string
	pendingBytes            int
}

type retirementBufferedEvent struct {
	raw    []byte
	extras [][]byte
}

// Only genuine own-delete events from the upstream stream can be evidence.
// Neither a partner event nor a synthetic alias/ACK can confirm retirement.
func retirementOwnDeleteID(raw []byte) string {
	var l syncLine
	var d struct {
		AssetID string `json:"assetId"`
	}
	if json.Unmarshal(raw, &l) != nil || l.Type != "AssetDeleteV1" || !strings.HasPrefix(l.Ack, "AssetDeleteV1|") || json.Unmarshal(l.Data, &d) != nil || hiddenID(d.AssetID) == "" {
		return ""
	}
	return d.AssetID
}

// Buffer only an unresolved terminal candidate and the following own deletes,
// bounded to prevent an unbounded wait or allocation. Keep all ACKs in order.
// No old event is released until the successor's genuine deletion is observed.
func (p *retirementStreamWriter) buffer(raw []byte, extras [][]byte) error {
	if len(p.pending) >= 4096 {
		return errRetirementUnresolved
	}
	size := len(raw)
	for _, b := range extras {
		size += len(b)
	}
	if size > 4<<20-p.pendingBytes {
		return errRetirementUnresolved
	}
	p.pendingBytes += size
	p.pending = append(p.pending, retirementBufferedEvent{raw: raw, extras: extras})
	return nil
}

func (p *retirementStreamWriter) finish() error {
	if len(p.pending) != 0 {
		return errRetirementUnresolved
	}
	return nil
}

func retirementNamespace(ack string) string {
	if strings.HasPrefix(ack, hiddenAckPrefix) {
		return "synthetic"
	}
	return strings.SplitN(ack, "|", 2)[0]
}
func (p *retirementStreamWriter) emit(w io.Writer, b []byte) error {
	var l syncLine
	if json.Unmarshal(b, &l) == nil {
		ns := retirementNamespace(l.Ack)
		// Native own deletes also need a fence when a synthetic alias
		// and a genuine upstream event share the displayed type.
		fenced := l.Type == "PartnerAssetV1" || l.Type == "PartnerAssetV2" || l.Type == "PartnerAssetDeleteV1" || l.Type == "AssetDeleteV1"
		if fenced && l.Type == p.lastType && ns != p.lastNamespace {
			fence := encodeLine(syncLine{Type: "SyncAckV1", Data: json.RawMessage(`{}`), Ack: hiddenAckPrefix + "retirement-fence"})
			if _, err := w.Write(fence); err != nil {
				return err
			}
		}
		p.lastType, p.lastNamespace = l.Type, ns
	} else {
		p.lastType, p.lastNamespace = "", ""
	}
	_, err := w.Write(b)
	return err
}
func (p *retirementStreamWriter) write(w io.Writer, raw []byte, extras [][]byte) error {
	id := retirementOwnDeleteID(raw)
	if len(p.pending) != 0 {
		if id == "" {
			return errRetirementUnresolved
		}
		if err := p.buffer(raw, extras); err != nil {
			return err
		}
		if id != p.pendingNext {
			return nil
		}
		events := p.pending
		old := retirementOwnDeleteID(events[0].raw)
		p.pending, p.pendingNext, p.pendingBytes = nil, "", 0
		// The original is a redundant retired copy, not a local deletion
		// command. The successor remains an ordinary own-delete event.
		resolve := func(owner, id string) retirementDecision {
			if owner == p.owner && id == old {
				return retirementConfirmed
			}
			return p.resolve(owner, id)
		}
		if err := p.writeResolved(w, events[0].raw, events[0].extras, resolve); err != nil {
			return err
		}
		for _, event := range events[1:] {
			if err := p.write(w, event.raw, event.extras); err != nil {
				return err
			}
		}
		return nil
	}
	err := p.writeResolved(w, raw, extras, p.resolve)
	if !errors.Is(err, errRetirementUnresolved) || id == "" || p.terminal == nil {
		return err
	}
	next := p.terminal(p.owner, id)
	if next == "" || next == id {
		return err
	}
	p.pendingNext = next
	return p.buffer(raw, extras)
}

func (p *retirementStreamWriter) writeResolved(w io.Writer, raw []byte, extras [][]byte, resolve func(string, string) retirementDecision) error {
	rewritten, changed, err := rewriteRetirementLine(raw, p.owner, resolve)
	if err != nil {
		return err
	}
	if !changed {
		// The stock own-delete injection sends the real row first and
		// shares its ACK with the alias. A mobile callback can ACK only
		// the real row before losing connectivity. In that case the
		// server will not replay the alias deletion on reconnect.
		// Emit only the corresponding synthetic delete first, with a
		// proxy-only ACK; keep intentional deletion semantics unchanged.
		id := retirementOwnDeleteID(raw)
		if id != "" {
			var after [][]byte
			for _, b := range extras {
				var l syncLine
				var d struct {
					AssetID string `json:"assetId"`
				}
				if json.Unmarshal(b, &l) == nil && l.Type == "AssetDeleteV1" && json.Unmarshal(l.Data, &d) == nil && d.AssetID == hiddenID(id) {
					l.Ack = hiddenAckPrefix + "own-delete-alias|" + id
					if err := p.emit(w, encodeLine(l)); err != nil {
						return err
					}
				} else {
					after = append(after, b)
				}
			}
			extras = after
		}
		if err := p.emit(w, raw); err != nil {
			return err
		}
		for _, b := range extras {
			if err := p.emit(w, b); err != nil {
				return err
			}
		}
		return nil
	}
	// Old alias must be retired before the real row can advance its genuine
	// checkpoint. Only alias operations associated with this same event
	// are reclassified; cloud/metadata lines stay after the real row.
	var original syncLine
	if err := json.Unmarshal(raw, &original); err != nil {
		return err
	}
	var old struct {
		ID      string `json:"id"`
		AssetID string `json:"assetId"`
	}
	if err := json.Unmarshal(original.Data, &old); err != nil {
		return err
	}
	id := old.ID
	if original.Type == "AssetDeleteV1" {
		id = old.AssetID
	}
	var after [][]byte
	for _, b := range extras {
		var l syncLine
		var d struct {
			ID      string `json:"id"`
			AssetID string `json:"assetId"`
		}
		if json.Unmarshal(b, &l) == nil && l.Type == original.Type && json.Unmarshal(l.Data, &d) == nil && (d.ID == hiddenID(id) || d.AssetID == hiddenID(id)) {
			l.Type = "Partner" + l.Type
			l.Ack = hiddenAckPrefix + "retirement-alias|" + id
			if err := p.emit(w, encodeLine(l)); err != nil {
				return err
			}
		} else {
			after = append(after, b)
		}
	}
	if err := p.emit(w, rewritten); err != nil {
		return err
	}
	for _, b := range after {
		if err := p.emit(w, b); err != nil {
			return err
		}
	}
	return nil
}
