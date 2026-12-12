package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/miguelangel-nubla/immich-optimizer/internal/audit"
	"github.com/miguelangel-nubla/immich-optimizer/internal/domain/entity"
)

const rpOwner = "13798d0a-3726-435b-a2a5-477799f27613"
const rpOther = "13798d0a-3726-435b-a2a5-477799f27614"
const rpOld = "2f908a71-185e-4fb6-960c-278a8d87e66b"
const rpNew = "552cdf2a-0e22-4fb6-960c-278a8d87e66b"
const rpNext = "552cdf2a-0e22-4fb6-960c-278a8d87e66c"
const rpOriginal = "c5672ab571a3ea3c0175cece91a5653bed744f7e"
const rpConverted = "aa4b3973067a48999828a2dd7918d910ff6e7a22"

func rpEntry(event string) audit.Entry {
	return audit.Entry{Source: "library", User: rpOwner, Event: event, Asset: rpOld, NewAsset: rpNew, OriginalSHA1: rpOriginal, ConvertedSHA1: rpConverted}
}
func rpIndex(t *testing.T, entries ...audit.Entry) retirementIndex {
	t.Helper()
	var b bytes.Buffer
	for _, e := range entries {
		if err := json.NewEncoder(&b).Encode(e); err != nil {
			t.Fatal(err)
		}
	}
	idx, err := readRetirementIndex(&b)
	if err != nil {
		t.Fatal(err)
	}
	return idx
}
func rpSnapshots() map[string]retirementAssetSnapshot {
	return map[string]retirementAssetSnapshot{
		rpOld: {exists: true, trashed: true, owner: rpOwner, checksum: rpOriginal},
		rpNew: {exists: true, owner: rpOwner, checksum: rpConverted, marker: &entity.Marker{V: entity.MarkerVersion, Source: "library", Replaces: rpOld, SHA1: rpOriginal, OutputSHA1: rpConverted}},
	}
}
func rpRead(s map[string]retirementAssetSnapshot) func(string) (retirementAssetSnapshot, error) {
	return func(id string) (retirementAssetSnapshot, error) { return s[id], nil }
}

