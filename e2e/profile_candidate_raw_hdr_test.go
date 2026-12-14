//go:build e2e

package e2e

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/motionphoto"
)

// RAW and HDR stills must remain byte-identical under the candidate profile.
// The native baseline tests actual preview availability on this Immich
// version, not RAW editing or HDR display fidelity on a specific device.
func TestCandidateRawHDRStills(t *testing.T) {
	candidateRawHDRStills(t, candidatePilotProxy(t, candidatePilotTasks))
}

func TestCandidateSoftwareProtectedRawHDR(t *testing.T) {
	candidateRawHDRStills(t, candidateCombinedProxy(t, candidateSoftwareProtectedProfile))
}

func candidateRawHDRStills(t *testing.T, proxy string) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("verified RAW/HDR fixture directory required")
	}
	gainmap := filepath.Join(dir, "gainmap.jpg")
	if !motionphoto.HasGainMap(gainmap) {
		t.Fatal("synthetic gain-map control not detected")
	}
	for _, name := range []string{"canon.CR2", "nikon.nef", "fuji.RAF", "ricoh.DNG", "hdr.avif", "hdr.jxl", "gainmap.jpg"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name)
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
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
			if !bytes.Equal(retirementOriginal(t, direct, immichURL, a.ID), source) ||
				!bytes.Equal(retirementOriginal(t, candidate, immichURL, b.ID), source) {
				t.Fatal("direct or candidate original differs from source")
			}
			if b.Checksum != sha1Base64(t, path) || a.Checksum != b.Checksum ||
				a.OriginalFileName != b.OriginalFileName || a.OriginalMimeType != b.OriginalMimeType ||
				a.FileCreatedAt != b.FileCreatedAt || a.LocalDateTime != b.LocalDateTime ||
				a.ExifInfo.Size != b.ExifInfo.Size || b.IsTrashed || len(candidate.live(t)) != 1 ||
				candidate.marker(t, b.ID) != nil {
				t.Fatal("passthrough asset identity, metadata or state differs")
			}
			for _, entry := range []struct {
				label string
				u *user
				id string
			}{{"direct", direct, a.ID}, {"candidate", candidate, b.ID}} {
				status, h, preview := candidateMediaGet(t, entry.u, entry.id+"/thumbnail?size=preview", "")
				if status != http.StatusOK || len(preview) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
					t.Fatalf("%s preview: HTTP %d type=%s bytes=%d", entry.label, status, h.Get("Content-Type"), len(preview))
				}
				local := filepath.Join(sharedDir(t), "preview.media")
				if err := os.WriteFile(local, preview, 0o644); err != nil {
					t.Fatal(err)
				}
				candidateDecode(t, local, false)
				t.Logf("RAW_HDR_PREVIEW case=%s mode=%s bytes=%d", name, entry.label, len(preview))
			}
			status, body := candidate.upload(t, proxy, path, name, nil)
			if status != http.StatusOK || body["status"] != "duplicate" || body["id"] != b.ID {
				t.Errorf("repeat upload not deduplicated: %d %s", status, body["_body"])
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, source) {
				t.Fatal("reference changed")
			}
			t.Logf("RAW_HDR_STILL case=%s bytes=%d unchanged=true", name, len(source))
		})
	}
}
