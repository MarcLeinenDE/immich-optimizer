package proxy

// Research prototype only. Connected by the opt-in live experiment.
// Confirm a completed, single library replacement from durable audit evidence
// plus current authoritative asset metadata. Do not treat unresolved evidence
// as permission to forward a destructive sync event.
import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/miguelangel-nubla/immich-optimizer/internal/audit"
	"github.com/miguelangel-nubla/immich-optimizer/internal/domain/entity"
)

type retirementKey struct{ owner, old string }
type retirementProof struct {
	next, originalHash, convertedHash string
	complete, ambiguous               bool
}
type retirementIndex map[retirementKey]retirementProof

// Read the existing append-only journal. This small experiment deliberately
// reads a snapshot rather than implementing a production tailing index.
func readRetirementIndex(r io.Reader) (retirementIndex, error) {
	out := make(retirementIndex)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var e audit.Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("invalid audit snapshot: %w", err)
		}
		if e.Source != "library" || e.DryRun || e.User == "" || hiddenID(e.User) == "" || hiddenID(e.Asset) == "" {
			continue
		}
		switch e.Event {
		case "verified", "replaced", "finalized", "rolled_back", "second_copy_trashed":
		default:
			continue
		}
		k := retirementKey{e.User, e.Asset}
		previous, found := out[k]
		if e.Event == "rolled_back" {
			if found && previous.next == e.NewAsset && !previous.complete && !previous.ambiguous {
				delete(out, k)
			}
			continue
		}
		p := retirementProof{next: e.NewAsset, originalHash: strings.ToLower(e.OriginalSHA1), convertedHash: strings.ToLower(e.ConvertedSHA1), complete: e.Event == "replaced"}
		if p.next == e.Asset || hiddenID(p.next) == "" {
			p.ambiguous = true
		}
		if found && (previous.next != p.next || previous.ambiguous) {
			p.ambiguous = true
		}
		// Never allow a later verified event to erase completed evidence.
		if found && previous.complete && previous.next == p.next && e.Event == "verified" {
			continue
		}
		out[k] = p
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

type retirementAssetSnapshot struct {
	exists, trashed bool
	owner, checksum string
	marker          *entity.Marker
}
type retirementDecision uint8

const (
	retirementUnrelated retirementDecision = iota
	retirementConfirmed
	retirementUnresolved
)

func validRetirementHash(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 20
}

// Only a completed single replacement, same owner, actual current checksum,
// original checksum and matching marker qualifies. A missing or uncertain
// successor does not become an ordinary destructive event automatically.
// Restore/retrash generations and multi-step chains are intentionally outside
// this prototype; a caller must not enable it as production deletion logic.
func (idx retirementIndex) decide(owner, old string, read func(string) (retirementAssetSnapshot, error)) retirementDecision {
	p, ok := idx[retirementKey{owner, old}]
	if !ok {
		return retirementUnrelated
	}
	if !p.complete || p.ambiguous || !validRetirementHash(p.originalHash) || !validRetirementHash(p.convertedHash) || p.originalHash == p.convertedHash || read == nil {
		return retirementUnresolved
	}
	previous, err := read(old)
	if err != nil || (previous.exists && (previous.owner != owner || !previous.trashed || !strings.EqualFold(previous.checksum, p.originalHash))) {
		return retirementUnresolved
	}
	next, err := read(p.next)
	if err != nil || !next.exists || next.trashed || next.owner != owner || !strings.EqualFold(next.checksum, p.convertedHash) {
		return retirementUnresolved
	}
	m := next.marker
	if m == nil || m.V != entity.MarkerVersion || m.Kept || m.State != "" || m.Source != "library" || m.Replaces != old || len(m.Earlier) != 0 || !strings.EqualFold(m.SHA1, p.originalHash) || !strings.EqualFold(m.OutputSHA1, p.convertedHash) {
		return retirementUnresolved
	}
	return retirementConfirmed
}

// terminalSuccessor identifies a candidate, not an authorization to rewrite.
// Two absent snapshots alone are ambiguous (including access failures). Only
// a matching pair of genuine own-delete stream events may confirm this case.
func (idx retirementIndex) terminalSuccessor(owner, old string, read func(string) (retirementAssetSnapshot, error)) string {
	p, ok := idx[retirementKey{owner, old}]
	if !ok || !p.complete || p.ambiguous || !validRetirementHash(p.originalHash) || !validRetirementHash(p.convertedHash) || p.originalHash == p.convertedHash || read == nil {
		return ""
	}
	// A successor that is itself retired is outside the single-hop experiment.
	if _, chained := idx[retirementKey{owner, p.next}]; chained {
		return ""
	}
	previous, err := read(old)
	if err != nil || previous.exists {
		return ""
	}
	next, err := read(p.next)
	if err != nil || next.exists {
		return ""
	}
	return p.next
}

var errRetirementUnresolved = errors.New("optimizer retirement evidence unresolved")

// Translate one line before it is sent to the mobile client. Existing app
// partner DTOs update/delete the remote row without touching local media.
// Same JSON data and acknowledgment token. A production stream integration
// must also prevent native and rewritten partner batches sharing ack cursors.
func rewriteRetirementLine(raw []byte, owner string, resolve func(string, string) retirementDecision) ([]byte, bool, error) {
	var l syncLine
	//nolint:nilerr // Preserve opaque sync lines that cannot be classified.
	if json.Unmarshal(raw, &l) != nil || resolve == nil {
		return raw, false, nil
	}
	var d struct {
		ID        string  `json:"id"`
		AssetID   string  `json:"assetId"`
		Owner     string  `json:"ownerId"`
		DeletedAt *string `json:"deletedAt"`
	}
	//nolint:nilerr // Preserve payloads outside the experiment's recognized DTOs.
	if json.Unmarshal(l.Data, &d) != nil {
		return raw, false, nil
	}
	id := d.ID
	switch l.Type {
	case "AssetV1", "AssetV2":
		if d.DeletedAt == nil || d.Owner != owner || owner == "" {
			return raw, false, nil
		}
	case "AssetDeleteV1":
		id = d.AssetID
		if owner == "" {
			return raw, false, nil
		}
	default:
		return raw, false, nil
	}
	if real, ok := realID(id); ok {
		id = real
	}
	if hiddenID(id) == "" {
		return raw, false, nil
	}
	switch resolve(owner, id) {
	case retirementUnrelated:
		return raw, false, nil
	case retirementUnresolved:
		return nil, false, errRetirementUnresolved
	case retirementConfirmed:
		l.Type = "Partner" + l.Type
		return encodeLine(l), true, nil
	default:
		return nil, false, errRetirementUnresolved
	}
}
