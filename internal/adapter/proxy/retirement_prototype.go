package proxy

// Research prototype only. Connected by the opt-in live experiment.
// Confirm completed library replacements from durable audit evidence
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
	complete, ambiguous, verified     bool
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
		// Recovery finalization deliberately has no hashes in its audit entry.
		// It completes only a matching, previously verified replacement
		// without a review note; an unverified or review recovery is not proof.
		if e.Event == "finalized" && found && previous.next == e.NewAsset {
			if e.Detail == "" && !previous.ambiguous && (previous.verified || previous.complete) {
				previous.complete = true
			} else {
				previous.complete = false
				previous.ambiguous = true
			}
			out[k] = previous
			continue
		}
		p := retirementProof{next: e.NewAsset, originalHash: strings.ToLower(e.OriginalSHA1), convertedHash: strings.ToLower(e.ConvertedSHA1), complete: e.Event == "replaced", verified: e.Event == "verified"}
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
	external        bool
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

// Bound the number of lookups for the occasional reconversion. Do not
// follow an unverified link, loop, or a chain with no active successor.
const maxRetirementChain = 16

// A completed chain requires an active same-owner successor and an exact
// correspondence between the journal links, the final marker's version
// history, and the checksums of the surviving retired assets. The journal's
// original hash denotes the first version, not each intermediate file.
// This still cannot establish the user's intent for a later restore/retrash,
// or the freshness of the phone's local bytes.
func (idx retirementIndex) decide(owner, old string, read func(string) (retirementAssetSnapshot, error)) retirementDecision {
	first, ok := idx[retirementKey{owner, old}]
	if !ok {
		return retirementUnrelated
	}
	if read == nil {
		return retirementUnresolved
	}
	type link struct {
		id    string
		proof retirementProof
	}
	var links []link
	seen := map[string]bool{}
	id := old
	p := first
	for {
		if len(links) >= maxRetirementChain || seen[id] || !p.complete || p.ambiguous ||
			!validRetirementHash(p.originalHash) || !validRetirementHash(p.convertedHash) ||
			p.originalHash != first.originalHash || p.originalHash == p.convertedHash ||
			hiddenID(p.next) == "" || seen[p.next] || p.next == id {
			return retirementUnresolved
		}
		seen[id] = true
		links = append(links, link{id: id, proof: p})
		id = p.next
		if following, found := idx[retirementKey{owner, id}]; found {
			p = following
			continue
		}
		break
	}
	next, err := read(id)
	if err != nil || !next.exists || next.external || next.trashed || next.owner != owner || !strings.EqualFold(next.checksum, p.convertedHash) {
		return retirementUnresolved
	}
	m := next.marker
	if m == nil || m.V != entity.MarkerVersion || m.Kept || m.State != "" || m.Source != "library" ||
		m.Replaces != links[len(links)-1].id || !strings.EqualFold(m.SHA1, first.originalHash) ||
		!strings.EqualFold(m.OutputSHA1, p.convertedHash) || len(m.Earlier) >= maxRetirementChain {
		return retirementUnresolved
	}
	// The requested old asset can be an intermediate version. Match the
	// suffix of the final marker to the exact number of journal links.
	hashes := []string{strings.ToLower(m.SHA1)}
	for _, earlier := range m.Earlier {
		hashes = append(hashes, strings.ToLower(earlier.SHA1))
	}
	hashes = append(hashes, strings.ToLower(m.OutputSHA1))
	offset := len(hashes) - len(links) - 1
	if offset < 0 {
		return retirementUnresolved
	}
	seenHash := map[string]bool{}
	for _, hash := range hashes {
		if !validRetirementHash(hash) || seenHash[hash] {
			return retirementUnresolved
		}
		seenHash[hash] = true
	}
	for i, l := range links {
		if l.proof.convertedHash != hashes[offset+i+1] {
			return retirementUnresolved
		}
		previous, err := read(l.id)
		if err != nil || (previous.exists && (previous.external || previous.owner != owner || !previous.trashed || !strings.EqualFold(previous.checksum, hashes[offset+i]))) {
			return retirementUnresolved
		}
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
