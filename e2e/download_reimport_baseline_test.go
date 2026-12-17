//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	stdimage "image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestDownloadReimportBaseline distinguishes a checksum present in app sync
// from a duplicate response after a full upload. The stock lossy outcome is
// recorded, not assumed; the safety checks remain mandatory in either case.
func TestDownloadReimportBaseline(t *testing.T) {
	for _, tc := range []struct {
		name, profile string
		lossless      bool
	}{
		{"lossless", "lossless", true},
		{"lossy", "profile1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newUser(t)
			env := map[string]string{"IO_MODE": "proxy", "IO_TASKS_FILE": "/cfg/" + tc.profile + "/tasks.yaml"}
			_, proxy := startOptimizer(t, env, true, sharedDir(t)+":/undone")
			_, plain := startOptimizer(t, map[string]string{"IO_MODE": "proxy", "IO_TASKS_FILE": env["IO_TASKS_FILE"], "IO_PROXY_CONVERT_DOWNLOADS": "false"}, true, sharedDir(t)+":/undone")

			dir := t.TempDir()
			src := filepath.Join(mediaDir, "photo.jpg")
			original, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			sum := func(data []byte) string {
				h := sha1.Sum(data)
				return base64.StdEncoding.EncodeToString(h[:])
			}
			save := func(name string, data []byte) string {
				t.Helper()
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
				return path
			}
			status, out := u.upload(t, proxy, src, "photo.jpg", nil)
			if status != http.StatusCreated {
				t.Fatalf("initial upload: %d %v", status, out)
			}
			a := u.waitReady(t, out["id"])
			if a.OriginalMimeType != "image/jxl" {
				t.Fatalf("fixture was not converted to JXL: %s", a.OriginalMimeType)
			}
			before := u.marker(t, a.ID)
			if before == nil || before["original.sha1"] != fileSHA1(t, src) {
				t.Fatalf("missing original provenance: %v", before)
			}
			get := func(base string) []byte {
				t.Helper()
				req, err := http.NewRequest(http.MethodGet, base+"/api/assets/"+a.ID+"/original?edited=true", nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set(u.key[0], u.key[1])
				resp, err := httpc.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				data, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != http.StatusOK || len(data) == 0 {
					t.Fatalf("download: status=%d bytes=%d error=%v", resp.StatusCode, len(data), err)
				}
				return data
			}
			stored, compatible := get(plain), get(proxy)
			if sum(stored) != a.Checksum || !bytes.Equal(stored, get(immichURL)) || sum(stored) == sum(original) {
				t.Fatal("stored download did not match real JXL checksum")
			}
			if tc.lossless != bytes.Equal(original, compatible) || sum(compatible) == sum(stored) {
				t.Fatal("unexpected compatible JPEG identity for selected profile")
			}
			if _, err := jpeg.Decode(bytes.NewReader(compatible)); err != nil {
				t.Fatalf("compatible download not a JPEG: %v", err)
			}
			b, c := save("stored.jxl", stored), save("compatible.jpg", compatible)
			t.Logf("A original=%s (%d B), B stored=%s (%d B), C compatible=%s (%d B)", sum(original), len(original), sum(stored), len(stored), sum(compatible), len(compatible))

			// A second independent proxy has no access to the first proxy's
			// temporary cache. Compare actual bytes, not a name or EXIF hint.
			if !tc.lossless {
				_, cold := startOptimizer(t, env, true, sharedDir(t)+":/undone")
				repeated := get(cold)
				t.Logf("cold download: checksum=%s bytes=%d identical=%t", sum(repeated), len(repeated), bytes.Equal(compatible, repeated))
				if !bytes.Equal(compatible, repeated) {
					t.Log("same-config download is not byte-stable; any future recognition must retain exact emitted checksums")
				}
			}

			// Native bulk upload check and the proxy's app-sync projection
			// are distinct contracts. Check both endpoints before reimport.
			preflight := func(base string, caller *user) map[string]map[string]any {
				t.Helper()
				payload, err := json.Marshal(map[string]any{"assets": []map[string]string{
					{"id": "A", "checksum": sum(original)},
					{"id": "B", "checksum": sum(stored)},
					{"id": "C", "checksum": sum(compatible)},
				}})
				if err != nil {
					t.Fatal(err)
				}
				req, err := http.NewRequest(http.MethodPost, base+"/api/assets/bulk-upload-check", bytes.NewReader(payload))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set(caller.key[0], caller.key[1])
				resp, err := httpc.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				var result struct {
					Results []map[string]any `json:"results"`
				}
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("bulk upload check: HTTP %d", resp.StatusCode)
				}
				if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
					t.Fatal(err)
				}
				index := map[string]map[string]any{}
				for _, item := range result.Results {
					id, _ := item["id"].(string)
					index[id] = item
				}
				if len(index) != 3 {
					t.Fatalf("unexpected bulk upload check result: %v", result)
				}
				return index
			}
			directCheck, proxyCheck := preflight(immichURL, u), preflight(proxy, u)
			t.Logf("bulk check native A=%v B=%v C=%v; proxy A=%v B=%v C=%v", directCheck["A"]["action"], directCheck["B"]["action"], directCheck["C"]["action"], proxyCheck["A"]["action"], proxyCheck["B"]["action"], proxyCheck["C"]["action"])
			if directCheck["B"]["action"] != "reject" || directCheck["B"]["assetId"] != a.ID || directCheck["B"]["isTrashed"] != false {
				t.Fatalf("native check did not identify exact active stored asset: %v", directCheck)
			}
			if !reflect.DeepEqual(directCheck, proxyCheck) {
				t.Fatalf("stock proxy unexpectedly altered bulk upload check: %v vs %v", directCheck, proxyCheck)
			}
			if directCheck["A"]["action"] != "accept" || directCheck["C"]["action"] != "accept" {
				t.Fatalf("native check unexpectedly identified a non-stored checksum: %v", directCheck)
			}

			// A fresh sync projection is observed before any re-upload can
			// change the server. It is not a real Android/iOS database test.
			seen := map[string]bool{}
			for _, line := range syncThrough(t, u, proxy) {
				if line.Type == "AssetV2" && line.Data["ownerId"] == u.id && line.Data["deletedAt"] == nil {
					if s, ok := line.Data["checksum"].(string); ok {
						seen[s] = true
					}
				}
			}
			if !seen[sum(original)] || !seen[sum(stored)] {
				t.Fatal("original alias or stored asset absent from sync")
			}
			t.Logf("compatible checksum already in sync: %t", seen[sum(compatible)])
			if tc.lossless && !seen[sum(compatible)] {
				t.Fatal("lossless reconstruction absent from sync")
			}

			status, out = u.upload(t, plain, b, "stored.jxl", nil)
			if status != http.StatusOK || out["status"] != "duplicate" || out["id"] != a.ID {
				t.Fatalf("exact stored reimport: %d %v", status, out)
			}
			if len(u.live(t)) != 1 {
				t.Fatal("exact stored reimport created an additional asset")
			}
			status, out = u.upload(t, proxy, c, "compatible.jpg", nil)
			t.Logf("compatible reimport: HTTP=%d status=%s sameID=%t", status, out["status"], out["id"] == a.ID)
			switch {
			case status == http.StatusOK && out["status"] == "duplicate" && out["id"] == a.ID:
				if len(u.live(t)) != 1 {
					t.Fatal("duplicate response with extra active asset")
				}
			case !tc.lossless && status == http.StatusCreated && out["id"] != "" && out["id"] != a.ID:
				second := u.waitReady(t, out["id"])
				t.Logf("additional active asset checksum=%s mime=%s", second.Checksum, second.OriginalMimeType)
				if len(u.live(t)) != 2 {
					t.Fatal("unexpected number of active assets after compatible reimport")
				}
			default:
				t.Fatalf("unexpected compatible reimport: %d %v", status, out)
			}

			// A changed image must never be treated as the original solely
			// because it was derived from a downloaded file.
			img, err := jpeg.Decode(bytes.NewReader(compatible))
			if err != nil {
				t.Fatal(err)
			}
			r := img.Bounds()
			crop := stdimage.NewRGBA(stdimage.Rect(0, 0, r.Dx()/2, r.Dy()/2))
			for y := 0; y < crop.Bounds().Dy(); y++ {
				for x := 0; x < crop.Bounds().Dx(); x++ {
					crop.Set(x, y, img.At(r.Min.X+x, r.Min.Y+y))
				}
			}
			var edited bytes.Buffer
			if err := jpeg.Encode(&edited, crop, &jpeg.Options{Quality: 90}); err != nil {
				t.Fatal(err)
			}
			status, out = u.upload(t, proxy, save("edited.jpg", edited.Bytes()), "edited.jpg", nil)
			if status != http.StatusCreated || out["id"] == "" || out["id"] == a.ID {
				t.Fatalf("edited photo not stored independently: %d %v", status, out)
			}

			// Exact bytes in a different account must not inherit the first
			// account's identity or optimizer metadata.
			other := newUser(t)
			for _, item := range preflight(proxy, other) {
				if item["action"] != "accept" {
					t.Fatalf("bulk check leaked another owner's checksum: %v", item)
				}
			}
			t.Log("second-account bulk upload check accepted all three checksums")
			status, out = other.upload(t, immichURL, b, "stored.jxl", nil)
			if status != http.StatusCreated || out["id"] == "" || out["id"] == a.ID {
				t.Fatalf("cross-account import: %d %v", status, out)
			}
			own := other.waitReady(t, out["id"])
			if own.Checksum != a.Checksum || other.marker(t, own.ID) != nil {
				t.Fatal("new account did not receive independent bytes without marker")
			}
			current := u.asset(t, a.ID)
			if current.IsTrashed || current.Checksum != a.Checksum || !reflect.DeepEqual(before, u.marker(t, a.ID)) || !bytes.Equal(stored, get(immichURL)) {
				t.Fatal("download or reimport altered the original active server asset")
			}
			t.Log("download reimport safety checks passed")
		})
	}
}
