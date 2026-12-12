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

// The profile is test-only. It is not a generally safe production profile.
const candidatePilotTasks = `motion_photos: keep
gain_maps: skip
tasks:
- name: pilot-sdr
  extensions: [mp4, mov]
  command: |
    set -eu
    src="{{.src_folder}}/{{.name}}.{{.extension}}"
    dst="{{.dst_folder}}/{{.name}}"
    if ! info=$(ffprobe -v error -show_streams -of json "$src"); then
      cp "$src" "$dst.{{.extension}}"
      exit 0
    fi
    if printf '%s' "$info" | jq -e '
         [.streams[] | select(.codec_type == "video")] as $v |
         ($v|length)==1 and
         ($v[0].color_transfer=="bt709") and
         ($v[0].color_primaries=="bt709") and
         ($v[0].color_space=="bt709") and
         ($v[0].pix_fmt=="yuv420p" or $v[0].pix_fmt=="yuvj420p") and
         all($v[0].side_data_list[]?; .side_data_type=="Display Matrix") and
         all(.streams[]; .codec_type=="video" or .codec_type=="audio")
       ' >/dev/null; then
      ffmpeg -hide_banner -nostdin -v error -filter_threads 2 -i "$src" \
        -map 0:v:0 -map '0:a?' \
        -vf "scale=w='min(iw,if(gte(iw,ih),1920,1080))':h='min(ih,if(gte(iw,ih),1080,1920))':force_original_aspect_ratio=decrease:force_divisible_by=2:flags=lanczos,setsar=1" \
        -c:v libx265 -preset fast -crf 23 -x265-params pools=2:frame-threads=2:log-level=error \
        -pix_fmt yuv420p -fps_mode passthrough -enc_time_base demux \
        -c:a aac -b:a 128k -movflags +faststart "$dst.mp4"
    else
      rc=$?
      # jq false (1) is a conservative bypass, not a broken predicate.
      if [ "$rc" -ne 1 ]; then exit "$rc"; fi
      cp "$src" "$dst.{{.extension}}"
    fi
- name: pilot-q80
  motion_photos: skip
  extensions: [jpg, jpeg]
  command: |
    set -eu
    src="{{.src_folder}}/{{.name}}.{{.extension}}"
    # Protect any detected GPano metadata, not just one projection value.
    # Require a positive JPEG identification; missing tools, warnings or
    # invalid output fall through to the untouched-original JPEG task.
    if ! info=$(exiftool -j -FileType -Warning -Error -XMP-GPano:all "$src" 2>&1); then
      echo "JPEG metadata inspection failed; use original fallback" >&2
      exit 1
    fi
    if ! printf '%s' "$info" | jq -e 'type == "array" and length == 1 and .[0].FileType == "JPEG" and (.[0] | del(.SourceFile, .FileType) | length == 0)' >/dev/null; then
      echo "GPano or uncertain metadata; use original fallback" >&2
      exit 1
    fi
    cjxl --lossless_jpeg=0 -q 80 -e 5 --num_threads=4 "$src" "{{.dst_folder}}/{{.name}}.jxl"
- name: keep-jpeg
  motion_photos: keep
  gain_maps: keep
  extensions: [jpg, jpeg]
  command: ""
- name: keep-other-supported-media
  motion_photos: keep
  gain_maps: keep
  command: ""
  extensions: [3fr, ari, arw, cap, cin, cr2, cr3, crw, dcr, dng, erf, fff, iiq, k25, kdc, mrw, nef, nrw, orf, ori, pef, psd, raf, raw, rw2, rwl, sr2, srf, srw, x3f, avif, bmp, gif, jfif, png, webp, heic, heif, hif, insp, jp2, jpe, jxl, mpo, svg, tif, tiff, 3gp, 3gpp, avi, flv, insv, m2t, m2ts, m4v, mkv, mpe, mpeg, mpg, mts, mxf, ts, vob, webm, wmv]
`

const candidateNoGainTasks = `tasks:
- name: deliberately-larger-photo
  extensions: [jpg]
  command: |
    ffmpeg -v error -nostdin -i "{{.src_folder}}/{{.name}}.{{.extension}}" -frames:v 1 -c:v png -threads 1 "{{.dst_folder}}/{{.name}}.png"
`

