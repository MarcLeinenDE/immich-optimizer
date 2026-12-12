//go:build e2e

package e2e

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Keep the preservation pilot intact; this is a separate, explicitly lossy
// motion policy experiment. HEIC is split but not re-encoded in this fixture
// pilot. HDR HEIC metadata preservation is not established by this test.
func TestCandidateAndroidDropMotion(t *testing.T) {
	tasks := strings.Replace(candidatePilotTasks, "motion_photos: skip", "motion_photos: drop_video", 1)
	tasks = strings.Replace(tasks, "- name: keep-other-supported-media", `- name: split-heic-motion
  motion_photos: drop_video
  extensions: [heic]
  command: ""
- name: keep-other-supported-media`, 1)
	proxy := candidatePilotProxy(t, tasks)
	for _, name := range []string{"motion.jpg", "motion.heic"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(mediaDir, name)
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			u := newUser(t)
			status, body := u.upload(t, proxy, path, name, nil)
			if status != http.StatusCreated || body["id"] == "" {
				t.Fatalf("upload: %d %s", status, body["_body"])
			}
			a := u.waitReady(t, body["id"])
			stored := retirementOriginal(t, u, immichURL, a.ID)
			m := u.marker(t, a.ID)
			if len(stored) >= len(source) || m == nil ||
				m["original.sha1"] != fileSHA1(t, path) ||
				m["latest.task.motion_photos"] != "drop_video" {
				t.Fatal("drop-video result is not smaller or has no original/drop provenance")
			}
			wantMime := "image/jxl"
			if name == "motion.heic" {
				wantMime = "image/heic"
			}
			if a.OriginalMimeType != wantMime || a.IsTrashed {
				t.Errorf("unexpected still asset MIME/state: %s", a.OriginalMimeType)
			}
			status, h, preview := candidateMediaGet(t, u, a.ID+"/thumbnail?size=preview", "")
			if status != http.StatusOK || len(preview) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
				t.Fatalf("preview: %d %s", status, h.Get("Content-Type"))
			}
			local := filepath.Join(sharedDir(t), "preview.media")
			if err := os.WriteFile(local, preview, 0o644); err != nil {
				t.Fatal(err)
			}
			candidateDecode(t, local, false)
			status, body = u.upload(t, proxy, path, name, nil)
			if status != http.StatusOK || body["id"] != a.ID || body["status"] != "duplicate" {
				t.Errorf("repeat upload not deduplicated: %d %s", status, body["_body"])
			}
			a = u.asset(t, a.ID)
			if a.LivePhotoVideoID != nil || len(u.live(t)) != 1 {
				t.Error("drop-video upload unexpectedly has a motion link or additional timeline asset")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(source, after) {
				t.Fatal("reference changed")
			}
			t.Logf("ANDROID_DROP case=%s input=%d stored=%d", name, len(source), len(stored))
		})
	}
}

// Native direct upload vs explicit mobile-style pairing through the candidate
// proxy. Each member is size-checked independently. The conservative video
// predicate may bypass this fixture; a bypass is not proof of video compression.
func TestCandidateAppleLivePair(t *testing.T) {
	proxy := candidatePilotProxy(t, candidatePilotTasks)
	videoPath := filepath.Join(mediaDir, "live.mov")
	photoPath := filepath.Join(mediaDir, "live.jpg")
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	video, photo := read(videoPath), read(photoPath)
	for _, tc := range []struct {
		name, base string
	}{
		{"direct", immichURL},
		{"candidate", proxy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newUser(t)
			upload := func(path string, fields map[string]string) string {
				t.Helper()
				status, b := u.upload(t, tc.base, path, filepath.Base(path), fields)
				if status != http.StatusCreated || b["id"] == "" {
					t.Fatalf("upload %s: %d %s", filepath.Base(path), status, b["_body"])
				}
				return b["id"]
			}
			vid := upload(videoPath, nil)
			pid := upload(photoPath, map[string]string{"livePhotoVideoId": vid})
			// Immich deliberately skips thumbnail generation for hidden assets.
			// Pairing plus actual video download/decode below is the readiness gate.
			u.waitReady(t, pid)
			eventually(t, time.Minute, "photo linked to its own video", func() bool {
				a := u.asset(t, pid)
				return a.LivePhotoVideoID != nil && *a.LivePhotoVideoID == vid
			})
			for _, entry := range []struct {
				id, path string
				source []byte
			}{
				{pid, photoPath, photo},
				{vid, videoPath, video},
			} {
				a := u.asset(t, entry.id)
				stored := retirementOriginal(t, u, immichURL, entry.id)
				if a.IsTrashed || len(stored) == 0 || len(stored) > len(entry.source) {
					t.Fatal("missing or larger live-photo member")
				}
				changed := !bytes.Equal(stored, entry.source)
				m := u.marker(t, entry.id)
				if tc.name == "direct" && changed {
					t.Fatal("native baseline changed original")
				}
				if changed && (len(stored) >= len(entry.source) || m == nil || m["original.sha1"] != fileSHA1(t, entry.path)) {
					t.Fatal("changed member missing smaller size or original provenance")
				}
				local := filepath.Join(sharedDir(t), "stored"+filepath.Ext(a.OriginalFileName))
				if err := os.WriteFile(local, stored, 0o644); err != nil {
					t.Fatal(err)
				}
				if a.Checksum != sha1Base64(t, local) {
					t.Fatal("stored member checksum mismatch")
				}
				if entry.id == vid {
					candidateDecode(t, local, true)
				} else {
					status, h, body := candidateMediaGet(t, u, pid+"/thumbnail?size=preview", "")
					if status != http.StatusOK || len(body) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
						t.Fatal("missing still preview")
					}
				}
				t.Logf("APPLE_LIVE mode=%s member=%s input=%d stored=%d changed=%t", tc.name, filepath.Base(entry.path), len(entry.source), len(stored), changed)
			}
			if !bytes.Equal(read(videoPath), video) || !bytes.Equal(read(photoPath), photo) {
				t.Fatal("reference changed")
			}
		})
	}
}
