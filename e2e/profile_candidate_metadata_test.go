//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// candidateMediaProbe reports the file returned by Immich, not merely the
// properties of the optimizer's intermediate conversion.
type candidateMediaProbe struct {
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
	Streams []struct {
		Type  string `json:"codec_type"`
		Codec string `json:"codec_name"`
	} `json:"streams"`
}

func candidatePlaybackProbe(t *testing.T, path string) candidateMediaProbe {
	t.Helper()
	out, err := exec.Command("docker", "run", "--rm", "--network", "none", "--cpus=2",
		"-v", filepath.Dir(path)+":/media:ro", "--entrypoint", "ffprobe", image,
		"-v", "error", "-show_entries", "format=duration:stream=codec_type,codec_name",
		"-of", "json", "/media/"+filepath.Base(path)).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v: %s", err, out)
	}
	var p candidateMediaProbe
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func candidateDecode(t *testing.T, path string, video bool) {
	t.Helper()
	args := []string{"run", "--rm", "--network", "none", "--cpus=2",
		"-v", filepath.Dir(path)+":/media:ro", "--entrypoint", "ffmpeg", image,
		"-v", "error", "-xerror", "-threads", "2", "-i", "/media/"+filepath.Base(path), "-map", "0:v:0"}
	if video {
		args = append(args, "-map", "0:a?")
	}
	args = append(args, "-f", "null", "-")
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("decode: %v: %s", err, out)
	}
}

func candidateMediaGet(t *testing.T, u *user, path, byteRange string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, immichURL+"/api/assets/"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(u.session[0], u.session[1])
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	resp, err := httpc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, b
}

func candidatePlayback(t *testing.T, u *user, id, label string, original []byte, source candidateMediaProbe) {
	t.Helper()
	path := id+"/video/playback"
	status, h, part := candidateMediaGet(t, u, path, "bytes=0-1023")
	if status != http.StatusPartialContent || len(part) != 1024 || !strings.HasPrefix(h.Get("Content-Range"), "bytes 0-1023/") {
		t.Errorf("%s range: status=%d length=%d range=%q", label, status, len(part), h.Get("Content-Range"))
	}
	status, h, body := candidateMediaGet(t, u, path, "")
	if status != http.StatusOK || len(body) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "video/") {
		t.Fatalf("%s playback: HTTP %d type=%q bytes=%d", label, status, h.Get("Content-Type"), len(body))
	}
	work := sharedDir(t)
	local := filepath.Join(work, "playback.media")
	if err := os.WriteFile(local, body, 0o644); err != nil {
		t.Fatal(err)
	}
	p := candidatePlaybackProbe(t, local)
	duration := func(p candidateMediaProbe) float64 {
		d, err := strconv.ParseFloat(p.Format.Duration, 64)
		if err != nil || math.IsNaN(d) || math.IsInf(d, 0) || d <= 0 {
			t.Fatalf("invalid duration %q", p.Format.Duration)
		}
		return d
	}
	count := func(p candidateMediaProbe, kind string) int {
		n := 0
		for _, s := range p.Streams {
			if s.Type == kind {
				n++
			}
		}
		return n
	}
	if count(p, "video") != 1 || (count(source, "audio") > 0) != (count(p, "audio") > 0) {
		t.Errorf("%s playback video/audio presence differs", label)
	}
	if math.Abs(duration(p)-duration(source)) > math.Max(0.25, 0.02*duration(source)) {
		t.Errorf("%s playback duration %s vs input %s", label, p.Format.Duration, source.Format.Duration)
	}
	candidateDecode(t, local, true)
	t.Logf("PLAYBACK_DECODE label=%s bytes=%d equals_stored=%t duration=%s streams=%+v", label, len(body), bytes.Equal(body, original), p.Format.Duration, p.Streams)
}

