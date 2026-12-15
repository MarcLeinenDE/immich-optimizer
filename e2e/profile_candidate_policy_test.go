//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Research-only projection of the pinned server policy. Do not retain or
// log the full administrative configuration (it can include credentials).
type candidatePolicyVideo struct {
	Transcode string `json:"transcode"`
	AcceptedVideo []string `json:"acceptedVideoCodecs"`
	AcceptedAudio []string `json:"acceptedAudioCodecs"`
	AcceptedContainers []string `json:"acceptedContainers"`
	TargetResolution string `json:"targetResolution"`
	MaxBitrate string `json:"maxBitrate"`
	TargetVideoCodec string `json:"targetVideoCodec"`
	TargetAudioCodec string `json:"targetAudioCodec"`
}

type candidatePolicyConfig struct {
	FFmpeg *candidatePolicyVideo `json:"ffmpeg"`
	Image *struct {
		Preview *struct {
			Format string `json:"format"`
			Size int `json:"size"`
			Quality int `json:"quality"`
		} `json:"preview"`
		Thumbnail *struct {
			Format string `json:"format"`
			Size int `json:"size"`
			Quality int `json:"quality"`
		} `json:"thumbnail"`
		Fullsize *struct {
			Enabled *bool `json:"enabled"`
			Format string `json:"format"`
			Quality int `json:"quality"`
		} `json:"fullsize"`
	} `json:"image"`
}

type candidatePolicyFacts struct {
	Container, Video, Pixel, Audio string
	Width, Height int
	Bitrate int64
	VideoStreams, AudioStreams, OtherStreams int
}

const (
	policyNone = "no-persistent-encode-or-remux-predicted"
	policyDerivative = "encode-or-remux-required"
	policyUnknown = "unknown"
)

