//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Characterize the new fullsize risk, not the general no-growth guarantee.
// Change exactly one setting in the disposable io-e2e server, restore it,
// and never change a real deployment or bypass the supported API.
func TestCandidatePhotoFullsizeStorage(t *testing.T) {
	candidatePhotoFullsizeStorage(t, false)
}

// A bounded challenge: already compressed JPEGs can leave less headroom
// for the newly introduced fullsize derivative. Characterize, not accept.
func TestCandidatePhotoFullsizeTightBudget(t *testing.T) {
	candidatePhotoFullsizeStorage(t, true)
}

func candidatePhotoFullsizeStorage(t *testing.T, tight bool) {
	t.Helper()
	parsed, err := url.Parse(immichURL)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" ||
		network != "io-e2e_default" || internalURL != "http://immich-server:2283" {
		t.Fatal("requires disposable io-e2e Compose server")
	}
	out, err := exec.Command("docker", "ps", "--filter", "label=com.docker.compose.project=io-e2e",
		"--filter", "label=com.docker.compose.service=immich-server", "--format", "{{.ID}}").Output()
	if err != nil || len(strings.Fields(string(out))) != 1 {
		t.Fatal("isolated server container not verified")
	}
	port, err := exec.Command("docker", "port", strings.TrimSpace(string(out)), "2283/tcp").Output()
	if err != nil || !strings.Contains("\n"+strings.TrimSpace(string(port))+"\n", "\n"+parsed.Host+"\n") {
		t.Fatal("isolated server port does not match test endpoint")
	}
	var original map[string]any
	must(t, admin(t), http.MethodGet, "/admin/config", nil, &original)
	raw, err := json.Marshal(original)
	if err != nil { t.Fatal(err) }
	var changed map[string]any
	if err := json.Unmarshal(raw, &changed); err != nil { t.Fatal(err) }
	imageConfig, ok := changed["image"].(map[string]any)
	if !ok { t.Fatal("missing image config") }
	fullsize, ok := imageConfig["fullsize"].(map[string]any)
	if !ok || fullsize["enabled"] != false || fullsize["format"] != "jpeg" || fullsize["quality"] != float64(80) {
		t.Fatal("expected pinned default fullsize policy, disabled JPEG quality 80")
	}
	fullsize["enabled"] = true
	// Verify the ordinary user can see the flag without admin access.
	control := newUser(t)
	readFlag := func(want bool) {
		t.Helper()
		for _, auth := range [][2]string{admin(t), control.key} {
			endpoint := "/config"
			if auth == admin(t) { endpoint = "/admin/config" }
			var p candidatePolicyConfig
			must(t, auth, http.MethodGet, endpoint, nil, &p)
			if p.Image == nil || p.Image.Fullsize == nil || p.Image.Fullsize.Enabled == nil ||
				*p.Image.Fullsize.Enabled != want {
				t.Fatalf("fullsize flag %s did not match %t", endpoint, want)
			}
			t.Logf("FULLSIZE_POLICY endpoint=%s enabled=%t", endpoint, want)
		}
	}
	readFlag(false)
	t.Cleanup(func(){
		if status := call(t, admin(t), http.MethodPut, "/admin/config", original, nil); status != http.StatusOK {
			t.Errorf("restore isolated configuration: HTTP %d", status)
			return
		}
		readFlag(false)
	})
	if status := call(t, admin(t), http.MethodPut, "/admin/config", changed, nil); status != http.StatusOK {
		t.Fatalf("enable isolated fullsize setting: HTTP %d", status)
	}
	readFlag(true)

	work := sharedDir(t)
	run := func(tool string, args ...string) {
		t.Helper()
		cmd := []string{"run","--rm","--network","none","--cpus=4","--memory=8g",
			"-v",work+":/work","--entrypoint",tool,image}
		if out, err := exec.Command("docker",append(cmd,args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s",tool,err,out)
		}
	}
	proxy := candidateCombinedProxy(t, "/research/docs/research/profile-software-media-policy.yaml")
	type controlCase struct{ name, size, quality string }
	cases := []controlCase{
		{"above-cap", "6000x4000", "2"}, {"below-cap","4032x3024","2"},
	}
	if tight {
		// Fixed quality controls, no parameter search or repeated retries.
		cases = []controlCase{
			{"tight-q12","4032x3024","12"}, {"tight-q24","4032x3024","24"},
		}
	}
	optimized := 0
	for _, tc := range cases {
		t.Run(tc.name,func(t *testing.T){
			name := tc.name+".jpg"
			run("ffmpeg","-hide_banner","-nostdin","-v","error","-filter_threads","2",
				"-f","lavfi","-i","testsrc=size="+tc.size+":rate=1,drawgrid=w=16:h=16:t=1:c=white@0.18",
				"-frames:v","1","-c:v","mjpeg","-q:v",tc.quality,"-pix_fmt","yuvj444p","-threads","1","/work/"+name)
			run("exiftool","-overwrite_original","-Comment=","/work/"+name)
			path := filepath.Join(work,name)
			source,err := os.ReadFile(path)
			if err != nil { t.Fatal(err) }
			direct,u := newUser(t),newUser(t)
			upload := func(owner *user, endpoint string) asset {
				t.Helper()
				status,body := owner.upload(t,endpoint,path,name,nil)
				if status!=http.StatusCreated || body["id"]=="" { t.Fatalf("upload: %d",status) }
				return owner.waitReady(t,body["id"])
			}
			a,b := upload(direct,immichURL),upload(u,proxy)
			stored := retirementOriginal(t,u,immichURL,b.ID)
			m := u.marker(t,b.ID)
			if !bytes.Equal(retirementOriginal(t,direct,immichURL,a.ID),source) ||
				a.Checksum!=sha1Base64(t,path) || b.IsTrashed || len(u.live(t))!=1 ||
				len(stored)>len(source) {
				t.Fatal("original identity or primary size invariant")
			}
			kept := bytes.Equal(stored,source)
			ext := ".jxl"
			if kept {
				if !tight || m!=nil || b.OriginalMimeType!="image/jpeg" {
					t.Fatal("unexpected fallback or provenance")
				}
				ext = ".jpg"
			} else {
				if b.OriginalMimeType!="image/jxl" || len(stored)>=len(source) ||
					m==nil || m["original.sha1"]!=fileSHA1(t,path) {
					t.Fatal("expected genuine smaller JXL with original provenance")
				}
				optimized++
			}
			local := filepath.Join(work,"stored-"+tc.name+ext)
			if err := os.WriteFile(local,stored,0o644); err!=nil { t.Fatal(err) }
			if b.Checksum!=sha1Base64(t,local) || (!kept && m["latest.sha1"]!=fileSHA1(t,local)) {
				t.Fatal("stored candidate checksum mismatch")
			}
			if kept {
				candidateDecode(t,local,false)
			} else {
				run("djxl","/work/"+filepath.Base(local),"/work/decoded-"+tc.name+".png","--num_threads=4")
				candidateDecode(t,filepath.Join(work,"decoded-"+tc.name+".png"),false)
			}
			// Require the fullsize derivative of every genuine JXL, and its
			// absence on unchanged JPEGs.
			baseline := candidatePhotoStorage(t,direct,a.ID,"fullsize-direct-"+tc.name,source,false)
			actual := candidatePhotoStorage(t,u,b.ID,"fullsize-proxy-"+tc.name,stored,!kept)
			if baseline.Fullsize!=0 || (actual.Fullsize>0)==kept { t.Fatal("unexpected fullsize state") }
			after,err := os.ReadFile(path)
			if err!=nil || !bytes.Equal(source,after) { t.Fatal("reference changed") }
			t.Logf("FULLSIZE_FINDING case=%s input=%d stored=%d baseline=%d actual=%d fullsize=%d delta=%d growth=%t kept=%t",
				tc.name,len(source),len(stored),baseline.Total,actual.Total,actual.Fullsize,actual.Total-baseline.Total,actual.Total>baseline.Total,kept)
		})
	}
	// Both fallbacks would be a valid bounded finding, not evidence that
	// all smaller JXL outputs are safe. Do not iterate quality settings.
	t.Logf("FULLSIZE_BUDGET tight=%t compared=%d optimized=%d",tight,len(cases),optimized)
}