func TestRetirementPrototypeEvidence(t *testing.T) {
	complete := rpIndex(t, rpEntry("verified"), rpEntry("replaced"))
	s := rpSnapshots()
	if got := complete.decide(rpOwner, rpOld, rpRead(s)); got != retirementConfirmed {
		t.Fatal(got)
	}
	delete(s, rpOld)
	if got := complete.decide(rpOwner, rpOld, rpRead(s)); got != retirementConfirmed {
		t.Fatal("purged old", got)
	}
	if got := complete.decide(rpOther, rpOld, rpRead(s)); got != retirementUnrelated {
		t.Fatal("wrong owner", got)
	}
	if got := complete.decide(rpOwner, rpNew, rpRead(s)); got != retirementUnrelated {
		t.Fatal("successor deletion", got)
	}
	if got := rpIndex(t, rpEntry("verified")).decide(rpOwner, rpOld, rpRead(s)); got != retirementUnresolved {
		t.Fatal("in-flight", got)
	}
	if got := rpIndex(t, rpEntry("verified"), rpEntry("rolled_back")).decide(rpOwner, rpOld, rpRead(s)); got != retirementUnrelated {
		t.Fatal("rollback", got)
	}
	if got := rpIndex(t, rpEntry("finalized")).decide(rpOwner, rpOld, rpRead(s)); got != retirementUnresolved {
		t.Fatal("finalized needs distinct proof", got)
	}
	if got := rpIndex(t, rpEntry("second_copy_trashed")).decide(rpOwner, rpOld, rpRead(s)); got != retirementUnresolved {
		t.Fatal("second copy needs distinct proof", got)
	}
	ambiguous := rpEntry("replaced")
	ambiguous.NewAsset = rpNext
	if got := rpIndex(t, rpEntry("replaced"), ambiguous).decide(rpOwner, rpOld, rpRead(s)); got != retirementUnresolved {
		t.Fatal("ambiguous", got)
	}
	dry := rpEntry("replaced")
	dry.DryRun = true
	if got := rpIndex(t, dry).decide(rpOwner, rpOld, rpRead(s)); got != retirementUnrelated {
		t.Fatal("dry run", got)
	}
	if _, err := readRetirementIndex(strings.NewReader("{broken")); err == nil {
		t.Fatal("malformed log accepted")
	}
}
func TestRetirementPrototypeRejectUncertainSnapshots(t *testing.T) {
	idx := rpIndex(t, rpEntry("replaced"))
	cases := []struct {
		name   string
		mutate func(map[string]retirementAssetSnapshot)
	}{
		{"successor absent", func(s map[string]retirementAssetSnapshot) { delete(s, rpNew) }},
		{"external successor", func(s map[string]retirementAssetSnapshot) { v := s[rpNew]; v.external = true; s[rpNew] = v }},
		{"external original", func(s map[string]retirementAssetSnapshot) { v := s[rpOld]; v.external = true; s[rpOld] = v }},
		{"successor trashed", func(s map[string]retirementAssetSnapshot) { v := s[rpNew]; v.trashed = true; s[rpNew] = v }},
		{"wrong successor owner", func(s map[string]retirementAssetSnapshot) { v := s[rpNew]; v.owner = rpOther; s[rpNew] = v }},
		{"wrong successor bytes", func(s map[string]retirementAssetSnapshot) { v := s[rpNew]; v.checksum = rpOriginal; s[rpNew] = v }},
		{"original restored", func(s map[string]retirementAssetSnapshot) { v := s[rpOld]; v.trashed = false; s[rpOld] = v }},
		{"original wrong owner", func(s map[string]retirementAssetSnapshot) { v := s[rpOld]; v.owner = rpOther; s[rpOld] = v }},
		{"original wrong bytes", func(s map[string]retirementAssetSnapshot) { v := s[rpOld]; v.checksum = rpConverted; s[rpOld] = v }},
		{"marker missing", func(s map[string]retirementAssetSnapshot) { v := s[rpNew]; v.marker = nil; s[rpNew] = v }},
		{"marker pending", func(s map[string]retirementAssetSnapshot) { s[rpNew].marker.State = "pending" }},
		{"marker verified not finalized", func(s map[string]retirementAssetSnapshot) { s[rpNew].marker.State = "verified" }},
		{"marker wrong replacement", func(s map[string]retirementAssetSnapshot) { s[rpNew].marker.Replaces = rpNext }},
		{"marker wrong original hash", func(s map[string]retirementAssetSnapshot) { s[rpNew].marker.SHA1 = rpConverted }},
		{"marker wrong converted hash", func(s map[string]retirementAssetSnapshot) { s[rpNew].marker.OutputSHA1 = rpOriginal }},
		{"marker wrong source", func(s map[string]retirementAssetSnapshot) { s[rpNew].marker.Source = "proxy" }},
		{"marker unsupported version", func(s map[string]retirementAssetSnapshot) { s[rpNew].marker.V = 99 }},
		{"marker reconversion unsupported", func(s map[string]retirementAssetSnapshot) {
			s[rpNew].marker.Earlier = []entity.MarkerStep{{SHA1: rpOriginal}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := rpSnapshots()
			tc.mutate(s)
			if got := idx.decide(rpOwner, rpOld, rpRead(s)); got != retirementUnresolved {
				t.Fatal(got)
			}
		})
	}
	if got := idx.decide(rpOwner, rpOld, func(string) (retirementAssetSnapshot, error) {
		return retirementAssetSnapshot{}, errors.New("lookup failed")
	}); got != retirementUnresolved {
		t.Fatal(got)
	}
}
func TestRetirementPrototypeTranslation(t *testing.T) {
	idx := rpIndex(t, rpEntry("replaced"))
	resolve := func(user, id string) retirementDecision { return idx.decide(user, id, rpRead(rpSnapshots())) }
	deleted := "2026-12-09T09:00:00Z"
	cases := []struct {
		name, typ, id, user string
		deleted             any
		expected            string
	}{
		{"trash v2", "AssetV2", rpOld, rpOwner, deleted, "PartnerAssetV2"},
		{"trash v1", "AssetV1", rpOld, rpOwner, deleted, "PartnerAssetV1"},
		{"purge", "AssetDeleteV1", rpOld, rpOwner, nil, "PartnerAssetDeleteV1"},
		{"old hidden purge", "AssetDeleteV1", hiddenID(rpOld), rpOwner, nil, "PartnerAssetDeleteV1"},
		{"old hidden trash", "AssetV2", hiddenID(rpOld), rpOwner, deleted, "PartnerAssetV2"},
		{"restore", "AssetV2", rpOld, rpOwner, nil, "AssetV2"},
		{"foreign owner", "AssetV2", rpOld, rpOther, deleted, "AssetV2"},
		{"intentional successor trash", "AssetV2", rpNew, rpOwner, deleted, "AssetV2"},
		{"intentional successor alias purge", "AssetDeleteV1", hiddenID(rpNew), rpOwner, nil, "AssetDeleteV1"},
		{"native partner", "PartnerAssetV2", rpOld, rpOwner, deleted, "PartnerAssetV2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := map[string]any{"id": tc.id, "assetId": tc.id, "ownerId": tc.user, "deletedAt": tc.deleted, "other": "preserve"}
			data, _ := json.Marshal(d)
			raw := encodeLine(syncLine{Type: tc.typ, Data: data, Ack: "AssetV2|test-ack"})
			got, changed, err := rewriteRetirementLine(raw, rpOwner, resolve)
			if err != nil {
				t.Fatal(err)
			}
			var l syncLine
			if err := json.Unmarshal(got, &l); err != nil {
				t.Fatal(err)
			}
			if l.Type != tc.expected || l.Ack != "AssetV2|test-ack" || !bytes.Equal(l.Data, data) || changed != (tc.expected != tc.typ) {
				t.Fatalf("bad event: %s", got)
			}
			if !changed && !bytes.Equal(raw, got) {
				t.Fatal("unrelated line changed")
			}
		})
	}
	raw := encodeLine(syncLine{Type: "AssetDeleteV1", Data: json.RawMessage(`{"assetId":"` + rpOld + `"}`), Ack: "AssetDeleteV1|test"})
	pending := rpIndex(t, rpEntry("verified"))
	out, changed, err := rewriteRetirementLine(raw, rpOwner, func(user, id string) retirementDecision { return pending.decide(user, id, rpRead(rpSnapshots())) })
	if !errors.Is(err, errRetirementUnresolved) || changed || out != nil {
		t.Fatal("uncertainty must stop translation, never release destructive event")
	}
}

