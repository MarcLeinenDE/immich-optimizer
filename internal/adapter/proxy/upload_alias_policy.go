package proxy

import (
	"encoding/hex"
	"path/filepath"
	"strings"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/downloadalias"
	"github.com/miguelangel-nubla/immich-optimizer/internal/domain/entity"
)

type reuseAssessment string

const (
	reuseFallback    reuseAssessment = "regular output required"
	reuseSameBytes   reuseAssessment = "already equivalent to regular output"
	reuseNeedsPolicy reuseAssessment = "different output requires explicit policy"
)

func canonicalDigest(s string, n int) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == n && hex.EncodeToString(b) == s
}

// assessReuse compares the proven stored B and actual regular result D.
// It does NOT authorize substitution. A marker is user-writable metadata,
// not proof of quality, and matching tasks may have arbitrary side effects.
// Different bytes require an explicit future policy even if all gates pass.
func assessReuse(c downloadalias.Candidate, b, d downloadalias.Digests, source *entity.Marker, res *entity.ConvertResult) reuseAssessment {
	if res == nil || res.Outcome != entity.OutcomeOptimized || !res.Checked || source == nil || res.Marker == nil {
		return reuseFallback
	}
	m := res.Marker
	if m.V != entity.MarkerVersion || source.V != entity.MarkerVersion || m.Source != string(entity.SourceProxy) ||
		m.State != "" || m.Replaces != "" || m.Kept || source.State != "" || source.Kept ||
		m.MotionPhotos != "" || m.GainMaps != "" || source.MotionPhotos != "" || source.GainMaps != "" {
		return reuseFallback
	}
	if !canonicalDigest(b.SHA256, 32) || !canonicalDigest(d.SHA256, 32) || !canonicalDigest(b.SHA1, 20) || !canonicalDigest(d.SHA1, 20) ||
		b.SHA1 != c.Metadata.StoredSHA1 || b.SHA1 != hex.EncodeToString(c.Asset.Stored[:]) ||
		m.SHA1 != c.Metadata.SHA1 || m.Size != c.Metadata.Size || res.OriginalSize != m.Size ||
		source.OutputSHA1 != b.SHA1 || source.OutputSize != b.Size || m.OutputSHA1 != d.SHA1 || m.OutputSize != d.Size || res.OutputSize != d.Size ||
		b.Size <= 0 || d.Size <= 0 || b.Size >= m.Size || d.Size >= m.Size {
		return reuseFallback
	}
	// B already exists: adding a distinct D consumes D additional bytes,
	// even if D is smaller than B. Both candidates must still shrink C.
	// Native preflight is not a reservation: if B disappears concurrently,
	// the ordinary native upload can create B instead of returning duplicate.
	ext := filepath.Ext(c.Asset.Name)
	if !downloadalias.SafeExtension(ext) || !strings.EqualFold(ext, filepath.Ext(source.OutputName)) ||
		!strings.EqualFold(ext, filepath.Ext(res.DeliverName)) || res.DeliverName != m.OutputName {
		return reuseFallback
	}
	// Exact equality means the existing regular engine already emits B.
	// Never change it merely to obtain a new optimization label.
	if b == d {
		return reuseSameBytes
	}
	if !canonicalDigest(m.ConfigSHA256, 32) || m.ConfigSHA256 != source.ConfigSHA256 ||
		strings.TrimSpace(m.Task) == "" || m.Task != source.Task || strings.TrimSpace(m.TaskCommand) == "" || m.TaskCommand != source.TaskCommand {
		return reuseFallback
	}
	return reuseNeedsPolicy
}
