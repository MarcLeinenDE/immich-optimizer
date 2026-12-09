//go:build e2e

package e2e

import (
	"path/filepath"
	"slices"
	"testing"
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
	t.Log("known gap G2: permanent delete after restore/retrash is still classified as retirement; active replacement retained")
}