// The same direct-server baseline and candidate are independent assets.
// The synthetic EXIF values make the photo check non-vacuous.
func TestCandidateProfileMetadataPlayback(t *testing.T) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("set IO_PILOT_FIXTURES to verified pilot media")
	}
	work := sharedDir(t)
	photo := filepath.Join(work, "metadata.jpg")
	data, err := os.ReadFile(filepath.Join(dir, "book.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(photo, data, 0o666); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("docker", "run", "--rm", "--network", "none", "-v", work+":/work",
		"--entrypoint", "exiftool", image, "-overwrite_original",
		"-Make=PilotCamera", "-Model=PilotModel", "-DateTimeOriginal=2020:06:07 08:09:10",
		"-OffsetTimeOriginal=+02:00", "-GPSLatitude=12.3456", "-GPSLatitudeRef=N",
		"-GPSLongitude=23.4567", "-GPSLongitudeRef=E", "-Orientation#=1", "/work/metadata.jpg").CombinedOutput()
	if err != nil {
		t.Fatalf("prepare photo metadata: %v: %s", err, out)
	}
	control := filepath.Join(work, "control.mp4")
	out, err = exec.Command("docker", "run", "--rm", "--network", "none",
		"-v", dir+":/fixtures:ro", "-v", work+":/work",
		"--entrypoint", "ffmpeg", image, "-v", "error", "-nostdin",
		"-i", "/fixtures/waterfall.mp4", "-map", "0:v:0", "-map", "0:a?",
		"-c", "copy", "/work/control.mp4").CombinedOutput()
	if err != nil {
		t.Fatalf("derive independent SDR control: %v: %s", err, out)
	}
	saved := httpc
	httpc = &http.Client{Timeout: 8*time.Minute}
	defer func() { httpc = saved }()
	proxy := candidatePilotProxy(t, candidatePilotTasks)
	for _, tc := range []struct {
		name, path string
		video, optimized bool
	}{
		{"q80-tagged-photo", photo, false, true},
		{"sdr-control", control, true, true},
		{"sdr-extra-tracks", filepath.Join(dir, "waterfall.mp4"), true, false},
		{"dolby-vision", filepath.Join(dir, "train.mov"), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			direct, candidate := newUser(t), newUser(t)
			upload := func(u *user, base string) string {
				status, body := u.upload(t, base, tc.path, filepath.Base(tc.path), nil)
				if status != http.StatusCreated || body["id"] == "" {
					t.Fatalf("upload: %d %s", status, body["_body"])
				}
				return body["id"]
			}
			plainID, candidateID := upload(direct, immichURL), upload(candidate, proxy)
			want, got := direct.videoFacts(t, plainID), candidate.videoFacts(t, candidateID)
			stored := retirementOriginal(t, candidate, immichURL, candidateID)
			if !bytes.Equal(retirementOriginal(t, direct, immichURL, plainID), source) {
				t.Fatal("direct baseline does not contain input")
			}
			if tc.optimized {
				if len(stored) >= len(source) || candidate.marker(t, candidateID) == nil {
					t.Fatal("expected actual optimization, not a bypass")
				}
			} else if !bytes.Equal(stored, source) {
				t.Fatal("protected source changed")
			}
			if !tc.video && (ptr(want.Exif.Make) != "PilotCamera" || ptr(want.Exif.Model) != "PilotModel" ||
				!near(want.Exif.Latitude, candidateFloat(12.3456)) || !near(want.Exif.Longitude, candidateFloat(23.4567)) ||
				!strings.HasPrefix(want.Exif.DateTimeOriginal, "2020-06-07")) {
				t.Fatalf("direct photo baseline did not read synthetic EXIF: %+v", want.Exif)
			}
			if want.Exif.DateTimeOriginal != got.Exif.DateTimeOriginal || want.LocalDateTime != got.LocalDateTime ||
				want.FileCreatedAt != got.FileCreatedAt || ptr(want.Exif.TimeZone) != ptr(got.Exif.TimeZone) {
				t.Errorf("date/time: baseline=%+v candidate=%+v", want, got)
			}
			if !near(want.Exif.Latitude, got.Exif.Latitude) || !near(want.Exif.Longitude, got.Exif.Longitude) {
				t.Errorf("GPS: baseline=%s,%s candidate=%s,%s", ptr(want.Exif.Latitude), ptr(want.Exif.Longitude), ptr(got.Exif.Latitude), ptr(got.Exif.Longitude))
			}
			if ptr(want.Exif.Make) != ptr(got.Exif.Make) || ptr(want.Exif.Model) != ptr(got.Exif.Model) {
				t.Errorf("camera: baseline=%s/%s candidate=%s/%s", ptr(want.Exif.Make), ptr(want.Exif.Model), ptr(got.Exif.Make), ptr(got.Exif.Model))
			}
			// Compare dimensions as shown by Immich, falling back to EXIF.
			dims := func(v videoFacts) (float64, float64) {
				if v.Width > 0 && v.Height > 0 { return v.Width, v.Height }
				if v.Exif.Width != nil && v.Exif.Height != nil { return *v.Exif.Width, *v.Exif.Height }
				return 0, 0
			}
			ww, wh := dims(want)
			gw, gh := dims(got)
			if ww <= 0 || wh <= 0 || gw <= 0 || gh <= 0 || math.Abs(ww/wh-gw/gh) > 0.01 || gw > ww || gh > wh ||
				(!tc.video && (ww != gw || wh != gh)) {
				t.Errorf("display dimensions: baseline=%gx%g candidate=%gx%g", ww, wh, gw, gh)
			}
			t.Logf("METADATA_COMPARE case=%s input=%d stored=%d display=%gx%g=>%gx%g baseline_date=%q candidate_date=%q orientation=%s=>%s", tc.name, len(source), len(stored), ww, wh, gw, gh, want.Exif.DateTimeOriginal, got.Exif.DateTimeOriginal, ptr(want.Exif.Orientation), ptr(got.Exif.Orientation))
			if tc.video {
				probe := candidatePlaybackProbe(t, tc.path)
				t.Run("direct-playback", func(t *testing.T) { candidatePlayback(t, direct, plainID, "direct", source, probe) })
				t.Run("candidate-playback", func(t *testing.T) { candidatePlayback(t, candidate, candidateID, "candidate", stored, probe) })
			} else {
				status, h, body := candidateMediaGet(t, candidate, candidateID+"/thumbnail?size=preview", "")
				if status != http.StatusOK || len(body) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
					t.Fatalf("preview: HTTP %d type=%s", status, h.Get("Content-Type"))
				}
				local := filepath.Join(sharedDir(t), "preview.media")
				if err := os.WriteFile(local, body, 0o644); err != nil { t.Fatal(err) }
				candidateDecode(t, local, false)
				t.Logf("PREVIEW_DECODE bytes=%d type=%s", len(body), h.Get("Content-Type"))
			}
			after, err := os.ReadFile(tc.path)
			if err != nil || !bytes.Equal(after, source) { t.Fatal("input reference changed") }
		})
	}
}

func candidateFloat(v float64) *float64 { return &v }
