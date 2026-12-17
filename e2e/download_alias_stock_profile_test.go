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
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/downloadalias"
)

// TestDownloadAliasStockProfile exercises actual reuse mode with the
// unmodified bundled lossy JPEG XL profile, including its size guard.
func TestDownloadAliasStockProfile(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cache := sharedDir(t) + ":/undone/.download-alias-index"
	u, control := newUser(t), newUser(t)
	env := map[string]string{"IO_MODE": "proxy", "IO_TASKS_FILE": "/cfg/profile1/tasks.yaml", "IO_PROXY_DOWNLOAD_REUSE": "observe"}
	_, observe := startOptimizer(t, env, true, sharedDir(t)+":/undone", cache)
	input := filepath.Join(mediaDir, "photo.jpg")
	status, out := u.upload(t, observe, input, "photo.jpg", nil)
	if status != http.StatusCreated {
		t.Fatalf("stock initial: %d %v", status, out)
	}
	a := u.waitReady(t, out["id"])
	before := u.marker(t, a.ID)
	if a.OriginalMimeType != "image/jxl" || before == nil {
		t.Fatal("expected stock JPEG XL conversion")
	}
	get := func(who *user, base, id string) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/assets/"+id+"/original?edited=false", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(who.key[0], who.key[1])
		resp, err := httpc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || len(data) == 0 || len(data) >= 1<<20 {
			t.Fatal("download failed")
		}
		return data
	}
	b, c := get(u, immichURL, a.ID), get(u, observe, a.ID)
	if len(c) < 2 || c[0] != 0xff || c[1] != 0xd8 || bytes.Equal(b, c) {
		t.Fatal("expected JPEG derivative")
	}
	cd, err := downloadalias.HashStream(bytes.NewReader(c), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var row struct {
		Value downloadalias.Metadata `json:"value"`
	}
	must(t, u.key, http.MethodGet, "/assets/"+a.ID+"/metadata/immich-optimizer-download-"+cd.SHA256, nil, &row)
	if row.Value.SHA256 != cd.SHA256 {
		t.Fatal("native hint missing")
	}
	p := filepath.Join(t.TempDir(), "download.jpg")
	if err := os.WriteFile(p, c, 0600); err != nil {
		t.Fatal(err)
	}
	// Independent owner, normal conversion only, same exact C and filename.
	status, out = control.upload(t, observe, p, "download.jpg", nil)
	if status != http.StatusCreated {
		t.Fatalf("stock control: %d %v", status, out)
	}
	dAsset := control.waitReady(t, out["id"])
	d := get(control, immichURL, dAsset.ID)
	if dAsset.OriginalMimeType != "image/jxl" || control.marker(t, dAsset.ID) == nil {
		t.Fatal("expected regular JXL conversion")
	}
	t.Logf("stock profile1 actual byte sizes B=%d C=%d D=%d; B equals D=%t", len(b), len(c), len(d), bytes.Equal(b, d))
	env["IO_PROXY_DOWNLOAD_REUSE"] = "reuse"
	name, reuse := startOptimizer(t, env, true, sharedDir(t)+":/undone", cache)
	status, out = u.upload(t, reuse, p, "download.jpg", nil)
	log, err := exec.Command("docker", "logs", name).CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	logs := string(log)
	if strings.Count(logs, "Download alias: exact derivative proof (shadow only)") != 1 {
		t.Fatal("stock exact proof missing")
	}
	selected := strings.Contains(logs, "Download alias: selected verified stored output (explicit opt-in)")
	switch {
	case bytes.Equal(b, d):
		if selected || status != http.StatusOK || out["id"] != a.ID || len(u.live(t)) != 1 {
			t.Fatal("identical regular result changed")
		}
		t.Log("stock profile1 ordinary conversion already deduplicates")
	case len(b) >= len(c) || len(d) >= len(c):
		if selected || status != http.StatusCreated || out["id"] == a.ID || out["id"] == "" || len(u.live(t)) != 2 {
			t.Fatalf("stock size guard failed: %d %v", status, out)
		}
		u.waitReady(t, out["id"])
		if !bytes.Equal(d, get(u, immichURL, out["id"])) {
			t.Fatal("stock fallback differed from control")
		}
		t.Log("stock profile1 preserves regular output when compression size gate fails")
	default:
		if !selected || status != http.StatusOK || out["id"] != a.ID || out["status"] != "duplicate" || len(u.live(t)) != 1 {
			t.Fatalf("eligible stock reuse failed: %d %v; policy=%s", status, out, logs)
		}
		t.Logf("stock profile1 selected verified JXL and returned native duplicate; avoided %d additional media bytes", len(d))
		if len(b) > len(d) {
			t.Log("existing B larger than D: library-storage policy avoids a new asset")
		}
	}
	if !reflect.DeepEqual(before, u.marker(t, a.ID)) || !bytes.Equal(b, get(u, immichURL, a.ID)) {
		t.Fatal("stock source changed")
	}
	t.Log("unmodified stock JPEG XL profile reuse policy checks passed")
}