func candidatePilotProxy(t *testing.T, tasks string) string {
	t.Helper()
	cfg := sharedDir(t)
	if err := os.WriteFile(filepath.Join(cfg, "tasks.yaml"), []byte(tasks), 0o644); err != nil {
		t.Fatal(err)
	}
	_, proxy := startOptimizer(t, map[string]string{
		"IO_MODE": "proxy", "IO_TASKS_FILE": "/pilot/tasks.yaml",
		"IO_PROXY_CONVERT_DOWNLOADS": "false",
	}, true, sharedDir(t)+":/undone", cfg+":/pilot:ro", "--cpus=4", "--memory=8g")
	return proxy
}

func TestCandidateProfileServer(t *testing.T) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Skip("set IO_PILOT_FIXTURES to verified pilot media")
	}
	work := sharedDir(t)
	originalSDR := filepath.Join(dir, "waterfall.mp4")
	// The separate A/V-only control is not a replacement for the phone
	// original, whose extra data stream must be preserved.
	out, err := exec.Command("docker", "run", "--rm", "--network", "none",
		"-v", dir+":/fixtures:ro", "-v", work+":/work",
		"--entrypoint", "ffmpeg", image, "-v", "error", "-nostdin",
		"-i", "/fixtures/waterfall.mp4", "-map", "0:v:0", "-map", "0:a?",
		"-c", "copy", "/work/control.mp4").CombinedOutput()
	if err != nil {
		t.Fatalf("derive independent SDR control: %v: %s", err, out)
	}
	saved := httpc
	httpc = &http.Client{Timeout: 8 * time.Minute}
	defer func() { httpc = saved }()
	proxy := candidatePilotProxy(t, candidatePilotTasks)
	noGain := candidatePilotProxy(t, candidateNoGainTasks)
	cases := []struct {
		name, path, endpoint, extension string
		optimized                       bool
	}{
		{"q80-photo", filepath.Join(dir, "book.jpg"), proxy, ".jxl", true},
		{"sdr-extra-tracks", originalSDR, proxy, ".mp4", false},
		{"dolby-vision", filepath.Join(dir, "train.mov"), proxy, ".mov", false},
		{"sdr-control", filepath.Join(work, "control.mp4"), proxy, ".mp4", true},
		{"no-gain-photo", filepath.Join(dir, "rocks.jpg"), noGain, ".jpg", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := newUser(t)
			original, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			name := filepath.Base(tc.path)
			status, body := u.upload(t, tc.endpoint, tc.path, name, nil)
			if status != http.StatusCreated || body["id"] == "" {
				t.Fatalf("upload: %d %s", status, body["_body"])
			}
			id := body["id"]
			a := u.waitReady(t, id)
			stored := retirementOriginal(t, u, immichURL, id)
			if a.IsTrashed || len(u.live(t)) != 1 || filepath.Ext(a.OriginalFileName) != tc.extension {
				t.Fatalf("unexpected stored asset: %s", a.OriginalFileName)
			}
			if len(stored) > len(original) {
				t.Fatal("stored media is larger than source")
			}
			m := u.marker(t, id)
			if tc.optimized {
				if len(stored) >= len(original) || m == nil || m["original.sha1"] != fileSHA1(t, tc.path) {
					t.Fatal("smaller stored media or original provenance missing")
				}
			} else if !bytes.Equal(stored, original) || a.Checksum != sha1Base64(t, tc.path) || m != nil || a.OriginalFileName != name {
				t.Fatal("passthrough did not retain original bytes, checksum, name and absence of replacement marker")
			}
			// Direct server download checksum must identify the actual bytes.
			local := filepath.Join(t.TempDir(), "stored"+tc.extension)
			if err := os.WriteFile(local, stored, 0o600); err != nil {
				t.Fatal(err)
			}
			if a.Checksum != sha1Base64(t, local) {
				t.Fatal("server checksum does not match stored media")
			}
			req, err := http.NewRequest(http.MethodGet, immichURL+"/api/assets/"+id+"/thumbnail", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(u.key[0], u.key[1])
			resp, err := httpc.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") {
				t.Fatalf("thumbnail response: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
			}
			after, err := os.ReadFile(tc.path)
			if err != nil || !bytes.Equal(original, after) {
				t.Fatal("reference changed")
			}
			t.Logf("SERVER_CANDIDATE case=%s input=%d stored=%d optimized=%t checksum=PASS thumbnail=PASS", tc.name, len(original), len(stored), tc.optimized)
		})
	}
}
