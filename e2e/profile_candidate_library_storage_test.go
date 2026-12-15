//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// An owner-scoped inventory of linked files in the disposable io-e2e
// instance only. Logical file lengths, not allocated blocks or DB/backup
// usage. Deduplicate canonical paths across assets and count trash separately.
type candidateLibraryFile struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Path string `json:"path"`
}

type candidateLibrarySnapshot struct {
	Active, TrashOnly, Total, ActiveSidecar int64
}

func candidateLibraryInventory(t *testing.T, u *user, expected map[string][]byte, activeID string, label string, requireSidecar ...bool) candidateLibrarySnapshot {
	t.Helper()
	uuid := regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	if !uuid.MatchString(u.id) || expected[activeID] == nil {
		t.Fatal("invalid isolated owner or active ID")
	}
	for id := range expected {
		if !uuid.MatchString(id) {
			t.Fatal("invalid isolated asset ID")
		}
	}
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("read-only inventory: %v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	container := func(service string) string {
		t.Helper()
		ids := strings.Fields(docker("ps", "--filter", "label=com.docker.compose.project=io-e2e",
			"--filter", "label=com.docker.compose.service="+service, "--format", "{{.ID}}"))
		if len(ids) != 1 {
			t.Fatalf("expected one isolated %s container", service)
		}
		return ids[0]
	}
	db, server := container("database"), container("immich-server")
	// No visibility or trash filter: all the test owner's linked paths
	// must be included, including an unexpected leftover asset.
	query := fmt.Sprintf(`SELECT json_build_object('read_only',current_setting('transaction_read_only'),'files',coalesce(json_agg(row_to_json(f) ORDER BY f.id,f.kind,f.path),'[]'::json)) FROM (
		SELECT a.id::text AS id, 'original' AS kind, a."originalPath" AS path FROM asset a WHERE a."ownerId"='%s'
		UNION ALL
		SELECT a.id::text, af.type::text, af.path FROM asset_file af JOIN asset a ON a.id=af."assetId" WHERE a."ownerId"='%s'
	) f`, u.id, u.id)
	type measured struct {
		candidateLibraryFile
		Physical string
		Size int64
	}
	read := func() ([]measured, bool) {
		t.Helper()
		raw := docker("exec", "-e", "PGOPTIONS=-c default_transaction_read_only=on", db,
			"psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", "immich", "-c", query)
		var result struct {
			ReadOnly string `json:"read_only"`
			Files []candidateLibraryFile `json:"files"`
		}
		if err := json.Unmarshal([]byte(raw), &result); err != nil || result.ReadOnly != "on" {
			t.Fatal("inventory query not verified read-only")
		}
		var files []measured
		originals := map[string]int{}
		preview, thumb, sidecar := false, false, false
		for _, f := range result.Files {
			if _, ok := expected[f.ID]; !ok {
				t.Fatalf("unexpected owner asset in inventory: %s", f.ID)
			}
			physical := docker("exec", server, "readlink", "-f", "--", f.Path)
			if !strings.HasPrefix(filepath.Clean(physical), "/data/") {
				t.Fatal("file outside isolated media root")
			}
			n, err := strconv.ParseInt(docker("exec", server, "stat", "-c", "%s", "--", physical), 10, 64)
			if err != nil || n <= 0 {
				t.Fatalf("invalid linked file size: %s", f.Kind)
			}
			files = append(files, measured{candidateLibraryFile: f, Physical: physical, Size: n})
			if f.Kind == "original" {
				originals[f.ID]++
			}
			if f.ID == activeID {
				preview = preview || f.Kind == "preview"
				thumb = thumb || f.Kind == "thumbnail"
				sidecar = sidecar || f.Kind == "sidecar"
			}
			if f.Kind == "encoded_video" {
				t.Fatal("unexpected video derivative for still control")
			}
		}
		ready := preview && thumb
		if len(requireSidecar) > 0 && requireSidecar[0] {
			ready = ready && sidecar
		}
		for id := range expected {
			ready = ready && originals[id] == 1
		}
		return files, ready
	}
	var files []measured
	var previous string
	stable := 0
	deadline := time.Now().Add(3*time.Minute)
	for {
		current, ready := read()
		raw, err := json.Marshal(current)
		if err != nil {
			t.Fatal(err)
		}
		if ready {
			if string(raw) == previous {
				stable++
			} else {
				stable = 1
			}
		} else {
			stable = 0
		}
		previous = string(raw)
		files = current
		if stable >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("incomplete or unstable library inventory: %s", label)
		}
		time.Sleep(time.Second)
	}
	sizes, active := map[string]int64{}, map[string]bool{}
	for _, f := range files {
		if n, ok := sizes[f.Physical]; ok && n != f.Size {
			t.Fatal("shared path size differs")
		}
		sizes[f.Physical] = f.Size
		if f.ID == activeID {
			active[f.Physical] = true
		}
		if f.Kind == "original" {
			want := expected[f.ID]
			hash := strings.Fields(docker("exec", server, "sha256sum", "--", f.Physical))
			if len(hash) == 0 || hash[0] != fmt.Sprintf("%x", sha256.Sum256(want)) || f.Size != int64(len(want)) {
				t.Fatal("persisted original differs from expected bytes")
			}
		}
		t.Logf("LIBRARY_STORAGE_FILE case=%s active=%t kind=%s bytes=%d", label, f.ID == activeID, f.Kind, f.Size)
	}
	// Recheck rows and sizes after hashing. No assumption that trash
	// thumbnails are still present; only the original must remain.
	after, ready := read()
	raw, err := json.Marshal(after)
	if err != nil || !ready || string(raw) != previous {
		t.Fatal("inventory changed during verification")
	}
	var result candidateLibrarySnapshot
	sidecars := map[string]bool{}
	for _, f := range files {
		if active[f.Physical] && f.Kind == "sidecar" && !sidecars[f.Physical] {
			result.ActiveSidecar += f.Size
			sidecars[f.Physical] = true
		}
	}
	for physical, n := range sizes {
		result.Total += n
		if active[physical] {
			result.Active += n
		} else {
			result.TrashOnly += n
		}
	}
	t.Logf("LIBRARY_STORAGE_SNAPSHOT case=%s assets=%d paths=%d active=%d trash_only=%d total=%d original_hash=PASS",
		label, len(expected), len(sizes), result.Active, result.TrashOnly, result.Total)
	return result
}

