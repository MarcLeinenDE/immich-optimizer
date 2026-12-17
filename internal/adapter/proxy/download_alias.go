package proxy

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/downloadalias"
	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/immich"
)

// observeDownloadAlias is an optional research observation, executed only
// after successful conversion and before the original spool is removed.
// Failure must never change download bytes, status, or native upload/sync
// behavior. Only an ordinary authenticated full GET is in scope.
func (s *Server) observeDownloadAlias(ctx context.Context, r *http.Request, storedPath, emittedPath, srcExt, outExt string) {
	if !s.cfg.ObserveDownloadAliases || r.Method != http.MethodGet ||
		r.Header.Get("Range") != "" || !downloadalias.SafeExtension(srcExt) ||
		!downloadalias.SafeExtension(outExt) {
		return
	}
	id, _, ok := originalID(r)
	if !ok {
		return
	}
	// Never drop query credentials or change the meaning of a shared-link
	// request. Only the normal edited preference is recognized.
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return
	}
	if r.URL.RawQuery != "" {
		if len(q) != 1 || len(q["edited"]) != 1 ||
			(q.Get("edited") != "true" && q.Get("edited") != "false") {
			return
		}
	}
	auth, allowed := downloadAliasAuth(r.Header)
	if !allowed {
		return
	}

	// Limit additional work; the source and converted output are already
	// on disk. Neither file is read fully into memory.
	const limit int64 = 128 << 20
	for _, path := range []string{storedPath, emittedPath} {
		st, err := os.Stat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit {
			return
		}
	}
	stored, err := os.Open(storedPath) // paths are owned by the download spool
	if err != nil {
		return
	}
	defer stored.Close()
	emitted, err := os.Open(emittedPath)
	if err != nil {
		return
	}
	defer emitted.Close()

	// Independent deadline for optional metadata operations; never retain
	// caller credentials or retry writes outside this preparation.
	observeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	n, err := downloadalias.NewNative(s.cfg.UpstreamURL.String(), auth, s.client.Transport)
	if err != nil {
		return
	}
	c, err := n.RegisterCandidate(observeCtx, id, stored, emitted, limit)
	if err != nil {
		s.logger.Debugf("Download alias observation skipped")
		return
	}
	if s.aliasIndex != nil {
		if err := s.aliasIndex.Remember(observeCtx, c); err != nil {
			s.logger.Debugf("Download alias hint not cached")
		}
	}
}

// downloadAliasAuth excludes all known higher-priority native shared-link
// and session header variants before forwarding a single caller credential.
func downloadAliasAuth(h http.Header) (http.Header, bool) {
	if len(h.Values("X-Immich-Share-Slug")) != 0 {
		return nil, false
	}
	auth := immich.AuthHeaders(h)
	if len(auth) != 1 || (len(auth.Values("Authorization")) != 1 && len(auth.Values("X-Api-Key")) != 1) {
		return nil, false
	}
	if len(auth.Values("Authorization")) == 1 && !strings.HasPrefix(auth.Get("Authorization"), "Bearer ") {
		return nil, false
	}
	return auth, true
}
