//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These are baseline acceptance tests of the current experimental proxy,
// not changes to production code. Only synthetic/sample media on the
// disposable CI emulator may be edited or deleted.
func matrixPhotoPath(t *testing.T, p phone, name string) string {
	t.Helper()
	path := strings.TrimSpace(p.shell("find /sdcard/DCIM -type f -name " + name))
	if !strings.HasPrefix(path, "/sdcard/DCIM/io") || strings.ContainsAny(path, "\n\r ;'") {
		t.Fatal("expected exactly one isolated emulator fixture path")
	}
	return path
}

func matrixPresent(p phone, path string) bool {
	return strings.TrimSpace(p.shell("test -f "+path+" && echo present || echo absent")) == "present"
}

func matrixOverwrite(t *testing.T, p phone, path string) {
	t.Helper()
	p.adb("push", filepath.Join(mediaDir, "plain.jpg"), path)
	p.shell("touch " + path)
	p.shell("am broadcast -a android.intent.action.MEDIA_SCANNER_SCAN_FILE -d file://" + path)
}

// Immich v3.4.2 uses StoreKey.manageLocalMediaAndroid (137) and
// MediaStore.canManageMedia. Set only that opt-in in the stopped app's
// disposable database; the actual native app and media operations are
// unmodified. The own-trash/restore positive control must prove permission.
func matrixEnableRemoteDeletion(t *testing.T, p phone) {
	t.Helper()
	p.shell("am force-stop " + immichApp)
	p.shell("sqlite3 " + appDB + " 'insert into store_entity(id,int_value) values(137,1) on conflict(id) do update set int_value=1'")
	p.shell("cmd appops set " + immichApp + " MANAGE_MEDIA allow")
	if p.queryInt("select int_value from store_entity where id=137") != 1 {
		t.Fatal("remote-deletion opt-in not configured in emulator")
	}
	p.restart()
}

func matrixRemoteRow(p phone, id, state string) int {
	return p.queryInt("select count(*) from remote_asset_entity where id='" + id + "' and deleted_at " + state)
}

