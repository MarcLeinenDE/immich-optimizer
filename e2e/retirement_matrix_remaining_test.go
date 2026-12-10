//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// The remaining protocol scenarios of the fixed mobile matrix. The client
// model uses actual server streams and ACKs; it cannot assert physical file
// deletion. Expected current limitations are reported as GAP, not as fixes.
func TestMobileSyncMatrixRemaining(t *testing.T) {
	t.Run("video alias retry and account isolation", func(t *testing.T) {
		u, other := newUser(t), newUser(t)
		work := sharedDir(t)
		src := filepath.Join(work, "matrix.mp4")
		// A short, high-bitrate synthetic recording ensures that a smaller
		// video is actually produced, unlike already compact phone clips.
		out, err := exec.Command("docker", "run", "--rm", "-v", work+":/work",
			"--entrypoint", "ffmpeg", image, "-v", "error", "-y",
			"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=24",
			"-t", "2", "-c:v", "libx264", "-qp", "0", "-preset", "ultrafast",
			"-pix_fmt", "yuv420p", "/work/matrix.mp4").CombinedOutput()
		if err != nil {
			t.Fatalf("synthetic video fixture: %v: %s", err, out)
		}
		cfg := sharedDir(t)
		tasks := `tasks:
- name: small-video
  command: |
    ffmpeg -v error -y -i "{{.src_folder}}/{{.name}}.{{.extension}}" -c:v libx264 -preset fast -crf 30 -an "{{.dst_folder}}/{{.name}}.mp4"
  extensions: [mp4]
`
		if err := os.WriteFile(filepath.Join(cfg, "tasks.yaml"), []byte(tasks), 0o644); err != nil {
			t.Fatal(err)
		}
		_, proxy := startOptimizer(t, map[string]string{
			"IO_MODE": "proxy", "IO_TASKS_FILE": "/matrix/tasks.yaml",
			"IO_EXPERIMENTAL_RETIREMENT_SYNC": "true", "IO_PROXY_CONVERT_DOWNLOADS": "false",
		}, true, sharedDir(t)+":/undone", cfg+":/matrix:ro")
		sum := sha1Base64(t, src)
		original, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]string{"deviceAssetId": "matrix-video-1", "deviceId": "matrix-device"}
		status, first := u.upload(t, proxy, src, "matrix.mp4", fields)
		if status != http.StatusCreated || first["id"] == "" {
			t.Fatalf("initial video upload: HTTP %d", status)
		}
		id := first["id"]
		// The first successful response is treated as lost at the modeled
		// client boundary. Resend the same device identity and bytes.
		status, retry := u.upload(t, proxy, src, "matrix.mp4", fields)
		if status >= 300 || retry["id"] != id || len(u.live(t)) != 1 {
			t.Fatalf("committed upload retry created a duplicate: HTTP %d", status)
		}
		converted := retirementOriginal(t, u, immichURL, id)
		if len(converted) >= len(original) || bytes.Equal(original, converted) {
			t.Fatal("fixture did not establish smaller video")
		}
		u.waitReady(t, id)
		device := newRetirementClient(t, u)
		device.local = sum
		if !device.wait(t, proxy, func() bool {
			return device.has(id) && device.markers[id] != nil && len(device.matches(sum, false)) == 1
		}) {
			t.Fatal("original video checksum did not match active backup")
		}
		alias := device.matches(sum, false)[0]
		if alias == id || device.rows[id].Data["type"] != "VIDEO" ||
			!bytes.Equal(retirementOriginal(t, device.user, proxy, alias), converted) {
			t.Fatal("video alias did not address the stored video")
		}
		device.syncNow(t, proxy)
		if !slices.Equal(device.matches(sum, false), []string{alias}) {
			t.Fatal("video alias not stable across sync")
		}
		t.Logf("M02/M15: smaller video %d -> %d bytes, original checksum matches; committed upload retry reused asset", len(original), len(converted))

		status, second := other.upload(t, proxy, src, "matrix.mp4", fields)
		if status != http.StatusCreated || second["id"] == id || second["id"] == "" {
			t.Fatalf("same content in separate account did not get separate ID: HTTP %d", status)
		}
		otherID := second["id"]
		otherDevice := newRetirementClient(t, other)
		otherDevice.local = sum
		if !otherDevice.wait(t, proxy, func() bool {
			return otherDevice.has(otherID) && len(otherDevice.matches(sum, false)) == 1
		}) {
			t.Fatal("other account missing its own backup")
		}
		otherAlias := otherDevice.matches(sum, false)[0]
		if otherAlias == alias || otherDevice.has(id) || otherDevice.has(alias) {
			t.Fatal("alias crossed account boundary")
		}
		retirementDelete(t, u, id, true)
		if !device.wait(t, proxy, func() bool { return !device.has(id) && !device.has(alias) }) {
			t.Fatal("own video deletion not delivered")
		}
		otherDevice.syncNow(t, proxy)
		if !slices.Equal(otherDevice.matches(sum, false), []string{otherAlias}) ||
			len(otherDevice.candidates) != 0 || other.asset(t, otherID).IsTrashed {
			t.Fatal("own deletion affected other account")
		}
		t.Log("M16: same original bytes in separate accounts, no cross-account delete or alias")

		// Exercise normal no-gain policy through the proxy rather than
		// relying on the standalone encoder's output size.
		compacted := filepath.Join(work, "compact.mp4")
		if err := os.WriteFile(compacted, converted, 0o644); err != nil {
			t.Fatal(err)
		}
		bigCfg := sharedDir(t)
		bigTasks := `tasks:
- name: lossless-video
  command: |
    ffmpeg -v error -y -i "{{.src_folder}}/{{.name}}.{{.extension}}" -c:v libx264 -qp 0 -preset ultrafast -an "{{.dst_folder}}/{{.name}}.mp4"
  extensions: [mp4]
`
		if err := os.WriteFile(filepath.Join(bigCfg, "tasks.yaml"), []byte(bigTasks), 0o644); err != nil {
			t.Fatal(err)
		}
		_, keepProxy := startOptimizer(t, map[string]string{
			"IO_MODE": "proxy", "IO_TASKS_FILE": "/matrix/tasks.yaml",
			"IO_PROXY_CONVERT_DOWNLOADS": "false",
		}, true, sharedDir(t)+":/undone", bigCfg+":/matrix:ro")
		keepUser := newUser(t)
		status, kept := keepUser.upload(t, keepProxy, compacted, "compact.mp4", nil)
		if status != http.StatusCreated || kept["id"] == "" {
			t.Fatalf("no-gain video upload: HTTP %d", status)
		}
		if !bytes.Equal(retirementOriginal(t, keepUser, immichURL, kept["id"]), converted) {
			t.Fatal("larger conversion was stored instead of compact original")
		}
		ready := keepUser.waitReady(t, kept["id"])
		keepSum := sha1Base64(t, compacted)
		if ready.Checksum != keepSum {
			t.Fatalf("no-gain server checksum %q, want %q", ready.Checksum, keepSum)
		}
		direct := retirementFresh(t, keepUser, immichURL)
		if !slices.Equal(direct.matches(keepSum, false), []string{kept["id"]}) {
			t.Fatalf("direct no-gain backup matches %v, want %s", direct.matches(keepSum, false), kept["id"])
		}
		keepDevice := retirementFresh(t, keepUser, keepProxy)
		if !slices.Equal(keepDevice.matches(keepSum, false), []string{kept["id"]}) {
			t.Fatalf("proxy no-gain backup matches %v, want only %s; real row present=%t", keepDevice.matches(keepSum, false), kept["id"], keepDevice.has(kept["id"]))
		}
		t.Log("M02: no-gain conversion preserved original compact bytes and real checksum")
	})

	t.Run("second library conversion with a mobile session", func(t *testing.T) {
		u := newUser(t)
		original := u.add(t, "plain.jpg", nil)
		device := retirementReadySession(t, u, immichURL, "before first conversion", original.Checksum, original.ID)
		cfg, dir := sharedDir(t), sharedDir(t)
		tasks := `tasks:
- name: jpeg-xl
  command: cjxl --lossless_jpeg=1 -d 0 "{{.src_folder}}/{{.name}}.{{.extension}}" "{{.dst_folder}}/{{.name}}.jxl"
  extensions: [jpg, jpeg]
- name: jxl-again
  command: |
    djxl "{{.src_folder}}/{{.name}}.{{.extension}}" "{{.dst_folder}}/pixels.png" \
    && cjxl "{{.dst_folder}}/pixels.png" -q 40 "{{.dst_folder}}/{{.name}}.jxl" \
    && rm "{{.dst_folder}}/pixels.png"
  extensions: [jxl]
`
		if err := os.WriteFile(filepath.Join(cfg, "tasks.yaml"), []byte(tasks), 0o644); err != nil {
			t.Fatal(err)
		}
		env := map[string]string{"IO_TASKS_FILE": "/matrix/tasks.yaml"}
		code, out, log := runLibrary(t, u, dir, env, cfg+":/matrix:ro")
		first := replacedBy(log, original.ID)
		if code != 0 || first == "" {
			t.Fatalf("first library conversion (exit %d):\n%s", code, out)
		}
		_, proxy := startOptimizer(t, map[string]string{
			"IO_MODE": "proxy", "IO_EXPERIMENTAL_RETIREMENT_SYNC": "true",
			"IO_PROXY_CONVERT_UPLOADS": "false",
		}, true, dir+":/undone")
		if !device.wait(t, proxy, func() bool {
			return device.trashed(original.ID) && device.has(first) && len(device.matches(original.Checksum, false)) == 1
		}) || len(device.candidates) != 0 {
			t.Fatal("first conversion not safely synced")
		}
		u.tag(t, tagConvert, first)
		env["E2E_TAGS"] = "own"
		code, out, log = runLibrary(t, u, dir, env, cfg+":/matrix:ro")
		second := replacedBy(log, first)
		if code != 0 || second == "" || second == first {
			t.Fatalf("second library conversion (exit %d):\n%s", code, out)
		}
		control := retirementFresh(t, u, immichURL)
		if !control.trashed(first) || !control.trashed(original.ID) || !control.has(second) ||
			control.trashed(second) || u.marker(t, second)["versions.count"] != float64(3) {
			t.Fatal("direct control did not establish conversion chain")
		}
		before := device.savedACKs(t)
		if err := device.sync(t, proxy); err != nil {
			after := device.savedACKs(t)
			if before["AssetV2"] != after["AssetV2"] || len(device.candidates) != 0 {
				t.Fatal("incomplete modeled sync advanced asset checkpoint or selected deletion")
			}
			t.Log("GAP M19: second conversion completed on server but experimental mobile sync cannot complete")
			return
		}
		if len(device.candidates) != 0 || len(device.matches(original.Checksum, false)) != 1 {
			t.Fatal("second conversion lost active backup or selected local deletion")
		}
		t.Log("M19: repeated conversion synced safely in modeled client")
	})

	t.Run("verified replacement recovery with mobile session", func(t *testing.T) {
		u := newUser(t)
		original := u.add(t, "photo.jpg", nil)
		device := retirementReadySession(t, u, immichURL, "before interrupted conversion", original.Checksum, original.ID)
		dir := sharedDir(t)
		code, _, log := runLibrary(t, u, dir, nil)
		next := replacedBy(log, original.ID)
		if code != 0 || next == "" {
			t.Fatal("could not establish actual verified replacement")
		}
		control := retirementFresh(t, u, immichURL)
		marker := control.markers[next]
		lineage, ok := marker["library"].(map[string]any)
		if !ok || lineage["replaces"] != original.ID || !control.trashed(original.ID) {
			t.Fatal("completed replacement evidence not established")
		}
		// Reconstruct the durable state immediately after successful Trash
		// and before finalizing marker/journal, using real recorded evidence.
		lineage["state"] = "verified"
		must(t, u.key, http.MethodPut, "/assets/"+next+"/metadata", map[string]any{
			"items": []map[string]any{{"key": "immich-optimizer", "value": marker}},
		}, nil)
		recovery := sharedDir(t)
		var audit bytes.Buffer
		for _, entry := range log {
			if entry["asset"] == original.ID && entry["new_asset"] == next && entry["event"] == "verified" {
				if err := json.NewEncoder(&audit).Encode(entry); err != nil {
					t.Fatal(err)
				}
			}
		}
		if audit.Len() == 0 {
			t.Fatal("real verified audit entry not found")
		}
		if err := os.WriteFile(filepath.Join(recovery, "audit.log"), audit.Bytes(), 0o666); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(recovery, "audit.log"), 0o666); err != nil {
			t.Fatal(err)
		}
		code, _, log = runLibrary(t, u, recovery, map[string]string{"E2E_TAGS": "own"})
		if code != 0 || !contains(events(log, original.ID), "finalized") ||
			u.marker(t, next)["library.state"] != nil || u.asset(t, next).IsTrashed {
			t.Fatal("library recovery did not finalize verified replacement")
		}
		_, proxy := startOptimizer(t, map[string]string{
			"IO_MODE": "proxy", "IO_EXPERIMENTAL_RETIREMENT_SYNC": "true",
			"IO_PROXY_CONVERT_UPLOADS": "false",
		}, true, recovery+":/undone")
		if err := device.sync(t, proxy); err != nil {
			t.Log("GAP M18: verified replacement recovered on server but experimental mobile sync cannot complete")
			return
		}
		if len(device.candidates) != 0 || len(device.matches(original.Checksum, false)) != 1 {
			t.Fatal("recovered replacement lost backup or selected local deletion")
		}
		t.Log("M18: verified recovery safely synced")
	})
}
