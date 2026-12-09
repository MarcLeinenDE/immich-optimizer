package proxy

// EXPERIMENT: opt-in, single completed library replacement only.
// Not a production-safe classifier for restored/retrashed or chained assets.
import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/immich"
)

func (s *Server) retirementDecisionFor(ctx context.Context, h http.Header, owner, id string) retirementDecision {
	if s.cfg.Audit == nil {
		return retirementUnresolved
	}
	f, err := os.Open(s.cfg.Audit.Path())
	if err != nil {
		return retirementUnresolved
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() > 64<<20 {
		return retirementUnresolved
	}
	idx, err := readRetirementIndex(io.NewSectionReader(f, 0, st.Size()))
	if err != nil {
		return retirementUnresolved
	}
	return idx.decide(owner, id, func(assetID string) (retirementAssetSnapshot, error) {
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
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&a); err != nil {
		return retirementAssetSnapshot{}, err
	}
	if a.ID != id || a.Owner == "" || a.Trashed == nil || a.Offline == nil || *a.Offline {
		return retirementAssetSnapshot{}, fmt.Errorf("invalid or offline asset snapshot")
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
	lastType, lastNamespace string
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
		partner := l.Type == "PartnerAssetV1" || l.Type == "PartnerAssetV2" || l.Type == "PartnerAssetDeleteV1"
		if partner && l.Type == p.lastType && ns != p.lastNamespace {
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
	rewritten, changed, err := rewriteRetirementLine(raw, p.owner, p.resolve)
	if err != nil {
		return err
	}
	if !changed {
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
