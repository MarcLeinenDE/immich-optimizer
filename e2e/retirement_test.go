//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	stdimage "image"
	"image/color"
	"image/png"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const retirementSyncRequest = `{"types":["AuthUsersV2","AssetsV2","PartnerAssetsV2","AssetMetadataV1"]}`

type retirementClient struct {
	user       *user
	rows       map[string]streamLine
	markers    map[string]map[string]any
	local      string
	candidates []retirementEvent
	rewrites   []retirementEvent
	last       []streamLine
}

type retirementEvent struct{ kind, id string }

func newRetirementClient(t *testing.T, u *user) *retirementClient {
	t.Helper()
	session := *u
	// Report the failing stage and status without logging credentials or
	// response bodies. Additional independent sessions must not share ACKs.
	var out struct {
		AccessToken string `json:"accessToken"`
	}
	body, err := json.Marshal(map[string]string{"email": u.email, "password": password})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, immichURL+"/api/auth/login", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpc.Do(req)
	if err != nil {
		t.Fatalf("retirement session login transport: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("retirement session login HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.AccessToken == "" {
		t.Fatal("retirement session login did not return a valid token")
	}
	session.session[1] = "Bearer " + out.AccessToken
	return &retirementClient{user: &session, rows: map[string]streamLine{}, markers: map[string]map[string]any{}}
}

// Model the mobile app's checksum join and ACK batching against actual server
// events. Candidates record what would be selected, without deleting files.
func (c *retirementClient) sync(t *testing.T, base string) error {
	t.Helper()
	for range 3 {
		lines, err := readSyncStream(c.user.session, base, retirementSyncRequest)
		c.last = lines
		if err != nil {
			return err
		}
		if len(lines) == 1 && lines[0].Type == "SyncResetV1" {
			clear(c.rows)
			clear(c.markers)
			ackAll(t, c.user, base, lines)
			continue
		}
		if len(lines) == 0 || lines[len(lines)-1].Type != "SyncCompleteV1" {
			return io.ErrUnexpectedEOF
		}
		c.apply(lines)
		ackAll(t, c.user, base, lines)
		return nil
	}
	return fmt.Errorf("repeated sync reset")
}

func (c *retirementClient) apply(lines []streamLine) {
	for _, line := range lines {
		id, _ := line.Data["id"].(string)
		switch line.Type {
		case "AssetV1", "AssetV2", "PartnerAssetV1", "PartnerAssetV2":
			c.rows[id] = line
			if line.Data["deletedAt"] != nil {
				c.observeDelete("trash", id, strings.HasPrefix(line.Type, "Partner"))
			}
		case "AssetDeleteV1", "PartnerAssetDeleteV1":
			id, _ = line.Data["assetId"].(string)
			c.observeDelete("purge", id, line.Type == "PartnerAssetDeleteV1")
			delete(c.rows, id)
			delete(c.markers, id)
		case "AssetMetadataV1", "AssetMetadataDeleteV1":
			if line.Data["key"] != "immich-optimizer" {
				continue
			}
			id, _ = line.Data["assetId"].(string)
			if line.Type == "AssetMetadataDeleteV1" {
				delete(c.markers, id)
			} else {
				c.markers[id], _ = line.Data["value"].(map[string]any)
			}
		}
	}
}

func (c *retirementClient) observeDelete(kind, id string, partner bool) {
	event := retirementEvent{kind, id}
	if partner {
		c.rewrites = append(c.rewrites, event)
	} else if c.local != "" && c.rows[id].Data["checksum"] == c.local {
		c.candidates = append(c.candidates, event)
	}
}

func (c *retirementClient) matches(sum string, includeTrash bool) []string {
	var ids []string
	for id, row := range c.rows {
		if row.Data["ownerId"] == c.user.id && row.Data["checksum"] == sum && (includeTrash || row.Data["deletedAt"] == nil) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (c *retirementClient) trashed(id string) bool { return c.rows[id].Data["deletedAt"] != nil }
func (c *retirementClient) has(id string) bool     { _, ok := c.rows[id]; return ok }

func (c *retirementClient) syncNow(t *testing.T, base string) {
	t.Helper()
	if err := c.sync(t, base); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
}

func (c *retirementClient) wait(t *testing.T, base string, ready func() bool) bool {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		c.syncNow(t, base)
		if ready() {
			return true
		}
	}
	return false
}

func (c *retirementClient) savedACKs(t *testing.T) map[string]string {
	t.Helper()
	var saved []struct{ Type, Ack string }
	must(t, c.user.session, http.MethodGet, "/sync/ack", nil, &saved)
	acks := make(map[string]string, len(saved))
	for _, row := range saved {
		acks[row.Type] = row.Ack
	}
	return acks
}

func (c *retirementClient) checkpoint(t *testing.T, namespace string) bool {
	t.Helper()
	var last string
	for _, line := range c.last {
		if strings.HasPrefix(line.Ack, namespace+"|") {
			last = line.Ack
		}
	}
	saved := c.savedACKs(t)
	for key := range saved {
		if strings.HasPrefix(key, "io-hidden") {
			return false
		}
	}
	return last != "" && saved[namespace] == last
}

func (c *retirementClient) aliasBeforeCheckpoint(old string) bool {
	variant := map[byte]byte{'8': 'c', '9': 'd', 'a': 'e', 'b': 'f'}
	if len(old) != 36 || variant[old[19]] == 0 {
		return false
	}
	oldAlias := old[:19] + string(variant[old[19]]) + old[20:]
	var alias, fence bool
	for _, event := range c.last {
		namespace, _, _ := strings.Cut(event.Ack, "|")
		switch {
		case event.Type == "PartnerAssetDeleteV1" && event.Ack == "io-hidden|retirement-alias|"+old:
			alias = event.Data["assetId"] == oldAlias
			fence = false
		case event.Type == "SyncAckV1" && alias:
			fence = true
		case event.Type == "PartnerAssetDeleteV1" && event.Data["assetId"] == old && namespace == "AssetDeleteV1":
			return alias && fence
		}
	}
	return false
}

// The real app applies each callback's contiguous same-type batches before
// acknowledging their last token. Its callback batch size is configurable.
// Deliver one complete line per callback here to exercise a boundary that
// may also occur inside a larger real mobile callback window.
type retirementFaultPhase string

const (
	retirementBeforeApply retirementFaultPhase = "before apply"
	retirementBeforeACK   retirementFaultPhase = "after apply before ACK"
	retirementLostACK     retirementFaultPhase = "server committed ACK, response lost"
)

// Disconnect an actual HTTP stream at the selected line, preserving the
// client model's already-applied rows and the server's real checkpoints.
// A committed-ACK fault discards a successful upstream response at the
// client boundary. This models ambiguity, not a physical radio handover.
func (c *retirementClient) interrupt(t *testing.T, base, typ, id string, phase retirementFaultPhase) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/sync/stream", strings.NewReader(retirementSyncRequest))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/jsonlines+json")
	req.Header.Set(c.user.session[0], c.user.session[1])
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("interrupted sync HTTP %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var line streamLine
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			t.Fatal(err)
		}
		if line.Type == "SyncResetV1" {
			t.Fatal("unexpected reset during interruption fixture")
		}
		target := line.Type == typ && line.Data["assetId"] == id
		if target && phase == retirementBeforeApply {
			cancel()
			return line.Ack
		}
		c.apply([]streamLine{line})
		if target && phase == retirementBeforeACK {
			cancel()
			return line.Ack
		}
		if line.Ack != "" {
			body, err := json.Marshal(map[string][]string{"acks": {line.Ack}})
			if err != nil {
				t.Fatal(err)
			}
			ack, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/sync/ack", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			ack.Header.Set("Content-Type", "application/json")
			ack.Header.Set(c.user.session[0], c.user.session[1])
			answer, err := client.Do(ack)
			if err != nil {
				t.Fatal(err)
			}
			status := answer.StatusCode
			answer.Body.Close()
			if status >= 300 {
				t.Fatalf("interrupted sync ACK HTTP %d", status)
			}
		}
		if target && phase == retirementLostACK {
			// The successful response is intentionally not delivered to the
			// modeled client. Verify persistence independently after reconnect.
			cancel()
			return line.Ack
		}
	}
	t.Fatalf("interruption boundary not observed: %s (%v)", typ, sc.Err())
	return ""
}

