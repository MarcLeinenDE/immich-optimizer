//go:build e2e

package e2e

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"os/exec"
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
	candidateAndroidDropMotion(t, proxy, false)
}

// The stricter combined Q80 gate may retain the split JPEG rather than
// re-encode it. The original pilot still requires JXL for its JPEG case.
const candidateSoftwareMotionProfile = "/research/docs/research/profile-software-media-motion.yaml"

func TestCandidateSoftwareMotionImport(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	_, proxy := startOptimizer(t, map[string]string{
		"IO_MODE": "proxy", "IO_TASKS_FILE": candidateSoftwareMotionProfile,
		"IO_PROXY_CONVERT_DOWNLOADS": "false",
	}, true, sharedDir(t)+":/undone", root+":/research:ro", "--cpus=4", "--memory=8g")
	candidateAndroidDropMotion(t, proxy, true)
}

func candidateAndroidDropMotion(t *testing.T, proxy string, combined bool) {
	t.Helper()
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
			mimeOK := a.OriginalMimeType == wantMime || (combined && name == "motion.jpg" && a.OriginalMimeType == "image/jpeg")
			if !mimeOK || a.IsTrashed {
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
			t.Logf("ANDROID_DROP case=%s input=%d stored=%d mime=%s", name, len(source), len(stored), a.OriginalMimeType)
		})
	}
}

// Native direct upload vs explicit mobile-style pairing through the candidate
// proxy. Each member is size-checked independently. The conservative video
// predicate may bypass this fixture; a bypass is not proof of video compression.
func TestCandidateAppleLivePair(t *testing.T) {
	proxy := candidatePilotProxy(t, candidatePilotTasks)
	candidateAppleLivePair(t, proxy, false)
}

const candidateSoftwarePairedProfile = "/research/docs/research/profile-software-media-paired.yaml"

func candidatePairedProxy(t *testing.T) string {
	return candidateCombinedProxy(t, candidateSoftwarePairedProfile)
}

const candidateSoftwareProtectedProfile = "/research/docs/research/profile-software-media-protected.yaml"

func candidateCombinedProxy(t *testing.T, tasksFile string) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	_, proxy := startOptimizer(t, map[string]string{
		"IO_MODE": "proxy", "IO_TASKS_FILE": tasksFile,
		"IO_PROXY_CONVERT_DOWNLOADS": "false",
	}, true, sharedDir(t)+":/undone", root+":/research:ro", "--cpus=4", "--memory=8g")
	return proxy
}

func TestCandidateSoftwareApplePair(t *testing.T) {
	candidateAppleLivePair(t, candidatePairedProxy(t), true)
}

