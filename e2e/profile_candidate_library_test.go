//go:build e2e

package e2e

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Test-only candidate profiles, using the same real media as the proxy pilot.
// Library mode retains replaced originals in Immich's trash; the active
// asset size is not a measurement of total storage while trash is retained.
func TestCandidateProfileLibrary(t *testing.T) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("set IO_PILOT_FIXTURES to verified pilot media")
	}
	work := sharedDir(t)
	control := filepath.Join(work, "control.mp4")
	out, err := exec.Command("docker", "run", "--rm", "--network", "none",
		"-v", dir+":/fixtures:ro", "-v", work+":/work",
		"--entrypoint", "ffmpeg", image, "-v", "error", "-nostdin",
		"-i", "/fixtures/waterfall.mp4", "-map", "0:v:0", "-map", "0:a?",
		"-c", "copy", "/work/control.mp4").CombinedOutput()
	if err != nil {
		t.Fatalf("derive independent SDR control: %v: %s", err, out)
	}
	cases := []struct {
		name, path, tasks, extension string
		optimized                    bool
	}{
		{"q80-photo", filepath.Join(dir, "book.jpg"), candidatePilotTasks, ".jxl", true},
		{"sdr-extra-tracks", filepath.Join(dir, "waterfall.mp4"), candidatePilotTasks, ".mp4", false},
		{"dolby-vision", filepath.Join(dir, "train.mov"), candidatePilotTasks, ".mov", false},
		{"sdr-control", control, candidatePilotTasks, ".mp4", true},
		{"no-gain-photo", filepath.Join(dir, "rocks.jpg"), candidateNoGainTasks, ".jpg", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := newUser(t)
			original, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			name := filepath.Base(tc.path)
			status, body := u.upload(t, immichURL, tc.path, name, nil)
			if status != http.StatusCreated || body["id"] == "" {
				t.Fatalf("upload: %d %s", status, body["_body"])
			}
			before := u.waitReady(t, body["id"])
			if before.Checksum != sha1Base64(t, tc.path) {
				t.Fatal("initial server checksum differs")
			}
			cfg := sharedDir(t)
			if err := os.WriteFile(filepath.Join(cfg, "tasks.yaml"), []byte(tc.tasks), 0o644); err != nil {
				t.Fatal(err)
			}
			logDir := sharedDir(t)
			exitCode, logs, audit := runLibrary(t, u, logDir, map[string]string{
				"IO_TASKS_FILE": "/pilot/tasks.yaml",
			}, cfg+":/pilot:ro", "--cpus=4", "--memory=8g")
			if exitCode != 0 {
				t.Fatalf("library exited %d: %s", exitCode, logs)
			}
			live := u.live(t)
			if len(live) != 1 || live[0].IsTrashed {
				t.Fatalf("expected exactly one active asset, got %d", len(live))
			}
			a := u.waitReady(t, live[0].ID)
			if filepath.Ext(a.OriginalFileName) != tc.extension {
				t.Fatalf("unexpected active filename: %s", a.OriginalFileName)
			}
			stored := retirementOriginal(t, u, immichURL, a.ID)
			if len(stored) > len(original) {
				t.Fatal("active media larger than source")
			}
			if tc.optimized {
				old := u.asset(t, before.ID)
				m := u.marker(t, a.ID)
				if a.ID == before.ID || !old.IsTrashed || old.Checksum != before.Checksum ||
					len(stored) >= len(original) || replacedBy(audit, before.ID) != a.ID ||
					m == nil || m["original.sha1"] != fileSHA1(t, tc.path) ||
					m["library.replaces"] != before.ID || m["library.state"] != nil {
					t.Fatalf("replacement, original trash state or provenance invalid: %v", events(audit, before.ID))
				}
			} else {
				// Library mode intentionally records a kept marker on an
				// unchanged original, unlike the proxy passthrough path.
				m := u.marker(t, a.ID)
				ev := events(audit, before.ID)
				if a.ID != before.ID || a.OriginalFileName != name ||
					a.Checksum != before.Checksum || !bytes.Equal(stored, original) {
					t.Fatalf("original changed: sameID=%t sameName=%t sameChecksum=%t sameBytes=%t",
						a.ID == before.ID, a.OriginalFileName == name, a.Checksum == before.Checksum, bytes.Equal(stored, original))
				}
				if m == nil || m["kept.note"] != "conversion gave no size reduction" ||
					m["versions.count"] != float64(1) || m["original.sha1"] != fileSHA1(t, tc.path) ||
					m["original.name"] != name || m["original.size"] != float64(len(original)) ||
					m["library.replaces"] != nil || m["library.state"] != nil || m["latest.sha1"] != nil {
					t.Fatalf("invalid kept marker: %v", m)
				}
				if !contains(ev, "kept") || contains(ev, "uploaded") ||
					contains(ev, "replaced") || contains(ev, "failed") {
					t.Fatalf("invalid kept audit events: %v", ev)
				}
			}
			local := filepath.Join(t.TempDir(), "stored"+tc.extension)
			if err := os.WriteFile(local, stored, 0o600); err != nil {
				t.Fatal(err)
			}
			if a.Checksum != sha1Base64(t, local) {
				t.Fatal("active asset checksum differs from actual bytes")
			}
			if tc.optimized {
				// Check the recoverable original without purging any asset.
				retirementRestore(t, u, before.ID)
				if old := u.asset(t, before.ID); old.IsTrashed || old.Checksum != before.Checksum {
					t.Fatal("original not restored")
				}
				if !bytes.Equal(retirementOriginal(t, u, immichURL, before.ID), original) {
					t.Fatal("restored original bytes differ")
				}
			}
			after, err := os.ReadFile(tc.path)
			if err != nil || !bytes.Equal(original, after) {
				t.Fatal("reference changed")
			}
			t.Logf("LIBRARY_CANDIDATE case=%s input=%d active=%d optimized=%t checksum=PASS original=PASS", tc.name, len(original), len(stored), tc.optimized)
		})
	}
}
