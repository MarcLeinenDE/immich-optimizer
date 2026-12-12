//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// B5: real read-only external library, separate from managed uploads. A
// successful ordinary conversion is required in the very same owner/run.
func TestCandidateProtectedLibrary(t *testing.T) {
	dir := os.Getenv("E2E_PROTECTED_DIR")
	fixtures := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" || fixtures == "" {
		t.Fatal("isolated protected library and verified fixtures required")
	}
	path := filepath.Join(dir, "book.jpg")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("docker", "ps", "--filter", "label=com.docker.compose.project=io-e2e",
		"--filter", "label=com.docker.compose.service=immich-server", "--format", "{{.ID}}").Output()
	if err != nil || len(strings.Fields(string(out))) != 1 {
		t.Fatalf("isolated Immich container lookup: %v %s", err, out)
	}
	server := strings.TrimSpace(string(out))
	raw, err := exec.Command("docker", "inspect", "--format", "{{json .Mounts}}", server).Output()
	if err != nil {
		t.Fatal(err)
	}
	var mounts []struct {
		Source, Destination string
		RW bool
	}
	if err := json.Unmarshal(raw, &mounts); err != nil {
		t.Fatal(err)
	}
	readOnly := false
	for _, mount := range mounts {
		if mount.Destination == "/e2e-protected" && !mount.RW && mount.Source == dir {
			readOnly = true
		}
	}
	if !readOnly {
		t.Fatal("protected library is not the expected read-only bind mount")
	}
	u := newUser(t)
	var library struct { ID string `json:"id"` }
	must(t, admin(t), http.MethodPost, "/libraries", map[string]any{
		"ownerId": u.id, "name": "E2E protected originals",
		"importPaths": []string{"/e2e-protected"},
	}, &library)
	if library.ID == "" {
		t.Fatal("library creation returned no ID")
	}
	must(t, admin(t), http.MethodPost, "/libraries/"+library.ID+"/scan", nil, nil)
	var protected asset
	eventually(t, 3*time.Minute, "external library imported exactly one asset", func() bool {
		items := u.live(t)
		if len(items) != 1 {
			return false
		}
		protected = items[0]
		return protected.Thumbhash != nil
	})
	protected = u.waitReady(t, protected.ID)
	type association struct {
		LibraryID string `json:"libraryId"`
		OriginalPath string `json:"originalPath"`
	}
	check := func(stage string, expectedCount int) {
		t.Helper()
		var assoc association
		must(t, u.key, http.MethodGet, "/assets/"+protected.ID, nil, &assoc)
		a := u.asset(t, protected.ID)
		current, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(source, current) ||
			assoc.LibraryID != library.ID || assoc.OriginalPath != "/e2e-protected/book.jpg" ||
			a.ID != protected.ID || a.IsTrashed || a.Checksum != protected.Checksum ||
			a.Checksum != sha1Base64(t, path) || a.ExifInfo.Size != int64(len(source)) ||
			a.OriginalFileName != protected.OriginalFileName ||
			u.marker(t, a.ID) != nil || len(u.live(t)) != expectedCount ||
			!bytes.Equal(retirementOriginal(t, u, immichURL, a.ID), source) {
			t.Fatalf("protected original/association/state changed: stage=%s", stage)
		}
		status, h, preview := candidateMediaGet(t, u, a.ID+"/thumbnail?size=preview", "")
		if status != http.StatusOK || len(preview) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
			t.Fatal("protected preview missing")
		}
		local := filepath.Join(sharedDir(t), "preview.media")
		if err := os.WriteFile(local, preview, 0o644); err != nil {
			t.Fatal(err)
		}
		candidateDecode(t, local, false)
		t.Logf("B5_PROTECTED stage=%s bytes=%d sha256=%x id=%s library=%s path=%s readonly=true", stage, len(current), sha256.Sum256(current), a.ID, assoc.LibraryID, assoc.OriginalPath)
	}
	check("before", 1)
	cfg := sharedDir(t)
	if err := os.WriteFile(filepath.Join(cfg, "tasks.yaml"), []byte(candidatePilotTasks), 0o644); err != nil {
		t.Fatal(err)
	}
	logDir := sharedDir(t)
	run := func() []map[string]any {
		t.Helper()
		code, logs, audit := runLibrary(t, u, logDir, map[string]string{
			"E2E_TAGS": "own", "IO_TASKS_FILE": "/pilot/tasks.yaml",
		}, cfg+":/pilot:ro", "--cpus=4", "--memory=8g")
		if code != 0 {
			t.Fatalf("library exited %d: %s", code, logs)
		}
		if replacedBy(audit, protected.ID) != "" {
			t.Fatal("protected original has replacement audit entry")
		}
		for _, event := range events(audit, protected.ID) {
			switch event {
			case "uploaded", "replaced", "second_copy_trashed", "kept", "rolled_back":
				t.Fatalf("protected original received mutation event %s", event)
			}
		}
		return audit
	}
	run()
	check("untagged", 1)
	control := filepath.Join(fixtures, "rocks.jpg")
	controlBytes, err := os.ReadFile(control)
	if err != nil {
		t.Fatal(err)
	}
	status, b := u.upload(t, immichURL, control, "rocks.jpg", nil)
	if status != http.StatusCreated || b["id"] == "" {
		t.Fatalf("control upload: %d %v", status, b)
	}
	ordinary := u.waitReady(t, b["id"])
	u.tag(t, tagConvert, protected.ID, ordinary.ID)
	eventually(t, time.Minute, "both assets explicitly selected", func() bool {
		return contains(u.tags(t, protected.ID), tagConvert) && contains(u.tags(t, ordinary.ID), tagConvert)
	})
	audit := run()
	check("tagged", 2)
	replacement := replacedBy(audit, ordinary.ID)
	if replacement == "" || replacement == ordinary.ID || !u.asset(t, ordinary.ID).IsTrashed {
		t.Fatal("ordinary positive control was not replaced")
	}
	a := u.waitReady(t, replacement)
	stored := retirementOriginal(t, u, immichURL, a.ID)
	m := u.marker(t, a.ID)
	if len(stored) >= len(controlBytes) || a.OriginalMimeType != "image/jxl" || a.IsTrashed ||
		m == nil || m["original.sha1"] != fileSHA1(t, control) {
		t.Fatal("ordinary positive control invalid")
	}
	t.Logf("B5_CONTROL input=%d stored=%d old=%s new=%s", len(controlBytes), len(stored), ordinary.ID, replacement)
}