// Characterization, not a proof of universal no-growth. The original
// must remain recoverable. Never purge it to manufacture a saving.
func TestCandidateSoftwareLibraryStorage(t *testing.T) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("verified fixture directory required")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	work := sharedDir(t)
	run := func(tool string, args ...string) {
		t.Helper()
		cmd := []string{"run", "--rm", "--network", "none", "--cpus=4", "--memory=8g",
			"-v", work+":/work", "--entrypoint", tool, image}
		out, err := exec.Command("docker", append(cmd, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", tool, err, out)
		}
	}
	// Exact positive control from the accepted mixed timeline.
	run("ffmpeg", "-hide_banner", "-nostdin", "-v", "error", "-filter_threads", "2",
		"-f", "lavfi", "-i", "testsrc=size=6000x4000:rate=1,drawgrid=w=16:h=16:t=1:c=white@0.18",
		"-frames:v", "1", "-c:v", "mjpeg", "-q:v", "2", "-pix_fmt", "yuvj444p", "-threads", "1", "/work/photo.jpg")
	run("exiftool", "-overwrite_original", "-Comment=", "/work/photo.jpg")
	for _, tc := range []struct {
		name, path string
		optimized bool
	}{
		{"q80", filepath.Join(work, "photo.jpg"), true},
		{"protected", filepath.Join(dir, "book.jpg"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			u := newUser(t)
			status, body := u.upload(t, immichURL, tc.path, filepath.Base(tc.path), nil)
			if status != http.StatusCreated || body["id"] == "" {
				t.Fatalf("initial upload: %d", status)
			}
			a := u.waitReady(t, body["id"])
			if a.IsTrashed || a.Checksum != sha1Base64(t, tc.path) ||
				!bytes.Equal(retirementOriginal(t, u, immichURL, a.ID), source) {
				t.Fatal("invalid initial original")
			}
			baseline := candidateLibraryInventory(t, u, map[string][]byte{a.ID: source}, a.ID, tc.name+"-before")
			code, logs, audit := runLibrary(t, u, sharedDir(t), map[string]string{
				"IO_TASKS_FILE": candidateSoftwareProtectedProfile,
			}, root+":/research:ro", "--cpus=4", "--memory=8g")
			if code != 0 {
				t.Fatalf("library exited %d: %s", code, logs)
			}
			live := u.live(t)
			if len(live) != 1 || live[0].IsTrashed {
				t.Fatal("expected exactly one active asset")
			}
			b := u.waitReady(t, live[0].ID)
			stored := retirementOriginal(t, u, immichURL, b.ID)
			old := u.asset(t, a.ID)
			m := u.marker(t, b.ID)
			expected := map[string][]byte{a.ID: source}
			if tc.optimized {
				if b.ID == a.ID || !old.IsTrashed || old.Checksum != a.Checksum ||
					len(stored) == 0 || len(stored) >= len(source) || b.OriginalMimeType != "image/jxl" ||
					replacedBy(audit, a.ID) != b.ID || m == nil ||
					m["original.sha1"] != fileSHA1(t, tc.path) || m["library.replaces"] != a.ID || m["library.state"] != nil {
					t.Fatal("replacement, original trash state or provenance invalid")
				}
				expected[b.ID] = stored
			} else {
				if b.ID != a.ID || old.IsTrashed || !bytes.Equal(source, stored) || m == nil ||
					m["kept.note"] != "conversion gave no size reduction" ||
					replacedBy(audit, a.ID) != "" {
					t.Fatal("protected original not retained")
				}
			}
			local := filepath.Join(work, "stored-"+tc.name+filepath.Ext(b.OriginalFileName))
			if err := os.WriteFile(local, stored, 0o644); err != nil {
				t.Fatal(err)
			}
			if b.Checksum != sha1Base64(t, local) {
				t.Fatal("stored asset checksum mismatch")
			}
			status, h, preview := candidateMediaGet(t, u, b.ID+"/thumbnail?size=preview", "")
			if status != http.StatusOK || len(preview) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
				t.Fatal("missing active preview")
			}
			previewPath := filepath.Join(work, "preview-"+tc.name+".media")
			if err := os.WriteFile(previewPath, preview, 0o644); err != nil {
				t.Fatal(err)
			}
			candidateDecode(t, previewPath, false)
			actual := candidateLibraryInventory(t, u, expected, b.ID, tc.name+"-after")
			if tc.optimized {
				if actual.TrashOnly < int64(len(source)) {
					t.Fatal("retained original not accounted for")
				}
				// Restore via API only, after the measured snapshot.
				retirementRestore(t, u, a.ID)
				if u.asset(t, a.ID).IsTrashed || !bytes.Equal(retirementOriginal(t, u, immichURL, a.ID), source) {
					t.Fatal("original not recoverable")
				}
			} else if actual.TrashOnly != 0 {
				t.Fatal("unexpected trash for protected source")
			}
			after, err := os.ReadFile(tc.path)
			if err != nil || !bytes.Equal(after, source) {
				t.Fatal("reference changed")
			}
			// Growth is a finding, not a test failure: preserving the
			// old original is required and actual totals are reported.
			t.Logf("LIBRARY_STORAGE_FINDING case=%s optimized=%t baseline=%d with_trash=%d active_only=%d trash_only=%d retained_delta=%d hypothetical_delta=%d retained_growth=%t active_growth=%t",
				tc.name, tc.optimized, baseline.Total, actual.Total, actual.Active, actual.TrashOnly,
				actual.Total-baseline.Total, actual.Active-baseline.Total,
				actual.Total>baseline.Total, actual.Active>baseline.Total)
		})
	}
}

