//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha1" // #nosec G505 -- match Immich external-library path identity
	"crypto/sha256"
	"encoding/base64"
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
		if err != nil {
			t.Fatal(err)
		}
		const expectedPath = "/e2e-protected/book.jpg"
		// Immich v3.4.2 external imports use SHA1("path:"+normalizedPath),
		// not SHA1(file). Verify that identity separately from media bytes.
		pathSum := sha1.Sum([]byte("path:" + expectedPath)) // #nosec G401 -- path identity, not security
		expectedChecksum := base64.StdEncoding.EncodeToString(pathSum[:])
		if assoc.LibraryID != library.ID || assoc.OriginalPath != expectedPath || a.ID != protected.ID {
			t.Fatalf("stage=%s association: id=%q want=%q library=%q want=%q path=%q want=%q", stage, a.ID, protected.ID, assoc.LibraryID, library.ID, assoc.OriginalPath, expectedPath)
		}
		if a.Checksum != protected.Checksum || a.Checksum != expectedChecksum {
			t.Fatalf("stage=%s path checksum: got=%q baseline=%q expected=%q", stage, a.Checksum, protected.Checksum, expectedChecksum)
		}
		if a.IsTrashed || a.OriginalFileName != protected.OriginalFileName || a.ExifInfo.Size != int64(len(source)) {
			t.Fatalf("stage=%s state: trashed=%t name=%q baseline=%q size=%d expected=%d", stage, a.IsTrashed, a.OriginalFileName, protected.OriginalFileName, a.ExifInfo.Size, len(source))
		}
		if !bytes.Equal(source, current) {
			t.Fatalf("stage=%s disk bytes changed: original=%x current=%x", stage, sha256.Sum256(source), sha256.Sum256(current))
		}
		if marker := u.marker(t, a.ID); marker != nil {
			t.Fatalf("stage=%s protected asset has optimizer marker: %v", stage, marker)
		}
		if count := len(u.live(t)); count != expectedCount {
			t.Fatalf("stage=%s visible assets=%d expected=%d", stage, count, expectedCount)
		}
		if stored := retirementOriginal(t, u, immichURL, a.ID); !bytes.Equal(stored, source) {
			t.Fatalf("stage=%s server original differs: original=%x download=%x", stage, sha256.Sum256(source), sha256.Sum256(stored))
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
		// Preserve diagnosis even when the process exits normally but a
		// per-asset conversion fails or is deferred.
		t.Logf("B5 library exit=%d logs:\n%s", code, strings.ReplaceAll(logs, u.keyS, "[test-key-redacted]"))
		if code != 0 {
			t.Fatalf("library exited %d", code)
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
	control := filepath.Join(fixtures, "book.jpg")
	controlBytes, err := os.ReadFile(control)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(controlBytes, source) || filepath.Clean(control) == filepath.Clean(path) {
		t.Fatal("control must be an independent copy of the proven convertible JPEG")
	}
	status, b := u.upload(t, immichURL, control, "managed-book.jpg", nil)
	if status != http.StatusCreated || b["id"] == "" {
		t.Fatalf("control upload: %d %v", status, b)
	}
	ordinary := u.waitReady(t, b["id"])
	if ordinary.ID == protected.ID || ordinary.Checksum != sha1Base64(t, control) {
		t.Fatal("managed control identity is not distinct from external asset")
	}
	u.tag(t, tagConvert, protected.ID, ordinary.ID)
	eventually(t, time.Minute, "both assets explicitly selected", func() bool {
		return contains(u.tags(t, protected.ID), tagConvert) && contains(u.tags(t, ordinary.ID), tagConvert)
	})
	audit := run()
	check("tagged", 2)
	replacement := replacedBy(audit, ordinary.ID)
	if replacement == "" || replacement == ordinary.ID || !u.asset(t, ordinary.ID).IsTrashed {
		t.Fatalf("ordinary positive control was not replaced: old=%s replacement=%q events=%v", ordinary.ID, replacement, events(audit, ordinary.ID))
	}
	a := u.waitReady(t, replacement)
	stored := retirementOriginal(t, u, immichURL, a.ID)
	m := u.marker(t, a.ID)
	if len(stored) >= len(controlBytes) || a.OriginalMimeType != "image/jxl" || a.IsTrashed ||
		m == nil || m["original.sha1"] != fileSHA1(t, control) {
		t.Fatal("ordinary positive control invalid")
	}
	after, err := os.ReadFile(control)
	if err != nil || !bytes.Equal(after, controlBytes) {
		t.Fatal("control source changed")
	}
	t.Logf("B5_CONTROL input=%d stored=%d old=%s new=%s", len(controlBytes), len(stored), ordinary.ID, replacement)

	// Deliberately inconsistent recovery provenance, only in this isolated
	// test server. A managed replacement must never authorize retirement of
	// the external original, even if its marker claims verification.
	var items []struct {
		Key string `json:"key"`
		Value map[string]any `json:"value"`
	}
	must(t, u.key, http.MethodGet, "/assets/"+replacement+"/metadata", nil, &items)
	var rawMarker map[string]any
	for _, item := range items {
		if item.Key == "immich-optimizer" {
			rawMarker = item.Value
		}
	}
	if rawMarker == nil {
		t.Fatal("managed replacement has no raw provenance")
	}
	rawMarker["library"] = map[string]any{"replaces": protected.ID, "state": "verified"}
	must(t, u.key, http.MethodPut, "/assets/"+replacement+"/metadata", map[string]any{
		"items": []map[string]any{{"key": "immich-optimizer", "value": rawMarker}},
	}, nil)
	injected := u.marker(t, replacement)
	if injected["library.replaces"] != protected.ID || injected["library.state"] != "verified" {
		t.Fatal("recovery fixture was not persisted")
	}
	// A fresh journal forces a full discovery pass, including the unfinished
	// replacement. This does not rely on an old audit cursor.
	logDir = sharedDir(t)
	recoveryAudit := run()
	check("recovery", 2)
	if u.asset(t, replacement).IsTrashed ||
		!bytes.Equal(retirementOriginal(t, u, immichURL, replacement), stored) {
		t.Fatal("managed recovery copy changed or was removed")
	}
	pending := u.marker(t, replacement)
	if pending == nil || pending["library.state"] != "verified" ||
		pending["library.replaces"] != protected.ID {
		t.Fatal("inconsistent recovery was falsely completed")
	}
	eventually(t, time.Minute, "managed inconsistent recovery marked for review", func() bool {
		return contains(u.tags(t, replacement), "immich-optimizer/review")
	})
	for _, event := range events(recoveryAudit, protected.ID) {
		if event == "finalized" {
			t.Fatal("external original was falsely retired by recovery")
		}
	}
	t.Logf("B5_RECOVERY external=%s managed=%s both_retained=true state=verified review=true", protected.ID, replacement)
}
