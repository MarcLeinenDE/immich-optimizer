package downloadalias

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RetentionReport counts only local hint records. The age is time since the
// record was last written, not the asset's age or last access.
type RetentionReport struct {
	Eligible  int
	Removed   int
	Ambiguous int
	Skipped   int
}

// PruneBefore is explicit maintenance, never called during upload/download.
// A dry run does not create lock files or alter the filesystem. Apply shares
// the writer's shard lock, rechecks entries under that lock, never removes
// ambiguous/invalid records or follows symlinks, and never contacts Immich.
// Do not use against a volume writable by untrusted processes.
func (i *DirectIndex) PruneBefore(ctx context.Context, cutoff time.Time, apply bool) (RetentionReport, error) {
	var report RetentionReport
	if i == nil || i.root == "" || cutoff.IsZero() || !cutoff.Before(time.Now()) {
		return report, errors.New("invalid retention cutoff")
	}
	st, err := os.Lstat(i.root)
	if errors.Is(err, os.ErrNotExist) {
		return report, nil
	}
	if err != nil {
		return report, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return report, errors.New("invalid cache directory")
	}
	for j := 0; j < 256; j++ {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		dir := filepath.Join(i.root, fmt.Sprintf("%02x", j))
		st, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return report, err
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			report.Skipped++
			continue
		}
		if err := i.pruneShard(ctx, dir, cutoff, apply, &report); err != nil {
			return report, err
		}
	}
	return report, nil
}

func (i *DirectIndex) pruneShard(ctx context.Context, dir string, cutoff time.Time, apply bool, report *RetentionReport) error {
	if apply {
		unlock, err := lockShard(ctx, dir)
		if err != nil {
			return err
		}
		defer unlock()
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	names, err := f.Readdirnames(i.perShard + 3)
	_ = f.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(names) > i.perShard+2 {
		return errors.New("cache shard exceeds maintenance limit")
	}
	for _, name := range names {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if name == ".lock" {
			continue
		}
		digest := strings.TrimSuffix(name, ".json")
		if !strings.HasSuffix(name, ".json") || !validHex(digest, 32) {
			report.Skipped++
			continue
		}
		path := filepath.Join(dir, name)
		st, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() || st.Size() > maxHintBytes {
			report.Skipped++
			continue
		}
		r, err := readDirect(path)
		_, expected, ok := i.location(r.Owner, r.Metadata.SHA256)
		if err != nil || !ok || expected != path {
			report.Skipped++
			continue
		}
		if r.Ambiguous {
			report.Ambiguous++
			continue
		}
		if !st.ModTime().Before(cutoff) {
			continue
		}
		report.Eligible++
		if apply {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			report.Removed++
		}
	}
	return nil
}
