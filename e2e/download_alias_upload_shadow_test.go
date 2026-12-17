//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/downloadalias"
)

// TestDownloadAliasUploadShadow checks actual upload observation without
// changing the original optimizer's reimport outcome.
func TestDownloadAliasUploadShadow(t *testing.T) {
	cache := sharedDir(t) + ":/undone/.download-alias-index"
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	u, other := newUser(t), newUser(t)
	env := map[string]string{"IO_MODE": "proxy", "IO_TASKS_FILE": "/cfg/profile1/tasks.yaml", "IO_PROXY_DOWNLOAD_REUSE": "observe"}
	_, download := startOptimizer(t, env, true, sharedDir(t)+":/undone", cache)
	status, out := u.upload(t, download, filepath.Join(mediaDir, "photo.jpg"), "photo.jpg", nil)
	if status != http.StatusCreated {
		t.Fatalf("initial upload: %d %v", status, out)
	}
	a := u.waitReady(t, out["id"])
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, download+"/api/assets/"+a.ID+"/original?edited=true", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(u.key[0], u.key[1])
	resp, err := httpc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || len(data) == 0 || len(data) >= 1<<20 {
		t.Fatal("download failed")
	}
	d, err := downloadalias.HashStream(bytes.NewReader(data), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var row struct {
		Value downloadalias.Metadata `json:"value"`
	}
	must(t, u.key, http.MethodGet, "/assets/"+a.ID+"/metadata/immich-optimizer-download-"+d.SHA256, nil, &row)
	if row.Value.SHA256 != d.SHA256 {
		t.Fatal("download hook did not register")
	}
	p := filepath.Join(t.TempDir(), "download.jpg")
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	env["IO_PROXY_DOWNLOAD_REUSE"] = "observe"
	name, upload := startOptimizer(t, env, true, sharedDir(t)+":/undone", cache)
	count := func() int {
		t.Helper()
		logs, err := exec.Command("docker", "logs", name).CombinedOutput()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(logs), "Download alias: exact derivative proof (shadow only)")
	}
	status, out = u.upload(t, upload, p, "download.jpg", nil)
	if status != http.StatusCreated || out["id"] == a.ID || out["id"] == "" {
		t.Fatalf("shadow altered native reimport: %d %v", status, out)
	}
	if count() != 1 {
		t.Fatalf("expected one exact proof, got %d", count())
	}
	u.waitReady(t, out["id"])
	if len(u.live(t)) != 2 {
		t.Fatal("shadow suppressed upload")
	}
	t.Log("real reimport produced exact shadow proof and unchanged HTTP 201/additional asset")
	// The same bytes in another account cannot match the owner record.
	status, out = other.upload(t, upload, p, "download.jpg", nil)
	if status != http.StatusCreated || count() != 1 {
		t.Fatalf("foreign upload changed or proved: %d %v", status, out)
	}
	// Extra form semantics must bypass the shadow path, leaving native handling.
	status, out = u.upload(t, upload, p, "download.jpg", map[string]string{"isFavorite": "true"})
	if (status != http.StatusOK && status != http.StatusCreated) || count() != 1 {
		t.Fatalf("special form altered or proved: %d %v", status, out)
	}
	// With feature disabled, no observation even for the same exact bytes.
	delete(env, "IO_PROXY_DOWNLOAD_REUSE")
	offName, off := startOptimizer(t, env, true, sharedDir(t)+":/undone", cache)
	status, out = u.upload(t, off, p, "download.jpg", nil)
	if status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("default upload: %d %v", status, out)
	}
	logs, err := exec.Command("docker", "logs", offName).CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logs), "Download alias: exact derivative proof") {
		t.Fatal("default emitted shadow proof")
	}
	t.Log("foreign account, special form and default off do not produce proof")
	t.Log("download alias upload shadow checks passed")
}