func candidateAppleLivePair(t *testing.T, proxy string, combined bool) {
	t.Helper()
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
				if (tc.name == "direct" || (combined && entry.id == vid)) && changed {
					t.Fatal("native baseline or protected paired video changed original")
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
				if combined && entry.id == pid && changed {
					// The strict Q80 gate must not silently erase the pairing
					// identifier if this fixture carries it in still metadata.
					identifier := func(file string) string {
						t.Helper()
						dir, err := filepath.Abs(filepath.Dir(file))
						if err != nil {
							t.Fatal(err)
						}
						out, err := exec.Command("docker", "run", "--rm", "--network", "none",
							"-v", dir+":/media:ro", "--entrypoint", "exiftool", image,
							"-s3", "-ContentIdentifier", "/media/"+filepath.Base(file)).CombinedOutput()
						if err != nil {
							t.Fatalf("identifier inspection: %v: %s", err, out)
						}
						return strings.TrimSpace(string(out))
					}
					if originalID := identifier(entry.path); originalID != "" && identifier(local) != originalID {
						t.Fatal("paired photo identifier lost")
					}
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

// Direct import must retain native extraction. The same combined task file
// may optimize the still later, but the library transaction must preserve
// the existing video ID and bytes. Never purge the original in this test.
func TestCandidateSoftwareMotionLibrary(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	u := newUser(t)
	path := filepath.Join(mediaDir, "motion.jpg")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a := u.add(t, "motion.jpg", nil)
	eventually(t, time.Minute, "native extraction before library conversion", func() bool {
		a = u.asset(t, a.ID)
		return a.LivePhotoVideoID != nil && *a.LivePhotoVideoID != ""
	})
	videoID := *a.LivePhotoVideoID
	video := retirementOriginal(t, u, immichURL, videoID)
	if len(video) == 0 || !bytes.Equal(retirementOriginal(t, u, immichURL, a.ID), source) {
		t.Fatal("invalid native motion baseline")
	}
	code, logs, audit := runLibrary(t, u, sharedDir(t), map[string]string{
		"IO_TASKS_FILE": candidateSoftwareMotionProfile,
	}, root+":/research:ro", "--cpus=4", "--memory=8g")
	if code != 0 {
		t.Fatalf("library exited %d: %s", code, logs)
	}
	id := replacedBy(audit, a.ID)
	if id == "" || id == a.ID {
		t.Fatalf("expected still replacement: %v", events(audit, a.ID))
	}
	b := u.waitReady(t, id)
	stored := retirementOriginal(t, u, immichURL, b.ID)
	m := u.marker(t, b.ID)
	old := u.asset(t, a.ID)
	if b.IsTrashed || b.LivePhotoVideoID == nil || *b.LivePhotoVideoID != videoID ||
		!old.IsTrashed || old.Checksum != a.Checksum || len(stored) >= len(source) ||
		m == nil || m["original.sha1"] != fileSHA1(t, path) ||
		m["latest.task.motion_photos"] != "drop_video" || m["library.replaces"] != a.ID {
		t.Fatal("library motion replacement or provenance mismatch")
	}
	v := u.asset(t, videoID)
	if v.IsTrashed || !bytes.Equal(retirementOriginal(t, u, immichURL, videoID), video) {
		t.Fatal("existing extracted motion video was changed or removed")
	}
	local := filepath.Join(sharedDir(t), "stored"+filepath.Ext(b.OriginalFileName))
	if err := os.WriteFile(local, stored, 0o644); err != nil {
		t.Fatal(err)
	}
	if b.Checksum != sha1Base64(t, local) {
		t.Fatal("stored still checksum differs")
	}
	status, h, preview := candidateMediaGet(t, u, b.ID+"/thumbnail?size=preview", "")
	if status != http.StatusOK || len(preview) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
		t.Fatal("replacement preview unavailable")
	}
	previewPath := filepath.Join(sharedDir(t), "preview.media")
	if err := os.WriteFile(previewPath, preview, 0o644); err != nil {
		t.Fatal(err)
	}
	candidateDecode(t, previewPath, false)
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(source, after) {
		t.Fatal("reference changed")
	}
	t.Logf("ANDROID_LIBRARY input=%d still=%d video=%d link_preserved=true trash_retained=true", len(source), len(stored), len(video))
}

// A separate A/V-only control isolates the container-tag protection from
// the existing extra-track and HDR checks. It is not a real Live Photo.
func TestCandidateSoftwareAppleVideoTag(t *testing.T) {
	candidateAppleVideoTag(t, candidateSoftwarePairedProfile)
}

// The new projection check must not disable ordinary SDR or Apple tag protection.
func TestCandidateSoftwareProtectedVideoTag(t *testing.T) {
	candidateAppleVideoTag(t, candidateSoftwareProtectedProfile)
}

func candidateAppleVideoTag(t *testing.T, tasksFile string) {
	work := sharedDir(t)
	run := func(tool string, args ...string) string {
		t.Helper()
		cmd := []string{"run", "--rm", "--network", "none", "--memory=2g", "--cpus=2",
			"-v", work+":/work", "--entrypoint", tool, image}
		out, err := exec.Command("docker", append(cmd, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", tool, err, out)
		}
		return string(out)
	}
	run("ffmpeg", "-v", "error", "-nostdin", "-f", "lavfi", "-i", "testsrc2=size=720x480:rate=30",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "3",
		"-c:v", "libx264", "-preset", "fast", "-crf", "10", "-threads", "2",
		"-pix_fmt", "yuv420p", "-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709",
		// MOV must expose all three BT.709 values to the same ffprobe gate.
		// Explicit AVC VUI plus colr avoids incomplete container color tags.
		"-color_range", "tv", "-x264-params", "colorprim=bt709:transfer=bt709:colormatrix=bt709",
		"-movflags", "+write_colr", "-c:a", "aac", "-b:a", "128k", "/work/ordinary.mov")
	run("ffmpeg", "-v", "error", "-nostdin", "-i", "/work/ordinary.mov", "-map", "0", "-c", "copy",
		"-movflags", "+use_metadata_tags+write_colr", "-metadata", "com.apple.quicktime.content.identifier=synthetic-pair-control",
		"/work/tagged.mov")
	if !strings.Contains(run("ffprobe", "-v", "error", "-show_format", "-of", "json", "/work/tagged.mov"),
		"synthetic-pair-control") {
		t.Fatal("missing protected input tag")
	}
	// Both inputs must pass the original SDR predicate; otherwise the
	// tagged case could appear protected simply due to unrelated metadata.
	for _, name := range []string{"ordinary.mov", "tagged.mov"} {
		info := run("ffprobe", "-v", "error", "-show_streams", "-of", "json", "/work/"+name)
		for _, field := range []string{"color_space", "color_primaries", "color_transfer"} {
			if !strings.Contains(info, fmt.Sprintf("\"%s\": \"bt709\"", field)) {
				t.Fatalf("fixture %s does not expose %s=bt709", name, field)
			}
		}
	}
	proxy := candidateCombinedProxy(t, tasksFile)
	for _, name := range []string{"ordinary.mov", "tagged.mov"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(work, name)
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
			if name == "tagged.mov" {
				if !bytes.Equal(stored, source) || m != nil || a.Checksum != sha1Base64(t, path) {
					t.Fatal("Apple identifier control must be retained exactly")
				}
			} else if len(stored) >= len(source) || m == nil || m["original.sha1"] != fileSHA1(t, path) {
				t.Fatal("ordinary A/V control must still optimize")
			}
			local := filepath.Join(work, "stored-"+name+filepath.Ext(a.OriginalFileName))
			if err := os.WriteFile(local, stored, 0o644); err != nil {
				t.Fatal(err)
			}
			if a.IsTrashed || a.Checksum != sha1Base64(t, local) {
				t.Fatal("stored video state or checksum mismatch")
			}
			candidateDecode(t, local, true)
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(source, after) {
				t.Fatal("reference changed")
			}
			t.Logf("APPLE_TAG case=%s input=%d stored=%d protected=%t", name, len(source), len(stored), name == "tagged.mov")
		})
	}
}
