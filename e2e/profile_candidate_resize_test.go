//go:build e2e

package e2e

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Bounded real-server check of the separately accepted encoder-level pilot.
// No bundled tasks, production library, or native mobile app are involved.
func TestCandidateQ80ResizeServer(t *testing.T) {
	candidateQ80ResizeServer(t, false)
}

// Measure the existing photo candidate's actual persisted file totals
// without changing encoder, eligibility or the original Sync/ACK gates.
func TestCandidateQ80ResizeStorage(t *testing.T) {
	candidateQ80ResizeServer(t, true)
}

func candidateQ80ResizeServer(t *testing.T, storage bool) {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(root, "docs", "research", "profile-q80-resize.yaml")
	if _, err := os.Stat(cfg); err != nil {
		t.Fatal(err)
	}
	work := sharedDir(t)
	run := func(tool string, args ...string) []byte {
		t.Helper()
		cmd := []string{"run", "--rm", "--network", "none", "--cpus=4", "--memory=8g",
			"-v", work+":/work", "--entrypoint", tool, image}
		out, err := exec.Command("docker", append(cmd, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", tool, err, out)
		}
		return out
	}
	// Same generator and metadata as the successful encoder pilot.
	fixture := func(name, size string) {
		t.Helper()
		run("ffmpeg", "-hide_banner", "-nostdin", "-v", "error", "-filter_threads", "2",
			"-f", "lavfi", "-i", "testsrc=size="+size+":rate=1,drawgrid=w=16:h=16:t=1:c=white@0.18",
			"-frames:v", "1", "-c:v", "mjpeg", "-q:v", "2", "-pix_fmt", "yuvj444p", "-threads", "1", "/work/"+name)
		run("exiftool", "-overwrite_original", "-Comment=", "/work/"+name)
	}
	fixture("tagged.jpg", "6000x4000")
	run("exiftool", "-overwrite_original", "-Make=PilotCamera", "-Model=PilotModel",
		"-DateTimeOriginal=2020:06:07 08:09:10", "-OffsetTimeOriginal=+02:00",
		"-GPSLatitude=12.3456", "-GPSLatitudeRef=N", "-GPSLongitude=23.4567", "-GPSLongitudeRef=E",
		"-Orientation#=1", "-ColorSpace#=1", "-ExifImageWidth=6000", "-ExifImageHeight=4000",
		"-XMP-dc:Description=Resize pilot description", "-XMP-xmp:Rating=4", "/work/tagged.jpg")
	fixture("portrait.jpg", "4000x6000")
	fixture("small.jpg", "4032x3024")
	fixture("small-protected.jpg", "4032x3024")
	run("exiftool", "-overwrite_original", "-Comment=Unreviewed small image comment", "/work/small-protected.jpg")
	fixture("exact-cap.jpg", "4000x4000")
	tagged, err := os.ReadFile(filepath.Join(work, "tagged.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "rotated.jpg"), tagged, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(work, "rotated.jpg"), 0o666); err != nil {
		t.Fatal(err)
	}
	run("exiftool", "-overwrite_original", "-Orientation#=6", "/work/rotated.jpg")
	if err := os.WriteFile(filepath.Join(work, "rotated-protected.jpg"), tagged, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(work, "rotated-protected.jpg"), 0o666); err != nil {
		t.Fatal(err)
	}
	run("exiftool", "-overwrite_original", "-Orientation#=6", "-Comment=Unreviewed rotated image comment", "/work/rotated-protected.jpg")

	// Same synthetic profiles used by the accepted encoder regression.
	profiles := map[string]string{
		"srgb.icc": "AAACTGxjbXMEQAAAbW50clJHQiBYWVogB+oADAANAA4ANAAVYWNzcEFQUEwAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAPbWAAEAAAAA0y1sY21zAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAALZGVzYwAAAQgAAAA2Y3BydAAAAUAAAABMd3RwdAAAAYwAAAAUY2hhZAAAAaAAAAAsclhZWgAAAcwAAAAUYlhZWgAAAeAAAAAUZ1hZWgAAAfQAAAAUclRSQwAAAggAAAAgZ1RSQwAAAggAAAAgYlRSQwAAAggAAAAgY2hybQAAAigAAAAkbWx1YwAAAAAAAAABAAAADGVuVVMAAAAaAAAAHABzAFIARwBCACAAYgB1AGkAbAB0AC0AaQBuAABtbHVjAAAAAAAAAAEAAAAMZW5VUwAAADAAAAAcAE4AbwAgAGMAbwBwAHkAcgBpAGcAaAB0ACwAIAB1AHMAZQAgAGYAcgBlAGUAbAB5WFlaIAAAAAAAAPbWAAEAAAAA0y1zZjMyAAAAAAABDEIAAAXe///zJQAAB5MAAP2Q///7of///aIAAAPcAADAblhZWiAAAAAAAABvoAAAOPUAAAOQWFlaIAAAAAAAACSfAAAPhAAAtsNYWVogAAAAAAAAYpcAALeHAAAY2XBhcmEAAAAAAAMAAAACZmYAAPKnAAANWQAAE9AAAApbY2hybQAAAAAAAwAAAACj1wAAVHsAAEzNAACZmgAAJmYAAA9c",
		"p3.icc": "AAACSGxjbXMEQAAAbW50clJHQiBYWVogB+oADAANABEAMAAlYWNzcEFQUEwAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAPbWAAEAAAAA0y1sY21zAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAALZGVzYwAAAQgAAAA0Y3BydAAAATwAAABMd3RwdAAAAYgAAAAUY2hhZAAAAZwAAAAsclhZWgAAAcgAAAAUYlhZWgAAAdwAAAAUZ1hZWgAAAfAAAAAUclRSQwAAAgQAAAAgZ1RSQwAAAgQAAAAgYlRSQwAAAgQAAAAgY2hybQAAAiQAAAAkbWx1YwAAAAAAAAABAAAADGVuVVMAAAAYAAAAHABSAEcAQgAgAGIAdQBpAGwAdAAtAGkAbm1sdWMAAAAAAAAAAQAAAAxlblVTAAAAMAAAABwATgBvACAAYwBvAHAAeQByAGkAZwBoAHQALAAgAHUAcwBlACAAZgByAGUAZQBsAHlYWVogAAAAAAAA9tYAAQAAAADTLXNmMzIAAAAAAAEMQgAABd7///MlAAAHkwAA/ZD///uh///9ogAAA9wAAMBuWFlaIAAAAAAAAIPfAAA9v////7tYWVogAAAAAAAAKDgAABELAADIuVhZWiAAAAAAAABKvwAAsTcAAAq5cGFyYQAAAAAAAwAAAAJmZgAA8qcAAA1ZAAAT0AAACltjaHJtAAAAAAADAAAAAK4UAABR7AAAQ9cAALCkAAAmZgAAD1w=",
	}
	for name, encoded := range profiles {
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copyTagged := func(name string) {
		t.Helper()
		path := filepath.Join(work, name)
		if err := os.WriteFile(path, tagged, 0o666); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	copyTagged("phone.jpg")
	run("exiftool", "-overwrite_original", "-ExifIFD:ExposureTime=1/125", "-ExifIFD:FNumber=1.8", "-ExifIFD:ISO=125", "-ExifIFD:ExposureProgram#=2", "-ExifIFD:ExposureCompensation=-0.3", "-ExifIFD:MeteringMode#=5", "-ExifIFD:Flash#=16", "-ExifIFD:FocalLength=5.4", "-ExifIFD:FocalLengthIn35mmFormat=24", "-ExifIFD:ExposureMode#=0", "-ExifIFD:WhiteBalance#=0", "-ExifIFD:SceneCaptureType#=0", "-ExifIFD:LensMake=PilotLens", "-ExifIFD:LensModel=Pilot 5.4mm f/1.8", "/work/phone.jpg")
	run("ffmpeg", "-hide_banner", "-nostdin", "-v", "error", "-filter_threads", "2",
		"-f", "lavfi", "-i", "testsrc2=size=640x480:rate=1,noise=alls=90:allf=u:all_seed=42",
		"-frames:v", "1", "-c:v", "mjpeg", "-q:v", "31", "-pix_fmt", "yuvj420p", "-threads", "1", "/work/no-gain.jpg")
	run("exiftool", "-overwrite_original", "-Comment=", "/work/no-gain.jpg")
	copyTagged("icc.jpg")
	run("exiftool", "-overwrite_original", "-ICC_Profile<=/work/srgb.icc", "/work/icc.jpg")
	copyTagged("icc-protected.jpg")
	run("exiftool", "-overwrite_original", "-ICC_Profile<=/work/srgb.icc", "-Comment=Unreviewed ICC comment", "/work/icc-protected.jpg")
	run("ffmpeg", "-hide_banner", "-nostdin", "-v", "error", "-filter_threads", "2",
		"-f", "lavfi", "-i", "color=c=0xc05030:size=6000x4000:rate=1,drawbox=x=3000:y=0:w=3000:h=2000:color=0x40b060:t=fill,drawbox=x=0:y=2000:w=3000:h=2000:color=0x5060b0:t=fill,drawbox=x=3000:y=2000:w=3000:h=2000:color=0xd0b050:t=fill,drawgrid=w=16:h=16:t=1:c=white@0.18",
		"-frames:v", "1", "-c:v", "mjpeg", "-q:v", "2", "-pix_fmt", "yuvj444p", "-threads", "1", "/work/p3.jpg")
	run("exiftool", "-overwrite_original", "-Comment=", "-ICC_Profile<=/work/p3.icc", "-ColorSpace#=65535", "/work/p3.jpg")

	// Binary extraction uses a file, not CombinedOutput (stderr may contain warnings).
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(work, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	extractICC := func(name, output string) []byte {
		t.Helper()
		run("sh", "-c", "exiftool -b -ICC_Profile \"$1\" > \"$2\"", "icc-extract", "/work/"+name, "/work/"+output)
		return read(output)
	}
	for name, profile := range map[string]string{"icc.jpg":"srgb.icc", "icc-protected.jpg":"srgb.icc", "p3.jpg":"p3.icc"} {
		if !bytes.Equal(extractICC(name, name+".icc"), read(profile)) {
			t.Fatalf("fixture %s does not contain expected ICC", name)
		}
	}

	// Compare actual direct and optimized Immich previews in sRGB. An
	// untagged preview is interpreted as sRGB; tagged previews are transformed.
	patchMeans := func(name string) []byte {
		t.Helper()
		var result []byte
		for _, y := range []int{25, 75} {
			for _, x := range []int{25, 75} {
				// Normalize sizes first to sample corresponding image regions.
				run("sh", "-c", "magick \"$1\" -profile /work/srgb.icc -resize 100x100! -crop \"8x8+$2+$3\" +repage -scale 1x1! -depth 8 rgb:\"$4\"", "patch", "/work/"+name, fmt.Sprint(x-4), fmt.Sprint(y-4), "/work/patch.rgb")
				p := read("patch.rgb")
				if len(p) != 3 {
					t.Fatalf("invalid RGB patch length %d", len(p))
				}
				result = append(result, p...)
			}
		}
		return result
	}
	saved := httpc
	httpc = &http.Client{Timeout: 8 * time.Minute}
	defer func() { httpc = saved }()
	_, proxy := startOptimizer(t, map[string]string{
		"IO_MODE": "proxy", "IO_TASKS_FILE": "/research/docs/research/profile-q80-resize.yaml",
		"IO_PROXY_CONVERT_DOWNLOADS": "false",
	}, true, sharedDir(t)+":/undone", root+":/research:ro", "--cpus=4", "--memory=8g")

	// Read XMP/EXIF from the actual original returned by Immich as well as
	// comparing the fields Immich extracted. Never use a preview as evidence
	// of stored-original metadata.
	tags := func(name string) map[string]any {
		t.Helper()
		raw := run("exiftool", "-j", "-G1", "-n", "-s", "-DateTimeOriginal",
			"-OffsetTimeOriginal", "-Make", "-Model", "-GPSLatitude", "-GPSLongitude",
			"-GPSLatitudeRef", "-GPSLongitudeRef", "-XMP-dc:Description", "-XMP-xmp:Rating", "/work/"+name)
		var a []map[string]any
		if err := json.Unmarshal(raw, &a); err != nil || len(a) != 1 {
			t.Fatalf("metadata JSON: %v %s", err, raw)
		}
		delete(a[0], "SourceFile")
		return a[0]
	}
	for _, tc := range []struct {
		name string
		optimized bool
		width, height float64
	}{
		{"tagged.jpg", true, 4898, 3265},
		{"portrait.jpg", true, 3265, 4898},
		{"small.jpg", true, 4032, 3024},
		{"exact-cap.jpg", true, 4000, 4000},
		{"small-protected.jpg", false, 4032, 3024},
		{"rotated.jpg", true, 3265, 4898},
		{"rotated-protected.jpg", false, 0, 0},
		{"icc.jpg", true, 4898, 3265},
		{"p3.jpg", true, 4898, 3265},
		{"icc-protected.jpg", false, 6000, 4000},
		{"phone.jpg", true, 4898, 3265},
		{"no-gain.jpg", false, 640, 480},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(work, tc.name)
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			direct, u := newUser(t), newUser(t)
			upload := func(owner *user, endpoint string) asset {
				t.Helper()
				status, body := owner.upload(t, endpoint, path, tc.name, nil)
				if status != http.StatusCreated || body["id"] == "" {
					t.Fatalf("upload: %d %s", status, body["_body"])
				}
				return owner.waitReady(t, body["id"])
			}
			a, b := upload(direct, immichURL), upload(u, proxy)
			if !bytes.Equal(retirementOriginal(t, direct, immichURL, a.ID), source) {
				t.Fatal("baseline original differs")
			}
			stored := retirementOriginal(t, u, immichURL, b.ID)
			m := u.marker(t, b.ID)
			ext := ".jpg"
			if tc.optimized {
				ext = ".jxl"
				if b.OriginalMimeType != "image/jxl" || len(stored) >= len(source) ||
					m == nil || m["original.sha1"] != fileSHA1(t, path) {
					t.Fatal("expected actual smaller JXL and original provenance")
				}
			} else if !bytes.Equal(stored, source) || m != nil || b.OriginalFileName != tc.name || b.Checksum != a.Checksum {
				t.Fatal("fallback did not retain original")
			}
			if b.IsTrashed || len(u.live(t)) != 1 || filepath.Ext(b.OriginalFileName) != ext {
				t.Fatal("unexpected visible asset state")
			}
			localName := "stored-"+strings.TrimSuffix(tc.name, ".jpg")+ext
			local := filepath.Join(work, localName)
			if err := os.WriteFile(local, stored, 0o644); err != nil {
				t.Fatal(err)
			}
			if b.Checksum != sha1Base64(t, local) {
				t.Fatal("server checksum differs from actual bytes")
			}
			if tc.optimized {
				// Independently verify the stored JXL container and the hash
				// of the optimizer's actual output, not just Immich's hash.
				signature := []byte{0, 0, 0, 12, 'J', 'X', 'L', ' ', 13, 10, 135, 10}
				if !bytes.HasPrefix(stored, signature) || m["latest.sha1"] != fileSHA1(t, local) {
					t.Fatal("stored JXL signature or optimizer output checksum mismatch")
				}
				// FFmpeg 7.1.6's direct container decode failed in the first
				// server run. Use the format's native decoder, as in the
				// accepted encoder gate. Do not waive decode failures.
				decoded := "decoded-" + strings.TrimSuffix(tc.name, ".jpg") + ".png"
				t.Logf("Q80_STORED_JXL case=%s input=%d stored=%d container=PASS output_sha1=PASS", tc.name, len(source), len(stored))
				if tc.name == "icc.jpg" || tc.name == "p3.jpg" {
					expectedICC := read("srgb.icc")
					if tc.name == "p3.jpg" {
						expectedICC = read("p3.icc")
					}
					run("djxl", "/work/"+localName, "/work/"+decoded, "--num_threads=4", "--orig_icc_out=/work/stored-original.icc", "--icc_out=/work/stored-decoded.icc")
					if !bytes.Equal(expectedICC, read("stored-original.icc")) ||
						!bytes.Equal(expectedICC, read("stored-decoded.icc")) ||
						!bytes.Equal(expectedICC, extractICC(decoded, "stored-png.icc")) {
						t.Fatal("downloaded JXL ICC roundtrip differs from input")
					}
					t.Logf("Q80_SERVER_ICC case=%s exact_profile_roundtrip=PASS", tc.name)
				} else {
					run("djxl", "/work/"+localName, "/work/"+decoded, "--num_threads=4")
				}
				dimensions := strings.TrimSpace(string(run("ffprobe", "-v", "error",
					"-select_streams", "v:0", "-show_entries", "stream=width,height",
					"-of", "csv=p=0:s=x", "/work/"+decoded)))
				expected := fmt.Sprintf("%.0fx%.0f", tc.width, tc.height)
				if dimensions != expected {
					t.Fatalf("decoded JXL geometry %q, want %q", dimensions, expected)
				}
				candidateDecode(t, filepath.Join(work, decoded), false)
				t.Logf("Q80_STORED_DECODE case=%s native_djxl=PASS dimensions=%s png_decode=PASS", tc.name, dimensions)
			} else {
				candidateDecode(t, local, false)
			}
			want, got := direct.videoFacts(t, a.ID), u.videoFacts(t, b.ID)
			if tc.width > 0 && (got.Exif.Width == nil || got.Exif.Height == nil ||
				*got.Exif.Width != tc.width || *got.Exif.Height != tc.height) {
				t.Errorf("Immich EXIF dimensions %s x %s expected %gx%g", ptr(got.Exif.Width), ptr(got.Exif.Height), tc.width, tc.height)
			}
			if tc.name == "tagged.jpg" || tc.name == "rotated.jpg" || tc.name == "icc.jpg" || tc.name == "phone.jpg" {
				if want.Exif.Width == nil || want.Exif.Height == nil ||
					*want.Exif.Width != 6000 || *want.Exif.Height != 4000 ||
					ptr(want.Exif.Make) != "PilotCamera" || ptr(want.Exif.Model) != "PilotModel" ||
					!near(want.Exif.Latitude, candidateFloat(12.3456)) || !near(want.Exif.Longitude, candidateFloat(23.4567)) ||
					!strings.HasPrefix(want.Exif.DateTimeOriginal, "2020-06-07") {
					t.Fatal("non-vacuous direct baseline missing expected metadata")
				}
				if want.Exif.DateTimeOriginal != got.Exif.DateTimeOriginal || want.LocalDateTime != got.LocalDateTime ||
					want.FileCreatedAt != got.FileCreatedAt || ptr(want.Exif.TimeZone) != ptr(got.Exif.TimeZone) ||
					ptr(want.Exif.Make) != ptr(got.Exif.Make) || ptr(want.Exif.Model) != ptr(got.Exif.Model) ||
					!near(want.Exif.Latitude, got.Exif.Latitude) || !near(want.Exif.Longitude, got.Exif.Longitude) {
					t.Error("Immich extracted metadata differs from direct baseline")
				}
				before, after := tags(tc.name), tags(localName)
				if before["XMP-dc:Description"] != "Resize pilot description" ||
					before["XMP-xmp:Rating"] != float64(4) || !reflect.DeepEqual(before, after) {
					t.Errorf("stored EXIF/XMP mismatch: %v vs %v", before, after)
				}
			}
			if tc.name == "phone.jpg" {
				phoneTags := func(name string) map[string]any {
					t.Helper()
					raw := run("exiftool", "-j", "-G1", "-n", "-s", "-ExifIFD:ExposureTime", "-ExifIFD:FNumber", "-ExifIFD:ISO", "-ExifIFD:ExposureProgram", "-ExifIFD:ExposureCompensation", "-ExifIFD:MeteringMode", "-ExifIFD:Flash", "-ExifIFD:FocalLength", "-ExifIFD:FocalLengthIn35mmFormat", "-ExifIFD:ExposureMode", "-ExifIFD:WhiteBalance", "-ExifIFD:SceneCaptureType", "-ExifIFD:LensMake", "-ExifIFD:LensModel", "/work/"+name)
					var a []map[string]any
					if err := json.Unmarshal(raw, &a); err != nil || len(a) != 1 {
						t.Fatalf("phone metadata JSON: %v %s", err, raw)
					}
					delete(a[0], "SourceFile")
					return a[0]
				}
				before, after := phoneTags(tc.name), phoneTags(localName)
				if len(before) != 14 || !reflect.DeepEqual(before, after) {
					t.Fatalf("phone exposure/lens tags missing or changed: %v vs %v", before, after)
				}
				t.Logf("Q80_SERVER_PHONE_METADATA fields=%d PASS", len(before))
			}
			status, h, preview := candidateMediaGet(t, u, b.ID+"/thumbnail?size=preview", "")
			if status != http.StatusOK || len(preview) == 0 || !strings.HasPrefix(h.Get("Content-Type"), "image/") {
				t.Fatal("preview unavailable")
			}
			p := filepath.Join(sharedDir(t), "preview.media")
			if err := os.WriteFile(p, preview, 0o644); err != nil {
				t.Fatal(err)
			}
			candidateDecode(t, p, false)

			if tc.name == "icc.jpg" || tc.name == "p3.jpg" {
				status, hdr, directPreview := candidateMediaGet(t, direct, a.ID+"/thumbnail?size=preview", "")
				if status != http.StatusOK || len(directPreview) == 0 || !strings.HasPrefix(hdr.Get("Content-Type"), "image/") {
					t.Fatal("direct preview unavailable")
				}
				for name, data := range map[string][]byte{"direct-preview.media":directPreview, "optimized-preview.media":preview} {
					if err := os.WriteFile(filepath.Join(work,name), data, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				ref, actual := patchMeans("direct-preview.media"), patchMeans("optimized-preview.media")
				maxDelta := 0
				for i, v := range ref {
					delta := int(v)-int(actual[i])
					if delta < 0 { delta = -delta }
					if delta > maxDelta { maxDelta = delta }
				}
				if maxDelta > 25 {
					t.Errorf("color-managed preview max patch channel delta %d > 25", maxDelta)
				}
				t.Logf("Q80_SERVER_ICC_PREVIEW case=%s max_patch_channel_delta=%d", tc.name, maxDelta)
			}

			// Real sync stream/ACK with an API client model, not the mobile app.
			lines := syncThrough(t, u, proxy)
			hidden := hiddenLines(lines)
			real := false
			for _, l := range lines {
				if l.Type == "AssetV2" && l.Data["id"] == b.ID {
					real = l.Data["checksum"] == b.Checksum && l.Data["deletedAt"] == nil && l.Data["visibility"] == "timeline"
				}
			}
			if !real {
				t.Fatal("live original server asset absent from sync")
			}
			if tc.optimized {
				if len(hidden) != 1 || hidden[0].Data["checksum"] != a.Checksum ||
					hidden[0].Data["ownerId"] != u.id || hidden[0].Data["deletedAt"] != nil || hidden[0].Data["id"] == b.ID {
					t.Fatal("original identity alias missing or incorrect")
				}
			} else if len(hidden) != 0 {
				t.Fatal("fallback has unexpected optimizer alias")
			}
			ackAll(t, u, proxy, lines)
			settle(t, u, proxy)
			status, body := u.upload(t, proxy, path, tc.name, nil)
			if status != http.StatusOK || body["status"] != "duplicate" || body["id"] != b.ID || len(u.live(t)) != 1 {
				t.Fatalf("repeat upload not deduplicated: %d %s", status, body["_body"])
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(source, after) {
				t.Fatal("source changed")
			}
			if storage {
				baseline:=candidatePhotoStorage(t,direct,a.ID,"direct-"+tc.name,source)
				actual:=candidatePhotoStorage(t,u,b.ID,"proxy-"+tc.name,stored)
				// Characterize, rather than hide a potential storage regression
				// behind a successful encoder test. Keep cases are reported too.
				growth:=actual.Total>baseline.Total
				t.Logf("B1_TOTAL_COMPARE case=%s optimized=%t baseline=%d candidate=%d delta=%d saving_percent=%.3f growth=%t",
					tc.name,tc.optimized,baseline.Total,actual.Total,actual.Total-baseline.Total,
					100*(1-float64(actual.Total)/float64(baseline.Total)),growth)
				if tc.optimized && growth {
					t.Logf("B1_TOTAL_STORAGE_GAP case=%s",tc.name)
				}
			}
			t.Logf("Q80_SERVER case=%s input=%d stored=%d optimized=%t metadata_dimensions=%s x %s preview=PASS sync_ack=PASS duplicate=PASS", tc.name, len(source), len(stored), tc.optimized, ptr(got.Exif.Width), ptr(got.Exif.Height))
		})
	}
}