func syntheticPNG(t *testing.T) (string, []byte, string, string) {
	t.Helper()
	im := stdimage.NewRGBA(stdimage.Rect(0, 0, 384, 384))
	for y := range 384 {
		for x := range 384 {
			im.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: uint8(x + y), A: 255})
		}
	}
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "synthetic.png")
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha1.Sum(b.Bytes())
	return path, b.Bytes(), base64.StdEncoding.EncodeToString(sum[:]), hex.EncodeToString(sum[:])
}

func retirementOriginal(t *testing.T, u *user, base, id string) []byte {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+"/api/assets/"+id+"/original", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(u.session[0], u.session[1])
	resp, err := httpc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read fixture original: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func retirementFixtureUpload(t *testing.T, u *user, base, path string) (int, string) {
	t.Helper()
	status, out := u.upload(t, base, path, "synthetic.png", nil)
	if out["id"] == "" {
		t.Fatalf("fixture upload: HTTP %d, no asset ID", status)
	}
	return status, out["id"]
}

func retirementReadySession(t *testing.T, u *user, base, label, sum, expected string) *retirementClient {
	t.Helper()
	t.Logf("establish mobile session: %s", label)
	device := newRetirementClient(t, u)
	device.local = sum
	if !device.wait(t, base, func() bool {
		return slices.Equal(device.matches(sum, false), []string{expected})
	}) {
		t.Fatalf("mobile session %s did not establish exact expected active match; rows=%d matches=%d", label, len(device.rows), len(device.matches(sum, false)))
	}
	t.Logf("mobile session ready: %s", label)
	return device
}

func retirementFresh(t *testing.T, u *user, base string) *retirementClient {
	t.Helper()
	c := newRetirementClient(t, u)
	c.syncNow(t, base)
	return c
}

func retirementDelete(t *testing.T, u *user, id string, force bool) {
	t.Helper()
	must(t, u.key, http.MethodDelete, "/assets", map[string]any{"ids": []string{id}, "force": force}, nil)
}

func retirementRestore(t *testing.T, u *user, id string) {
	t.Helper()
	must(t, u.key, http.MethodPost, "/trash/restore/assets", map[string]any{"ids": []string{id}}, nil)
}

func retirementRestart(t *testing.T, name string) string {
	t.Helper()
	if err := exec.Command("docker", "restart", name).Run(); err != nil {
		t.Fatalf("restart fixture optimizer: %v", err)
	}
	return waitOptimizerProxy(t, name)
}

func retirementTag(t *testing.T, u *user, id string) bool {
	t.Helper()
	type result struct {
		ID      string
		Success bool
	}
	var tagged []result
	must(t, u.key, http.MethodPut, "/tags/"+u.tagID(t, tagConvert)+"/assets", map[string]any{"ids": []string{id}}, &tagged)
	return slices.ContainsFunc(tagged, func(r result) bool { return r.ID == id && r.Success })
}

func TestRetirementSyncBaseline(t *testing.T) {
	checks := 0
	check := func(label string, ok bool) {
		t.Helper()
		if !ok {
			t.Fatalf("check %d: %s", checks+1, label)
		}
		checks++
		t.Logf("check %02d passed: %s", checks, label)
	}
	u := newUser(t)
	path, original, sum, sumHex := syntheticPNG(t)
	_, proxy := startOptimizer(t, map[string]string{"IO_MODE": "proxy", "IO_PROXY_CONVERT_DOWNLOADS": "false"}, true, sharedDir(t)+":/undone")
	direct := retirementFresh(t, u, immichURL)
	check("baseline no matching asset", len(direct.matches(sum, false)) == 0)
	status, id := retirementFixtureUpload(t, u, proxy, path)
	if status != http.StatusCreated {
		t.Fatalf("fixture upload: HTTP %d", status)
	}
	stored := retirementOriginal(t, u, immichURL, id)
	convertedSum := sha1.Sum(stored)
	converted := base64.StdEncoding.EncodeToString(convertedSum[:])
	check("optimizer changed file and reduced size", converted != sum && len(stored) < len(original))
	check("one real server asset from direct mobile sync", direct.wait(t, immichURL, func() bool {
		return len(direct.rows) == 1 && direct.has(id) && direct.markers[id] != nil
	}))
	check("exact checksum does not match the original", len(direct.matches(sum, false)) == 0)
	check("stored byte checksum matches direct sync", slices.Equal(direct.matches(converted, false), []string{id}))
	meta := direct.markers[id]
	check("server delivered the optimizer marker", meta != nil)
	versions, err := json.Marshal(meta["versions"])
	if err != nil {
		t.Fatal(err)
	}
	var chain []struct {
		SHA1 string
		Size int
	}
	if err := json.Unmarshal(versions, &chain); err != nil {
		t.Fatal(err)
	}
	check("provenance records original and stored checksum", len(chain) > 1 && chain[0].SHA1 == sumHex && chain[len(chain)-1].SHA1 == hex.EncodeToString(convertedSum[:]))
	check("provenance records original bytes", chain[0].Size == len(original))

	client := retirementFresh(t, u, proxy)
	check("proxy delivers real asset and one alias", len(client.rows) == 2 && client.has(id))
	aliases := client.matches(sum, false)
	check("hidden alias represents original checksum", len(aliases) == 1 && aliases[0] != id && client.rows[aliases[0]].Data["visibility"] == "hidden")
	alias := aliases[0]
	check("exact checksum comparison matches original", slices.Equal(client.matches(sum, false), []string{alias}))
	check("stored checksum still matches real asset", slices.Equal(client.matches(converted, false), []string{id}))
	timeline := 0
	for _, row := range client.rows {
		if row.Data["visibility"] == "timeline" && row.Data["deletedAt"] == nil {
			timeline++
		}
	}
	check("one active timeline-visible remote entry", timeline == 1)
	changed := sha1.Sum(append([]byte("changed"), original...))
	check("changed local file does not match", len(client.matches(base64.StdEncoding.EncodeToString(changed[:]), false)) == 0)
	check("hidden ID original endpoint maps to real asset", bytes.Equal(retirementOriginal(t, client.user, proxy, alias), stored))
	client.syncNow(t, proxy)
	check("repeat sync retains exact-match alias", slices.Equal(client.matches(sum, false), []string{alias}))
	check("fresh session reconstructs alias", slices.Equal(retirementFresh(t, u, proxy).matches(sum, false), []string{alias}))
	direct = retirementFresh(t, u, immichURL)
	check("no synthetic server asset persisted", len(direct.rows) == 1 && direct.has(id))
	retirementDelete(t, u, id, false)
	check("trash propagated to real asset and alias", client.wait(t, proxy, func() bool { return client.trashed(id) && client.trashed(alias) }))
	check("trashed original remains matched for backup suppression", slices.Equal(client.matches(sum, true), []string{alias}))
	check("trashed alias excluded from active matches", len(client.matches(sum, false)) == 0)
	check("fresh session sees trashed alias", retirementFresh(t, u, proxy).trashed(alias))
	retirementRestore(t, u, id)
	check("restore propagates to real asset and alias", client.wait(t, proxy, func() bool {
		return client.has(id) && client.has(alias) && !client.trashed(id) && !client.trashed(alias)
	}))
	check("restored original eligible for active matching", slices.Equal(client.matches(sum, false), []string{alias}))
	_, duplicate := retirementFixtureUpload(t, u, proxy, path)
	check("repeat original upload resolves same server asset", duplicate == id)
	client.syncNow(t, proxy)
	check("repeat upload does not multiply alias rows", len(client.rows) == 2)
	retirementDelete(t, u, id, true)
	check("permanent deletion removes real and alias rows", client.wait(t, proxy, func() bool { return !client.has(id) && !client.has(alias) }))
	check("permanently deleted original no longer suppresses backup", len(client.matches(sum, true)) == 0)
	check("permanently deleted original not eligible for removal", len(client.matches(sum, false)) == 0)
	check("fresh session after delete contains neither asset nor alias", len(retirementFresh(t, u, proxy).rows) == 0)

	_, old := retirementFixtureUpload(t, u, immichURL, path)
	check("library fixture starts as byte-exact original", bytes.Equal(retirementOriginal(t, u, immichURL, old), original))
	dir := sharedDir(t)
	name, experiment := startOptimizer(t, map[string]string{
		"IO_MODE": "proxy,library", "IO_IMMICH_API_KEY": u.keyS, "IO_EXPERIMENTAL_RETIREMENT_SYNC": "true",
		"IO_PROXY_CONVERT_UPLOADS": "false", "IO_PROXY_CONVERT_DOWNLOADS": "false",
	}, true, dir+":/undone")
	existing := retirementReadySession(t, u, experiment, "existing", sum, old)
	check("existing phone sees original before library conversion", slices.Equal(existing.matches(sum, false), []string{old}))
	protected := retirementReadySession(t, u, experiment, "protected", sum, old)
	offline := retirementReadySession(t, u, experiment, "offline", sum, old)
	// This session stays offline until both physical server assets are gone.
	// Unlike protected and offline above, it never receives the replacement alias.
	preConversion := retirementReadySession(t, u, experiment, "pre-conversion", sum, old)
	// Independent sessions for each mobile interruption. All start with
	// the original in their local/remote association before conversion.
	networkBefore := make([]*retirementClient, 4)
	for i := range networkBefore {
		networkBefore[i] = retirementReadySession(t, u, experiment, fmt.Sprintf("network-before-%d", i+1), sum, old)
	}
	check("library original preview available before tagging", u.waitReady(t, old).Thumbhash != nil)
	check("library tag request accepted", retirementTag(t, u, old))
	experiment = retirementRestart(t, name)

	var next string
	auditPath := filepath.Join(dir, "audit.log")
	eventually(t, 3*time.Minute, "library retirement audit", func() bool {
		next = replacedBy(readLog(t, auditPath), old)
		return next != ""
	})
	check("library mode created replacement and trashed old asset", existing.wait(t, experiment, func() bool { return existing.has(next) && !existing.trashed(next) && existing.trashed(old) }))
	replacement := retirementOriginal(t, u, immichURL, next)
	check("replacement is smaller and different", len(replacement) < len(original) && !bytes.Equal(replacement, original))
	active := existing.matches(sum, false)
	check("replacement active alias matches original", len(active) == 1 && active[0] != old)
	check("patched stream preserves original during live replacement", slices.Contains(existing.rewrites, retirementEvent{"trash", old}) && len(existing.candidates) == 0)
	lineage, _ := existing.markers[next]["library"].(map[string]any)
	check("finalized marker and audit confirm retirement", lineage["replaces"] == old && lineage["state"] == nil && replacedBy(readLog(t, auditPath), old) == next)

	protected.syncNow(t, experiment)
	check("retirement trash rewritten to partner DTO", slices.Contains(protected.rewrites, retirementEvent{"trash", old}))
	check("retired original in remote trash without local delete candidate", protected.trashed(old) && len(protected.candidates) == 0)
	check("replacement supplies active backup in protected session", slices.Equal(protected.matches(sum, false), active))
	check("server stored genuine own asset checkpoint", protected.checkpoint(t, "AssetV2"))
	experiment = retirementRestart(t, name)
	retirementDelete(t, u, old, true)
	check("old original purged while replacement stays active", existing.wait(t, experiment, func() bool { return !existing.has(old) && slices.Equal(existing.matches(sum, false), active) }))
	check("replacement still suppresses original backup after purge", slices.Equal(existing.matches(sum, true), active))
	check("patched stream preserves original during purge", slices.Contains(existing.rewrites, retirementEvent{"purge", old}) && len(existing.candidates) == 0)
	check("fresh session reconstructs library alias after purge", slices.Equal(retirementFresh(t, u, experiment).matches(sum, false), active))
	for _, stale := range []*retirementClient{protected, offline} {
		check("stale session purges retired remote row", stale.wait(t, experiment, func() bool { return !stale.has(old) && slices.Equal(stale.matches(sum, false), active) }))
		check("retirement purge rewritten without selecting local original", slices.Contains(stale.rewrites, retirementEvent{"purge", old}) && len(stale.candidates) == 0)
		check("old alias precedes genuine checkpoint with fence", stale.aliasBeforeCheckpoint(old))
		check("server stored genuine own delete checkpoint", stale.checkpoint(t, "AssetDeleteV1"))
		stale.syncNow(t, experiment)
		check("repeat sync retains protected backup and no delete candidate", slices.Equal(stale.matches(sum, false), active) && len(stale.candidates) == 0)
	}
	activeAlias := active[0]
	// This session has the successor alias but has not seen its terminal deletion.
	postConversion := retirementFresh(t, u, experiment)
	postConversion.local = sum
	if !slices.Equal(postConversion.matches(sum, false), active) || postConversion.has(old) {
		t.Fatal("post-conversion session did not establish only the active alias")
	}
	networkAfter := make([]*retirementClient, 4)
	for i := range networkAfter {
		networkAfter[i] = retirementReadySession(t, u, experiment, fmt.Sprintf("network-after-%d", i+1), sum, activeAlias)
		if !slices.Equal(networkAfter[i].matches(sum, false), active) || networkAfter[i].has(old) {
			t.Fatal("post-conversion network fixture did not establish successor")
		}
	}
	retirementDelete(t, u, next, false)
	check("intentional trash of replacement still propagates", protected.wait(t, experiment, func() bool { return protected.trashed(next) && protected.trashed(activeAlias) }))
	check("intentional replacement trash selects local original", slices.Contains(protected.candidates, retirementEvent{"trash", activeAlias}))
	retirementRestore(t, u, next)
	check("intentional restore still yields active backup", protected.wait(t, experiment, func() bool { return slices.Equal(protected.matches(sum, false), active) }))
	protected.candidates = nil
	retirementDelete(t, u, next, true)
	check("intentional purge removes replacement and alias", protected.wait(t, experiment, func() bool { return !protected.has(next) && !protected.has(activeAlias) }))
	check("intentional replacement purge selects local original", slices.Contains(protected.candidates, retirementEvent{"purge", activeAlias}))
	if checks != 62 {
		t.Fatalf("ran %d baseline checks, want 62", checks)
	}

	// Establish shared fixture independently of any diagnostic subtest.
	_, second := retirementFixtureUpload(t, u, immichURL, path)
	if second == old || second == next {
		t.Fatal("second fixture did not get independent identity")
	}
	u.waitReady(t, second)
	t.Run("fresh session after both assets were purged", func(t *testing.T) {
		fresh := newRetirementClient(t, u)
		// A local file with the same checksum is not enough to cause native
		// remote deletion: its remote ID must already exist in the app database.
		fresh.local = sum
		before := fresh.savedACKs(t)
		control, err := readSyncStream(fresh.user.session, immichURL, retirementSyncRequest)
		if err != nil {
			t.Fatalf("direct control: %v", err)
		}
		var order []string
		for _, event := range control {
			if event.Type == "AssetDeleteV1" {
				switch event.Data["assetId"] {
				case old:
					namespace, _, _ := strings.Cut(event.Ack, "|")
					t.Logf("direct historical delete: asset=retired-original type=%s ack_namespace=%s", event.Type, namespace)
					order = append(order, "original")
				case next:
					order = append(order, "successor")
				}
			}
		}
		if len(control) == 0 || control[len(control)-1].Type != "SyncCompleteV1" || !slices.Equal(order, []string{"original", "successor"}) {
			t.Fatalf("direct control did not complete with both historical deletes in order: %v", order)
		}
		oldStatus := call(t, u.key, http.MethodGet, "/assets/"+old, nil, nil)
		nextStatus := call(t, u.key, http.MethodGet, "/assets/"+next, nil, nil)
		auditReplaced := replacedBy(readLog(t, auditPath), old) == next
		t.Logf("fixture evidence: audit_replaced=%t original_lookup=%d successor_lookup=%d", auditReplaced, oldStatus, nextStatus)
		missing := func(status int) bool { return status == http.StatusBadRequest || status == http.StatusNotFound }
		if !auditReplaced || !missing(oldStatus) || !missing(nextStatus) {
			t.Fatal("control did not establish completed retirement followed by deletion of both assets")
		}
		fresh.syncNow(t, experiment)
		t.Logf("fresh proxy completed: events=%d; local rows=%d; deletion candidates=%d", len(fresh.last), len(fresh.rows), len(fresh.candidates))
		if maps.Equal(before, fresh.savedACKs(t)) || !fresh.checkpoint(t, "AssetDeleteV1") {
			t.Fatal("fresh delete checkpoint did not advance")
		}
		if fresh.has(old) || fresh.has(next) || fresh.has(activeAlias) || len(fresh.candidates) != 0 || !slices.Equal(fresh.matches(sum, true), []string{second}) || !slices.Contains(fresh.rewrites, retirementEvent{"purge", old}) {
			t.Fatal("fresh client did not retain only independent upload without local deletion")
		}
		fresh.syncNow(t, experiment)
		if len(fresh.candidates) != 0 {
			t.Fatal("fresh acknowledged deletion repeated")
		}
	})

	t.Run("offline since before conversion and both assets purged", func(t *testing.T) {
		before := preConversion.savedACKs(t)
		control, err := readSyncStream(preConversion.user.session, immichURL, retirementSyncRequest)
		if err != nil {
			t.Fatalf("direct stale control: %v", err)
		}
		var deletes []string
		for _, event := range control {
			if event.Type == "AssetDeleteV1" {
				switch event.Data["assetId"] {
				case old:
					deletes = append(deletes, old)
				case next:
					deletes = append(deletes, next)
				}
			}
		}
		if len(control) == 0 || control[len(control)-1].Type != "SyncCompleteV1" || !slices.Equal(deletes, []string{old, next}) {
			t.Fatal("stale control did not contain both own delete events in order")
		}
		if !preConversion.has(old) || preConversion.has(activeAlias) || len(preConversion.candidates) != 0 {
			t.Fatal("stale client no longer represents pre-conversion state")
		}
		preConversion.syncNow(t, experiment)
		t.Logf("stale pre-conversion sync completed: events=%d; deletion candidates=%d", len(preConversion.last), len(preConversion.candidates))
		if preConversion.has(old) || preConversion.has(next) || preConversion.has(activeAlias) || len(preConversion.candidates) != 0 || !slices.Equal(preConversion.matches(sum, true), []string{second}) || !slices.Contains(preConversion.rewrites, retirementEvent{"purge", old}) {
			t.Fatal("stale original was not safely retired")
		}
		if maps.Equal(before, preConversion.savedACKs(t)) || !preConversion.checkpoint(t, "AssetDeleteV1") || !preConversion.aliasBeforeCheckpoint(old) {
			t.Fatal("stale terminal delete checkpoint or alias fence missing")
		}
		preConversion.syncNow(t, experiment)
		if len(preConversion.candidates) != 0 {
			t.Fatal("stale acknowledged deletion repeated")
		}
	})

	t.Run("offline after conversion and both assets purged", func(t *testing.T) {
		// This session was created after the old row was purged, so it
		// already acknowledged the historical retirement. Its local photo
		// is mapped to the active successor's hidden alias, not the old ID.
		postConversion.syncNow(t, experiment)
		t.Logf("post-conversion sync completed: events=%d; deletion candidates=%d", len(postConversion.last), len(postConversion.candidates))
		if postConversion.has(next) || postConversion.has(activeAlias) || postConversion.has(old) {
			t.Fatal("post-conversion client retained a purged asset")
		}
		if !slices.Contains(postConversion.candidates, retirementEvent{"purge", activeAlias}) {
			t.Fatal("intentional terminal deletion did not select the known alias")
		}
		if second == "" || !slices.Equal(postConversion.matches(sum, true), []string{second}) {
			// The second fixture in the fresh-session subtest is an independent
			// upload of the same original. It is not the deleted successor.
			t.Fatal("expected independent newly uploaded original, not stale alias")
		}
		if !postConversion.checkpoint(t, "AssetDeleteV1") {
			t.Fatal("terminal deletion checkpoint missing")
		}
		postConversion.candidates = nil
		postConversion.syncNow(t, experiment)
		if len(postConversion.candidates) != 0 {
			t.Fatal("acknowledged terminal deletion repeated")
		}
	})

	// Mobile fault injection against actual stream/ACK endpoints. Each case
	// has a separate session and starts with its own durable sync cursor.
	oldAlias := old[:19] + string(map[byte]byte{'8': 'c', '9': 'd', 'a': 'e', 'b': 'f'}[old[19]]) + old[20:]
	for i, tc := range []struct {
		name, target string
		phase        retirementFaultPhase
	}{
		{"disconnect after synthetic alias ACK", oldAlias, retirementLostACK},
		{"disconnect before applying retired original", old, retirementBeforeApply},
		{"disconnect after applying retired original before ACK", old, retirementBeforeACK},
		{"retired original ACK committed but response lost", old, retirementLostACK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			device := networkBefore[i]
			before := device.savedACKs(t)["AssetDeleteV1"]
			token := device.interrupt(t, experiment, "PartnerAssetDeleteV1", tc.target, tc.phase)
			saved := device.savedACKs(t)["AssetDeleteV1"]
			want := before
			if tc.target == old && tc.phase == retirementLostACK {
				want = token
			}
			wantOld := tc.target == oldAlias || tc.phase == retirementBeforeApply
			if saved != want || device.has(old) != wantOld || len(device.candidates) != 0 {
				t.Fatal("interruption changed retired-copy state or genuine cursor unexpectedly")
			}
			t.Logf("mobile interruption: %s; old row retained=%t; own delete ACK advanced=%t; deletion candidates=%d", tc.phase, device.has(old), saved != before, len(device.candidates))
			device.syncNow(t, experiment)
			if device.has(old) || device.has(next) || device.has(activeAlias) || len(device.candidates) != 0 || !slices.Equal(device.matches(sum, true), []string{second}) || !device.checkpoint(t, "AssetDeleteV1") {
				t.Fatal("reconnect did not retire stale rows safely and complete")
			}
			device.syncNow(t, experiment)
			if len(device.candidates) != 0 {
				t.Fatal("reconnect replayed an unintended deletion")
			}
			t.Log("mobile reconnect complete; independent backup retained; no local delete candidate")
		})
	}
	// With the alias-first fix the previous negative case must now
	// prove the alias has already been processed when the genuine ACK
	// commits. Also exercise disconnects at the new alias-first boundary.
	for i, tc := range []struct {
		name, target string
		phase        retirementFaultPhase
	}{
		{"successor alias applied before ACK", activeAlias, retirementBeforeACK},
		{"successor synthetic alias ACK response lost", activeAlias, retirementLostACK},
		{"successor real applied before ACK", next, retirementBeforeACK},
		{"successor real ACK committed response lost", next, retirementLostACK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			device := networkAfter[i]
			before := device.savedACKs(t)["AssetDeleteV1"]
			token := device.interrupt(t, experiment, "AssetDeleteV1", tc.target, tc.phase)
			saved := device.savedACKs(t)["AssetDeleteV1"]
			want := before
			if tc.target == next && tc.phase == retirementLostACK {
				want = token
			}
			if saved != want || device.has(next) != (tc.target == activeAlias) || device.has(activeAlias) || !slices.Equal(device.candidates, []retirementEvent{{"purge", activeAlias}}) {
				t.Fatal("interruption did not preserve alias-first deletion and genuine cursor")
			}
			t.Logf("mobile interruption: %s; alias present=%t; real row present=%t; own delete ACK advanced=%t; candidates=%d", tc.phase, device.has(activeAlias), device.has(next), saved != before, len(device.candidates))
			device.syncNow(t, experiment)
			t.Logf("mobile reconnect: alias present=%t; real row present=%t; deletion candidates=%d", device.has(activeAlias), device.has(next), len(device.candidates))
			if device.has(next) || device.has(activeAlias) || !slices.Equal(device.candidates, []retirementEvent{{"purge", activeAlias}}) || !slices.Equal(device.matches(sum, true), []string{second}) {
				t.Fatal("reconnect skipped successor deletion, replayed it, or changed independent backup")
			}
			after := device.savedACKs(t)["AssetDeleteV1"]
			if tc.target == next && tc.phase == retirementLostACK {
				if after != token {
					t.Fatal("committed genuine delete ACK changed unexpectedly")
				}
			} else if after == before || !device.checkpoint(t, "AssetDeleteV1") {
				t.Fatal("reconnect did not commit genuine delete ACK")
			}
			device.candidates = nil
			device.syncNow(t, experiment)
			if len(device.candidates) != 0 {
				t.Fatal("reconnect replayed an acknowledged deletion")
			}
		})
	}
}
