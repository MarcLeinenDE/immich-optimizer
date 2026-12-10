//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The cleanup UI is a scrolling Flutter Stepper. Use its real accessibility
// labels, not a direct call to a reconstructed SQL deletion query. Bound all
// scrolling attempts; any mismatch is a visible test failure.
func matrixCleanupNode(t *testing.T, p phone, class, prefix string, scroll int) node {
	t.Helper()
	var seen []string
	for i := 0; i < 12; i++ {
		nodes := p.screen()
		seen = nil
		w, h := 0, 0
		for _, n := range nodes {
			label := n.label()
			_, _, x2, y2 := n.box()
			if x2 > w {
				w = x2
			}
			if y2 > h {
				h = y2
			}
			if label != "" || n.Text != "" {
				seen = append(seen, label+" "+n.Text)
			}
			matches := strings.HasPrefix(label, prefix) || strings.HasPrefix(n.Text, prefix)
			// Flutter prefixes the scan summary with its step number when
			// the result is empty. Match the exact summary segment only.
			if strings.HasPrefix(prefix, "Found ") {
				for _, segment := range strings.Split(label, " / ") {
					matches = matches || strings.HasPrefix(segment, prefix)
				}
			}
			if (class == "" || strings.HasSuffix(n.Class, "."+class)) && matches {
				return n
			}
		}
		if i >= 2 && scroll != 0 && w > 0 && h > 0 {
			from, to := h*7/10, h*3/10
			if scroll < 0 {
				from, to = to, from
			}
			p.shell(fmt.Sprintf("input swipe %d %d %d %d 350", w/2, from, w/2, to))
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("cleanup UI %q not found; last visible labels: %v", prefix, seen)
	return node{}
}

func matrixCleanupTap(t *testing.T, p phone, class, prefix string, scroll int) {
	t.Helper()
	x1, y1, x2, y2 := matrixCleanupNode(t, p, class, prefix, scroll).box()
	p.tapAt((x1+x2)/2, (y1+y2)/2)
}

func matrixCleanupSize(bytes int64) string {
	units := []string{"B", "KiB", "MiB", "GiB"}
	v := float64(bytes)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f %s", v, units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

func TestAndroidFreeUpSpaceMatrix(t *testing.T) {
	if androidSerial == "" || adbPath == "" {
		t.Skip("needs the native Android emulator")
	}
	u := newUser(t)
	_, proxy := startOptimizer(t, map[string]string{"IO_MODE": "proxy"}, true, sharedDir(t)+":/undone")
	samples := []string{"photo.jpg", "plain.jpg", "photo.png", "clip.mp4"}
	p := setUpPhoneFixtures(t, proxy, u, samples, true)
	eventuallyRestarting(t, p, 3*time.Minute, "cleanup fixtures backed up", func() bool {
		return p.queryInt("select count(*) from local_asset_entity") == len(samples) &&
			p.queryInt(sqlNotBackedUp) == 0 && p.queryInt(sqlHidden) == 3
	})
	paths := make(map[string]string)
	for _, s := range samples {
		paths[s] = matrixPhotoPath(t, p, s)
	}
	localBytes, err := strconv.ParseInt(strings.TrimSpace(p.shell("stat -c %s "+paths["photo.jpg"])), 10, 64)
	if err != nil || localBytes <= 0 {
		t.Fatalf("local fixture size unavailable: %v", err)
	}
	target, favorite, trashed := u.assetOf(t, "photo.jpg"), u.assetOf(t, "plain.jpg"), u.assetOf(t, "photo.png")
	must(t, u.key, http.MethodPut, "/assets/"+favorite, map[string]any{"isFavorite": true}, nil)
	retirementDelete(t, u, trashed, false)
	eventuallyRestarting(t, p, 2*time.Minute, "favorite and trash state synchronized", func() bool {
		return p.queryInt("select count(*) from remote_asset_entity where id='"+favorite+"' and is_favorite=1") == 1 &&
			p.queryInt(sqlHidden+" and checksum='"+sha1Base64(t, filepath.Join(mediaDir, "plain.jpg"))+"' and is_favorite=1") == 1 &&
			matrixRemoteRow(p, trashed, "is not null") == 1 &&
			p.queryInt(sqlHidden+" and deleted_at is not null") == 1 &&
			p.queryInt("select e.file_size from remote_exif_entity e join remote_asset_entity a on a.id=e.asset_id where a.library_id='"+hiddenLibrary+"' and a.checksum='"+sha1Base64(t, filepath.Join(mediaDir, "photo.jpg"))+"'") == int(localBytes)
	})
	// Allow the real MediaStore operation, without opting into automatic
	// remote deletion. The trashed-server fixture must still exist locally.
	p.shell("cmd appops set " + immichApp + " MANAGE_MEDIA allow")
	for _, s := range samples {
		if !matrixPresent(p, paths[s]) {
			t.Fatalf("fixture missing before cleanup: %s", s)
		}
	}
	p.restart()
	matrixCleanupTap(t, p, "", "Logged in as", 0)
	matrixCleanupTap(t, p, "", "Free Up Space", 1)
	matrixCleanupTap(t, p, "", "30", 1)
	matrixCleanupTap(t, p, "", "Keep on device", -1)
	matrixCleanupTap(t, p, "", "Videos", 1)
	// Changing a keep setting invalidates the scan and moves the stepper
	// to Scan; choose the button, not its identically named step heading.
	matrixCleanupTap(t, p, "Button", "Scan", 1)
	found := matrixCleanupNode(t, p, "", "Found ", -1)
	report := found.label() + " " + found.Text
	if !strings.Contains(report, "Found 1 backed up assets") {
		t.Fatalf("M14: expected one eligible photo (favorite, server-trash and video excluded), UI reports %q", report)
	}
	wantSize := matrixCleanupSize(localBytes)
	if !strings.Contains(report, "("+wantSize+")") {
		t.Errorf("M14: UI size %q differs from actual local original %d bytes (%s)", report, localBytes, wantSize)
	}
	t.Logf("M14 initial scan: %s; expected original size %s", report, wantSize)
	// The same selected album contains every fixture. Keeping it must
	// exclude the otherwise eligible photo, then clearing it must restore
	// the candidate. Verify the app's own result rather than our SQL model.
	album := filepath.Base(filepath.Dir(paths["photo.jpg"]))
	matrixCleanupTap(t, p, "", album, -1)
	matrixCleanupTap(t, p, "Button", "Scan", 1)
	empty := matrixCleanupNode(t, p, "", "Found 0 backed up assets", -1)
	t.Logf("M14 protected album: %s", empty.label())
	matrixCleanupTap(t, p, "", album, -1)
	matrixCleanupTap(t, p, "Button", "Scan", 1)
	matrixCleanupNode(t, p, "", "Found 1 backed up assets", -1)

	matrixCleanupTap(t, p, "Button", "Move to device trash", 1)
	matrixCleanupNode(t, p, "", "Remove from this device?", 0)
	matrixCleanupTap(t, p, "Button", "Confirm", 0)
	matrixCleanupNode(t, p, "", "Moved 1 assets to device trash", 0)
	matrixCleanupTap(t, p, "Button", "Done", 0)
	eventually(t, time.Minute, "cleanup removes only the target from active gallery", func() bool {
		return !matrixPresent(p, paths["photo.jpg"]) &&
			p.queryInt("select count(*) from local_asset_entity where name='photo.jpg'") == 0
	})
	for _, s := range samples[1:] {
		if !matrixPresent(p, paths[s]) {
			t.Fatalf("M14: cleanup removed protected fixture %s", s)
		}
	}
	if u.asset(t, target).IsTrashed || len(retirementOriginal(t, u, immichURL, target)) == 0 {
		t.Fatal("M14: eligible server backup was not retained and downloadable")
	}
	t.Logf("M14: real UI selected and moved the original (%d bytes) to device trash, protected fixtures retained; physical storage is reclaimed only after emptying device trash", localBytes)
}
