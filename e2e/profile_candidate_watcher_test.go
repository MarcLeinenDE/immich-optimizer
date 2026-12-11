//go:build e2e

package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The watch directory is a disposable import queue, not the reference
// library. Watcher removes successfully delivered files by design.
func TestCandidateProfileWatcher(t *testing.T) {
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
			cfg, watch, undone := sharedDir(t), sharedDir(t), sharedDir(t)
			if err := os.WriteFile(filepath.Join(cfg, "tasks.yaml"), []byte(tc.tasks), 0o644); err != nil {
				t.Fatal(err)
			}
			// Publish only a disposable copy using the existing atomic
			// rename convention; never mount the reference as /watch.
			name := filepath.Base(tc.path)
			final := filepath.Join(watch, name)
			tmp := filepath.Join(watch, "."+name+".partial")
			if err := os.WriteFile(tmp, original, 0o666); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(tmp, final); err != nil {
				t.Fatal(err)
			}
			startOptimizer(t, map[string]string{
				"IO_MODE": "watcher", "IO_IMMICH_API_KEY": u.keyS,
				"IO_TASKS_FILE": "/pilot/tasks.yaml",
			}, false, cfg+":/pilot:ro", watch+":/watch", undone+":/undone", "--cpus=4", "--memory=8g")
			eventually(t, 5*time.Minute, "watcher to deliver one asset and remove import copy", func() bool {
				_, err := os.Stat(final)
				return os.IsNotExist(err) && len(u.live(t)) == 1
			})
			live := u.live(t)
			if len(live) != 1 || live[0].IsTrashed {
				t.Fatalf("expected one active asset, got %d", len(live))
			}
			a := u.waitReady(t, live[0].ID)
			stored := retirementOriginal(t, u, immichURL, a.ID)
			if filepath.Ext(a.OriginalFileName) != tc.extension || len(stored) > len(original) {
				t.Fatalf("invalid delivered extension or size: %s %d", a.OriginalFileName, len(stored))
			}
			m := u.marker(t, a.ID)
			outcome := "unchanged"
			if tc.optimized {
				outcome = "optimized"
				if len(stored) >= len(original) || m == nil ||
					m["original.sha1"] != fileSHA1(t, tc.path) || m["latest.source"] != "watcher" {
					t.Fatal("smaller delivered media or watcher provenance missing")
				}
			} else if !bytes.Equal(stored, original) || a.Checksum != sha1Base64(t, tc.path) ||
				a.OriginalFileName != name || m != nil {
				t.Fatal("protected or no-gain media changed")
			}
			local := filepath.Join(t.TempDir(), "stored"+tc.extension)
			if err := os.WriteFile(local, stored, 0o600); err != nil {
				t.Fatal(err)
			}
			if a.Checksum != sha1Base64(t, local) {
				t.Fatal("server checksum differs from actual bytes")
			}
			audit := readLog(t, filepath.Join(undone, "audit.log"))
			if len(audit) != 2 || audit[0]["event"] != "started" ||
				audit[1]["event"] != "uploaded" || audit[1]["source"] != "watcher" ||
				audit[1]["asset"] != a.ID || audit[1]["file"] != name ||
				audit[1]["outcome"] != outcome {
				t.Fatalf("unexpected watcher audit: %v", audit)
			}
			if f := undoneFolders(t, undone); len(f) != 0 {
				t.Fatalf("unexpected undone folders: %v", f)
			}
			after, err := os.ReadFile(tc.path)
			if err != nil || !bytes.Equal(original, after) {
				t.Fatal("separate reference changed")
			}
			t.Logf("WATCHER_CANDIDATE case=%s input=%d stored=%d optimized=%t checksum=PASS queue=PASS reference=PASS", tc.name, len(original), len(stored), tc.optimized)
		})
	}
}
