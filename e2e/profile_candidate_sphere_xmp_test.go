//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCandidateSphericalVideo(t *testing.T) {
	candidateSphericalVideo(t, candidatePilotProxy(t, candidatePilotTasks))
}

func TestCandidateSoftwareProtectedSphere(t *testing.T) {
	// Test the precise new guard independently of SDR eligibility.
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("verified fixture directory required")
	}
	out, err := exec.Command("docker", "run", "--rm", "--network", "none",
		"-v", root+":/research:ro", "-v", dir+":/fixtures:ro",
		"--entrypoint", "sh", image,
		"/research/scripts/profile-video-projection-safe.sh", "/fixtures/sphere.mp4").CombinedOutput()
	if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 10 ||
		!bytes.Contains(out, []byte("VIDEO_PROJECTION_KEEP detected")) {
		t.Fatalf("known sphere must trigger explicit projection guard: %v %s", err, out)
	}
	t.Log("SPHERE_GUARD detected=PASS")
	candidateSphericalVideo(t, candidateCombinedProxy(t, candidateSoftwareProtectedProfile))
}

func candidateSphericalVideo(t *testing.T, proxy string) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("verified fixture directory required")
	}
	path := filepath.Join(dir, "sphere.mp4")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The pinned spherical Google VR calibration clip is untagged despite its
	// README. The verified derived fixture adds a V1 UUID without changing mdat.
	// This is a genuine spherical projection, not a renamed flat clip.
	if !bytes.Contains(source, []byte("GSpherical:Spherical")) ||
		!bytes.Contains(source, []byte("equirectangular")) {
		t.Fatal("expected spherical V1 metadata missing")
	}
	direct, candidate := newUser(t), newUser(t)
	upload := func(u *user, base string) asset {
		t.Helper()
		status, b := u.upload(t, base, path, "sphere.mp4", nil)
		if status != http.StatusCreated || b["id"] == "" {
			t.Fatalf("upload: %d %s", status, b["_body"])
		}
		return u.waitReady(t, b["id"])
	}
	a, b := upload(direct, immichURL), upload(candidate, proxy)
	stored := retirementOriginal(t, candidate, immichURL, b.ID)
	if !bytes.Equal(retirementOriginal(t, direct, immichURL, a.ID), source) {
		t.Fatal("native source mismatch")
	}
	projection := func(u *user, id string) string {
		t.Helper()
		var result struct {
			ExifInfo struct {
				ProjectionType string `json:"projectionType"`
			} `json:"exifInfo"`
		}
		must(t, u.key, http.MethodGet, "/assets/"+id, nil, &result)
		return result.ExifInfo.ProjectionType
	}
	p1, p2 := projection(direct, a.ID), projection(candidate, b.ID)
	t.Logf("SPHERE_VIDEO input=%d stored=%d equal=%t projection_direct=%q projection_candidate=%q", len(source), len(stored), bytes.Equal(source, stored), p1, p2)
	if !bytes.Equal(source, stored) || a.Checksum != b.Checksum ||
		b.Checksum != sha1Base64(t, path) || a.OriginalFileName != b.OriginalFileName ||
		a.OriginalMimeType != b.OriginalMimeType || p1 != p2 ||
		candidate.marker(t, b.ID) != nil || b.IsTrashed {
		t.Error("spherical video original, identity or projection changed")
	}
	// Native projection/playback support is separately reported; do not
	// infer interactive spherical rendering from a successful decode.
	work := sharedDir(t)
	src := filepath.Join(work, "source.mp4")
	if err := os.WriteFile(src, source, 0o644); err != nil {
		t.Fatal(err)
	}
	probe := candidatePlaybackProbe(t, src)
	t.Run("direct-playback", func(t *testing.T) {
		candidatePlayback(t, direct, a.ID, "direct-sphere", source, probe)
	})
	t.Run("candidate-playback", func(t *testing.T) {
		candidatePlayback(t, candidate, b.ID, "candidate-sphere", stored, probe)
	})
	status, body := candidate.upload(t, proxy, path, "sphere.mp4", nil)
	if status != http.StatusOK || body["status"] != "duplicate" || body["id"] != b.ID {
		t.Errorf("repeat upload not deduplicated: %d %s", status, body["_body"])
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, source) {
		t.Fatal("reference changed")
	}
}

