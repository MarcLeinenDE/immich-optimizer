//go:build e2e

package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestAndroidM08RemoteDeletionDisabled covers the proposed restricted
// operating mode with an unmodified native app and the existing research
// Library harness. It does not replace the opt-in M08 hard-fail check
// or establish stock-binary, iOS or general production safety.
func TestAndroidM08RemoteDeletionDisabled(t *testing.T) {
	if androidSerial == "" || adbPath == "" {
		t.Skip("needs the native Android emulator")
	}
	u := newUser(t)
	old := u.add(t, "photo.jpg", nil)
	control := u.add(t, "plain.jpg", nil)
	dir := sharedDir(t)
	_, proxy := startOptimizer(t, map[string]string{
		"IO_MODE": "proxy", "IO_EXPERIMENTAL_RETIREMENT_SYNC": "false",
		"IO_PROXY_CONVERT_UPLOADS": "false",
	}, true, dir+":/undone")
	p := setUpPhone(t, proxy, u, []string{"photo.jpg", "plain.jpg"})
	eventuallyRestarting(t, p, 3*time.Minute, "two original backups matched", func() bool {
		return p.queryInt(sqlRemote) == 2 && p.queryInt(sqlNotBackedUp) == 0 &&
			p.queryInt("select count(*) from local_asset_entity") == 2
	})
	originalPath := matrixPhotoPath(t, p, "photo.jpg")
	controlPath := matrixPhotoPath(t, p, "plain.jpg")
	// Grant MediaStore authority, but keep the native remote-delete setting
	// off. This isolates the setting from lack of OS permission.
	p.shell("cmd appops set " + immichApp + " MANAGE_MEDIA allow")
	assertOptOut := func() {
		t.Helper()
		if p.queryInt("select count(*) from store_entity where id=137 and int_value=1") != 0 {
			t.Fatal("M08 opt-out: remote deletion must remain disabled")
		}
	}
	assertOptOut()
	// Deliver a genuine unrelated server trash and restore; the local
	// file must survive with the setting off, despite OS permission.
	retirementDelete(t, u, control.ID, false)
	eventuallyRestarting(t, p, 2*time.Minute, "control remote trash delivered", func() bool {
		return matrixRemoteRow(p, control.ID, "is not null") == 1
	})
	p.restart()
	if !matrixPresent(p, controlPath) || !matrixPresent(p, originalPath) {
		t.Fatal("M08 opt-out: unrelated server trash removed local media")
	}
	retirementRestore(t, u, control.ID)
	eventuallyRestarting(t, p, 2*time.Minute, "control restored", func() bool {
		return matrixRemoteRow(p, control.ID, "is null") == 1
	})
	assertOptOut()

	// Only the target photo is converted; use the existing Library harness.
	// The experimental retirement stream is explicitly disabled.
	p.shell("am force-stop " + immichApp)
	u.tag(t, tagConvert, old.ID)
	eventually(t, time.Minute, "target tagged", func() bool { return contains(u.tags(t, old.ID), tagConvert) })
	code, _, log := runLibrary(t, u, dir, map[string]string{"E2E_TAGS": "own"})
	next := replacedBy(log, old.ID)
	if code != 0 || next == "" {
		t.Fatal("library conversion did not complete")
	}
	p.restart()
	eventuallyRestarting(t, p, 3*time.Minute, "technical trash and active alias delivered", func() bool {
		return matrixRemoteRow(p, old.ID, "is not null") == 1 && matrixRemoteRow(p, next, "is null") == 1 &&
			p.queryInt(sqlHidden+" and deleted_at is null") == 1
	})
	if !matrixPresent(p, originalPath) || !matrixPresent(p, controlPath) {
		t.Fatal("technical retirement deleted local media")
	}
	// M08: an explicit restore/retrash of the redundant physical
	// copy must not remove the phone's media while the verified
	// replacement remains active. Check actual bytes and MediaStore,
	// not just receipt of a rewritten sync event.
	originalSum := old.Checksum
	originalHex := fileSHA1(t, filepath.Join(mediaDir, "photo.jpg"))
	originalID := p.queryInt("select cast(id as integer) from local_asset_entity where checksum='" + originalSum + "'")
	if originalID <= 0 {
		t.Fatal("M08: original MediaStore ID missing")
	}
	assertOriginal := func(stage string) {
		t.Helper()
		assertOptOut()
		fields := strings.Fields(p.shell("sha1sum " + originalPath + " 2>/dev/null || true"))
		media := strings.TrimSpace(p.shell(fmt.Sprintf("content query --uri content://media/external/images/media/%d --projection _id:is_trashed:_data 2>&1 || true", originalID)))
		if len(fields) == 0 || fields[0] != originalHex || !strings.Contains(media, "is_trashed=0") || !matrixPresent(p, controlPath) {
			t.Fatalf("M08 %s: original or control not preserved; media=%s, hash=%v", stage, media, fields)
		}
		t.Logf("M08 %s: original hash and active MediaStore ID preserved: %s", stage, media)
	}
	assertOriginal("initial retirement")
	retirementRestore(t, u, old.ID)
	eventuallyRestarting(t, p, 2*time.Minute, "restored old copy and replacement active", func() bool {
		return matrixRemoteRow(p, old.ID, "is null") == 1 && matrixRemoteRow(p, next, "is null") == 1 &&
			p.queryInt(sqlHidden+" and deleted_at is null and checksum='"+originalSum+"'") == 1
	})
	assertOriginal("restore")
	retirementDelete(t, u, old.ID, false)
	eventuallyRestarting(t, p, 2*time.Minute, "redundant old copy retrash delivered", func() bool {
		return matrixRemoteRow(p, old.ID, "is not null") == 1 && matrixRemoteRow(p, next, "is null") == 1 &&
			p.queryInt(sqlHidden+" and deleted_at is null and checksum='"+originalSum+"'") == 1
	})
	assertOriginal("retrash")
	// Native local trash reconciliation also runs independently of the
	// remote stream. Exercise one ordinary app restart with the old
	// row still trashed, rather than purging it immediately.
	p.restart()
	for i := 0; i < 10; i++ {
		assertOriginal("restart with redundant copy in trash")
		time.Sleep(time.Second)
	}
	retirementDelete(t, u, old.ID, true)
	eventuallyRestarting(t, p, 2*time.Minute, "retired old row removed", func() bool {
		return p.queryInt("select count(*) from remote_asset_entity where id='"+old.ID+"'") == 0 &&
			matrixRemoteRow(p, next, "is null") == 1 &&
			p.queryInt(sqlHidden+" and deleted_at is null and checksum='"+originalSum+"'") == 1
	})
	assertOriginal("purge of redundant copy")
	if u.asset(t, next).IsTrashed || p.queryInt(sqlNotBackedUp) != 0 {
		t.Fatal("M08: active logical backup not preserved")
	}
	t.Log("M08: redundant restored copy deleted without removing local original; active backup retained")
}
