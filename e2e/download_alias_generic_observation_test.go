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

// TestDownloadAliasGenericObservation proves the same shadow path works for
// a user-defined WebP -> PNG download, as well as shipped JPEG XL profiles.
// No real upload is suppressed; this is not a generic reuse approval.
func TestDownloadAliasGenericObservation(t *testing.T) {
	cache := sharedDir(t) + ":/undone/.download-alias-index"
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	const profile = `downloads:
- name: webp-to-png
  command: 'vips copy "{{.src_folder}}/{{.name}}.{{.extension}}" "{{.dst_folder}}/{{.name}}.png"'
  extensions: [webp]
tasks:
- name: webp-output
  command: 'vips copy "{{.src_folder}}/{{.name}}.{{.extension}}" "{{.dst_folder}}/{{.name}}.webp[Q=60]"'
  extensions: [jpg, jpeg, png]
- name: keep
  command: ""
  extensions: [webp]
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tasks.yaml"), []byte(profile), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	u := newUser(t)
	env := map[string]string{"IO_MODE": "proxy", "IO_TASKS_FILE": "/test-profile/tasks.yaml", "IO_PROXY_DOWNLOAD_REUSE": "observe"}
	_, download := startOptimizer(t, env, true, dir+":/test-profile:ro", sharedDir(t)+":/undone", cache)
	status, out := u.upload(t, download, filepath.Join(mediaDir, "photo.jpg"), "photo.jpg", nil)
	if status != http.StatusCreated {
		t.Fatalf("initial upload: %d %v", status, out)
	}
	a := u.waitReady(t, out["id"])
	if a.OriginalMimeType != "image/webp" {
		t.Fatalf("fixture did not produce WebP: %s", a.OriginalMimeType)
	}
	get := func(base string) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/assets/"+a.ID+"/original?edited=false", nil)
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
		return data
	}
	b, c := get(immichURL), get(download)
	if bytes.Equal(b, c) || !bytes.HasPrefix(c, []byte{137, 80, 78, 71, 13, 10, 26, 10}) {
		t.Fatal("expected converted PNG")
	}
	d, err := downloadalias.HashStream(bytes.NewReader(c), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var row struct {
		Value downloadalias.Metadata `json:"value"`
	}
	must(t, u.key, http.MethodGet, "/assets/"+a.ID+"/metadata/immich-optimizer-download-"+d.SHA256, nil, &row)
	if row.Value.SHA256 != d.SHA256 {
		t.Fatal("generic registration missing")
	}
	p := filepath.Join(t.TempDir(), "download.png")
	if err := os.WriteFile(p, c, 0600); err != nil {
		t.Fatal(err)
	}
	env["IO_PROXY_DOWNLOAD_REUSE"] = "observe"
	name, upload := startOptimizer(t, env, true, dir+":/test-profile:ro", sharedDir(t)+":/undone", cache)
	status, out = u.upload(t, upload, p, "download.png", nil)
	if status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("regular reimport: %d %v", status, out)
	}
	count := func(container string) int {
		t.Helper()
		logs, err := exec.Command("docker", "logs", container).CombinedOutput()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(logs), "Download alias: exact derivative proof (shadow only)")
	}
	if count(name) != 1 {
		t.Fatal("generic WebP/PNG shadow proof missing")
	}
	logs, err := exec.Command("docker", "logs", name).CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(logs), "Download alias policy: ") != 1 {
		t.Fatal("actual regular conversion not assessed")
	}
	t.Log("user-defined WebP-to-PNG profile produced exact shadow proof")
	// The download task remains identical, but the active upload policy
	// explicitly keeps PNG. A valid derivative proof must not bypass Keep.
	keepDir := t.TempDir()
	if err := os.Chmod(keepDir, 0755); err != nil {
		t.Fatal(err)
	}
	keepProfile := strings.Replace(profile, "extensions: [jpg, jpeg, png]", "extensions: [jpg, jpeg]", 1)
	keepProfile += "\n- name: keep-png\n  command: \"\"\n  extensions: [png]\n"
	if err := os.WriteFile(filepath.Join(keepDir, "tasks.yaml"), []byte(keepProfile), 0644); err != nil {
		t.Fatal(err)
	}
	keepName, keepProxy := startOptimizer(t, env, true, keepDir+":/test-profile:ro", sharedDir(t)+":/undone", cache)
	status, out = u.upload(t, keepProxy, p, "download.png", nil)
	if status != http.StatusCreated || out["id"] == a.ID || out["id"] == "" {
		t.Fatalf("keep did not create actual C: %d %v", status, out)
	}
	keepID := out["id"]
	kept := u.waitReady(t, keepID)
	if kept.OriginalMimeType != "image/png" || u.marker(t, keepID) != nil {
		t.Fatal("keep policy altered")
	}
	logs, err = exec.Command("docker", "logs", keepName).CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if count(keepName) != 1 || !strings.Contains(string(logs), "Download alias policy: regular output required (shadow only)") {
		t.Fatal("Keep was not respected by assessment")
	}
	t.Log("exact derivative proof does not override active Keep policy")
	// Remove only the newly created disposable C so other regression
	// cases can still create an independent native C fixture.
	must(t, u.key, http.MethodDelete, "/assets", map[string]any{"ids": []string{keepID}, "force": true}, nil)
	deadline := time.Now().Add(20 * time.Second)
	h := http.Header{}
	h.Set(u.key[0], u.key[1])
	native, err := downloadalias.NewNative(immichURL, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	for !native.UploadMiss(ctx, d.SHA1) {
		if time.Now().After(deadline) || ctx.Err() != nil {
			t.Fatal("keep fixture deletion did not settle")
		}
		time.Sleep(200 * time.Millisecond)
	}
	// The profile was switched to the stock profile. It has no WebP
	// download task; the existing hint must not cause any proof.
	env["IO_TASKS_FILE"] = "/cfg/profile1/tasks.yaml"
	changed, changedProxy := startOptimizer(t, env, true, sharedDir(t)+":/undone", cache)
	status, out = u.upload(t, changedProxy, p, "download.png", nil)
	if status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("changed profile upload: %d %v", status, out)
	}
	if count(changed) != 0 {
		t.Fatal("unsupported download task proved alias")
	}
	t.Log("profile switch with no matching download task falls back")
	// Disabling download conversion also disables observation.
	env["IO_TASKS_FILE"] = "/test-profile/tasks.yaml"
	env["IO_PROXY_CONVERT_DOWNLOADS"] = "false"
	off, offProxy := startOptimizer(t, env, true, dir+":/test-profile:ro", sharedDir(t)+":/undone", cache)
	status, out = u.upload(t, offProxy, p, "download.png", nil)
	if status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("disabled download upload: %d %v", status, out)
	}
	if count(off) != 0 {
		t.Fatal("disabled download conversion proved alias")
	}
	if !bytes.Equal(b, get(immichURL)) {
		t.Fatal("observation changed original bytes")
	}
	t.Log("disabled download conversion falls back")
	// Native C can coexist with the original B. Its actual checksum wins,
	// including when native C is in the trash. The shadow must stay silent.
	status, out = u.upload(t, immichURL, p, "download.png", nil)
	if status != http.StatusCreated || out["id"] == a.ID || out["id"] == "" {
		t.Fatalf("native C fixture: %d %v", status, out)
	}
	cID := out["id"]
	u.waitReady(t, cID)
	delete(env, "IO_PROXY_CONVERT_DOWNLOADS")
	for _, trashed := range []bool{false, true} {
		if trashed {
			must(t, u.key, http.MethodDelete, "/assets", map[string]any{"ids": []string{cID}}, nil)
		}
		container, endpoint := startOptimizer(t, env, true, dir+":/test-profile:ro", sharedDir(t)+":/undone", cache)
		status, out = u.upload(t, endpoint, p, "download.png", nil)
		if status != http.StatusOK && status != http.StatusCreated {
			t.Fatalf("native C precedence shadow: %d %v", status, out)
		}
		if count(container) != 0 {
			t.Fatalf("native C was considered an alias (trashed=%v)", trashed)
		}
	}
	t.Log("active and trashed native C prevent alias observation; ordinary upload remains unchanged")
	t.Log("download alias generic observation checks passed")
}
