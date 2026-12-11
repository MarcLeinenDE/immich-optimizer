//go:build e2e

package e2e

import (
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Diagnose the generation gap with actual Immich upserts and delete audit
// events. This is an expected-gap test, not approval of the current
// classification. No actual local files are removed by the client model.
func TestRetirementSyncRestoreGeneration(t *testing.T) {
	u := newUser(t)
	path, _, sum, _ := syntheticPNG(t)
	_, old := retirementFixtureUpload(t, u, immichURL, path)
	online := retirementReadySession(t, u, immichURL, "restore observer", sum, old)
	offline := retirementReadySession(t, u, immichURL, "offline during restore", sum, old)
	control := retirementReadySession(t, u, immichURL, "direct generation control", sum, old)
	if u.waitReady(t, old).Thumbhash == nil {
		t.Fatal("original not ready for conversion")
	}

	// Run library once, then stop it. A restored file must not be retired
	// by a second optimizer pass while we measure the user's actions.
	dir := sharedDir(t)
	code, _, log := runLibrary(t, u, dir, nil)
	next := replacedBy(log, old)
	if code != 0 || next == "" || next == old {
		t.Fatalf("single library replacement not established (exit %d)", code)
	}
	name, proxy := startOptimizer(t, map[string]string{
		"IO_MODE": "proxy", "IO_EXPERIMENTAL_RETIREMENT_SYNC": "true",
		"IO_PROXY_CONVERT_UPLOADS": "false", "IO_PROXY_CONVERT_DOWNLOADS": "false",
	}, true, dir+":/undone")

	for _, device := range []*retirementClient{online, offline} {
		if !device.wait(t, proxy, func() bool {
			return device.has(old) && device.trashed(old) && device.has(next) && !device.trashed(next) &&
				len(device.matches(sum, false)) == 1 && device.markers[next] != nil
		}) {
			t.Fatal("initial technical retirement not delivered")
		}
		if len(device.candidates) != 0 || !slices.Contains(device.rewrites, retirementEvent{"trash", old}) {
			t.Fatal("initial technical retirement did not protect the local original")
		}
	}
	first, ok := online.rows[old].Data["deletedAt"].(string)
	if !ok || first == "" || offline.rows[old].Data["deletedAt"] != first {
		t.Fatal("clients did not observe the same initial trash generation")
	}
	active := online.matches(sum, false)
	if len(active) != 1 || active[0] == old || active[0] == next || !slices.Equal(offline.matches(sum, false), active) {
		t.Fatal("expected a single active original-checksum alias")
	}
	t.Log("G1: technical retirement protected both clients, successor active")

	// Direct server control sees the same first trash generation, then
	// the explicit restore. Only the online proxy client sees the restore.
	if !control.wait(t, immichURL, func() bool {
		return control.has(old) && control.rows[old].Data["deletedAt"] == first
	}) {
		t.Fatal("direct control did not see first trash generation")
	}
	// The public asset endpoint exposes a general modification time, not
	// the deletion generation. A benign edit while still in the same
	// trash generation must not be interpreted as a restore/retrash.
	var before, after map[string]any
	must(t, u.key, http.MethodGet, "/assets/"+old, nil, &before)
	updated, ok := before["updatedAt"].(string)
	if !ok || updated == "" || before["isTrashed"] != true {
		t.Fatal("missing initial public asset snapshot")
	}
	if _, present := before["deletedAt"]; present {
		t.Fatal("public asset response unexpectedly exposes deletedAt; reassess generation strategy")
	}
	must(t, u.key, http.MethodPut, "/assets/"+old, map[string]any{"isFavorite": true}, nil)
	eventually(t, 30*time.Second, "benign edit changes asset updatedAt", func() bool {
		must(t, u.key, http.MethodGet, "/assets/"+old, nil, &after)
		return after["isFavorite"] == true && after["updatedAt"] != updated
	})
	if after["isTrashed"] != true || after["checksum"] != before["checksum"] || after["ownerId"] != before["ownerId"] {
		t.Fatal("benign edit altered trash state, checksum or ownership")
	}
	if !control.wait(t, immichURL, func() bool {
		return control.rows[old].Data["isFavorite"] == true
	}) || control.rows[old].Data["deletedAt"] != first {
		t.Fatal("benign edit changed the actual trash generation")
	}
	if !online.wait(t, proxy, func() bool {
		return online.rows[old].Data["isFavorite"] == true
	}) || online.rows[old].Data["deletedAt"] != first || len(online.candidates) != 0 {
		t.Fatal("benign edit did not preserve the technical retirement")
	}
	t.Log("G3 evidence: public updatedAt changed without a new deletedAt generation")

	retirementRestore(t, u, old)
	if !online.wait(t, proxy, func() bool { return online.has(old) && !online.trashed(old) }) ||
		!control.wait(t, immichURL, func() bool { return control.has(old) && !control.trashed(old) }) {
		t.Fatal("explicit restore not observed")
	}
	if offline.rows[old].Data["deletedAt"] != first || !slices.Contains(online.matches(sum, false), old) ||
		!slices.Contains(online.matches(sum, false), active[0]) {
		t.Fatal("fixture did not distinguish restored online and stale offline states")
	}
	t.Log("G2: direct and online clients observed restore, offline client retained first generation")

	// Restart the proxy to rule out in-memory observations of the restore.
	proxy = retirementRestart(t, name)
	for _, device := range []*retirementClient{online, offline, control} {
		device.candidates = nil
		device.rewrites = nil
	}
	retirementDelete(t, u, old, false)
	if !control.wait(t, immichURL, func() bool {
		since, ok := control.rows[old].Data["deletedAt"].(string)
		return ok && since != "" && since != first
	}) {
		t.Fatal("direct server did not expose a distinct second trash generation")
	}
	second := control.rows[old].Data["deletedAt"].(string)
	if !slices.Contains(control.candidates, retirementEvent{"trash", old}) {
		t.Fatal("direct control did not expose native own-trash semantics")
	}
	for _, device := range []*retirementClient{online, offline} {
		if !device.wait(t, proxy, func() bool {
			return device.has(old) && device.rows[old].Data["deletedAt"] == second
		}) {
			t.Fatal("second trash generation did not reach proxy client")
		}
		// Current prototype erroneously reuses historical evidence. Keep
		// this assertion explicit until the generation policy is fixed.
		if len(device.candidates) != 0 || !slices.Contains(device.rewrites, retirementEvent{"trash", old}) ||
			!slices.Equal(device.matches(sum, false), active) || !device.checkpoint(t, "AssetV2") {
			t.Fatal("expected generation ambiguity not reproduced")
		}
	}
	if replacedBy(readLog(t, filepath.Join(dir, "audit.log")), old) != next ||
		u.asset(t, next).IsTrashed {
		t.Fatal("replacement evidence or successor changed during restore/retrash")
	}
	t.Log("known gap G1/G2: second trash has a different deletedAt, but both proxy clients still receive retirement semantics")

	// A later permanent delete carries only the old ID and its audit ACK.
	// Keep the verified replacement alive: the old proof is still reused.
	for _, device := range []*retirementClient{online, offline, control} {
		device.candidates = nil
		device.rewrites = nil
	}
	retirementDelete(t, u, old, true)
	if !control.wait(t, immichURL, func() bool { return !control.has(old) }) ||
		!slices.Contains(control.candidates, retirementEvent{"purge", old}) {
		t.Fatal("direct control did not observe own purge of restored/retrashed original")
	}
	// The genuine terminal audit payload cannot tell either client
	// which trash generation led to permanent deletion.
	var ownDelete bool
	for _, event := range control.last {
		if event.Type == "AssetDeleteV1" && event.Data["assetId"] == old {
			if len(event.Data) != 1 {
				t.Fatal("delete payload changed; reassess generation observability")
			}
			ownDelete = true
		}
	}
	if !ownDelete {
		t.Fatal("direct own-delete payload not found")
	}
	t.Log("G3 evidence: permanent delete payload has assetId only, no deletion generation")
	for _, device := range []*retirementClient{online, offline} {
		if !device.wait(t, proxy, func() bool { return !device.has(old) }) ||
			!slices.Contains(device.rewrites, retirementEvent{"purge", old}) || len(device.candidates) != 0 ||
			!slices.Equal(device.matches(sum, false), active) || !device.checkpoint(t, "AssetDeleteV1") {
			t.Fatal("expected historical-proof reuse on purge not reproduced")
		}
		device.syncNow(t, proxy)
		if len(device.candidates) != 0 || !slices.Equal(device.matches(sum, false), active) {
			t.Fatal("repeat sync changed the protected backup")
		}
	}
	t.Log("G2 evidence: redundant old copy removed; active replacement retained")

	// Distinguish the old physical copy from deletion of the logical
	// backup itself. This is a proposed policy check, not proof of the
	// native phone's independent local trash reconciliation.
	for _, device := range []*retirementClient{online, offline} {
		device.candidates = nil
		device.rewrites = nil
	}
	retirementDelete(t, u, next, false)
	for _, device := range []*retirementClient{online, offline} {
		if !device.wait(t, proxy, func() bool { return device.trashed(next) && device.trashed(active[0]) }) ||
			!slices.Contains(device.candidates, retirementEvent{"trash", active[0]}) ||
			len(device.matches(sum, false)) != 0 {
			t.Fatal("deletion of the logical backup did not retain native own-trash semantics")
		}
	}
	t.Log("M08: logical replacement trash remains an own-trash event for both modeled devices")
}
