//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Inspect only the isolated io-e2e Compose project, using the pinned
// Immich v3.4.2 asset/asset_file schema. No database or filesystem writes.
type candidateStorage struct {
	Original, Encoded, Images, Other, Total, Fullsize int64
}

func candidateAssetStorage(t *testing.T, u *user, id, label string, original []byte, expectDirectPlayback bool) candidateStorage {
	t.Helper()
	return candidateLinkedStorage(t, u, id, label, original, false, expectDirectPlayback)
}

func candidatePhotoStorage(t *testing.T, u *user, id, label string, original []byte, expectFullsize ...bool) candidateStorage {
	t.Helper()
	return candidateLinkedStorage(t, u, id, label, original, true, false, expectFullsize...)
}

// Photo inventories use the same read-only, owner-scoped physical-file
// accounting, but never invoke a video playback endpoint.
func candidateLinkedStorage(t *testing.T, u *user, id, label string, original []byte, photo, expectDirectPlayback bool, expectFullsize ...bool) candidateStorage {
	t.Helper()
	uuid := regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	if !uuid.MatchString(id) || !uuid.MatchString(u.id) {
		t.Fatal("invalid isolated asset/user UUID")
	}
	docker := func(args ...string) string {
		t.Helper()
		var stderr bytes.Buffer
		cmd := exec.Command("docker", args...)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil { t.Fatalf("isolated storage inspection: %v: %s", err, stderr.String()) }
		return strings.TrimSpace(string(out))
	}
	container := func(service string) string {
		t.Helper()
		ids := strings.Fields(docker("ps", "--filter", "label=com.docker.compose.project=io-e2e",
			"--filter", "label=com.docker.compose.service="+service, "--format", "{{.ID}}"))
		if len(ids) != 1 { t.Fatalf("expected one isolated %s container", service) }
		return ids[0]
	}
	db, server := container("database"), container("immich-server")
	// Select every physical file linked to the target asset. Use owner
	// constraint even though this database contains only disposable fixtures.
	query := fmt.Sprintf(`SELECT json_build_object('read_only',current_setting('transaction_read_only'),'files',coalesce(json_agg(row_to_json(f) ORDER BY f.kind,f.path),'[]'::json)) FROM (
		SELECT 'original' AS kind, a."originalPath" AS path FROM asset a WHERE a.id='%s' AND a."ownerId"='%s'
		UNION ALL
		SELECT af.type::text, af.path FROM asset_file af JOIN asset a ON a.id=af."assetId" WHERE a.id='%s' AND a."ownerId"='%s'
	) f`, id,u.id,id,u.id)
	type entry struct { Kind string `json:"kind"`; Path string `json:"path"` }
	readRows := func() []entry {
		t.Helper()
		// One SELECT result, not a multi-statement -c ending in COMMIT.
		// PGOPTIONS makes the session read-only before executing the SELECT.
		raw := docker("exec", "-e", "PGOPTIONS=-c default_transaction_read_only=on", db,
			"psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", "immich", "-c", query)
		var result struct {
			ReadOnly string `json:"read_only"`
			Files []entry `json:"files"`
		}
		if err:=json.Unmarshal([]byte(raw), &result); err!=nil {
			t.Fatalf("storage rows: %v (stdout bytes=%d)",err,len(raw))
		}
		if result.ReadOnly!="on" || result.Files==nil { t.Fatal("storage query not verified read-only or missing file list") }
		return result.Files
	}
	// Compatible AVC under this policy may be played directly, without
	// encoded_video. Only the known direct AVC baseline expects this.
	// Require a stable inventory and independently verify playback bytes.
	var rows []entry
	deadline:=time.Now().Add(3*time.Minute)
	stable:=0
	var last string
	for {
		rows=readRows()
		have:=map[string]bool{}
		for _, f:=range rows { have[f.Kind]=true }
		ready:=have["original"] && have["thumbnail"] && have["preview"] &&
			(have["encoded_video"] == (!photo && !expectDirectPlayback))
		if len(expectFullsize)>0 { ready = ready && have["fullsize"]==expectFullsize[0] }
		serialized,err:=json.Marshal(rows)
		if err!=nil { t.Fatal(err) }
		if ready {
			if last==string(serialized) { stable++ } else { stable=1 }
		} else { stable=0 }
		last=string(serialized)
		if stable>=3 { break }
		if time.Now().After(deadline) { t.Fatalf("incomplete persisted asset inventory for %s: %v",label,have) }
		time.Sleep(time.Second)
	}
	var playback []byte
	if photo {
		// The existing photo E2E independently decodes the actual preview.
		// Here count all linked files, and verify an available HTTP preview.
		status,h,preview:=candidateMediaGet(t,u,id+"/thumbnail?size=preview","")
		if status!=http.StatusOK || len(preview)==0 || !strings.HasPrefix(h.Get("Content-Type"),"image/") {
			t.Fatalf("storage preview unavailable: HTTP %d",status)
		}
	} else {
		status,h,body:=candidateMediaGet(t,u,id+"/video/playback","")
		if status!=http.StatusOK || len(body)==0 || !strings.HasPrefix(h.Get("Content-Type"),"video/") {
			t.Fatalf("storage playback unavailable: HTTP %d",status)
		}
		playback=body
		if expectDirectPlayback && !bytes.Equal(playback,original) {
			t.Fatal("expected original bytes for direct AVC playback")
		}
	}
	// Recheck after playback so a newly registered derivative cannot be
	// silently omitted from the measured snapshot.
	after,err:=json.Marshal(readRows())
	if err!=nil || string(after)!=last { t.Fatal("persisted inventory changed during media read") }
	var total candidateStorage
	seen:=map[string]bool{}
	for _, f:=range rows {
		// All referenced files must reside under the mounted media root
		// (/data), including relative paths resolved by the server.
		physical:=docker("exec",server,"readlink","-f","--",f.Path)
		if !strings.HasPrefix(path.Clean(physical),"/data/") || seen[physical] { t.Fatalf("unexpected or repeated file path for %s",f.Kind) }
		seen[physical]=true
		n,err:=strconv.ParseInt(docker("exec",server,"stat","-c","%s","--",physical),10,64)
		if err!=nil||n<=0 { t.Fatalf("invalid persisted file size: %s",f.Kind) }
		switch f.Kind {
		case "original","encoded_video":
			want:=original
			if f.Kind=="encoded_video" { want=playback }
			hash:=strings.Fields(docker("exec",server,"sha256sum","--",physical))
			if len(hash)==0 || hash[0]!=fmt.Sprintf("%x",sha256.Sum256(want)) || n!=int64(len(want)) {
				t.Fatalf("persisted %s differs from actual HTTP response",f.Kind)
			}
			if f.Kind=="original" { total.Original+=n } else { total.Encoded+=n }
		case "preview","thumbnail": total.Images+=n
		case "fullsize": total.Images+=n; total.Fullsize+=n
		default: total.Other+=n
		}
		total.Total+=n
		t.Logf("B2_STORAGE_FILE case=%s kind=%s bytes=%d",label,f.Kind,n)
	}
	expectedEncoded:=int64(len(playback))
	if photo || expectDirectPlayback { expectedEncoded=0 }
	if total.Original!=int64(len(original)) || total.Encoded!=expectedEncoded {
		t.Fatal("missing or duplicate original/encoded file")
	}
	if photo {
		t.Logf("B1_STORAGE case=%s original=%d encoded=%d images=%d other=%d total=%d original_physical_http_hash=PASS",
			label,total.Original,total.Encoded,total.Images,total.Other,total.Total)
		return total
	}
	t.Logf("B2_STORAGE case=%s original=%d encoded=%d images=%d other=%d total=%d direct_playback=%t physical_http_hash=PASS",
		label,total.Original,total.Encoded,total.Images,total.Other,total.Total,expectDirectPlayback)
	return total
}
