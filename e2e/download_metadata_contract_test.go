//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
)

// TestDownloadMetadataContract uses native custom metadata as a storage
// experiment, not as authorization to suppress an upload. Each test user
// and asset belongs to the disposable Immich instance.
func TestDownloadMetadataContract(t *testing.T) {
	u, other := newUser(t), newUser(t)
	env := map[string]string{"IO_MODE": "proxy", "IO_TASKS_FILE": "/cfg/profile1/tasks.yaml"}
	_, proxy := startOptimizer(t, env, true, sharedDir(t)+":/undone")
	status, out := u.upload(t, proxy, filepath.Join(mediaDir, "photo.jpg"), "photo.jpg", nil)
	if status != http.StatusCreated {
		t.Fatalf("initial upload: %d %v", status, out)
	}
	a := u.waitReady(t, out["id"])
	before := u.marker(t, a.ID)
	if a.OriginalMimeType != "image/jxl" || before == nil {
		t.Fatal("expected converted asset and original optimizer marker")
	}
	getBytes := func(base string) []byte {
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
			t.Fatalf("download: %d %v", resp.StatusCode, err)
		}
		return data
	}
	stored, emitted := getBytes(immichURL), getBytes(proxy)
	bsum, csum := sha1.Sum(stored), sha1.Sum(emitted)
	if base64.StdEncoding.EncodeToString(bsum[:]) != a.Checksum || bsum == csum {
		t.Fatal("fixture did not produce an independent compatible download")
	}
	digest := sha256.Sum256(emitted)
	key := "immich-optimizer-download-" + hex.EncodeToString(digest[:])
	// A second independent key is a storage isolation probe, not a second
	// proven derivative. It must not be used by any production resolver.
	probeKey := "immich-optimizer-download-contract-probe"
	record := map[string]any{"v": float64(1), "sha256": hex.EncodeToString(digest[:]), "sha1": hex.EncodeToString(csum[:]), "storedSha1": hex.EncodeToString(bsum[:]), "size": float64(len(emitted))}
	probe := map[string]any{"probe": true}
	endpoint := "/assets/" + a.ID + "/metadata"

	// The native ACK boundary is crossed before the custom record is written.
	settle(t, u, immichURL)
	put := func(auth [2]string, k string, value map[string]any) int {
		t.Helper()
		return call(t, auth, http.MethodPut, endpoint, map[string]any{"items": []map[string]any{{"key": k, "value": value}}}, nil)
	}
	read := func(base string, auth [2]string, k string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, base+"/api"+endpoint+"/"+k, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(auth[0], auth[1])
		resp, err := httpc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result struct {
			Value map[string]any `json:"value"`
		}
		if resp.StatusCode == http.StatusOK {
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
		}
		return resp.StatusCode, result.Value
	}
	if status := put(u.key, key, record); status != http.StatusOK {
		t.Fatalf("metadata write: %d", status)
	}
	if status := put(u.key, probeKey, probe); status != http.StatusOK {
		t.Fatalf("independent key write: %d", status)
	}
	_, cold := startOptimizer(t, env, true, sharedDir(t)+":/undone")
	for _, base := range []string{immichURL, proxy, cold} {
		if status, got := read(base, u.key, key); status != http.StatusOK || !reflect.DeepEqual(got, record) {
			t.Fatalf("record read via independent instance: %d %v", status, got)
		}
		if status, got := read(base, u.key, probeKey); status != http.StatusOK || !reflect.DeepEqual(got, probe) {
			t.Fatalf("independent key read: %d %v", status, got)
		}
	}
	t.Log("custom keys persisted and were readable through a cold proxy")

	// Normal users cannot modify another account's records. An upload-only
	// API key is also insufficient for native metadata access.
	var limited struct {
		Secret string `json:"secret"`
	}
	must(t, u.session, http.MethodPost, "/api-keys", map[string]any{"name": "upload-only", "permissions": []string{"asset.upload"}}, &limited)
	if limited.Secret == "" {
		t.Fatal("no limited API key")
	}
	for _, auth := range [][2]string{other.key, {"x-api-key", limited.Secret}} {
		if status, _ := read(cold, auth, key); status != http.StatusUnauthorized && status != http.StatusForbidden && status != http.StatusBadRequest && status != http.StatusNotFound {
			t.Fatalf("restricted read: unexpected %d", status)
		}
		if status := put(auth, key, probe); status != http.StatusUnauthorized && status != http.StatusForbidden && status != http.StatusBadRequest && status != http.StatusNotFound {
			t.Fatalf("restricted write: unexpected %d", status)
		}
	}
	if status, got := read(cold, u.key, key); status != http.StatusOK || !reflect.DeepEqual(got, record) {
		t.Fatal("restricted access changed owner record")
	}
	t.Log("foreign account and upload-only key cannot read or write alias")

	// Native sync carries custom metadata, but the stock proxy must not
	// synthesize another hidden checksum from this independent record.
	lines := syncThrough(t, u, cold)
	found := false
	for _, line := range lines {
		if line.Type == "AssetMetadataV1" && line.Data["assetId"] == a.ID && line.Data["key"] == key {
			found = reflect.DeepEqual(line.Data["value"], record)
		}
		if line.Type == "AssetV2" && line.Data["checksum"] == base64.StdEncoding.EncodeToString(csum[:]) {
			t.Fatal("stock proxy unexpectedly projected download alias")
		}
	}
	if !found {
		t.Fatal("custom record not found in incremental native sync")
	}
	ackAll(t, u, cold, lines)
	for _, line := range syncThrough(t, other, cold) {
		if line.Type == "AssetMetadataV1" && line.Data["assetId"] == a.ID && line.Data["key"] == key {
			t.Fatal("foreign metadata in another user's sync")
		}
	}
	t.Log("native incremental sync delivers custom metadata only to owner")

	// Search by actual file checksum still cannot find a derivative stored
	// only as metadata. Do not confuse /search/metadata with JSON-key search.
	var search struct {
		Assets struct {
			Items []asset `json:"items"`
		} `json:"assets"`
	}
	must(t, u.key, http.MethodPost, "/search/metadata", map[string]any{"checksum": hex.EncodeToString(csum[:]), "size": 20}, &search)
	if len(search.Assets.Items) != 0 {
		t.Fatal("download checksum unexpectedly matched a stored file")
	}
	t.Log("native checksum search does not index custom download hash")

	// Delete just the storage probe. The actual record and stock marker
	// must survive, and the original media bytes must not change.
	must(t, u.key, http.MethodDelete, endpoint+"/"+probeKey, nil, nil)
	if status, _ := read(cold, u.key, probeKey); status != http.StatusBadRequest && status != http.StatusNotFound {
		t.Fatalf("deleted key still available: %d", status)
	}
	if status, got := read(cold, u.key, key); status != http.StatusOK || !reflect.DeepEqual(got, record) {
		t.Fatal("deleting independent key damaged the record")
	}
	current := u.asset(t, a.ID)
	if current.IsTrashed || current.Checksum != a.Checksum || !reflect.DeepEqual(before, u.marker(t, a.ID)) || !bytes.Equal(stored, getBytes(immichURL)) || len(u.live(t)) != 1 {
		t.Fatal("custom metadata changed original asset or marker")
	}
	t.Log("download metadata contract checks passed")
}
