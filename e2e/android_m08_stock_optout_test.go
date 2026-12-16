//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestAndroidM08StockRemoteDeletionDisabled runs against the untouched upstream
// optimizer source and its own native Android/Library test harness. Only this
// test file is injected by CI. It covers opt-out, not opt-in or iOS.
func TestAndroidM08StockRemoteDeletionDisabled(t *testing.T) {
	if androidSerial == "" || adbPath == "" {
		t.Skip("needs the native Android emulator")
	}
	u := newUser(t)
	old := u.add(t, "photo.jpg", nil)
	control := u.add(t, "plain.jpg", nil)
	dir := sharedDir(t)
	name, proxy := startOptimizer(t, map[string]string{
		"IO_MODE":                  "proxy",
		"IO_PROXY_CONVERT_UPLOADS": "false",
	}, true, dir+":/undone")
	p := setUpPhone(t, proxy, u, []string{"photo.jpg", "plain.jpg"})
	eventuallyRestarting(t, p, 3*time.Minute, "two original backups matched", func() bool {
		return p.queryInt(sqlRemote) == 2 && p.queryInt(sqlNotBackedUp) == 0 &&
			p.queryInt("select count(*) from local_asset_entity") == 2
	})
	originalPath := stockM08MatrixPhotoPath(t, p, "photo.jpg")
	controlPath := stockM08MatrixPhotoPath(t, p, "plain.jpg")
	originalSum := old.Checksum
	originalHex := fileSHA1(t, filepath.Join(mediaDir, "photo.jpg"))
	originalID := p.queryInt("select cast(id as integer) from local_asset_entity where checksum='" + originalSum + "'")
	if originalID <= 0 {
		t.Fatal("M08: original MediaStore ID missing")
	}
	controlHex := fileSHA1(t, filepath.Join(mediaDir, "plain.jpg"))
	controlID := p.queryInt("select cast(id as integer) from local_asset_entity where checksum='" + control.Checksum + "'")
	if controlID <= 0 || controlID == originalID {
		t.Fatal("M08 opt-out: invalid independent control MediaStore ID")
	}
	// Grant MediaStore authority, but keep the native remote-delete setting
	// off. This isolates the setting from lack of OS permission.
	p.shell("cmd appops set " + immichApp + " MANAGE_MEDIA allow")
	assertOptOut := func() {
		t.Helper()
		if !strings.Contains(p.shell("cmd appops get "+immichApp+" MANAGE_MEDIA"), "MANAGE_MEDIA: allow") {
			t.Fatal("M08 opt-out: MediaStore permission not granted")
		}
		if p.queryInt("select count(*) from store_entity where id=137 and int_value=1") != 0 {
			t.Fatal("M08 opt-out: remote deletion must remain disabled")
		}
	}
	assertFile := func(stage, path, wantHex string, id int) {
		t.Helper()
		fields := strings.Fields(p.shell("sha1sum " + path + " 2>/dev/null || true"))
		media := strings.TrimSpace(p.shell(fmt.Sprintf("content query --uri content://media/external/images/media/%d --projection _id:is_trashed:_data 2>&1 || true", id)))
		if len(fields) == 0 || fields[0] != wantHex || !strings.Contains(media, "is_trashed=0") {
			t.Fatalf("M08 opt-out %s: local fixture not preserved; media=%s, hash=%v", stage, media, fields)
		}
	}
	assertOriginal := func(stage string) {
		t.Helper()
		assertOptOut()
		assertFile(stage, originalPath, originalHex, originalID)
		assertFile(stage, controlPath, controlHex, controlID)
	}
	assertOriginal("baseline")
	// Deliver a genuine unrelated server trash and restore; the local
	// file must survive with the setting off, despite OS permission.
	stockM08RetirementDelete(t, u, control.ID, false)
	eventuallyRestarting(t, p, 2*time.Minute, "control remote trash delivered", func() bool {
		return stockM08MatrixRemoteRow(p, control.ID, "is not null") == 1
	})
	p.restart()
	assertOriginal("control trash and restart")
	stockM08RetirementRestore(t, u, control.ID)
	eventuallyRestarting(t, p, 2*time.Minute, "control restored", func() bool {
		return stockM08MatrixRemoteRow(p, control.ID, "is null") == 1
	})
	assertOriginal("control restored")

	// Only the target photo is converted using the stock Library harness.
	p.shell("am force-stop " + immichApp)
	u.tag(t, tagConvert, old.ID)
	eventually(t, time.Minute, "target tagged", func() bool { return contains(u.tags(t, old.ID), tagConvert) })
	code, _, log := runLibrary(t, u, dir, map[string]string{"E2E_TAGS": "own"})
	next := replacedBy(log, old.ID)
	if code != 0 || next == "" || next == old.ID {
		t.Fatal("library conversion did not complete")
	}
	converted := u.asset(t, next)
	if converted.IsTrashed || converted.OriginalMimeType != "image/jxl" || converted.Checksum == old.Checksum || converted.ExifInfo.Size <= 0 || converted.ExifInfo.Size >= old.ExifInfo.Size {
		t.Fatalf("expected a smaller active JXL replacement, got %+v", converted)
	}
	t.Logf("stock conversion: %d -> %d bytes", old.ExifInfo.Size, converted.ExifInfo.Size)
	p.restart()
	eventuallyRestarting(t, p, 3*time.Minute, "technical trash and active alias delivered", func() bool {
		return stockM08MatrixRemoteRow(p, old.ID, "is not null") == 1 && stockM08MatrixRemoteRow(p, next, "is null") == 1 &&
			p.queryInt(sqlHidden+" and deleted_at is null") == 1
	})
	// M08: an explicit restore/retrash of the redundant physical
	// copy must not remove the phone's media while the verified
	// replacement remains active. Check actual bytes and MediaStore,
	// not just receipt of a rewritten sync event.
	assertOriginal("initial retirement")
	stockM08RetirementRestore(t, u, old.ID)
	eventuallyRestarting(t, p, 2*time.Minute, "restored old copy and replacement active", func() bool {
		return stockM08MatrixRemoteRow(p, old.ID, "is null") == 1 && stockM08MatrixRemoteRow(p, next, "is null") == 1 &&
			p.queryInt(sqlHidden+" and deleted_at is null and checksum='"+originalSum+"'") == 1
	})
	assertOriginal("restore")
	stockM08RetirementDelete(t, u, old.ID, false)
	eventuallyRestarting(t, p, 2*time.Minute, "redundant old copy retrash delivered", func() bool {
		return stockM08MatrixRemoteRow(p, old.ID, "is not null") == 1 && stockM08MatrixRemoteRow(p, next, "is null") == 1 &&
			p.queryInt(sqlHidden+" and deleted_at is null and checksum='"+originalSum+"'") == 1
	})
	assertOriginal("retrash")
	// Native local trash reconciliation also runs independently of the
	// remote stream. Exercise one ordinary app restart with the old
	// row still trashed, rather than purging it immediately.
	p.restart()
	for i := 0; i < 10; i++ {
		time.Sleep(time.Second)
		assertOriginal("restart with redundant copy in trash")
	}
	stockM08RetirementDelete(t, u, old.ID, true)
	eventuallyRestarting(t, p, 2*time.Minute, "retired old row removed", func() bool {
		return p.queryInt("select count(*) from remote_asset_entity where id='"+old.ID+"'") == 0 &&
			stockM08MatrixRemoteRow(p, next, "is null") == 1 &&
			p.queryInt(sqlHidden+" and deleted_at is null and checksum='"+originalSum+"'") == 1
	})
	p.restart()
	assertOriginal("purge of redundant copy and restart")
	if u.asset(t, next).IsTrashed || p.queryInt(sqlNotBackedUp) != 0 || received(t, name) != 0 || len(u.live(t)) != 2 {
		t.Fatal("M08: active logical backup not preserved")
	}
	t.Log("M08 stock opt-out: redundant restored copy deleted without removing local original; active backup retained")
}

func stockM08MatrixPhotoPath(t *testing.T, p phone, name string) string {
	t.Helper()
	path := strings.TrimSpace(p.shell("find /sdcard/DCIM -type f -name " + name))
	if !strings.HasPrefix(path, "/sdcard/DCIM/io") || strings.ContainsAny(path, "\n\r ;'") {
		t.Fatal("expected exactly one isolated emulator fixture path")
	}
	return path
}

func stockM08MatrixRemoteRow(p phone, id, state string) int {
	return p.queryInt("select count(*) from remote_asset_entity where id='" + id + "' and deleted_at " + state)
}

func stockM08RetirementDelete(t *testing.T, u *user, id string, force bool) {
	t.Helper()
	must(t, u.key, http.MethodDelete, "/assets", map[string]any{"ids": []string{id}, "force": force}, nil)
}

func stockM08RetirementRestore(t *testing.T, u *user, id string) {
	t.Helper()
	must(t, u.key, http.MethodPost, "/trash/restore/assets", map[string]any{"ids": []string{id}}, nil)
}
