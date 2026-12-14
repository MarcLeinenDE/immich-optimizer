//go:build e2e

package e2e

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"encoding/json"
	"strings"
	"testing"
)

// The web panorama viewer can load the original at higher zoom. Until
// format/geometry/viewer compatibility is proven, retain spherical JPEGs.
func TestCandidatePanoramaStills(t *testing.T) {
	candidatePanoramaStills(t, candidatePilotProxy(t, candidatePilotTasks))
}

func TestCandidateSoftwareProtectedPanorama(t *testing.T) {
	candidatePanoramaStills(t, candidateCombinedProxy(t, candidateSoftwareProtectedProfile))
}

func candidatePanoramaStills(t *testing.T, proxy string) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("verified panorama fixture directory required")
	}
	gpano := func(path string) map[string]any {
		t.Helper()
		out, err := exec.Command("docker", "run", "--rm", "--network", "none",
			"-v", filepath.Dir(path)+":/media:ro", "--entrypoint", "exiftool", image,
			"-j", "-n", "-XMP-GPano:all", "/media/"+filepath.Base(path)).Output()
		if err != nil {
			t.Fatalf("GPano read: %v", err)
		}
		var tags []map[string]any
		if err := json.Unmarshal(out, &tags); err != nil || len(tags) != 1 {
			t.Fatalf("GPano JSON: %v", err)
		}
		delete(tags[0], "SourceFile")
		return tags[0]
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
	for _, name := range []string{"reference.jpg", "photo.jpg"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name)
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			tags := gpano(path)
			if tags["ProjectionType"] != "equirectangular" {
				t.Fatalf("fixture is not a GPano equirectangular JPEG: %v", tags)
			}
			direct, candidate := newUser(t), newUser(t)
			upload := func(u *user, base string) asset {
				t.Helper()
				status, body := u.upload(t, base, path, name, nil)
				if status != http.StatusCreated || body["id"] == "" {
					t.Fatalf("upload: %d %s", status, body["_body"])
				}
				return u.waitReady(t, body["id"])
			}
			a, b := upload(direct, immichURL), upload(candidate, proxy)
			if !bytes.Equal(retirementOriginal(t, direct, immichURL, a.ID), source) {
				t.Fatal("native baseline changed source")
			}
			p1, p2 := projection(direct, a.ID), projection(candidate, b.ID)
			stored := retirementOriginal(t, candidate, immichURL, b.ID)
			local := filepath.Join(sharedDir(t), "stored"+filepath.Ext(b.OriginalFileName))
			if err := os.WriteFile(local, stored, 0o644); err != nil {
				t.Fatal(err)
			}
			unchanged := bytes.Equal(source, stored)
			tagsEqual := reflect.DeepEqual(tags, gpano(local))
			t.Logf("PANO_STILL case=%s input=%d stored=%d unchanged=%t MIME=%s projection_direct=%q projection_candidate=%q gpano_equal=%t", name, len(source), len(stored), unchanged, b.OriginalMimeType, p1, p2, tagsEqual)
			if !strings.EqualFold(p1, "equirectangular") || p1 != p2 || !tagsEqual {
				t.Error("panorama projection or GPano metadata not preserved")
			}
			if !unchanged || a.OriginalMimeType != b.OriginalMimeType || a.Checksum != b.Checksum ||
				b.Checksum != sha1Base64(t, path) || a.OriginalFileName != b.OriginalFileName || len(candidate.live(t)) != 1 ||
				candidate.marker(t, b.ID) != nil || b.IsTrashed {
				t.Error("spherical JPEG must remain byte-identical until native original viewer compatibility is proven")
			}
			for _, entry := range []struct {
				u *user
				id string
			}{{direct, a.ID}, {candidate, b.ID}} {
				status, h, preview := candidateMediaGet(t, entry.u, entry.id+"/thumbnail?size=preview", "")
				if status != http.StatusOK || len(preview) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
					t.Fatal("panorama preview unavailable")
				}
				p := filepath.Join(sharedDir(t), "preview.media")
				if err := os.WriteFile(p, preview, 0o644); err != nil {
					t.Fatal(err)
				}
				candidateDecode(t, p, false)
			}
			status, body := candidate.upload(t, proxy, path, name, nil)
			if status != http.StatusOK || body["status"] != "duplicate" || body["id"] != b.ID {
				t.Errorf("repeat upload not deduplicated: %d %s", status, body["_body"])
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, source) {
				t.Fatal("reference changed")
			}
		})
	}
}
