//go:build e2e

package e2e

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Compare the candidate against the same native Immich version and fixture.
// Do not assume that a recognized extension implies native rendering support.
// For special media the candidate must not destroy information for byte savings.
func TestCandidateSpecialMedia(t *testing.T) {
	proxy := candidatePilotProxy(t, candidatePilotTasks)
	for _, tc := range []struct {
		name string
		motion bool
	}{
		{"photo.png", false},
		{"photo.heic", false},
		{"still.webp", false},
		{"anim.gif", false},
		{"anim.webp", false},
		{"pages.tif", false},
		{"motion.jpg", true},
		{"motion.heic", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(mediaDir, tc.name)
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			direct, candidate := newUser(t), newUser(t)
			upload := func(u *user, base string) string {
				status, body := u.upload(t, base, path, tc.name, nil)
				if status != http.StatusCreated || body["id"] == "" {
					t.Fatalf("upload: %d %s", status, body["_body"])
				}
				return body["id"]
			}
			plainID := upload(direct, immichURL)
			candidateID := upload(candidate, proxy)
			want, got := direct.waitReady(t, plainID), candidate.waitReady(t, candidateID)
			baseline := retirementOriginal(t, direct, immichURL, plainID)
			stored := retirementOriginal(t, candidate, immichURL, candidateID)
			if !bytes.Equal(baseline, source) {
				t.Fatal("native baseline does not retain source bytes")
			}
			unchanged := bytes.Equal(stored, source) && got.Checksum == want.Checksum &&
				got.OriginalFileName == want.OriginalFileName && candidate.marker(t, candidateID) == nil
			t.Logf("SPECIAL_MEDIA case=%s input=%d stored=%d unchanged=%t", tc.name, len(source), len(stored), unchanged)
			if !unchanged {
				t.Error("special media must be retained byte-for-byte without a replacement marker")
			}
			if got.IsTrashed || got.OriginalMimeType != want.OriginalMimeType ||
				got.LocalDateTime != want.LocalDateTime || got.FileCreatedAt != want.FileCreatedAt {
				t.Errorf("asset MIME/date/state differs: baseline=%s candidate=%s", want.OriginalMimeType, got.OriginalMimeType)
			}
			for _, entry := range []struct {
				label string
				u *user
				id string
			}{
				{"direct", direct, plainID},
				{"candidate", candidate, candidateID},
			} {
				t.Run(entry.label+"-preview", func(t *testing.T) {
					status, h, body := candidateMediaGet(t, entry.u, entry.id+"/thumbnail?size=preview", "")
					if status != http.StatusOK || len(body) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
						t.Fatalf("preview: HTTP %d type=%s bytes=%d", status, h.Get("Content-Type"), len(body))
					}
					local := filepath.Join(sharedDir(t), "preview.media")
					if err := os.WriteFile(local, body, 0o644); err != nil {
						t.Fatal(err)
					}
					candidateDecode(t, local, false)
					t.Logf("SPECIAL_PREVIEW case=%s mode=%s type=%s bytes=%d", tc.name, entry.label, h.Get("Content-Type"), len(body))
				})
			}
			if tc.motion {
				eventually(t, time.Minute, "native motion video association", func() bool {
					want = direct.asset(t, plainID)
					return want.LivePhotoVideoID != nil && *want.LivePhotoVideoID != ""
				})
				// Wait for candidate pairing only if its preserved media is
				// eligible. If it already changed, record the missing link.
				if unchanged {
					eventually(t, time.Minute, "candidate motion video association", func() bool {
						got = candidate.asset(t, candidateID)
						return got.LivePhotoVideoID != nil && *got.LivePhotoVideoID != ""
					})
				}
				got = candidate.asset(t, candidateID)
				if got.LivePhotoVideoID == nil || *got.LivePhotoVideoID == "" {
					t.Error("candidate lost native motion video association")
				} else {
					a := retirementOriginal(t, direct, immichURL, *want.LivePhotoVideoID)
					b := retirementOriginal(t, candidate, immichURL, *got.LivePhotoVideoID)
					if len(a) == 0 || !bytes.Equal(a, b) {
						t.Error("extracted motion video differs from direct baseline")
					} else {
						t.Logf("SPECIAL_MOTION case=%s extracted_bytes=%d equal=true", tc.name, len(a))
					}
				}
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(source, after) {
				t.Fatal("reference changed")
			}
		})
	}
}


// Positive control: the skip/fallback policy must not disable ordinary JPEG
// conversion. The fixture is the same pinned real image used in the pilot.
func TestCandidateSpecialMediaOrdinaryJPEG(t *testing.T) {
	dir := os.Getenv("IO_PILOT_FIXTURES")
	if dir == "" {
		t.Fatal("set IO_PILOT_FIXTURES to verified pilot media")
	}
	path := filepath.Join(dir, "book.jpg")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	u := newUser(t)
	proxy := candidatePilotProxy(t, candidatePilotTasks)
	status, body := u.upload(t, proxy, path, "book.jpg", nil)
	if status != http.StatusCreated || body["id"] == "" {
		t.Fatalf("upload: %d %s", status, body["_body"])
	}
	a := u.waitReady(t, body["id"])
	stored := retirementOriginal(t, u, immichURL, a.ID)
	m := u.marker(t, a.ID)
	if len(stored) >= len(source) || a.OriginalMimeType != "image/jxl" ||
		m == nil || m["original.sha1"] != fileSHA1(t, path) {
		t.Fatal("ordinary JPEG positive control was not optimized")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(source, after) {
		t.Fatal("reference changed")
	}
	t.Logf("SPECIAL_POSITIVE input=%d stored=%d", len(source), len(stored))
}
