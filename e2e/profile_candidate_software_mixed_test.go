//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// One shared normal-media profile, one mixed timeline, one sync/ACK session.
// The separate codec/metadata acceptance suites remain intact. This is not
// a native app test or a complete special-media policy.
func TestCandidateSoftwareMixedTimeline(t *testing.T) {
	candidateSoftwareMixedTimeline(t, "/research/docs/research/profile-software-normal-media.yaml")
}

// The same normal-media controls must pass with the TIFF route present.
func TestCandidateSoftwareTIFFMixedTimeline(t *testing.T) {
	candidateSoftwareMixedTimeline(t, "/research/docs/research/profile-software-media-tiff.yaml")
}

// Final combined user-profile smoke test, not a native app regression.
// Select the conservative stock-compatible user profile only for the
// explicit stock-binary experiment. All normal research tests stay unchanged.
func candidateStorageSafeProfile() string {
	if os.Getenv("IO_PILOT_STOCK_V043")=="1" {
		return "/research/docs/research/profile-software-media-stock-v043.yaml"
	}
	return "/research/docs/research/profile-software-media-storage-safe.yaml"
}

func TestCandidateStorageSafeMixedTimeline(t *testing.T) {
	candidateSoftwareMixedTimeline(t, candidateStorageSafeProfile())
}