// A regular photo plus sidecarData. The native server must actually extract
// the nonempty description and rating from the sidecar, rather than merely
// accept the multipart request. This is not a raw sidecar byte-download test.
func TestCandidateXMPSidecar(t *testing.T) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("verified fixture directory required")
	}
	path := filepath.Join(dir, "book.jpg")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const description = "Optimizer XMP sidecar preservation control"
	const xmp = `<?xml version="1.0" encoding="UTF-8"?>
<x:xmpmeta xmlns:x="adobe:ns:meta/">
 <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
  <rdf:Description rdf:about="" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:xmp="http://ns.adobe.com/xap/1.0/" xmp:Rating="4">
   <dc:description><rdf:Alt><rdf:li xml:lang="x-default">Optimizer XMP sidecar preservation control</rdf:li></rdf:Alt></dc:description>
  </rdf:Description>
 </rdf:RDF>
</x:xmpmeta>`
	proxy := candidatePilotProxy(t, candidatePilotTasks)
	for _, tc := range []struct {
		name, base string
		optimized bool
	}{{"direct", immichURL, false}, {"candidate", proxy, true}} {
		t.Run(tc.name, func(t *testing.T) {
			u := newUser(t)
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			for k, v := range map[string]string{
				"deviceAssetId": "sidecar-"+randomName(),
				"deviceId": "e2e",
				"fileCreatedAt": "2019-03-04T05:06:07.000Z",
				"fileModifiedAt": "2019-03-04T05:06:07.000Z",
			} {
				if err := mw.WriteField(k, v); err != nil { t.Fatal(err) }
			}
			for _, part := range []struct{
				field, name string
				data []byte
			}{{"assetData", "book.jpg", source}, {"sidecarData", "book.xmp", []byte(xmp)}} {
				p, err := mw.CreateFormFile(part.field, part.name)
				if err != nil { t.Fatal(err) }
				if _, err := p.Write(part.data); err != nil { t.Fatal(err) }
			}
			if err := mw.Close(); err != nil { t.Fatal(err) }
			req, err := http.NewRequest(http.MethodPost, tc.base+"/api/assets", &buf)
			if err != nil { t.Fatal(err) }
			req.Header.Set("Content-Type", mw.FormDataContentType())
			req.Header.Set(u.key[0], u.key[1])
			resp, err := httpc.Do(req)
			if err != nil { t.Fatal(err) }
			defer resp.Body.Close()
			var b map[string]string
			if err := json.NewDecoder(resp.Body).Decode(&b); err != nil { t.Fatal(err) }
			if resp.StatusCode != http.StatusCreated || b["id"] == "" {
				t.Fatal(fmt.Sprintf("upload with sidecar: %d %v", resp.StatusCode, b))
			}
			a := u.waitReady(t, b["id"])
			if a.ExifInfo.Description != description || a.ExifInfo.Rating == nil || *a.ExifInfo.Rating != 4 {
				t.Fatalf("sidecar metadata not extracted: %+v", a.ExifInfo)
			}
			stored := retirementOriginal(t, u, immichURL, a.ID)
			m := u.marker(t, a.ID)
			if tc.optimized {
				if len(stored) >= len(source) || a.OriginalMimeType != "image/jxl" ||
					m == nil || m["original.sha1"] != fileSHA1(t, path) {
					t.Fatal("ordinary JPEG with XMP was not optimized")
				}
			} else if !bytes.Equal(stored, source) || m != nil {
				t.Fatal("native baseline changed source")
			}
			if len(u.live(t)) != 1 || a.IsTrashed {
				t.Fatal("sidecar must not be a separate visible asset")
			}
			t.Logf("XMP_SIDECAR mode=%s description=%q rating=4 input=%d stored=%d", tc.name, a.ExifInfo.Description, len(source), len(stored))
		})
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, source) {
		t.Fatal("reference changed")
	}
}