func TestAndroidSyncMatrix(t *testing.T) {
	if androidSerial == "" || adbPath == "" {
		t.Skip("needs the native Android emulator")
	}
	t.Run("overwrite same photo during proxy outage and back up edited version", func(t *testing.T) {
		u := newUser(t)
		port := freePort(t)
		name, proxy := startOptimizerOn(t, map[string]string{
			"IO_MODE": "proxy", "IO_EXPERIMENTAL_RETIREMENT_SYNC": "true",
		}, true, port, sharedDir(t)+":/undone")
		p := setUpPhone(t, proxy, u, []string{"photo.jpg"})
		oldSum := sha1Base64(t, filepath.Join(mediaDir, "photo.jpg"))
		newSum := sha1Base64(t, filepath.Join(mediaDir, "plain.jpg"))
		eventually(t, 3*time.Minute, "original backed up", func() bool {
			return p.queryInt(sqlNotBackedUp) == 0 && p.queryInt(sqlHidden) == 1 &&
				p.queryInt("select count(*) from local_asset_entity where checksum='"+oldSum+"'") == 1
		})
		old := u.assetOf(t, "photo.jpg")
		path := matrixPhotoPath(t, p, "photo.jpg")
		localID := p.queryInt("select cast(id as integer) from local_asset_entity where name='photo.jpg'")
		if localID <= 0 {
			t.Fatal("could not establish original MediaStore ID")
		}

		// Stop only the proxy, not the isolated Immich server. This is a
		// deterministic endpoint outage, not a physical radio handover.
		p.shell("am force-stop " + immichApp)
		if err := exec.Command("docker", "stop", "-t", "10", name).Run(); err != nil {
			t.Fatal(err)
		}
		matrixOverwrite(t, p, path)
		p.launch()
		time.Sleep(15 * time.Second)
		if !matrixPresent(p, path) || len(u.live(t)) != 1 {
			t.Fatal("edited fixture lost or unexpectedly backed up during outage")
		}
		if err := exec.Command("docker", "start", name).Run(); err != nil {
			t.Fatal(err)
		}
		if got := waitOptimizerProxy(t, name); got != proxy {
			t.Fatal("fixed-port proxy did not recover at the original endpoint")
		}
		p.restart()
		eventuallyRestarting(t, p, 4*time.Minute, "changed bytes backed up with new checksum", func() bool {
			return p.queryInt("select count(*) from local_asset_entity where name='photo.jpg' and checksum='"+newSum+"'") == 1 &&
				p.queryInt(sqlNotBackedUp) == 0 && p.queryInt(sqlHidden) == 2 && len(u.live(t)) == 2
		})
		if got := p.queryInt("select cast(id as integer) from local_asset_entity where name='photo.jpg'"); got != localID {
			t.Fatalf("fixture was not an in-place edit: local ID %d became %d", localID, got)
		}
		next := u.assetOf(t, "plain.jpg")
		if next == old {
			t.Fatal("edited bytes did not acquire their own real asset")
		}
		eventually(t, time.Minute, "edited and earlier asset stacked", func() bool {
			a, b := u.asset(t, old), u.asset(t, next)
			return a.Stack != nil && b.Stack != nil && a.Stack.ID == b.Stack.ID
		})
		p.restart()
		time.Sleep(15 * time.Second)
		if len(u.live(t)) != 2 || p.queryInt(sqlNotBackedUp) != 0 {
			t.Fatal("repeat sync lost or duplicated a version")
		}
		matrixEnableRemoteDeletion(t, p)
		retirementDelete(t, u, old, false)
		eventuallyRestarting(t, p, 2*time.Minute, "old server version in trash", func() bool {
			return matrixRemoteRow(p, old, "is not null") == 1
		})
		if !matrixPresent(p, path) || p.queryInt("select count(*) from local_asset_entity where checksum='"+newSum+"'") != 1 {
			t.Fatal("deletion of old version removed the newer local edit")
		}
		t.Log("M09/M10: in-place edit, outage recovery, version stack and older version deletion verified")
		// Model a different app deleting the file: remove exactly the
		// validated fixture path, then ask MediaStore to scan it. The
		// previous content-delete command alone did not establish that
		// the file was actually deleted.
		p.shell("am force-stop " + immichApp)
		p.shell("rm -- " + path)
		if matrixPresent(p, path) {
			t.Fatal("fixture setup: external file removal did not occur")
		}
		p.shell("am broadcast -a android.intent.action.MEDIA_SCANNER_SCAN_FILE -d file://" + path)
		// Explicitly remove the stale index row if still present, now
		// that file absence has been independently established.
		p.shell(fmt.Sprintf("content delete --uri content://media/external/images/media/%d", localID))
		p.restart()
		eventuallyRestarting(t, p, 2*time.Minute, "external local deletion discovered", func() bool {
			return p.queryInt("select count(*) from local_asset_entity where name='photo.jpg'") == 0
		})
		if matrixPresent(p, path) || u.asset(t, next).IsTrashed {
			t.Fatal("external local deletion removed the server backup")
		}
		t.Log("M11: external local deletion observed, server backup retained")
	})

	t.Run("native opt-in protects technical replacement but follows intentional deletion", func(t *testing.T) {
		u := newUser(t)
		old := u.add(t, "photo.jpg", nil)
		control := u.add(t, "plain.jpg", nil)
		dir := sharedDir(t)
		_, proxy := startOptimizer(t, map[string]string{
			"IO_MODE": "proxy", "IO_EXPERIMENTAL_RETIREMENT_SYNC": "true",
			"IO_PROXY_CONVERT_UPLOADS": "false",
		}, true, dir+":/undone")
		p := setUpPhone(t, proxy, u, []string{"photo.jpg", "plain.jpg"})
		eventuallyRestarting(t, p, 3*time.Minute, "two original backups matched", func() bool {
			return p.queryInt(sqlRemote) == 2 && p.queryInt(sqlNotBackedUp) == 0 &&
				p.queryInt("select count(*) from local_asset_entity") == 2
		})
		originalPath := matrixPhotoPath(t, p, "photo.jpg")
		controlPath := matrixPhotoPath(t, p, "plain.jpg")
		matrixEnableRemoteDeletion(t, p)
		// A genuine own-trash is a positive control for actual permission,
		// not merely an assertion about a synthetic DB setting.
		retirementDelete(t, u, control.ID, false)
		eventuallyRestarting(t, p, 2*time.Minute, "native control file moved to trash", func() bool {
			return matrixRemoteRow(p, control.ID, "is not null") == 1 && !matrixPresent(p, controlPath)
		})
		retirementRestore(t, u, control.ID)
		eventuallyRestarting(t, p, 2*time.Minute, "native control file restored", func() bool {
			return matrixRemoteRow(p, control.ID, "is null") == 1 && matrixPresent(p, controlPath)
		})
		if !matrixPresent(p, originalPath) {
			t.Fatal("unrelated control deletion affected original")
		}

		// Only the target photo is converted. Use the same durable journal
		// for the one-shot library process and the opt-in proxy.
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
		matrixRestorePurge(t, p, u, next, old.Checksum, originalPath, control.ID, controlPath, true)
	})

	// The native restore/purge limitation was reproduced directly and
	// through the optimizer. Keep the failing diagnostic opt-in.
	t.Run("direct Immich restore and purge control", func(t *testing.T) {
		if os.Getenv("E2E_M06_REPRODUCE") != "1" {
			t.Skip("known Immich v3.4.2 restore/purge limitation; set E2E_M06_REPRODUCE=1 to reproduce")
		}
		u := newUser(t)
		original := u.add(t, "photo.jpg", nil)
		control := u.add(t, "plain.jpg", nil)
		p := setUpPhone(t, immichURL, u, []string{"photo.jpg", "plain.jpg"})
		eventuallyRestarting(t, p, 3*time.Minute, "direct original backups matched", func() bool {
			return p.queryInt(sqlRemote) == 2 && p.queryInt(sqlNotBackedUp) == 0 &&
				p.queryInt("select count(*) from local_asset_entity") == 2
		})
		originalPath := matrixPhotoPath(t, p, "photo.jpg")
		controlPath := matrixPhotoPath(t, p, "plain.jpg")
		matrixEnableRemoteDeletion(t, p)
		// Same permission/restore positive control as the proxy case.
		retirementDelete(t, u, control.ID, false)
		eventuallyRestarting(t, p, 2*time.Minute, "direct control file moved to trash", func() bool {
			return matrixRemoteRow(p, control.ID, "is not null") == 1 && !matrixPresent(p, controlPath)
		})
		retirementRestore(t, u, control.ID)
		eventuallyRestarting(t, p, 2*time.Minute, "direct control file restored", func() bool {
			return matrixRemoteRow(p, control.ID, "is null") == 1 && matrixPresent(p, controlPath)
		})
		matrixRestorePurge(t, p, u, original.ID, original.Checksum, originalPath, control.ID, controlPath, false)
	})

	// The native client limitation has been reproduced both directly and
	// through the optimizer. Test the recommended operating mode by default;
	// retain the known-failing diagnostic explicitly, without rerunning it
	// during every ordinary CI.
	t.Run("remote deletion disabled preserves offline edit", func(t *testing.T) {
		matrixOfflineEditAuthority(t, true, false)
	})
	t.Run("known native offline edit limitation", func(t *testing.T) {
		if os.Getenv("E2E_M12_REPRODUCE") != "1" {
			t.Skip("known Immich v3.4.2 limitation; set E2E_M12_REPRODUCE=1 to reproduce with remote deletion enabled")
		}
		t.Run("direct Immich control", func(t *testing.T) {
			matrixOfflineEditAuthority(t, false, true)
		})
		t.Run("experimental optimizer", func(t *testing.T) {
			matrixOfflineEditAuthority(t, true, true)
		})
	})
}