func candidateSoftwareMixedTimeline(t *testing.T, tasksFile string) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("set IO_PILOT_FIXTURES to verified public media")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	work := sharedDir(t)
	run := func(tool string, args ...string) {
		t.Helper()
		cmd := []string{"run", "--rm", "--network", "none", "--cpus=4", "--memory=8g",
			"-v", dir + ":/fixtures:ro", "-v", work + ":/work", "--entrypoint", tool, image}
		out, err := exec.Command("docker", append(cmd, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", tool, err, out)
		}
	}
	// Reuse established positive/negative controls, not another codec search.
	run("ffmpeg", "-hide_banner", "-nostdin", "-v", "error", "-filter_threads", "2",
		"-f", "lavfi", "-i", "testsrc=size=6000x4000:rate=1,drawgrid=w=16:h=16:t=1:c=white@0.18",
		"-frames:v", "1", "-c:v", "mjpeg", "-q:v", "2", "-pix_fmt", "yuvj444p", "-threads", "1", "/work/photo.jpg")
	run("exiftool", "-overwrite_original", "-Comment=", "/work/photo.jpg")
	run("ffmpeg", "-v", "error", "-nostdin", "-xerror", "-filter_threads", "2",
		"-i", "/fixtures/waterfall.mp4", "-t", "3", "-map", "0:v:0", "-map", "0:a?",
		"-vf", "scale=720:1280:flags=lanczos:out_range=tv,setsar=1",
		"-c:v", "libx264", "-preset", "fast", "-crf", "21",
		"-threads", "2", "-pix_fmt", "yuv420p", "-color_range", "tv",
		"-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709",
		"-fps_mode", "passthrough", "-enc_time_base", "demux",
		"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", "/work/avc.mp4")
	saved := httpc
	httpc = &http.Client{Timeout: 8 * time.Minute}
	defer func() { httpc = saved }()
	env := map[string]string{
		"IO_MODE": "proxy", "IO_TASKS_FILE": tasksFile,
		"IO_PROXY_CONVERT_DOWNLOADS": "false",
	}
	mounts := []string{sharedDir(t)+":/undone", root+":/research:ro", "--cpus=4", "--memory=8g"}
	if tasksFile==candidateStorageSafeProfile() {
		// Project only the minimal media-policy fields into read-only
		// user snapshots. No credentials in the optimizer environment.
		var p candidatePolicyConfig
		must(t, admin(t), http.MethodGet, "/admin/config", nil, &p)
		if p.FFmpeg==nil || p.FFmpeg.Transcode!="required" ||
			!contains(p.FFmpeg.AcceptedVideo,"h264") || contains(p.FFmpeg.AcceptedVideo,"hevc") {
			t.Fatal("expected pinned Required/AVC test policy")
		}
		control := newUser(t)
		var userPolicy candidatePolicyConfig
		must(t, control.key, http.MethodGet, "/config", nil, &userPolicy)
		if userPolicy.Image==nil || userPolicy.Image.Fullsize==nil ||
			userPolicy.Image.Fullsize.Enabled==nil || *userPolicy.Image.Fullsize.Enabled {
			t.Fatal("expected user-visible fullsize-disabled policy")
		}
		snapshots := map[string]map[string]any{
			"video.json": {"schema":1,"serverVersion":"3.4.2","transcode":p.FFmpeg.Transcode,
				"acceptedVideoCodecs":p.FFmpeg.AcceptedVideo,"acceptedAudioCodecs":p.FFmpeg.AcceptedAudio,
				"acceptedContainers":p.FFmpeg.AcceptedContainers},
			"image.json": {"schema":1,"serverVersion":"3.4.2","fullsizeEnabled":false},
		}
		policyDir:=sharedDir(t)
		for name,value:=range snapshots {
			raw,err:=json.Marshal(value)
			if err!=nil { t.Fatal(err) }
			if err:=os.WriteFile(filepath.Join(policyDir,name),raw,0o644); err!=nil { t.Fatal(err) }
		}
		env["IO_PROFILE_PLAYBACK_POLICY_FILE"]="/policy/video.json"
		env["IO_PROFILE_IMAGE_POLICY_FILE"]="/policy/image.json"
		mounts=append(mounts,policyDir+":/policy:ro")
	}
	_, proxy := startOptimizer(t, env, true, mounts...)
	direct, u := newUser(t), newUser(t)
	type entry struct {
		path, ext string
		video, optimized bool
		id, checksum, sourceChecksum string
	}
	cases := []entry{
		{path: filepath.Join(work, "photo.jpg"), ext: ".jxl", optimized: true},
		{path: filepath.Join(work, "avc.mp4"), ext: ".mp4", video: true, optimized: true},
		{path: filepath.Join(dir, "book.jpg"), ext: ".jpg"},
	}
	for i := range cases {
		tc := &cases[i]
		name := filepath.Base(tc.path)
		before, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		upload := func(owner *user, endpoint string) asset {
			t.Helper()
			status, body := owner.upload(t, endpoint, tc.path, name, nil)
			if status != http.StatusCreated || body["id"] == "" {
				t.Fatalf("mixed upload %s: %d", name, status)
			}
			return owner.waitReady(t, body["id"])
		}
		a, b := upload(direct, immichURL), upload(u, proxy)
		stored := retirementOriginal(t, u, immichURL, b.ID)
		if !bytes.Equal(retirementOriginal(t, direct, immichURL, a.ID), before) ||
			a.Checksum != sha1Base64(t, tc.path) || b.IsTrashed ||
			filepath.Ext(b.OriginalFileName) != tc.ext || len(u.live(t)) != i+1 {
			t.Fatalf("mixed asset baseline/state mismatch: %s", name)
		}
		tc.id, tc.checksum, tc.sourceChecksum = b.ID, b.Checksum, a.Checksum
		m := u.marker(t, b.ID)
		local := filepath.Join(work, "stored-"+strings.TrimSuffix(name, filepath.Ext(name))+tc.ext)
		if err := os.WriteFile(local, stored, 0o644); err != nil {
			t.Fatal(err)
		}
		if b.Checksum != sha1Base64(t, local) {
			t.Fatal("actual stored checksum differs")
		}
		if tc.optimized {
			if len(stored) >= len(before) || m == nil ||
				m["original.sha1"] != fileSHA1(t, tc.path) || m["latest.sha1"] != fileSHA1(t, local) {
				t.Fatalf("expected smaller candidate with provenance: %s", name)
			}
		} else if !bytes.Equal(stored, before) || m != nil || b.Checksum != a.Checksum {
			t.Fatal("protected real photo did not pass through unchanged")
		}
		var baseline, actual candidateStorage
		if tc.video {
			probe := candidatePlaybackProbe(t, local)
			n := 0
			for _, stream := range probe.Streams {
				if stream.Type == "video" {
					n++
					if stream.Codec != "h264" {
						t.Fatal("unexpected codec switch")
					}
				}
			}
			if n != 1 {
				t.Fatal("expected one AVC stream")
			}
			candidateDecode(t, local, true)
			candidatePlayback(t, u, b.ID, name, stored, candidatePlaybackProbe(t, tc.path))
			baseline = candidateAssetStorage(t, direct, a.ID, "mixed-direct-"+name, before, true)
			actual = candidateAssetStorage(t, u, b.ID, "mixed-proxy-"+name, stored, true)
		} else {
			if tc.optimized {
				run("djxl", "/work/"+filepath.Base(local), "/work/decoded.png", "--num_threads=4")
				candidateDecode(t, filepath.Join(work, "decoded.png"), false)
				facts := u.videoFacts(t, b.ID)
				if facts.Exif.Width == nil || facts.Exif.Height == nil ||
					*facts.Exif.Width != 4898 || *facts.Exif.Height != 3265 {
					t.Fatal("expected exact capped photo dimensions")
				}
			} else {
				candidateDecode(t, local, false)
			}
			baseline = candidatePhotoStorage(t, direct, a.ID, "mixed-direct-"+name, before)
			actual = candidatePhotoStorage(t, u, b.ID, "mixed-proxy-"+name, stored)
		}
		if actual.Total > baseline.Total {
			t.Errorf("mixed linked storage increased: %s %d -> %d", name, baseline.Total, actual.Total)
		}
		after, err := os.ReadFile(tc.path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("reference changed")
		}
		t.Logf("MIXED_MEDIA case=%s optimized=%t baseline=%d candidate=%d codec_storage_checksum=PASS",
			name, tc.optimized, baseline.Total, actual.Total)
	}

	// All three real assets and only two hidden original-checksum aliases
	// must coexist in one owner's actual server sync response.
	lines := syncThrough(t, u, proxy)
	realIDs, aliasSums, hiddenIDs := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, tc := range cases {
		realIDs[tc.id] = false
		if tc.optimized {
			aliasSums[tc.sourceChecksum] = false
		}
	}
	for _, l := range lines {
		if l.Type != "AssetV2" {
			continue
		}
		for _, tc := range cases {
			if l.Data["id"] == tc.id && l.Data["checksum"] == tc.checksum &&
				l.Data["ownerId"] == u.id && l.Data["visibility"] == "timeline" && l.Data["deletedAt"] == nil {
				realIDs[tc.id] = true
			}
		}
	}
	hidden := hiddenLines(lines)
	if len(hidden) != 2 || len(aliasSums) != 2 {
		t.Fatalf("expected exactly two independent aliases, got %d", len(hidden))
	}
	for _, l := range hidden {
		sum, ok := l.Data["checksum"].(string)
		id, idOK := l.Data["id"].(string)
		seen, expected := aliasSums[sum]
		_, real := realIDs[id]
		if !ok || !idOK || id == "" || !expected || seen || real || hiddenIDs[id] ||
			l.Data["ownerId"] != u.id || l.Data["deletedAt"] != nil {
			t.Fatal("mixed alias identity/ownership mismatch")
		}
		aliasSums[sum], hiddenIDs[id] = true, true
	}
	for _, seen := range realIDs {
		if !seen {
			t.Fatal("real timeline asset missing from mixed sync")
		}
	}
	ackAll(t, u, proxy, lines)
	settle(t, u, proxy)
	for _, tc := range cases {
		status, body := u.upload(t, proxy, tc.path, filepath.Base(tc.path), nil)
		if status != http.StatusOK || body["status"] != "duplicate" || body["id"] != tc.id || len(u.live(t)) != 3 {
			t.Fatal("mixed duplicate changed timeline")
		}
		if u.asset(t, tc.id).IsTrashed {
			t.Fatal("mixed active backup unexpectedly trashed")
		}
	}
	t.Log("MIXED_SYNC assets=3 aliases=2 ack=PASS duplicate=PASS")
}