// Isolate the native command-tag lifecycle from the optimizer's metadata
// record. A tagged baseline is diagnostic only: the original untagged
// baseline remains the user's strict active-storage acceptance reference.
func TestCandidateLibrarySidecarAttribution(t *testing.T) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("verified fixture directory required")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(dir, "book.jpg")
	source, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"metadata-only", "native-tags", "optimizer-keep"} {
		t.Run(mode, func(t *testing.T) {
			u := newUser(t)
			status, body := u.upload(t, immichURL, sourcePath, "book.jpg", nil)
			if status != http.StatusCreated || body["id"] == "" {
				t.Fatalf("initial upload: %d", status)
			}
			a := u.waitReady(t, body["id"])
			expected := map[string][]byte{a.ID: source}
			snapshot := func(stage string, requireSidecar ...bool) candidateLibrarySnapshot {
				t.Helper()
				return candidateLibraryInventory(t, u, expected, a.ID, mode+"-"+stage, requireSidecar...)
			}
			before := snapshot("before")
			if before.ActiveSidecar != 0 || before.TrashOnly != 0 {
				t.Fatal("expected fresh no-sidecar baseline")
			}
			var tagged, final candidateLibrarySnapshot
			switch mode {
			case "metadata-only":
				// Same supported API as writeKept, isolated test-only key.
				must(t, u.key, http.MethodPut, "/assets/"+a.ID+"/metadata",
					map[string]any{"items": []map[string]any{{"key": "storage-probe", "value": map[string]any{"checked": true}}}}, nil)
				var items []struct {
					Key string `json:"key"`
					Value map[string]any `json:"value"`
				}
				must(t, u.key, http.MethodGet, "/assets/"+a.ID+"/metadata", nil, &items)
				found := false
				for _, item := range items {
					found = found || (item.Key == "storage-probe" && item.Value["checked"] == true)
				}
				if !found {
					t.Fatal("metadata-only record missing")
				}
				final = snapshot("after-metadata")
				if final.ActiveSidecar != 0 || final.Active != before.Active {
					t.Fatal("metadata-only API caused linked storage growth")
				}
			case "native-tags", "optimizer-keep":
				u.tag(t, tagConvert, a.ID)
				tagged = snapshot("tagged", true)
				if !contains(u.tags(t, a.ID), tagConvert) || tagged.ActiveSidecar <= 0 ||
					tagged.Active-before.Active != tagged.ActiveSidecar {
					t.Fatal("native tag addition did not isolate sidecar growth")
				}
				if mode == "native-tags" {
					u.untag(t, tagConvert, a.ID)
				} else {
					code, logs, audit := runLibrary(t, u, sharedDir(t), map[string]string{
						"IO_TASKS_FILE": candidateSoftwareProtectedProfile,
						"E2E_TAGS": "own",
					}, root+":/research:ro", "--cpus=4", "--memory=8g")
					if code != 0 {
						t.Fatalf("library exited %d: %s", code, logs)
					}
					m := u.marker(t, a.ID)
					if m == nil || m["kept.note"] != "conversion gave no size reduction" ||
						replacedBy(audit, a.ID) != "" || !contains(events(audit, a.ID), "kept") {
						t.Fatal("expected unchanged library asset and kept marker")
					}
				}
				final = snapshot("after-untag", true)
				if contains(u.tags(t, a.ID), tagConvert) || final.ActiveSidecar <= 0 ||
					final.Active-before.Active != final.ActiveSidecar {
					t.Fatal("native tag removal did not leave isolated sidecar growth")
				}
			}
			if len(u.live(t)) != 1 || u.asset(t, a.ID).IsTrashed ||
				!bytes.Equal(retirementOriginal(t, u, immichURL, a.ID), source) ||
				final.TrashOnly != 0 {
				t.Fatal("original asset changed")
			}
			t.Logf("SIDECAR_ATTRIBUTION mode=%s before=%d tagged=%d tagged_sidecar=%d final=%d final_sidecar=%d delta=%d",
				mode, before.Active, tagged.Active, tagged.ActiveSidecar, final.Active, final.ActiveSidecar, final.Active-before.Active)
		})
	}
	after, err := os.ReadFile(sourcePath)
	if err != nil || !bytes.Equal(after, source) {
		t.Fatal("reference changed")
	}
}
