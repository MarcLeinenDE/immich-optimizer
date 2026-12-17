package proxy

import (
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/downloadalias"
	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/immich"
	"github.com/miguelangel-nubla/immich-optimizer/internal/domain/entity"
)

// ordinaryAliasForm is intentionally narrower than Immich's accepted upload
// schema. Unknown, repeated or special fields cause observation to be skipped;
// they never affect normal upload handling.
func ordinaryAliasForm(path, boundary string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	mr := multipart.NewReader(f, boundary)
	seen := map[string]bool{}
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false
		}
		k := p.FormName()
		if seen[k] {
			return false
		}
		seen[k] = true
		switch k {
		case "assetData":
			if p.FileName() == "" {
				return false
			}
		case "deviceAssetId", "deviceId", "fileCreatedAt", "fileModifiedAt", "filename":
			if p.FileName() != "" {
				return false
			}
			b, err := io.ReadAll(io.LimitReader(p, 4097))
			if err != nil || len(b) == 0 || len(b) > 4096 {
				return false
			}
		default:
			return false
		}
	}
	return seen["assetData"] && seen["deviceAssetId"] && seen["deviceId"] && seen["fileCreatedAt"] && seen["fileModifiedAt"]
}

// observeUploadAlias assesses the candidate after regular conversion. Only
// explicit experimental opt-in allows replacing the outgoing result.
func (s *Server) observeUploadAlias(ctx context.Context, spec jobSpec, boundary string, targets []*targetPart) {
	if (!s.cfg.ObserveUploadAliases && !s.cfg.ReuseDownloadAliases) || s.cfg.Processor == nil || len(s.cfg.Downloads) == 0 || s.cfg.PassDownloads ||
		len(targets) != 1 || spec.method != http.MethodPost || spec.url.Path != "/api/assets" || spec.url.RawQuery != "" {
		return
	}
	t := targets[0]
	ext := filepath.Ext(t.fileName)
	if !downloadalias.SafeExtension(ext) {
		return
	}
	auth, ok := downloadAliasAuth(spec.header)
	if !ok {
		return
	}
	const limit int64 = 128 << 20
	st, err := os.Stat(t.srcPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit {
		return
	}
	// Bound simultaneous extra work. No waiting for a research slot.
	select {
	case s.downloadSem <- struct{}{}:
	default:
		return
	}
	defer func() { <-s.downloadSem }()
	if !ordinaryAliasForm(spec.spoolPath, boundary) {
		return
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	n, err := downloadalias.NewNative(s.cfg.UpstreamURL.String(), auth, s.client.Transport)
	if err != nil {
		return
	}
	// Native C identity always has priority over an optional alias candidate.
	if !n.UploadMiss(probe, t.sha1) {
		return
	}
	idx := s.aliasIndex
	if idx == nil {
		return
	}
	f, err := os.Open(t.srcPath)
	if err != nil {
		return
	}
	c, ok := idx.Lookup(probe, n, f, limit)
	_ = f.Close()
	if !ok {
		return
	}
	// Fetch exactly the native original B using the same caller.
	req, err := http.NewRequestWithContext(probe, http.MethodGet, "/api/assets/"+c.Asset.ID+"/original?edited=false", nil)
	if err != nil {
		return
	}
	req.Header = auth.Clone()
	resp, err := s.upstreamGet(probe, req, req.URL.Path, s.streamClient)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	dir, err := os.MkdirTemp("", "io-alias-proof-*")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)
	// Native snapshot supplies the filename; active download tasks decide
	// eligibility, not a hardcoded codec or private profile.
	sourceExt := filepath.Ext(c.Asset.Name)
	if !downloadalias.SafeExtension(sourceExt) || !s.downloadTask(c.Asset.Name) {
		return
	}
	src := filepath.Join(dir, "original"+sourceExt)
	if err := spoolTo(src, io.LimitReader(resp.Body, limit+1)); err != nil {
		return
	}
	in, err := os.Open(src)
	if err != nil {
		return
	}
	b, err := downloadalias.HashStream(in, limit)
	_ = in.Close()
	if err != nil || b.SHA1 != c.Metadata.StoredSHA1 {
		return
	}
	// Use precisely the configured download tasks and the actual source
	// spool, not a second unrelated download or claimed checksum.
	// Use the freshly verified native name, not a possibly stale name cache.
	res, err := s.convertDownload(entity.WithTaskInfo(probe, entity.TaskInfo{OriginalName: c.Asset.Name, Source: entity.SourceDownload}), src)
	if res != nil && res.Cleanup != nil {
		defer res.Cleanup()
	}
	if err != nil || res == nil || res.ProcessedFilePath == "" || res.ProcessedSize <= 0 {
		return
	}
	resultExt := filepath.Ext(res.ProcessedFilename)
	if resultExt == "" {
		resultExt = filepath.Ext(res.ProcessedFilePath)
	}
	if !downloadalias.SafeExtension(resultExt) || !strings.EqualFold(resultExt, ext) {
		return
	}
	out, err := os.Open(res.ProcessedFilePath)
	if err != nil {
		return
	}
	d, err := downloadalias.HashStream(out, limit)
	_ = out.Close()
	if err != nil || !c.Proof(b, d) || probe.Err() != nil {
		return
	}
	f, err = os.Open(t.srcPath)
	if err != nil {
		return
	}
	current, ok := idx.Lookup(probe, n, f, limit)
	_ = f.Close()
	if !ok || current != c || probe.Err() != nil || !n.ReusePreflight(probe, c) {
		return
	}
	// Deliberately no IDs, filenames, hashes or credentials in this log.
	s.logger.Printf("Download alias: exact derivative proof (shadow only)")
	// The ordinary engine already completed. Assess actual bytes and current
	// conversion policy before considering any optional substitution.
	assessment := reuseFallback
	if t.res != nil && t.res.Outcome == entity.OutcomeOptimized && t.res.Checked {
		source, err := immich.GetMarker(probe, s.client, s.cfg.UpstreamURL.String(), auth, c.Asset.ID)
		if err == nil && source != nil {
			f, err := os.Open(t.res.DeliverPath)
			if err == nil {
				regular, err := downloadalias.HashStream(f, limit)
				_ = f.Close()
				if err == nil && probe.Err() == nil {
					assessment = assessReuse(c, b, regular, source, t.res)
				}
			}
		}
	}
	s.logger.Printf("Download alias policy: %s (shadow only)", assessment)
	if !s.cfg.ReuseDownloadAliases || assessment != reuseNeedsPolicy {
		return
	}
	s.tryReuseDownload(probe, n, idx, c, b, src, t, limit)
}
