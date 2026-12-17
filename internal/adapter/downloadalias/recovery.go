package downloadalias

import (
	"context"
	"errors"
	"sort"
)

// RestoreReport counts cached hints, not verified backups. On a scan error
// no new hints are published. After a successful scan, a local write error
// may leave a partially populated cache; every lookup still revalidates.
type RestoreReport struct {
	Hints     int
	Ambiguous int
}

// RestoreFromNative is an explicit maintenance operation, never invoked from
// the upload or download path. It reads only using the supplied caller,
// retains no credentials, and performs no native writes or sync ACKs.
// Native pagination is not an atomic snapshot. Run during quiet maintenance.
// Existing ambiguous records remain poisoned; no existing hints are erased.
func (i *DirectIndex) RestoreFromNative(ctx context.Context, n *Native, maxAssets, maxRecords int) (RestoreReport, error) {
	var report RestoreReport
	if i == nil || i.root == "" || n == nil {
		return report, errors.New("missing index or native client")
	}
	scan := NewIndex(n)
	if err := scan.Rebuild(ctx, maxAssets, maxRecords); err != nil {
		return report, err
	}
	// The scanner is private to this operation and cannot refresh concurrently.
	keys := make([]string, 0, len(scan.entries))
	for k := range scan.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		entry := scan.entries[k]
		if err := i.remember(ctx, entry.c, entry.ambiguous); err != nil {
			return report, err
		}
		report.Hints++
		if entry.ambiguous {
			report.Ambiguous++
		}
	}
	return report, nil
}