// BackupSelection.selected is enum index 0 in the pinned app v3.4.2.
// This read-only query reproduces the local selected-album join needed by
// getAssetsFromBackupAlbums. Never repair the client's database here.
func matrixSelectedAlbumLinks(p phone, sum string) int {
	return p.queryInt("select count(*) from local_album_asset_entity aa join local_album_entity a on a.id=aa.album_id join local_asset_entity l on l.id=aa.asset_id where a.backup_selection=0 and l.checksum='" + sum + "'")
}

func matrixRestorePurge(t *testing.T, p phone, u *user, target, sum, path, control, controlPath string, optimized bool) {
	t.Helper()
	id := p.queryInt("select cast(id as integer) from local_asset_entity where checksum='" + sum + "'")
	beforeLinks := matrixSelectedAlbumLinks(p, sum)
	if id <= 0 || beforeLinks <= 0 {
		t.Fatalf("M06 fixture not in a selected album: optimized=%t id=%d selected_links=%d", optimized, id, beforeLinks)
	}
	retirementDelete(t, u, target, false)
	eventuallyRestarting(t, p, 2*time.Minute, "intentional target trash removes local file from active gallery", func() bool {
		return matrixRemoteRow(p, target, "is not null") == 1 && !matrixPresent(p, path)
	})
	if !matrixPresent(p, controlPath) {
		t.Fatal("intentional deletion affected unrelated photo")
	}
	retirementRestore(t, u, target)
	eventuallyRestarting(t, p, 2*time.Minute, "intentional target restore restores local file", func() bool {
		return matrixRemoteRow(p, target, "is null") == 1 && matrixPresent(p, path)
	})
	t.Logf("M06 optimized=%t: permission and intentional trash/restore verified; selected_links_before=%d after_restore=%d", optimized, beforeLinks, matrixSelectedAlbumLinks(p, sum))

	eventuallyRestarting(t, p, 2*time.Minute, "restored local checksum and active backup indexed", func() bool {
		if p.queryInt("select count(*) from local_asset_entity where name='photo.jpg' and checksum='"+sum+"'") != 1 ||
			p.queryInt(sqlNotBackedUp) != 0 {
			return false
		}
		if optimized {
			return p.queryInt(sqlHidden+" and deleted_at is null and checksum='"+sum+"'") == 1
		}
		return matrixRemoteRow(p, target, "is null") == 1
	})
	// Keep the successful technical retirement and intentional trash/
	// restore assertions in ordinary CI. The known native failure is not
	// a passing purge test; explicitly report the diagnostic as skipped.
	if !matrixPresent(p, controlPath) || u.asset(t, control).IsTrashed {
		t.Fatal("logical trash/restore affected unrelated control")
	}
	if os.Getenv("E2E_M06_REPRODUCE") != "1" {
		t.Run("known native restore purge limitation", func(t *testing.T) {
			t.Skip("known Immich v3.4.2 restore/purge limitation; set E2E_M06_REPRODUCE=1 to reproduce")
		})
		return
	}
	// Do not wait for or manipulate album links: observe whether the
	// normal completed restore has recreated the required association.
	last := ""
	observe := func() bool {
		remote := p.queryInt("select count(*) from remote_asset_entity where id='" + target + "'")
		alias := p.queryInt(sqlHidden + " and checksum='" + sum + "'")
		local := p.queryInt("select count(*) from local_asset_entity where name='photo.jpg'")
		links := matrixSelectedAlbumLinks(p, sum)
		reuploaded := p.queryInt(sqlRemote + " and checksum='" + sum + "' and id<>'" + target + "'")
		present := matrixPresent(p, path)
		state := fmt.Sprintf("successor=%d alias=%d local=%d selected_links=%d original_checksum_remote=%d active_path=%t", remote, alias, local, links, reuploaded, present)
		if state != last {
			t.Logf("M06 optimized=%t purge state: %s; media=%s", optimized, state, strings.TrimSpace(p.shell(fmt.Sprintf("content query --uri content://media/external/images/media/%d --projection _id:is_trashed:_data 2>&1 || true", id))))
			last = state
		}
		return remote == 0 && alias == 0 && !present && reuploaded == 0
	}
	observe()
	retirementDelete(t, u, target, true)
	eventuallyRestarting(t, p, 2*time.Minute, "logical target purged and local file moved out of the active gallery", observe)
	if !matrixPresent(p, controlPath) || u.asset(t, control).IsTrashed {
		t.Fatal("logical purge affected unrelated control")
	}
	t.Logf("M06 optimized=%t: intentional logical server purge followed by native local trash; permanent local trash emptying not asserted", optimized)
}