// Narrow conservative subset, not a port of all of Immich's media pipeline.
// "None" means no persisted playback derivative predicted by this policy,
// not that every native client can play the original.
func candidatePlaybackPolicy(p *candidatePolicyVideo, f candidatePolicyFacts) string {
	if p == nil || f.VideoStreams != 1 || f.AudioStreams < 0 || f.AudioStreams > 1 || f.OtherStreams != 0 ||
		(f.Container != "mp4" && f.Container != "mov") || f.Width <= 0 || f.Height <= 0 ||
		(f.Video != "h264" && f.Video != "hevc") || f.Pixel == "" ||
		(f.AudioStreams == 1 && f.Audio == "") || (f.AudioStreams == 0 && f.Audio != "") {
		return policyUnknown
	}
	switch p.Transcode {
	case "disabled":
		return policyNone
	case "all":
		return policyDerivative
	case "required", "optimal", "bitrate":
	default:
		return policyUnknown
	}
	if p.AcceptedVideo == nil || p.AcceptedAudio == nil || p.AcceptedContainers == nil {
		return policyUnknown
	}
	if !contains(p.AcceptedVideo, f.Video) || !strings.HasSuffix(f.Pixel, "420p") ||
		(f.AudioStreams == 1 && !contains(p.AcceptedAudio, f.Audio)) ||
		(f.Container != "mp4" && !contains(p.AcceptedContainers, f.Container)) {
		return policyDerivative
	}
	switch p.Transcode {
	case "optimal":
		if p.TargetResolution != "original" {
			res, err := strconv.Atoi(p.TargetResolution)
			if err != nil || res <= 0 {
				return policyUnknown
			}
			if min(f.Width, f.Height) > res {
				return policyDerivative
			}
		}
	case "bitrate":
		s := strings.ToLower(p.MaxBitrate)
		factor := int64(1)
		if strings.HasSuffix(s, "k") {
			s, factor = strings.TrimSuffix(s, "k"), 1000
		} else if strings.HasSuffix(s, "m") {
			s, factor = strings.TrimSuffix(s, "m"), 1000000
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 || n > (1<<63-1)/factor {
			return policyUnknown
		}
		if n > 0 {
			if f.Bitrate <= 0 {
				return policyUnknown
			}
			if f.Bitrate > n*factor {
				return policyDerivative
			}
		}
	}
	return policyNone
}

// Permit only the both-no-derivative subset for further storage checks.
// Existing derivatives are deliberately not estimated or assumed smaller.
func candidatePolicyAllowsFurtherChecks(p *candidatePolicyVideo, in, out candidatePolicyFacts, inSize, outSize int64) bool {
	return inSize > 0 && outSize > 0 && outSize < inSize &&
		candidatePlaybackPolicy(p, in) == policyNone && candidatePlaybackPolicy(p, out) == policyNone
}

func TestCandidateStoragePolicyModel(t *testing.T) {
	base := candidatePolicyVideo{Transcode: "required", AcceptedVideo: []string{"h264"},
		AcceptedAudio: []string{"aac"}, AcceptedContainers: []string{"mov"}, TargetResolution: "720", MaxBitrate: "0"}
	avc := candidatePolicyFacts{Container: "mp4", Video: "h264", Pixel: "yuv420p", Audio: "aac",
		Width: 720, Height: 1280, Bitrate: 5000000, VideoStreams: 1, AudioStreams: 1}
	for _, tc := range []struct {
		name, policy, want string
		change func(*candidatePolicyVideo, *candidatePolicyFacts)
	}{
		{"required-avc", "required", policyNone, nil},
		{"required-hevc", "required", policyDerivative, func(_ *candidatePolicyVideo, f *candidatePolicyFacts) { f.Video = "hevc" }},
		{"accepted-hevc", "required", policyNone, func(p *candidatePolicyVideo, f *candidatePolicyFacts) { p.AcceptedVideo = []string{"h264","hevc"}; f.Video = "hevc" }},
		{"audio", "required", policyDerivative, func(_ *candidatePolicyVideo, f *candidatePolicyFacts) { f.Audio = "pcm_s16le" }},
		{"pixel", "required", policyDerivative, func(_ *candidatePolicyVideo, f *candidatePolicyFacts) { f.Pixel = "yuv420p10le" }},
		{"remux", "required", policyDerivative, func(p *candidatePolicyVideo, f *candidatePolicyFacts) { p.AcceptedContainers = []string{}; f.Container = "mov" }},
		{"optimal-resolution", "optimal", policyDerivative, func(_ *candidatePolicyVideo, f *candidatePolicyFacts) { f.Width = 1080; f.Height = 1920 }},
		{"optimal-original", "optimal", policyNone, func(p *candidatePolicyVideo, _ *candidatePolicyFacts) { p.TargetResolution = "original" }},
		{"bitrate", "bitrate", policyDerivative, func(p *candidatePolicyVideo, _ *candidatePolicyFacts) { p.MaxBitrate = "4M" }},
		{"bitrate-unknown", "bitrate", policyUnknown, func(p *candidatePolicyVideo, f *candidatePolicyFacts) { p.MaxBitrate = "4M"; f.Bitrate = 0 }},
		{"all", "all", policyDerivative, nil},
		{"disabled", "disabled", policyNone, nil},
		{"unknown-policy", "future", policyUnknown, nil},
		{"missing-config", "required", policyUnknown, func(p *candidatePolicyVideo, _ *candidatePolicyFacts) { p.AcceptedVideo = nil }},
		{"extra-track", "required", policyUnknown, func(_ *candidatePolicyVideo, f *candidatePolicyFacts) { f.OtherStreams = 1 }},
		{"missing-dimensions", "required", policyUnknown, func(_ *candidatePolicyVideo, f *candidatePolicyFacts) { f.Width = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, f := base, avc
			p.Transcode = tc.policy
			if tc.change != nil { tc.change(&p, &f) }
			if got := candidatePlaybackPolicy(&p, f); got != tc.want {
				t.Fatalf("policy: %s want %s", got, tc.want)
			}
		})
	}
	hevc := avc
	hevc.Video = "hevc"
	// F135: a smaller output is insufficient when it requires a new
	// persistent playback file. F136: same-codec AVC remains eligible.
	for _, tc := range []struct {
		name string
		p *candidatePolicyVideo
		in, out candidatePolicyFacts
		inSize, outSize int64
		want bool
	}{
		{"f135-cross-codec", &base, avc, hevc, 4728710, 2132417, false},
		{"f136-same-codec", &base, avc, avc, 4728710, 2472703, true},
		{"no-gain", &base, avc, avc, 1000, 1000, false},
		{"no-config", nil, avc, avc, 1000, 500, false},
		{"existing-derivative", &base, hevc, hevc, 1000, 500, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := candidatePolicyAllowsFurtherChecks(tc.p, tc.in, tc.out, tc.inSize, tc.outSize); got != tc.want {
				t.Fatalf("eligibility: %t want %t", got, tc.want)
			}
		})
	}
	t.Log("POLICY_MODEL 16 classification and 5 eligibility cases; not a storage guarantee")
}

