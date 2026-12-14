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
	"time"
)

// Characterize the file-size gate's remaining storage risk, not a release
// acceptance test. A compatible AVC original may need no playback copy,
// whereas a smaller HEVC candidate can cause an additional H.264 derivative.
// Keep the original public fixture read-only and use only disposable users.
func TestCandidateVideoTotalStorageRisk(t *testing.T) {
	candidateVideoStorageComparison(t, false, false)
}

// Separate research-only alternative for AVC inputs. Keeping the original
// codec avoids introducing a playback copy under the tested server policy.
// This is not a generally safe profile or a new default.
func TestCandidateVideoAVCStorageGuard(t *testing.T) {
	candidateVideoStorageComparison(t, true, false)
}

// Check the actual combined task file on the same risky inputs.
func TestCandidateVideoSoftwareAVC(t *testing.T) {
	candidateVideoStorageComparison(t, true, true)
}

func candidateVideoStorageComparison(t *testing.T, preserveAVC, routing bool) {
	t.Helper()
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("set IO_PILOT_FIXTURES to verified public media")
	}
	work := sharedDir(t)
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(work, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	run := func(args ...string) {
		t.Helper()
		cmd := []string{"run", "--rm", "--network", "none", "--cpus=4", "--memory=8g",
			"-v", dir + ":/fixtures:ro", "-v", work + ":/work", "--entrypoint", "ffmpeg", image}
		out, err := exec.Command("docker", append(cmd, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("fixture generation: %v: %s", err, out)
		}
	}
	saved := httpc
	httpc = &http.Client{Timeout: 8 * time.Minute}
	defer func() { httpc = saved }()
	tasks := candidatePilotTasks
	if routing {
		tasks=softwareVideoTasks(t)
	} else if preserveAVC {
		old := "-c:v libx265 -preset fast -crf 23 -x265-params pools=2:frame-threads=2:log-level=error"
		if strings.Count(tasks, old) != 1 {
			t.Fatal("expected exact single encoder substitution")
		}
		tasks = strings.Replace(tasks, old, "-c:v libx264 -preset fast -crf 23 -threads 2", 1)
	}
	proxy := candidatePilotProxy(t, tasks)
	// Three bounded ordinary AVC quality settings; not a search across
	// arbitrary codecs, settings or timings. Stop on a proven counterexample.
	observedGrowth := false
	compared := 0
	optimized := 0
	for _, crf := range []string{"18", "21", "24"} {
		t.Run("avc-crf-"+crf, func(t *testing.T) {
			name := "avc-" + crf + ".mp4"
			local := filepath.Join(work, name)
			run("-v", "error", "-nostdin", "-xerror", "-filter_threads", "2",
				"-i", "/fixtures/waterfall.mp4", "-t", "3", "-map", "0:v:0", "-map", "0:a?",
				"-vf", "scale=720:1280:flags=lanczos:out_range=tv,setsar=1",
				"-c:v", "libx264", "-preset", "fast", "-crf", crf,
				"-threads", "2", "-pix_fmt", "yuv420p", "-color_range", "tv",
				"-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709",
				"-fps_mode", "passthrough", "-enc_time_base", "demux",
				"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", "/work/"+name)
			before := read(name)
			sourceProbe := candidatePlaybackProbe(t, local)
			direct := newUser(t)
			status, body := direct.upload(t, immichURL, local, name, nil)
			if status != http.StatusCreated || body["id"] == "" {
				t.Fatalf("baseline upload: %d", status)
			}
			directID := body["id"]
			direct.waitReady(t, directID)
			if !bytes.Equal(retirementOriginal(t, direct, immichURL, directID), before) {
				t.Fatal("direct source bytes changed")
			}
			baseline := candidateAssetStorage(t, direct, directID, "risk-direct-"+crf, before, true)
			u := newUser(t)
			status, body = u.upload(t, proxy, local, name, nil)
			if status != http.StatusCreated || body["id"] == "" {
				t.Fatalf("proxy upload: %d", status)
			}
			id := body["id"]
			a := u.waitReady(t, id)
			stored := retirementOriginal(t, u, immichURL, id)
			m := u.marker(t, id)
			if a.IsTrashed || len(u.live(t)) != 1 || len(stored) > len(before) {
				t.Fatal("file-size gate or active-asset invariant violated")
			}
			kept := bytes.Equal(stored, before)
			if kept {
				if m != nil || a.Checksum != sha1Base64(t, local) {
					t.Fatal("original fallback provenance mismatch")
				}
			} else {
				if len(stored) >= len(before) || m == nil || m["original.sha1"] != fileSHA1(t, local) {
					t.Fatal("optimized candidate provenance mismatch")
				}
				output := filepath.Join(work, "stored-"+name)
				if err := os.WriteFile(output, stored, 0o644); err != nil {
					t.Fatal(err)
				}
				if a.Checksum != sha1Base64(t, output) || m["latest.sha1"] != fileSHA1(t, output) {
					t.Fatal("optimized checksum mismatch")
				}
				candidateDecode(t, output, true)
				if preserveAVC {
					probe := candidatePlaybackProbe(t, output)
					count := 0
					for _, stream := range probe.Streams {
						if stream.Type == "video" {
							count++
							if stream.Codec != "h264" {
								t.Fatal("AVC alternative changed video codec")
							}
						}
					}
					if count != 1 {
						t.Fatal("expected one AVC video stream")
					}
					want, got := direct.videoFacts(t, directID), u.videoFacts(t, id)
					if want.Width != got.Width || want.Height != got.Height || want.Width <= 0 || want.Height <= 0 ||
						want.FileCreatedAt != got.FileCreatedAt || want.LocalDateTime != got.LocalDateTime {
						t.Fatalf("AVC dimensions or timestamps changed: direct=%+v candidate=%+v", want, got)
					}
				}
			}
			candidatePlayback(t, u, id, "risk-"+crf, stored, sourceProbe)
			actual := candidateAssetStorage(t, u, id, "risk-proxy-"+crf, stored, kept || preserveAVC)
			if !bytes.Equal(read(name), before) {
				t.Fatal("generated source changed")
			}
			status, body = u.upload(t, proxy, local, name, nil)
			if status != http.StatusOK || body["id"] != id || len(u.live(t)) != 1 {
				t.Fatal("repeat upload not deduplicated")
			}
			if kept && actual.Total != baseline.Total {
				// Do not label different generated thumbnail sizes an
				// optimizer-induced HEVC regression in a passthrough case.
				t.Logf("TOTAL_STORAGE_KEEP_DIFFERENCE crf=%s direct=%d proxy=%d", crf, baseline.Total, actual.Total)
			}
			compared++
			if !kept {
				optimized++
			}
			growth := !kept && actual.Total > baseline.Total
			if growth {
				observedGrowth = true
			}
			if preserveAVC && actual.Total > baseline.Total {
				t.Errorf("AVC alternative increased linked storage: %d -> %d", baseline.Total, actual.Total)
			}
			t.Logf("TOTAL_STORAGE_CASE crf=%s input=%d stored=%d direct_total=%d proxy_total=%d delta=%d kept=%t growth=%t",
				crf, len(before), len(stored), baseline.Total, actual.Total, actual.Total-baseline.Total, kept, growth)
		})
		if observedGrowth && !preserveAVC {
			break
		}
	}
	// A characterization run can pass with a demonstrated gap. Never
	// represent a successful measurement as proof of the product guarantee.
	if preserveAVC && (compared != 3 || optimized == 0) {
		t.Errorf("AVC alternative needs all three comparisons and at least one smaller stored candidate: compared=%d optimized=%d", compared, optimized)
	}
	if compared == 0 {
		t.Fatal("no storage comparisons completed")
	}
	t.Logf("TOTAL_STORAGE_FINDING preserve_avc=%t compared=%d optimized=%d counterexample=%t", preserveAVC, compared, optimized, observedGrowth)
	if !observedGrowth {
		t.Log("TOTAL_STORAGE_LIMIT no counterexample in bounded controls; general guarantee unproven")
	}
}
