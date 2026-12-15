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
)

// User-supplied policy artifact, not a credential or a new runtime option.
// Only the disposable test admin session prepares the minimal snapshot.
func TestCandidateUserProfilePlaybackGuard(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil { t.Fatal(err) }
	var p candidatePolicyConfig
	must(t, admin(t), http.MethodGet, "/admin/config", nil, &p)
	if p.FFmpeg == nil || p.FFmpeg.Transcode != "required" ||
		!contains(p.FFmpeg.AcceptedVideo, "h264") || contains(p.FFmpeg.AcceptedVideo, "hevc") {
		t.Fatal("expected pinned isolated Required/AVC policy")
	}
	work := sharedDir(t)
	snapshot := map[string]any{
		"schema": 1, "serverVersion":"3.4.2", "transcode": p.FFmpeg.Transcode,
		"acceptedVideoCodecs": p.FFmpeg.AcceptedVideo,
		"acceptedAudioCodecs": p.FFmpeg.AcceptedAudio,
		"acceptedContainers": p.FFmpeg.AcceptedContainers,
	}
	write := func(name string, value any) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil { t.Fatal(err) }
		if err := os.WriteFile(filepath.Join(work,name),raw,0o644); err != nil { t.Fatal(err) }
	}
	write("policy.json",snapshot)
	write("invalid.json",map[string]any{"schema":1,"transcode":"required"})
	run := func(tool string, args ...string) string {
		t.Helper()
		cmd := []string{"run","--rm","--network","none","--memory=2g","--cpus=2",
			"-v",work+":/work","--entrypoint",tool,image}
		out, err := exec.Command("docker",append(cmd,args...)...).CombinedOutput()
		if err != nil { t.Fatalf("%s: %v: %s",tool,err,out) }
		return string(out)
	}
	for _, codec := range []string{"h264","hevc"} {
		encoder := "libx264"
		if codec == "hevc" { encoder = "libx265" }
		args := []string{"-v","error","-nostdin","-f","lavfi","-i","testsrc2=size=720x480:rate=30",
			"-f","lavfi","-i","sine=frequency=440:sample_rate=48000","-t","3","-c:v",encoder,
			"-preset","fast","-crf","10","-threads","2","-pix_fmt","yuv420p",
			"-colorspace","bt709","-color_primaries","bt709","-color_trc","bt709","-color_range","tv"}
		if codec == "h264" {
			args = append(args,"-x264-params","colorprim=bt709:transfer=bt709:colormatrix=bt709")
		} else {
			args = append(args,"-x265-params","pools=2:frame-threads=2:log-level=error:colorprim=bt709:transfer=bt709:colormatrix=bt709")
		}
		args = append(args,"-movflags","+write_colr","-c:a","aac","-b:a","128k","/work/"+codec+".mp4")
		run("ffmpeg",args...)
		info := run("ffprobe","-v","error","-show_streams","-of","json","/work/"+codec+".mp4")
		for _, field := range []string{"color_space","color_primaries","color_transfer"} {
			if !strings.Contains(info,"\""+field+"\": \"bt709\"") { t.Fatal("missing SDR fixture color facts") }
		}
	}
	// Exact shell guard, independently of other profile predicates.
	for _, tc := range []struct{ file, policy string; want int }{
		{"h264.mp4","policy.json",0},
		{"hevc.mp4","policy.json",10},
		{"h264.mp4","missing.json",2},
		{"h264.mp4","invalid.json",10},
	} {
		out, err := exec.Command("docker","run","--rm","--network","none",
			"-v",root+":/research:ro","-v",work+":/work:ro","--entrypoint","sh",image,
			"/research/scripts/profile-video-playback-safe.sh","/work/"+tc.policy,"/work/"+tc.file).CombinedOutput()
		got := 0
		if err != nil {
			if e, ok := err.(*exec.ExitError); ok { got=e.ExitCode() } else { t.Fatal(err) }
		}
		if got!=tc.want { t.Fatalf("guard %s/%s exit=%d want=%d: %s",tc.file,tc.policy,got,tc.want,out) }
		t.Logf("PROFILE_POLICY_GATE media=%s snapshot=%s exit=%d",tc.file,tc.policy,got)
	}
	tasksFile := "/research/docs/research/profile-software-media-policy.yaml"
	if os.Getenv("IO_PILOT_STOCK_V043")=="1" {
		tasksFile = candidateStorageSafeProfile()
	}
	for _, tc := range []struct{ name, file, policy string; optimized, direct bool }{
		{"accepted-avc","h264.mp4","policy.json",true,true},
		{"rejected-hevc","hevc.mp4","policy.json",false,false},
		{"missing-snapshot","h264.mp4","missing.json",false,true},
	} {
		t.Run(tc.name,func(t *testing.T){
			_, proxy := startOptimizer(t,map[string]string{
				"IO_MODE":"proxy","IO_TASKS_FILE":tasksFile,
				"IO_PROXY_CONVERT_DOWNLOADS":"false","IO_PROFILE_PLAYBACK_POLICY_FILE":"/policy/"+tc.policy,
			},true,sharedDir(t)+":/undone",root+":/research:ro",work+":/policy:ro","--cpus=4","--memory=8g")
			path := filepath.Join(work,tc.file)
			source, err := os.ReadFile(path)
			if err != nil { t.Fatal(err) }
			direct,u := newUser(t),newUser(t)
			upload := func(owner *user, endpoint string) asset {
				t.Helper()
				status,body := owner.upload(t,endpoint,path,tc.file,nil)
				if status!=http.StatusCreated || body["id"]=="" { t.Fatalf("upload: %d",status) }
				return owner.waitReady(t,body["id"])
			}
			a,b := upload(direct,immichURL),upload(u,proxy)
			if !bytes.Equal(retirementOriginal(t,direct,immichURL,a.ID),source) { t.Fatal("baseline changed") }
			stored := retirementOriginal(t,u,immichURL,b.ID)
			m := u.marker(t,b.ID)
			if tc.optimized {
				if len(stored)>=len(source) || m==nil || m["original.sha1"]!=fileSHA1(t,path) { t.Fatal("expected smaller candidate with provenance") }
			} else if !bytes.Equal(stored,source) || m!=nil { t.Fatal("policy fallback must preserve original") }
			local := filepath.Join(work,"stored-"+tc.name+".mp4")
			if err := os.WriteFile(local,stored,0o644); err != nil { t.Fatal(err) }
			if b.Checksum!=sha1Base64(t,local) || b.IsTrashed || len(u.live(t))!=1 { t.Fatal("stored asset mismatch") }
			candidateDecode(t,local,true)
			if tc.optimized {
				out,err := exec.Command("docker","run","--rm","--network","none",
					"-v",root+":/research:ro","-v",work+":/work:ro","--entrypoint","sh",image,
					"/research/scripts/profile-video-playback-safe.sh","/work/policy.json","/work/"+filepath.Base(local)).CombinedOutput()
				if err!=nil { t.Fatalf("output guard: %v %s",err,out) }
			}
			baseline := candidateAssetStorage(t,direct,a.ID,"profile-direct-"+tc.name,source,tc.direct)
			actual := candidateAssetStorage(t,u,b.ID,"profile-proxy-"+tc.name,stored,tc.direct)
			if actual.Total>baseline.Total { t.Errorf("active linked storage grew: %d -> %d",baseline.Total,actual.Total) }
			after,err := os.ReadFile(path)
			if err!=nil || !bytes.Equal(after,source) { t.Fatal("reference changed") }
			t.Logf("PROFILE_POLICY_STORAGE case=%s input=%d stored=%d baseline=%d actual=%d optimized=%t encoded=%d",
				tc.name,len(source),len(stored),baseline.Total,actual.Total,tc.optimized,actual.Encoded)
		})
	}
}
