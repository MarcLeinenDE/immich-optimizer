//go:build integration

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/mediacheck"
	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/processor"
	"github.com/miguelangel-nubla/immich-optimizer/internal/audit"
	"github.com/miguelangel-nubla/immich-optimizer/internal/domain/entity"
	"github.com/miguelangel-nubla/immich-optimizer/internal/domain/port"
	"github.com/miguelangel-nubla/immich-optimizer/internal/usecase/convert"
)

const pilotInput = "{{.src_folder}}/{{.name}}.{{.extension}}"
const pilotOutput = "{{.dst_folder}}/{{.name}}"

// Experimental SDR-only task, restricted to the verified pilot fixtures.
// Do not use this as a general production metadata-preservation policy.
const pilotVideo = `set -eu
src="` + pilotInput + `"
dst="` + pilotOutput + `"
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
fi`

func pilotHash(t *testing.T, path string) [32]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(data)
}

// Observe actual processor results before the engine's size decision.
type pilotProcessor struct {
	inner port.MediaProcessor
	size  int64
	path  string
}

func (p *pilotProcessor) Process(ctx context.Context, path string, tasks []entity.Task) (*entity.ProcessResult, error) {
	res, err := p.inner.Process(ctx, path, tasks)
	if err == nil && res != nil {
		p.size, p.path = res.ProcessedSize, res.ProcessedFilePath
	}
	return res, err
}