// Keep the official client untouched. Verify the stale local DB precondition
// while stopped, then let its real startup/sync order decide the outcome.
// A successful observation cannot by itself close the previously observed gap.
func matrixOfflineEditAuthority(t *testing.T, optimized, remoteDeletion bool) {
	t.Helper()
	u := newUser(t)
	control := u.add(t, "photo.png", nil)
	endpoint, old := immichURL, ""
	wantHidden := 0
	if optimized {
		_, endpoint = startOptimizer(t, map[string]string{
			"IO_MODE": "proxy", "IO_EXPERIMENTAL_RETIREMENT_SYNC": "true",
		}, true, sharedDir(t)+":/undone")
		wantHidden = 1
	} else {
		old = u.add(t, "photo.jpg", nil).ID
	}
	p := setUpPhone(t, endpoint, u, []string{"photo.jpg", "photo.png"})
	oldSum := sha1Base64(t, filepath.Join(mediaDir, "photo.jpg"))
	newSum := sha1Base64(t, filepath.Join(mediaDir, "plain.jpg"))
	newHex := fileSHA1(t, filepath.Join(mediaDir, "plain.jpg"))
	eventuallyRestarting(t, p, 3*time.Minute, "original and independent control backed up", func() bool {
		return p.queryInt("select count(*) from local_asset_entity") == 2 &&
			p.queryInt("select count(*) from local_asset_entity where name='photo.jpg' and checksum='"+oldSum+"'") == 1 &&
			p.queryInt(sqlNotBackedUp) == 0 && p.queryInt(sqlHidden) == wantHidden
	})
	if optimized {
		old = u.assetOf(t, "photo.jpg")
	}
	path, controlPath := matrixPhotoPath(t, p, "photo.jpg"), matrixPhotoPath(t, p, "photo.png")
	id := p.queryInt("select cast(id as integer) from local_asset_entity where name='photo.jpg'")
	if id <= 0 {
		t.Fatal("M12: fixture lacks MediaStore ID")
	}
	if remoteDeletion {
		matrixEnableRemoteDeletion(t, p)
		retirementDelete(t, u, control.ID, false)
		eventuallyRestarting(t, p, 2*time.Minute, "positive native deletion control", func() bool {
			return matrixRemoteRow(p, control.ID, "is not null") == 1 && !matrixPresent(p, controlPath)
		})
		retirementRestore(t, u, control.ID)
		eventuallyRestarting(t, p, 2*time.Minute, "positive native restoration control", func() bool {
			return matrixRemoteRow(p, control.ID, "is null") == 1 && matrixPresent(p, controlPath)
		})
	} else {
		// Check the default setting, even with MediaStore authority granted.
		p.shell("cmd appops set " + immichApp + " MANAGE_MEDIA allow")
		if p.queryInt("select count(*) from store_entity where id=137 and int_value=1") != 0 {
			t.Fatal("M12: remote deletion must be disabled in the safe-mode test")
		}
	}

	p.shell("am force-stop " + immichApp)
	mediaRow := func() string {
		return strings.TrimSpace(p.shell(fmt.Sprintf("content query --uri content://media/external/images/media/%d --projection _id:is_trashed:_data:date_modified:_size:width:height 2>&1 || true", id)))
	}
	beforeEdit := mediaRow()
	// Model an external editor whose change has not yet been explicitly
	// scanned by MediaStore. Do not freeze timestamps or manipulate the
	// local database. Record whether Android notices the write itself.
	p.adb("push", filepath.Join(mediaDir, "plain.jpg"), path)
	currentHash := func() string {
		fields := strings.Fields(p.shell("sha1sum " + path + " 2>/dev/null || true"))
		if len(fields) == 0 {
			return ""
		}
		return fields[0]
	}
	stale := p.queryInt(fmt.Sprintf("select count(*) from local_asset_entity where cast(id as integer)=%d and checksum='%s'", id, oldSum))
	if stale != 1 || currentHash() != newHex {
		t.Fatal("M12: failed to establish stale local DB checksum with changed fixture bytes")
	}
	t.Logf("M12 before edit optimized=%t media=%s", optimized, beforeEdit)
	t.Logf("M12 precondition delayed_scan=true optimized=%t id=%d old_db_sha1=%s new_file_sha1=%s media=%s", optimized, id, oldSum, newHex, mediaRow())
	retirementDelete(t, u, old, false)
	if !u.asset(t, old).IsTrashed {
		t.Fatal("M12: old server version did not enter trash")
	}
	logState := func() {
		t.Helper()
		t.Logf("M12 observed optimized=%t id=%d old_db_rows=%d new_db_rows=%d remote_trashed=%d actual_sha1=%s media=%s",
			optimized, id,
			p.queryInt("select count(*) from local_asset_entity where checksum='"+oldSum+"'"),
			p.queryInt("select count(*) from local_asset_entity where checksum='"+newSum+"'"),
			matrixRemoteRow(p, old, "is not null"), currentHash(), mediaRow())
		t.Logf("M12 fixture directory (including any device-trash bytes): %s", p.shell("find "+filepath.Dir(path)+" -type f -exec sha1sum {} \\; 2>&1 || true"))
	}
	assertBytes := func() {
		t.Helper()
		if currentHash() != newHex {
			logState()
			t.Fatal("M12: unbacked edited bytes disappeared or changed at active path")
		}
	}
	// Launch without waiting for a rendered screen so the first observations
	// are not delayed by the UI. Do not repair or restore the fixture here.
	p.launch()
	eventually(t, 2*time.Minute, "old server trash received without losing edit", func() bool {
		assertBytes()
		return matrixRemoteRow(p, old, "is not null") == 1
	})
	logState()
	// If the edited bytes survived remote deletion, let the external
	// editor finish indexing now and require successful normal backup.
	p.shell("touch " + path)
	p.shell("am broadcast -a android.intent.action.MEDIA_SCANNER_SCAN_FILE -d file://" + path)
	eventuallyRestarting(t, p, 3*time.Minute, "edited version independently backed up", func() bool {
		assertBytes()
		return p.queryInt("select count(*) from local_asset_entity where checksum='"+newSum+"'") == 1 &&
			p.queryInt(sqlNotBackedUp) == 0 && p.queryInt(sqlHidden+" and deleted_at is null") == wantHidden
	})
	if !matrixPresent(p, controlPath) || !u.asset(t, old).IsTrashed {
		t.Fatal("M12: unrelated control or old server trash changed")
	}
	assertBytes()
	logState()
	t.Logf("M12 observed survival optimized=%t remote_deletion=%t; known opt-in limitation not invalidated by this observation", optimized, remoteDeletion)
}
