//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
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

// Compare the two bounded test-only profiles on the same real A/V control.
// The original phone clip with extra streams and the HDR fixture remain protected.
func TestCandidateVideoBounds(t *testing.T) {
	candidateVideoBounds(t, false)
}

// One mixed-codec profile, not another 1080/1440 comparison.
func TestCandidateVideoSoftwareRouting(t *testing.T) {
	candidateVideoBounds(t, true)
}

func softwareVideoTasks(t *testing.T) string {
	t.Helper()
	data,err:=os.ReadFile(filepath.Join("..","docs","research","profile-software-video.yaml"))
	if err!=nil { t.Fatal(err) }
	return string(data)
}

func candidateVideoBounds(t *testing.T, routing bool) {
	t.Helper()
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("set IO_PILOT_FIXTURES to verified public media")
	}
	work := sharedDir(t)
	run := func(tool string, args ...string) []byte {
		t.Helper()
		cmd := []string{"run", "--rm", "--network", "none", "--cpus=4", "--memory=8g",
			"-v", dir+":/fixtures:ro", "-v", work+":/work", "--entrypoint", tool, image}
		var stderr bytes.Buffer
		command := exec.Command("docker", append(cmd, args...)...)
		command.Stderr = &stderr
		out, err := command.Output()
		if err != nil {
			t.Fatalf("%s: %v: %s", tool, err, stderr.String())
		}
		return out
	}
	run("ffmpeg", "-v", "error", "-nostdin", "-i", "/fixtures/waterfall.mp4",
		"-map", "0:v:0", "-map", "0:a?", "-c", "copy", "/work/control.mp4")
	control := filepath.Join(work, "control.mp4")
	// The only profile difference is the long/short bound. The exact old
	// filter must exist before replacement; no silent identical comparison.
	filter1080 := "scale=w='min(iw,if(gte(iw,ih),1920,1080))':h='min(ih,if(gte(iw,ih),1080,1920))'"
	filter1440 := "scale=w='min(iw,if(gte(iw,ih),2560,1440))':h='min(ih,if(gte(iw,ih),1440,2560))'"
	if strings.Count(candidatePilotTasks, filter1080) != 1 {
		t.Fatal("1080p pilot filter changed")
	}
	tasks1440 := strings.Replace(candidatePilotTasks, filter1080, filter1440, 1)
	saved := httpc
	httpc = &http.Client{Timeout: 8*time.Minute}
	defer func() { httpc = saved }()
	tasks1080:=candidatePilotTasks
	if routing { tasks1080=softwareVideoTasks(t) }
	p1080 := candidatePilotProxy(t, tasks1080)
	p1440:=p1080
	if !routing { p1440=candidatePilotProxy(t, tasks1440) }
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil { t.Fatal(err) }
		return b
	}
	type stream struct {
		Width int `json:"width"`
		Height int `json:"height"`
		Codec string `json:"codec_name"`
		Pix string `json:"pix_fmt"`
		Transfer string `json:"color_transfer"`
		Primaries string `json:"color_primaries"`
		Space string `json:"color_space"`
		Range string `json:"color_range"`
	}
	probe := func(name string) stream {
		t.Helper()
		out := run("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries",
			"stream=width,height,codec_name,pix_fmt,color_transfer,color_primaries,color_space,color_range", "-of", "json", "/work/"+name)
		var v struct { Streams []stream `json:"streams"` }
		if err := json.Unmarshal(out, &v); err != nil || len(v.Streams)!=1 {
			t.Fatalf("video probe: %v %s", err, out)
		}
		return v.Streams[0]
	}
	pts := func(name string) []float64 {
		t.Helper()
		// CSV may contain multiline side-data dumps in addition to the
		// requested timestamp. JSON separates frame fields from side data.
		out := run("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_frames", "-show_entries",
			"frame=best_effort_timestamp_time", "-of", "json", "/work/"+name)
		var v struct {
			Frames []struct {
				PTS string `json:"best_effort_timestamp_time"`
			} `json:"frames"`
		}
		if err := json.Unmarshal(out, &v); err != nil {
			t.Fatalf("frame JSON: %v", err)
		}
		if len(v.Frames) == 0 {
			t.Fatal("no frame timestamps")
		}
		result := make([]float64, 0, len(v.Frames))
		for i, frame := range v.Frames {
			x, err := strconv.ParseFloat(frame.PTS, 64)
			if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
				t.Fatalf("invalid or missing PTS at frame %d: %q", i, frame.PTS)
			}
			result = append(result, x)
		}
		t.Logf("B2_FRAME_PROBE file=%s frames=%d", name, len(result))
		return result
	}
	original := read(control)
	refPTS := pts("control.mp4")
	sourceProbe := candidatePlaybackProbe(t, control)
	source := probe("control.mp4")
	// ffprobe can describe full-range 8-bit 4:2:0 as yuvj420p even
	// when FFmpeg was explicitly asked for yuv420p. Check the range
	// separately and require it to match the actual source.
	isSDR420 := func(v stream) bool {
		return (v.Pix == "yuv420p" || v.Pix == "yuvj420p") &&
			(v.Range == "pc" || v.Range == "tv") &&
			(v.Pix != "yuvj420p" || v.Range == "pc") &&
			v.Transfer == "bt709" && v.Primaries == "bt709" && v.Space == "bt709"
	}
	t.Logf("B2_SOURCE bytes=%d video=%+v", len(original), source)
	if !isSDR420(source) {
		t.Fatalf("control not the expected explicitly ranged SDR source: %+v", source)
	}
	duration, err := strconv.ParseFloat(sourceProbe.Format.Duration,64)
	if err!=nil || math.IsNaN(duration) || math.IsInf(duration,0) || duration<=0 { t.Fatal("invalid source duration") }
	direct := newUser(t)
	status, body := direct.upload(t, immichURL, control, "control.mp4", nil)
	if status!=http.StatusCreated || body["id"]=="" { t.Fatalf("baseline upload: %d %v",status,body) }
	directID:=body["id"]
	direct.waitReady(t,directID)
	if !bytes.Equal(retirementOriginal(t,direct,immichURL,directID),original) { t.Fatal("baseline differs") }
	want:=direct.videoFacts(t,directID)
	baselineStorage := candidateAssetStorage(t,direct,directID,"direct-4k",original,false)
	storageTotals:=map[int]candidateStorage{}
	sizes:=map[int]int{}
	bounds:=[]struct{ bound,w,h int; endpoint string }{{1080,1080,1920,p1080},{1440,1440,2560,p1440}}
	if routing { bounds=bounds[:1] }
	for _, tc:=range bounds {
		t.Run(fmt.Sprint(tc.bound),func(t *testing.T){
			u:=newUser(t)
			status, body:=u.upload(t,tc.endpoint,control,"control.mp4",nil)
			if status!=http.StatusCreated || body["id"]=="" { t.Fatalf("upload: %d %v",status,body) }
			id:=body["id"]
			a:=u.waitReady(t,id)
			stored:=retirementOriginal(t,u,immichURL,id)
			m:=u.marker(t,id)
			if len(stored)>=len(original)||m==nil||m["original.sha1"]!=fileSHA1(t,control)||a.IsTrashed||len(u.live(t))!=1 {
				t.Fatal("expected actual smaller single candidate with provenance")
			}
			name:=fmt.Sprintf("stored-%d.mp4",tc.bound)
			local:=filepath.Join(work,name)
			if err:=os.WriteFile(local,stored,0o644);err!=nil { t.Fatal(err) }
			if a.Checksum!=sha1Base64(t,local)||m["latest.sha1"]!=fileSHA1(t,local) { t.Fatal("stored checksum mismatch") }
			v:=probe(name)
				if v.Width != tc.w || v.Height != tc.h || v.Codec != "hevc" ||
				!isSDR420(v) || v.Range != source.Range {
				t.Fatalf("stored geometry/codec/color or range mismatch: source=%+v stored=%+v", source, v)
			}
			t.Logf("B2_STORED bound=%d bytes=%d->%d video=%+v checksum=PASS", tc.bound, len(original), len(stored), v)
			actual:=pts(name)
			if len(actual)!=len(refPTS) { t.Fatalf("frames %d vs %d",len(actual),len(refPTS)) }
			for i,p:=range actual { if math.Abs((p-actual[0])-(refPTS[i]-refPTS[0]))>0.005 { t.Fatalf("PTS drift at frame %d",i) } }
			got:=u.videoFacts(t,id)
			if want.Exif.DateTimeOriginal!=got.Exif.DateTimeOriginal||want.LocalDateTime!=got.LocalDateTime||
				want.FileCreatedAt!=got.FileCreatedAt||ptr(want.Exif.TimeZone)!=ptr(got.Exif.TimeZone)||
				!near(want.Exif.Latitude,got.Exif.Latitude)||!near(want.Exif.Longitude,got.Exif.Longitude)||
				ptr(want.Exif.Make)!=ptr(got.Exif.Make)||ptr(want.Exif.Model)!=ptr(got.Exif.Model) {
				t.Error("baseline metadata differs")
			}
			candidateDecode(t,local,true)
			candidatePlayback(t,u,id,fmt.Sprint(tc.bound),stored,sourceProbe)
			status, body=u.upload(t,tc.endpoint,control,"control.mp4",nil)
			if status!=http.StatusOK||body["id"]!=id||len(u.live(t))!=1 { t.Fatal("repeat upload not deduplicated") }
			storageTotals[tc.bound]=candidateAssetStorage(t,u,id,fmt.Sprint(tc.bound),stored,false)
			if routing && storageTotals[tc.bound].Total>baselineStorage.Total { t.Error("mixed profile increased 4K linked storage") }
			sizes[tc.bound]=len(stored)
			t.Logf("B2_BOUND bound=%d bytes=%d->%d gbh=%.6f frames=%d pts=PASS playback=PASS duplicate=PASS",
				tc.bound,len(original),len(stored),float64(len(stored))/1e9*3600/duration,len(actual))
		})
	}
	if sizes[1080]>0 && sizes[1440]>0 { t.Logf("B2_COMPARE extra_1440_percent=%.3f",100*(float64(sizes[1440])/float64(sizes[1080])-1)) }
	for _, bound:=range []int{1080,1440} {
		if s,ok:=storageTotals[bound];ok {
			t.Logf("B2_TOTAL_COMPARE bound=%d baseline=%d candidate=%d saving_percent=%.3f",bound,baselineStorage.Total,s.Total,100*(1-float64(s.Total)/float64(baselineStorage.Total)))
		}
	}
	for _, name:=range []string{"waterfall.mp4","train.mov"} {
		t.Run("protected-"+name,func(t *testing.T){
			path:=filepath.Join(dir,name)
			before:=read(path)
			u:=newUser(t)
			status,body:=u.upload(t,p1440,path,name,nil)
			if status!=http.StatusCreated||body["id"]=="" { t.Fatalf("protected upload: %d %v",status,body) }
			id:=body["id"]
			a:=u.waitReady(t,id)
			if !bytes.Equal(retirementOriginal(t,u,immichURL,id),before)||a.Checksum!=sha1Base64(t,path)||u.marker(t,id)!=nil||a.IsTrashed||len(u.live(t))!=1 {
				t.Fatal("protected original changed")
			}
			if !bytes.Equal(read(path),before) { t.Fatal("reference changed") }
			t.Logf("B2_PROTECTED case=%s bytes=%d exact_original=PASS",name,len(before))
		})
	}
	// Bounded practical lower-resolution checks. Two generated independent
	// SDR derivatives of the same legal footage, never rewritten originals.
	// An efficient HEVC source is a real no-gain hypothesis, not a padded file.
	for _, tc := range []struct {
		name, codec, crf string
		w, h int
		keep bool
	}{
		{"small-avc.mp4", "libx264", "12", 720, 1280, false},
		{"efficient-hevc.mp4", "libx265", "37", 360, 640, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(work, tc.name)
			run("ffmpeg", "-v", "error", "-nostdin", "-filter_threads", "2",
				"-i", "/work/control.mp4", "-t", "3", "-map", "0:v:0", "-map", "0:a?",
				"-vf", fmt.Sprintf("scale=%d:%d:flags=lanczos:out_range=tv,setsar=1", tc.w, tc.h),
				"-c:v", tc.codec, "-preset", "fast", "-crf", tc.crf,
				"-threads", "2", "-pix_fmt", "yuv420p", "-color_range", "tv",
				"-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709",
				"-fps_mode", "passthrough", "-enc_time_base", "demux",
				"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", "/work/"+tc.name)
			before := read(path)
			input := probe(tc.name)
			if !isSDR420(input) || input.Range != "tv" || input.Width != tc.w || input.Height != tc.h {
				t.Fatalf("unexpected generated input: %+v", input)
			}
			inputPTS := pts(tc.name)
			inputProbe := candidatePlaybackProbe(t, path)
			directSmall := newUser(t)
			ds,db := directSmall.upload(t,immichURL,path,tc.name,nil)
			if ds!=http.StatusCreated || db["id"]=="" { t.Fatalf("small baseline upload: %d",ds) }
			directSmall.waitReady(t,db["id"])
			if !bytes.Equal(retirementOriginal(t,directSmall,immichURL,db["id"]),before) { t.Fatal("small direct original mismatch") }
			smallBaseline := candidateAssetStorage(t,directSmall,db["id"],"direct-"+tc.name,before,tc.codec=="libx264")
			// Independently encode the efficient source with the exact same
			// 1440p task parameters to demonstrate the size rejection,
			// rather than mistaking a metadata bypass for a no-gain pass.
			if tc.keep {
				filterForNoGain:=filter1440
				if routing { filterForNoGain=filter1080 }
				run("ffmpeg", "-hide_banner", "-nostdin", "-v", "error", "-filter_threads", "2",
					"-i", "/work/"+tc.name, "-map", "0:v:0", "-map", "0:a?",
					"-vf", filterForNoGain+":force_original_aspect_ratio=decrease:force_divisible_by=2:flags=lanczos,setsar=1",
					"-c:v", "libx265", "-preset", "fast", "-crf", "23",
					"-x265-params", "pools=2:frame-threads=2:log-level=error",
					"-pix_fmt", "yuv420p", "-fps_mode", "passthrough", "-enc_time_base", "demux",
					"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", "/work/efficient-candidate.mp4")
				n := len(read(filepath.Join(work, "efficient-candidate.mp4")))
				if n < len(before) { t.Fatalf("no-gain fixture did not exercise size gate: input=%d candidate=%d", len(before), n) }
				t.Logf("B2_NO_GAIN_MEASURE input=%d candidate=%d", len(before), n)
			}
			u := newUser(t)
			status, body := u.upload(t, p1440, path, tc.name, nil)
			if status != http.StatusCreated || body["id"] == "" { t.Fatalf("small upload: %d %v", status, body) }
			id := body["id"]
			a := u.waitReady(t, id)
			stored := retirementOriginal(t, u, immichURL, id)
			m := u.marker(t, id)
			if a.IsTrashed || len(u.live(t)) != 1 { t.Fatal("expected one active asset") }
			if tc.keep {
				if !bytes.Equal(stored, before) || a.Checksum != sha1Base64(t,path) || m != nil || a.OriginalFileName != tc.name {
					t.Fatal("efficient source not retained exactly")
				}
			} else if len(stored) >= len(before) || m == nil || m["original.sha1"] != fileSHA1(t,path) {
				t.Fatal("expected smaller candidate with provenance")
			}
			name := "stored-"+tc.name
			local := filepath.Join(work,name)
			if err := os.WriteFile(local,stored,0o644); err != nil { t.Fatal(err) }
			if a.Checksum != sha1Base64(t,local) { t.Fatal("stored checksum mismatch") }
			if !tc.keep && m["latest.sha1"] != fileSHA1(t,local) { t.Fatal("stored provenance mismatch") }
			v := probe(name)
			wantCodec:="hevc"
			if routing && tc.codec=="libx264" { wantCodec="h264" }
			if v.Width != tc.w || v.Height != tc.h || v.Codec != wantCodec || !isSDR420(v) || v.Range != input.Range {
				t.Fatalf("small video dimensions/color changed: source=%+v stored=%+v",input,v)
			}
			actual := pts(name)
			if len(actual) != len(inputPTS) { t.Fatal("small video frame count changed") }
			for i,p := range actual {
				if math.Abs((p-actual[0])-(inputPTS[i]-inputPTS[0])) > 0.005 { t.Fatalf("small video PTS drift frame %d",i) }
			}
			candidateDecode(t,local,true)
			candidatePlayback(t,u,id,tc.name,stored,inputProbe)
			status,body = u.upload(t,p1440,path,tc.name,nil)
			if status != http.StatusOK || body["id"] != id || len(u.live(t)) != 1 { t.Fatal("small video duplicate mismatch") }
			if !bytes.Equal(read(path),before) { t.Fatal("generated source changed") }
			smallStorage := candidateAssetStorage(t,u,id,tc.name,stored,routing && tc.codec=="libx264")
			if routing && smallStorage.Total>smallBaseline.Total { t.Error("mixed profile increased small-video linked storage") }
			t.Logf("B2_SMALL_TOTAL_COMPARE case=%s baseline=%d candidate=%d saving_percent=%.3f",tc.name,smallBaseline.Total,smallStorage.Total,100*(1-float64(smallStorage.Total)/float64(smallBaseline.Total)))
			t.Logf("B2_SMALL case=%s input=%d stored=%d keep=%t geometry=%dx%d frames=%d range=%s playback=PASS duplicate=PASS",
				tc.name,len(before),len(stored),tc.keep,v.Width,v.Height,len(actual),v.Range)
		})
	}
	if !bytes.Equal(read(control),original) { t.Fatal("control changed") }
}