func TestIntegrationCandidateEngine(t *testing.T) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Skip("set IO_PILOT_FIXTURES to verified real-media fixtures")
	}
	cases := []struct {
		name, file, command string
		want                entity.ConvertOutcome
		relation            int
		ext                 string
		width, height       int
	}{
		{"lossless-jpeg", "book.jpg", `cjxl --lossless_jpeg=1 -d 0 -e 5 --num_threads=4 "` + pilotInput + `" "` + pilotOutput + `.jxl"`, entity.OutcomeOptimized, -1, ".jxl", 3024, 4032},
		{"q80-jpeg", "book.jpg", `cjxl --lossless_jpeg=0 -q 80 -e 5 --num_threads=4 "` + pilotInput + `" "` + pilotOutput + `.jxl"`, entity.OutcomeOptimized, -1, ".jxl", 3024, 4032},
		{"equal-size", "rocks.jpg", `cp "` + pilotInput + `" "` + pilotOutput + `.jpg"`, entity.OutcomeUnchanged, 0, ".jpg", 512, 341},
		{"larger-valid-photo", "rocks.jpg", `ffmpeg -v error -nostdin -i "` + pilotInput + `" -frames:v 1 -c:v png -threads 1 "` + pilotOutput + `.png"`, entity.OutcomeUnchanged, 1, ".jpg", 512, 341},
		{"sdr-1080", "waterfall.mp4", pilotVideo, entity.OutcomeOptimized, -1, ".mp4", 1080, 1920},
		{"hdr-passthrough", "train.mov", pilotVideo, entity.OutcomeUnchanged, 0, ".mov", 1080, 1920},
	}
	// Inspect the whole source, not only the selected video stream. The
	// previous run bypassed waterfall; do not silently discard extra tracks.
	waterfall := filepath.Join(dir, "waterfall.mp4")
	info := runTool(t, "ffprobe", "-v", "error", "-show_streams", "-of", "json", waterfall)
	var probe struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			CodecName string `json:"codec_name"`
			CodecTag string `json:"codec_tag_string"`
			SideData []struct {
				Type string `json:"side_data_type"`
			} `json:"side_data_list"`
		} `json:"streams"`
	}
	if err := json.Unmarshal([]byte(info), &probe); err != nil {
		t.Fatal(err)
	}
	var extra bool
	for _, stream := range probe.Streams {
		t.Logf("SDR_SOURCE_STREAM type=%s codec=%s tag=%s side_data=%+v", stream.CodecType, stream.CodecName, stream.CodecTag, stream.SideData)
		if stream.CodecType != "video" && stream.CodecType != "audio" {
			extra = true
		}
	}
	if extra {
		// The actual phone original is a negative case. Only the separate,
		// explicitly derived test fixture omits extra tracks. Never remove
		// them from the original as part of the optimizer's task.
		for i := range cases {
			if cases[i].name == "sdr-1080" {
				cases[i].name = "sdr-extra-tracks-passthrough"
				cases[i].want = entity.OutcomeUnchanged
				cases[i].relation = 0
				cases[i].width, cases[i].height = 2160, 3840
				clean := filepath.Join(t.TempDir(), "sdr-control.mp4")
				runTool(t, "ffmpeg", "-v", "error", "-nostdin", "-i", waterfall, "-map", "0:v:0", "-map", "0:a?", "-c", "copy", clean)
				control := cases[i]
				control.name, control.file = "sdr-1080-clean-control", clean
				control.want, control.relation = entity.OutcomeOptimized, -1
				control.width, control.height = 1080, 1920
				cases = append(cases, control)
				break
			}
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.file
			if !filepath.IsAbs(src) {
				src = filepath.Join(dir, src)
			}
			filename := filepath.Base(src)
			before := pilotHash(t, src)
			st, err := os.Stat(src)
			if err != nil {
				t.Fatal(err)
			}
			log, err := audit.Open(filepath.Join(t.TempDir(), "audit.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			task := entity.Task{
				Name: tc.name, Extensions: []string{filepath.Ext(src)[1:]},
				Command: tc.command, MotionPhotos: entity.MotionPhotosKeep,
				GainMaps: entity.GainMapsKeep,
			}
			p := &pilotProcessor{inner: processor.NewLocalProcessor(nil, dir)}
			e := convert.New(convert.Config{
				Tasks: []entity.Task{task}, MaxConcurrent: 1,
				TaskTimeout: 5 * time.Minute, Checker: mediacheck.New(), Audit: log,
			}, p, nil, nil)
			res, err := e.Convert(context.Background(), entity.ConvertInput{
				Path: src, Filename: filename, Source: entity.SourceProxy,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer res.Release()
			t.Logf("CANDIDATE_ENGINE fixture=%s source_bytes=%d processor_bytes=%d delivered_bytes=%d outcome=%v", tc.name, st.Size(), p.size, res.OutputSize, res.Outcome)
			if res.Outcome != tc.want || filepath.Ext(res.DeliverName) != tc.ext {
				t.Fatalf("unexpected result: %+v", res)
			}
			delta := p.size - st.Size()
			if (tc.relation < 0 && delta >= 0) || (tc.relation == 0 && delta != 0) || (tc.relation > 0 && delta <= 0) {
				t.Fatalf("candidate size did not exercise expected relation: %d", delta)
			}
			if res.OriginalSize != st.Size() || res.OutputSize > st.Size() {
				t.Fatal("size invariant failed")
			}
			checkPath := res.DeliverPath
			if res.Outcome == entity.OutcomeUnchanged {
				if res.DeliverPath != src || res.DeliverName != filename || res.Marker != nil || pilotHash(t, res.DeliverPath) != before {
					t.Fatal("unchanged result must be the exact original without a replacement marker")
				}
			} else {
				if res.Marker == nil || !res.Checked || res.OutputSize >= st.Size() {
					t.Fatal("smaller candidate must be checked and marked")
				}
				if tc.name == "lossless-jpeg" {
					back := filepath.Join(t.TempDir(), "back.jpg")
					runTool(t, "djxl", res.DeliverPath, back, "--num_threads=4")
					if pilotHash(t, back) != before {
						t.Fatal("JPEG reconstruction changed bytes")
					}
				}
				if tc.ext == ".jxl" {
					checkPath = filepath.Join(t.TempDir(), "decoded.png")
					runTool(t, "djxl", res.DeliverPath, checkPath, "--num_threads=4")
				}
			}
			w, h := displaySize(t, checkPath)
			if w != tc.width || h != tc.height {
				t.Fatalf("display size = %dx%d, want %dx%d", w, h, tc.width, tc.height)
			}
			if pilotHash(t, src) != before {
				t.Fatal("source changed")
			}
			res.Release()
			if p.path != src {
				if _, err := os.Stat(p.path); !os.IsNotExist(err) {
					t.Fatalf("temporary output not removed: %v", err)
				}
			}
		})
	}
}
