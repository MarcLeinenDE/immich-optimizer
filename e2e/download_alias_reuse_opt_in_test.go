//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// Deliberately different quality settings in one user-defined task provide
// a stable B smaller than D. These are fixtures, not a required user profile.
func TestDownloadAliasReuseOptIn(t *testing.T) {
	cache := sharedDir(t) + ":/undone/.download-alias-index"
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	const profile = `downloads:
- name: webp-to-png
  command: 'vips copy "{{.src_folder}}/{{.name}}.{{.extension}}" "{{.dst_folder}}/{{.name}}.png"'
  extensions: [webp]
tasks:
- name: image-output
  command: |
    case "{{.extension}}" in png) q=90 ;; *) q=40 ;; esac
    vips copy "{{.src_folder}}/{{.name}}.{{.extension}}" "{{.dst_folder}}/{{.name}}.webp[Q=$q]"
  extensions: [jpg, jpeg, png]
- name: keep
  command: ""
  extensions: [webp]
`
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tasks.yaml"), []byte(profile), 0644); err != nil {
		t.Fatal(err)
	}
	u, other := newUser(t), newUser(t)
	env := map[string]string{"IO_MODE": "proxy", "IO_TASKS_FILE": "/test-profile/tasks.yaml", "IO_PROXY_DOWNLOAD_REUSE": "observe"}
	_, proxy := startOptimizer(t, env, true, dir+":/test-profile:ro", sharedDir(t)+":/undone", cache)
	status, out := u.upload(t, proxy, filepath.Join(mediaDir, "photo.jpg"), "photo.jpg", nil)
	if status != http.StatusCreated {
		t.Fatalf("initial upload: %d %v", status, out)
	}
	a := u.waitReady(t, out["id"])
	before := u.marker(t, a.ID)
	if a.OriginalMimeType != "image/webp" || before == nil {
		t.Fatal("expected converted source")
	}
	get := func(base, id string) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/assets/"+id+"/original?edited=false", nil)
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
	b, c := get(immichURL, a.ID), get(proxy, a.ID)
	if bytes.Equal(b, c) || !bytes.HasPrefix(c, []byte{137, 80, 78, 71, 13, 10, 26, 10}) {
		t.Fatal("expected converted PNG")
	}
	p := filepath.Join(t.TempDir(), "download.png")
	if err := os.WriteFile(p, c, 0600); err != nil {
		t.Fatal(err)
	}
	// First obtain ordinary D in an independent account. This is the control
	// for actual output size, and cannot create a native C/B hit for u.
	status, out = other.upload(t, proxy, p, "download.png", nil)
	if status != http.StatusCreated {
		t.Fatalf("control upload: %d %v", status, out)
	}
	d := other.waitReady(t, out["id"])
	if d.OriginalMimeType != "image/webp" || d.Checksum == a.Checksum {
		t.Fatal("expected different regular output")
	}
	// Exceed the previous 32-asset scan cap with distinct valid JPEG
	// fixtures. JPEG COM segments change bytes without changing pixels.
	jpeg, err := os.ReadFile(filepath.Join(mediaDir, "photo.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if len(jpeg) < 2 || jpeg[0] != 0xff || jpeg[1] != 0xd8 {
		t.Fatal("fixture is not JPEG")
	}
	bulkPath := filepath.Join(t.TempDir(), "bulk.jpg")
	for j := 0; j < 35; j++ {
		comment := []byte(fmt.Sprintf("scale fixture %03d", j))
		n := len(comment) + 2
		data := append([]byte{0xff, 0xd8, 0xff, 0xfe, byte(n >> 8), byte(n)}, comment...)
		data = append(data, jpeg[2:]...)
		if err := os.WriteFile(bulkPath, data, 0600); err != nil {
			t.Fatal(err)
		}
		code, result := u.upload(t, immichURL, bulkPath, fmt.Sprintf("scale-%03d.jpg", j), nil)
		if code != http.StatusCreated || result["id"] == "" {
			t.Fatalf("scale fixture %d: %d %v", j, code, result)
		}
	}
	countBefore := len(u.live(t))
	if countBefore != 36 {
		t.Fatalf("expected 36 live assets, got %d", countBefore)
	}
	env["IO_PROXY_DOWNLOAD_REUSE"] = "reuse"
	name, reuse := startOptimizer(t, env, true, dir+":/test-profile:ro", sharedDir(t)+":/undone", cache)
	status, out = u.upload(t, reuse, p, "download.png", nil)
	logs, err := exec.Command("docker", "logs", name).CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if status != http.StatusOK || out["id"] != a.ID || out["status"] != "duplicate" {
		t.Fatalf("reuse: %d %v; logs: %s", status, out, logs)
	}
	if strings.Count(string(logs), "Download alias: selected verified stored output (explicit opt-in)") != 1 {
		t.Fatal("reuse was not selected")
	}
	if len(u.live(t)) != countBefore || !reflect.DeepEqual(before, u.marker(t, a.ID)) || !bytes.Equal(b, get(immichURL, a.ID)) {
		t.Fatal("reuse changed original asset or history")
	}
	t.Log("explicit opt-in returns native duplicate for actual B bytes; existing marker and asset unchanged")
	t.Log("reuse succeeds with 36 native assets, beyond the previous scan cap")
	// The native response was duplicate, and the actual delivery audit must
	// describe C->B rather than the unused regular conversion D.
	auditBytes, err := exec.Command("docker", "exec", name, "cat", "/undone/audit.log").CombinedOutput()
	if err != nil {
		t.Fatalf("read fixture audit: %v", err)
	}
	bHash, cHash := sha1.Sum(b), sha1.Sum(c)
	found := false
	for _, line := range strings.Split(string(auditBytes), "\n") {
		var row struct {
			Event          string `json:"event"`
			Asset          string `json:"asset"`
			Task           string `json:"task"`
			OriginalSHA1   string `json:"original_sha1"`
			ConvertedSHA1  string `json:"converted_sha1"`
			OriginalBytes  int64  `json:"original_bytes"`
			ConvertedBytes int64  `json:"converted_bytes"`
		}
		if json.Unmarshal([]byte(line), &row) == nil && row.Event == "duplicate" && row.Asset == a.ID && row.Task == "download-derivative-reuse" && row.OriginalSHA1 == hex.EncodeToString(cHash[:]) && row.ConvertedSHA1 == hex.EncodeToString(bHash[:]) && row.OriginalBytes == int64(len(c)) && row.ConvertedBytes == int64(len(b)) {
			found = true
		}
	}
	if !found {
		t.Fatal("actual reuse audit entry missing")
	}
	t.Log("reuse audit records actual C and B hashes, sizes and native duplicate asset ID")
	// Explicit maintenance rebuild into a completely empty local cache,
	// with only the native records as source. No upload-triggered scan.
	h := http.Header{}
	h.Set(u.key[0], u.key[1])
	native, err := downloadalias.NewNative(immichURL, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	recoveredDir := t.TempDir()
	recovered := downloadalias.NewDirectIndex(recoveredDir)
	if _, ok := recovered.Lookup(ctx, native, bytes.NewReader(c), 1<<20); ok {
		t.Fatal("empty cache hit")
	}
	if report, err := recovered.RestoreFromNative(ctx, native, 32, 128); err == nil || report.Hints != 0 {
		t.Fatal("limited scan unexpectedly published")
	}
	// Invoke the real one-shot binary against the fixture, using an explicit
	// owner key file (never command-line key contents).
	keyFile := filepath.Join(t.TempDir(), "recovery-key")
	if err := os.WriteFile(keyFile, []byte(u.key[1]+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, binary, "download-alias-recover", "-immich_url", immichURL, "-undone_dir", recoveredDir, "-api_key_file", keyFile, "-max_assets", "100", "-max_records", "128", "-timeout", "30s")
	result, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(result), "hints=1 ambiguous=0") || strings.Contains(string(result), u.key[1]) {
		t.Fatalf("recovery command failed: %v", err)
	}
	recovered = downloadalias.NewDirectIndex(filepath.Join(recoveredDir, ".download-alias-index"))
	t.Log("explicit recovery command rebuilt a cache from native metadata without logging credentials")
	candidate, ok := recovered.Lookup(ctx, native, bytes.NewReader(c), 1<<20)
	bd, err := downloadalias.HashStream(bytes.NewReader(get(immichURL, a.ID)), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	cd, err := downloadalias.HashStream(bytes.NewReader(get(proxy, a.ID)), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || candidate.Asset.ID != a.ID || !candidate.Proof(bd, cd) {
		t.Fatal("recovered candidate proof failed")
	}
	if len(u.live(t)) != countBefore || !reflect.DeepEqual(before, u.marker(t, a.ID)) {
		t.Fatal("recovery altered native assets")
	}
	t.Log("empty local index restored from native metadata for 36 assets; exact independent byte proof passed")
	// A genuine native duplicate response is not a persistent mobile
	// checksum mapping. Characterize the official sync protocol before
	// considering any extra hidden entry or cleanup eligibility.
	aHash := sha1.Sum(jpeg)
	a64, b64, c64 := base64.StdEncoding.EncodeToString(aHash[:]), base64.StdEncoding.EncodeToString(bHash[:]), base64.StdEncoding.EncodeToString(cHash[:])
	lines := syncThrough(t, u, reuse)
	originalAlias, stored, downloadMetadata := false, false, false
	for _, l := range lines {
		if l.Type == "AssetV2" && l.Data["ownerId"] == u.id {
			if l.Data["checksum"] == c64 {
				t.Fatal("unapproved C projection")
			}
			if l.Data["checksum"] == a64 && l.Data["visibility"] == "hidden" && l.Data["deletedAt"] == nil {
				originalAlias = true
			}
			if l.Data["checksum"] == b64 && l.Data["id"] == a.ID && l.Data["visibility"] == "timeline" && l.Data["deletedAt"] == nil {
				stored = true
			}
		}
		if l.Type == "AssetMetadataV1" && l.Data["assetId"] == a.ID && l.Data["key"] == "immich-optimizer-download-"+cd.SHA256 {
			downloadMetadata = true
		}
	}
	if !originalAlias || !stored || !downloadMetadata {
		t.Fatalf("stock A/B and download hint: %v %v %v", originalAlias, stored, downloadMetadata)
	}
	ackAll(t, u, reuse, lines)
	// No fabricated sync identity or native checksum match for C. The
	// regular upload fallback is still allowed by Immich.
	if !native.UploadMiss(ctx, hex.EncodeToString(cHash[:])) {
		t.Fatal("C incorrectly reported as natively stored")
	}
	t.Log("real reuse and metadata recovery preserve stock A/B sync identities; C has no persistent remote checksum match")
	// A keep profile must not be overridden even with the experimental flag.
	keepDir := t.TempDir()
	if err := os.Chmod(keepDir, 0755); err != nil {
		t.Fatal(err)
	}
	keepProfile := strings.Replace(profile, "extensions: [jpg, jpeg, png]", "extensions: [jpg, jpeg]", 1) + "\n- name: keep-png\n  command: \"\"\n  extensions: [png]\n"
	if err := os.WriteFile(filepath.Join(keepDir, "tasks.yaml"), []byte(keepProfile), 0644); err != nil {
		t.Fatal(err)
	}
	keepName, keep := startOptimizer(t, env, true, keepDir+":/test-profile:ro", sharedDir(t)+":/undone", cache)
	status, out = u.upload(t, keep, p, "download.png", nil)
	if status != http.StatusCreated || out["id"] == a.ID || out["id"] == "" {
		t.Fatalf("keep: %d %v", status, out)
	}
	id := out["id"]
	kept := u.waitReady(t, id)
	if kept.OriginalMimeType != "image/png" || u.marker(t, id) != nil || !bytes.Equal(c, get(immichURL, id)) {
		t.Fatal("keep changed bytes or marker")
	}
	logs, err = exec.Command("docker", "logs", keepName).CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logs), "selected verified stored output") {
		t.Fatal("keep was overridden")
	}
	// Once C is actually stored natively, incremental sync supplies its
	// real identity. No optimizer-generated C alias is necessary.
	lines = syncThrough(t, u, keep)
	realC := false
	for _, l := range lines {
		if l.Type == "AssetV2" && l.Data["ownerId"] == u.id && l.Data["checksum"] == c64 {
			if l.Data["id"] != id || l.Data["libraryId"] != nil || l.Data["visibility"] != "timeline" || l.Data["deletedAt"] != nil {
				t.Fatal("non-native C identity")
			}
			realC = true
		}
	}
	if !realC {
		t.Fatal("native C missing from incremental sync")
	}
	ackAll(t, u, keep, lines)
	t.Log("native Keep creates the real C identity in incremental sync; no fabricated alias")
	t.Log("explicit opt-in preserves Keep")
	t.Log("download alias reuse opt-in checks passed")
}
