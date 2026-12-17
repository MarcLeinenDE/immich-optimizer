package downloadalias

import (
	"context"
	"encoding/hex"
	"net/http"
)

type uploadCheckItem struct {
	ID       string `json:"id"`
	Checksum string `json:"checksum"`
}

type uploadCheckResult struct {
	ID        string  `json:"id"`
	Action    string  `json:"action"`
	Reason    *string `json:"reason"`
	AssetID   *string `json:"assetId"`
	IsTrashed *bool   `json:"isTrashed"`
}

func (r uploadCheckResult) valid() bool {
	switch r.Action {
	case "accept":
		return r.Reason == nil && r.AssetID == nil && r.IsTrashed == nil
	case "reject":
		return r.Reason != nil && *r.Reason == "duplicate" && r.AssetID != nil && uuid.MatchString(*r.AssetID) && r.IsTrashed != nil
	default:
		return false
	}
}

// checkUploads is a read-only native preflight under the current caller's
// upload permission. It does not create an asset or reserve its identity.
func (n *Native) checkUploads(ctx context.Context, items []uploadCheckItem) (map[string]uploadCheckResult, bool) {
	if n == nil || ctx.Err() != nil || len(items) == 0 || len(items) > 2 {
		return nil, false
	}
	expected := map[string]bool{}
	for _, i := range items {
		if i.ID == "" || expected[i.ID] || !validHex(i.Checksum, 20) {
			return nil, false
		}
		expected[i.ID] = true
	}
	var out struct {
		Results []uploadCheckResult `json:"results"`
	}
	if err := n.call(ctx, http.MethodPost, "/assets/bulk-upload-check", map[string]any{"assets": items}, &out); err != nil || len(out.Results) != len(items) || ctx.Err() != nil {
		return nil, false
	}
	results := map[string]uploadCheckResult{}
	for _, r := range out.Results {
		if !expected[r.ID] || !r.valid() {
			return nil, false
		}
		if _, ok := results[r.ID]; ok {
			return nil, false
		}
		results[r.ID] = r
	}
	return results, true
}

// UploadMiss refuses alias consideration for ANY native duplicate of the
// actual upload checksum, even a trashed or external-library asset.
func (n *Native) UploadMiss(ctx context.Context, actualSHA1 string) bool {
	results, ok := n.checkUploads(ctx, []uploadCheckItem{{"uploaded", actualSHA1}})
	return ok && results["uploaded"].Action == "accept"
}

// ReusePreflight rechecks C and B together immediately after byte proof.
// This is necessary but not sufficient for reuse: the caller must already
// have authorized and revalidated an owned active native snapshot, and
// verified actual bytes. Native APIs provide no atomic reservation.
func (n *Native) ReusePreflight(ctx context.Context, c Candidate) bool {
	m := c.Metadata
	if !c.Asset.eligible() || !uuid.MatchString(c.Asset.ID) || !m.valid(prefix+m.SHA256) || m.StoredSHA1 != hex.EncodeToString(c.Asset.Stored[:]) {
		return false
	}
	results, ok := n.checkUploads(ctx, []uploadCheckItem{{"uploaded", m.SHA1}, {"stored", m.StoredSHA1}})
	if !ok || results["uploaded"].Action != "accept" {
		return false
	}
	b := results["stored"]
	return b.Action == "reject" && *b.AssetID == c.Asset.ID && !*b.IsTrashed
}