// Native API permission and derivative checks in the disposable server.
// Never change its policy or pass an administrative key to the optimizer.
func TestCandidateStoragePolicyAPI(t *testing.T) {
	u := newUser(t)
	for _, endpoint := range []string{"/admin/config", "/system-config"} {
		status := call(t, u.key, http.MethodGet, endpoint, nil, nil)
		if status != http.StatusUnauthorized && status != http.StatusForbidden {
			t.Fatalf("non-admin config read unexpectedly returned %d for %s", status, endpoint)
		}
		t.Logf("POLICY_ACCESS endpoint=%s ordinary_status=%d", endpoint, status)
	}
	var p candidatePolicyConfig
	must(t, admin(t), http.MethodGet, "/admin/config", nil, &p)
	if p.FFmpeg == nil || p.FFmpeg.Transcode == "" || p.FFmpeg.AcceptedVideo == nil ||
		p.FFmpeg.AcceptedAudio == nil || p.FFmpeg.AcceptedContainers == nil || p.Image == nil ||
		p.Image.Preview == nil || p.Image.Thumbnail == nil || p.Image.Fullsize == nil ||
		p.Image.Fullsize.Enabled == nil || p.Image.Preview.Size <= 0 || p.Image.Thumbnail.Size <= 0 ||
		p.Image.Preview.Format == "" || p.Image.Thumbnail.Format == "" {
		t.Fatal("administrative media policy incomplete")
	}
	for _, endpoint := range []string{"/public/config", "/config", "/server/config"} {
		var restricted candidatePolicyConfig
		auth := u.key
		if endpoint != "/config" { auth = [2]string{} }
		must(t, auth, http.MethodGet, endpoint, nil, &restricted)
		if restricted.FFmpeg != nil && (restricted.FFmpeg.Transcode != "" || restricted.FFmpeg.AcceptedVideo != nil ||
			restricted.FFmpeg.AcceptedAudio != nil || restricted.FFmpeg.AcceptedContainers != nil) {
			t.Fatalf("unexpected full video policy in restricted endpoint %s", endpoint)
		}
		t.Logf("POLICY_ACCESS endpoint=%s full_video_policy=false", endpoint)
	}
	t.Logf("POLICY_READ transcode=%s accepted_video=%v accepted_audio=%v accepted_containers=%v resolution=%s bitrate=%s preview=%s/%d thumbnail=%s/%d fullsize=%t",
		p.FFmpeg.Transcode, p.FFmpeg.AcceptedVideo, p.FFmpeg.AcceptedAudio, p.FFmpeg.AcceptedContainers,
		p.FFmpeg.TargetResolution, p.FFmpeg.MaxBitrate, p.Image.Preview.Format, p.Image.Preview.Size,
		p.Image.Thumbnail.Format, p.Image.Thumbnail.Size, *p.Image.Fullsize.Enabled)

	work := sharedDir(t)
	run := func(tool string, args ...string) []byte {
		t.Helper()
		cmd := []string{"run", "--rm", "--network", "none", "--memory=2g", "--cpus=2",
			"-v", work+":/work", "--entrypoint", tool, image}
		out, err := exec.Command("docker", append(cmd, args...)...).CombinedOutput()
		if err != nil { t.Fatalf("%s: %v: %s", tool, err, out) }
		return out
	}
	for _, tc := range []struct { codec, encoder, want string }{
		{"h264", "libx264", policyNone}, {"hevc", "libx265", policyDerivative},
	} {
		t.Run(tc.codec, func(t *testing.T) {
			name := tc.codec+".mp4"
			args := []string{"-v","error","-nostdin","-f","lavfi","-i","testsrc2=size=640x360:rate=30",
				"-f","lavfi","-i","sine=frequency=440:sample_rate=48000","-t","2",
				"-c:v",tc.encoder,"-preset","fast","-crf","23","-threads","2","-pix_fmt","yuv420p"}
			if tc.codec == "hevc" {
				args = append(args, "-x265-params","pools=2:frame-threads=2:log-level=error")
			}
			args = append(args,"-c:a","aac","-b:a","128k","-movflags","+faststart","-f","mp4","/work/"+name)
			run("ffmpeg", args...)
			var probe struct {
				Streams []struct {
					Type string `json:"codec_type"`
					Codec string `json:"codec_name"`
					Pixel string `json:"pix_fmt"`
					Width int `json:"width"`
					Height int `json:"height"`
					Bitrate string `json:"bit_rate"`
				} `json:"streams"`
			}
			if err := json.Unmarshal(run("ffprobe","-v","error","-show_streams","-of","json","/work/"+name), &probe); err != nil {
				t.Fatal(err)
			}
			f := candidatePolicyFacts{Container:"mp4"} // explicitly muxed above
			for _, stream := range probe.Streams {
				switch stream.Type {
				case "video":
					f.VideoStreams++
					f.Video, f.Pixel, f.Width, f.Height = stream.Codec, stream.Pixel, stream.Width, stream.Height
					f.Bitrate, _ = strconv.ParseInt(stream.Bitrate,10,64)
				case "audio":
					f.AudioStreams++
					f.Audio = stream.Codec
				default:
					f.OtherStreams++
				}
			}
			if f.Video != tc.codec || candidatePlaybackPolicy(p.FFmpeg, f) != tc.want {
				t.Fatalf("fixture or current isolated policy differs from expected %s", tc.want)
			}
			path := filepath.Join(work,name)
			source, err := os.ReadFile(path)
			if err != nil { t.Fatal(err) }
			owner := newUser(t)
			status, body := owner.upload(t, immichURL, path, name, nil)
			if status != http.StatusCreated || body["id"] == "" { t.Fatalf("upload: %d", status) }
			a := owner.waitReady(t, body["id"])
			if a.IsTrashed || a.Checksum != sha1Base64(t,path) || !bytes.Equal(retirementOriginal(t, owner, immichURL, a.ID),source) {
				t.Fatal("native source mismatch")
			}
			size := candidateAssetStorage(t, owner, a.ID, "policy-"+tc.codec, source, tc.want==policyNone)
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after,source) { t.Fatal("reference changed") }
			t.Logf("POLICY_NATIVE codec=%s predicted=%s original=%d encoded=%d linked_total=%d",tc.codec,tc.want,size.Original,size.Encoded,size.Total)
		})
	}
}
