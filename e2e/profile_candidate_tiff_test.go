//go:build e2e

package e2e

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const candidateTIFFTasks = `tasks:
- name: pilot-tiff-deflate
  extensions: [tif, tiff]
  command: |
    python3 /opt/tiff_recode.py recode "{{.src_folder}}/{{.name}}.{{.extension}}" "{{.dst_folder}}/{{.name}}.{{.extension}}"
- name: keep-tiff
  extensions: [tif, tiff]
  command: ""
`

// Narrow test profile only; verify the actual Immich original download, not
// only the intermediate conversion. Existing repo pages.tif is independent
// of the generated positive and negative controls.
func TestCandidateTIFFServer(t *testing.T) {
	candidateTIFFServer(t, false)
}

// Exercise the exact combined profile, not a TIFF-only task list.
func TestCandidateSoftwareTIFFServer(t *testing.T) {
	candidateTIFFServer(t, true)
}

func candidateTIFFServer(t *testing.T, combined bool) {
	work := sharedDir(t)
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := []string{"run", "--rm", "--network", "none", "--memory=1g", "--cpus=2",
			"-v", dir+":/work", "--entrypoint", "python3", image, "/opt/tiff_recode.py"}
		out, err := exec.Command("docker", append(cmd, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("TIFF pilot tool: %v: %s", err, out)
		}
		t.Logf("%s", out)
	}
	run(work, "fixtures", "/work")
	var proxy string
	if combined {
		root, err := filepath.Abs("..")
		if err != nil {
			t.Fatal(err)
		}
		_, proxy = startOptimizer(t, map[string]string{
			"IO_MODE": "proxy", "IO_TASKS_FILE": "/research/docs/research/profile-software-media-tiff.yaml",
			"IO_PROXY_CONVERT_DOWNLOADS": "false",
		}, true, sharedDir(t)+":/undone", root+":/research:ro", "--cpus=4", "--memory=8g")
	} else {
		proxy = candidatePilotProxy(t, candidateTIFFTasks)
	}
	for _, tc := range []struct {
		name, path string
		wantChange int // 1 required, 0 forbidden, -1 either safe outcome
	}{
		{"plain", filepath.Join(work, "plain.tif"), 1},
		{"private", filepath.Join(work, "private.tif"), 0},
		{"packed", filepath.Join(work, "packed.tif"), 0},
		{"repository-pages", filepath.Join(mediaDir, "pages.tif"), -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			direct, candidate := newUser(t), newUser(t)
			upload := func(u *user, base string) asset {
				t.Helper()
				status, b := u.upload(t, base, tc.path, filepath.Base(tc.path), nil)
				if status != http.StatusCreated || b["id"] == "" {
					t.Fatalf("upload: %d %s", status, b["_body"])
				}
				return u.waitReady(t, b["id"])
			}
			a, b := upload(direct, immichURL), upload(candidate, proxy)
			if !bytes.Equal(retirementOriginal(t, direct, immichURL, a.ID), source) {
				t.Fatal("direct baseline differs from source")
			}
			stored := retirementOriginal(t, candidate, immichURL, b.ID)
			changed := !bytes.Equal(stored, source)
			m := candidate.marker(t, b.ID)
			if len(stored) > len(source) || b.IsTrashed || len(candidate.live(t)) != 1 ||
				a.OriginalMimeType != b.OriginalMimeType || a.FileCreatedAt != b.FileCreatedAt ||
				a.LocalDateTime != b.LocalDateTime || a.OriginalFileName != b.OriginalFileName {
				t.Fatal("stored size, format, date, name or asset state differs")
			}
			if tc.wantChange == 1 && !changed || tc.wantChange == 0 && changed {
				t.Fatalf("unexpected conversion: changed=%t", changed)
			}
			if changed {
				if len(stored) >= len(source) || m == nil || m["original.sha1"] != fileSHA1(t, tc.path) {
					t.Fatal("smaller result or original provenance missing")
				}
			} else if m != nil || b.Checksum != a.Checksum {
				t.Fatal("unchanged original has replacement marker or wrong checksum")
			}
			dir := sharedDir(t)
			for name, data := range map[string][]byte{"source.tif": source, "stored.tif": stored} {
				if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			run(dir, "verify", "/work/source.tif", "/work/stored.tif")
			if b.Checksum != sha1Base64(t, filepath.Join(dir, "stored.tif")) {
				t.Fatal("actual stored checksum differs")
			}
			for _, entry := range []struct {
				u *user
				id string
			}{{direct, a.ID}, {candidate, b.ID}} {
				status, h, preview := candidateMediaGet(t, entry.u, entry.id+"/thumbnail?size=preview", "")
				if status != http.StatusOK || len(preview) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
					t.Fatal("native/candidate preview unavailable")
				}
				path := filepath.Join(dir, "preview.jpg")
				if err := os.WriteFile(path, preview, 0o644); err != nil {
					t.Fatal(err)
				}
				candidateDecode(t, path, false)
			}
			if combined {
				// Count linked previews as well as TIFF originals; a smaller
				// original alone does not establish storage savings.
				baseline := candidatePhotoStorage(t, direct, a.ID, "tiff-direct-"+tc.name, source)
				actual := candidatePhotoStorage(t, candidate, b.ID, "tiff-proxy-"+tc.name, stored)
				if actual.Total > baseline.Total {
					t.Errorf("TIFF linked storage increased: %s %d -> %d", tc.name, baseline.Total, actual.Total)
				}
				t.Logf("TIFF_TOTAL case=%s baseline=%d candidate=%d", tc.name, baseline.Total, actual.Total)
			}
			status, body := candidate.upload(t, proxy, tc.path, filepath.Base(tc.path), nil)
			if status != http.StatusOK || body["status"] != "duplicate" || body["id"] != b.ID {
				t.Errorf("repeat upload not deduplicated: %d %s", status, body["_body"])
			}
			after, err := os.ReadFile(tc.path)
			if err != nil || !bytes.Equal(after, source) {
				t.Fatal("reference changed")
			}
			t.Logf("TIFF_SERVER case=%s input=%d stored=%d changed=%t", tc.name, len(source), len(stored), changed)
		})
	}
}