func TestRetirementTerminalCandidate(t *testing.T) {
	idx := rpIndex(t, rpEntry("replaced"))
	absent := map[string]retirementAssetSnapshot{}
	if got := idx.terminalSuccessor(rpOwner, rpOld, rpRead(absent)); got != rpNew {
		t.Fatal(got)
	}
	if got := idx.decide(rpOwner, rpOld, rpRead(absent)); got != retirementUnresolved {
		t.Fatal("absence alone must not confirm", got)
	}
	for _, tc := range []struct {
		name  string
		owner string
		index retirementIndex
		read  func(string) (retirementAssetSnapshot, error)
	}{
		{"wrong owner", rpOther, idx, rpRead(absent)},
		{"pending", rpOwner, rpIndex(t, rpEntry("verified")), rpRead(absent)},
		{"present original", rpOwner, idx, rpRead(map[string]retirementAssetSnapshot{rpOld: {exists: true}})},
		{"present successor", rpOwner, idx, rpRead(map[string]retirementAssetSnapshot{rpNew: {exists: true}})},
		{"lookup error", rpOwner, idx, func(string) (retirementAssetSnapshot, error) {
			return retirementAssetSnapshot{}, errors.New("unavailable")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.index.terminalSuccessor(tc.owner, rpOld, tc.read); got != "" {
				t.Fatal(got)
			}
		})
	}
	chain := rpEntry("replaced")
	chain.Asset, chain.NewAsset = rpNew, rpNext
	if got := rpIndex(t, rpEntry("replaced"), chain).terminalSuccessor(rpOwner, rpOld, rpRead(absent)); got != "" {
		t.Fatal("chained successor", got)
	}
}

func TestRetirementVerifiedRecovery(t *testing.T) {
	final := rpEntry("finalized")
	final.OriginalSHA1, final.ConvertedSHA1 = "", ""
	for _, event := range []string{"verified", "replaced"} {
		idx := rpIndex(t, rpEntry(event), final)
		if got := idx.decide(rpOwner, rpOld, rpRead(rpSnapshots())); got != retirementConfirmed {
			t.Fatalf("%s then finalized: %v", event, got)
		}
	}
	final.Detail = "needs review"
	idx := rpIndex(t, rpEntry("verified"), final)
	if got := idx.decide(rpOwner, rpOld, rpRead(rpSnapshots())); got != retirementUnresolved {
		t.Fatal("review finalization must not prove retirement", got)
	}
}

func TestRetirementCompletedChain(t *testing.T) {
	const last = "f5672ab571a3ea3c0175cece91a5653bed744f7e"
	chain := rpEntry("replaced")
	chain.Asset, chain.NewAsset, chain.ConvertedSHA1 = rpNew, rpNext, last
	idx := rpIndex(t, rpEntry("replaced"), chain)
	s := rpSnapshots()
	intermediate := s[rpNew]
	intermediate.trashed = true
	s[rpNew] = intermediate
	s[rpNext] = retirementAssetSnapshot{
		exists: true, owner: rpOwner, checksum: last,
		marker: &entity.Marker{
			V: entity.MarkerVersion, Source: "library", Replaces: rpNew,
			SHA1: rpOriginal, OutputSHA1: last,
			Earlier: []entity.MarkerStep{{SHA1: rpConverted}},
		},
	}
	for _, old := range []string{rpOld, rpNew} {
		if got := idx.decide(rpOwner, old, rpRead(s)); got != retirementConfirmed {
			t.Fatalf("completed chain from %s: %v", old, got)
		}
	}
	s[rpNext].marker.Earlier[0].SHA1 = rpOriginal
	if got := idx.decide(rpOwner, rpOld, rpRead(s)); got != retirementUnresolved {
		t.Fatal("wrong version history accepted", got)
	}
	s[rpNext].marker.Earlier[0].SHA1 = rpConverted
	intermediate.trashed = false
	s[rpNew] = intermediate
	if got := idx.decide(rpOwner, rpOld, rpRead(s)); got != retirementUnresolved {
		t.Fatal("active intermediate must not be retired", got)
	}
	intermediate.trashed = true
	s[rpNew] = intermediate
	chain.Event = "verified"
	if got := rpIndex(t, rpEntry("replaced"), chain).decide(rpOwner, rpOld, rpRead(s)); got != retirementUnresolved {
		t.Fatal("unfinished chain accepted", got)
	}
}
