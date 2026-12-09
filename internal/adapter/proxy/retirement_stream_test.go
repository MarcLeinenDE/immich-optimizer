package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestRetirementStreamAliasFirstAndFence(t *testing.T) {
	p := retirementStreamWriter{owner: rpOwner, resolve: func(owner, id string) retirementDecision {
		if owner == rpOwner && id == rpOld {
			return retirementConfirmed
		}
		return retirementUnrelated
	}}
	original := encodeLine(syncLine{Type: "AssetDeleteV1", Data: json.RawMessage(`{"assetId":"` + rpOld + `"}`), Ack: "AssetDeleteV1|1"})
	extra := encodeLine(syncLine{Type: "AssetDeleteV1", Data: json.RawMessage(`{"assetId":"` + hiddenID(rpOld) + `"}`), Ack: "AssetDeleteV1|1"})
	native := encodeLine(syncLine{Type: "PartnerAssetDeleteV1", Data: json.RawMessage(`{"assetId":"` + rpNext + `"}`), Ack: "PartnerAssetDeleteV1|7"})
	var buf bytes.Buffer
	if err := p.write(&buf, original, [][]byte{extra}); err != nil {
		t.Fatal(err)
	}
	if err := p.write(&buf, native, nil); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 lines, got %d: %s", len(lines), buf.String())
	}
	var items []syncLine
	for _, b := range lines {
		var l syncLine
		if err := json.Unmarshal([]byte(b), &l); err != nil {
			t.Fatal(err)
		}
		items = append(items, l)
	}
	if items[0].Type != "PartnerAssetDeleteV1" || !strings.HasPrefix(items[0].Ack, hiddenAckPrefix) || !bytes.Contains(items[0].Data, []byte(hiddenID(rpOld))) {
		t.Fatal("alias not first")
	}
	if items[1].Type != "SyncAckV1" || items[2].Ack != "AssetDeleteV1|1" || items[3].Type != "SyncAckV1" || items[4].Ack != "PartnerAssetDeleteV1|7" {
		t.Fatal("checkpoint fence missing")
	}
}
func TestRetirementStreamUnresolvedWritesNothing(t *testing.T) {
	p := retirementStreamWriter{owner: rpOwner, resolve: func(string, string) retirementDecision { return retirementUnresolved }}
	raw := encodeLine(syncLine{Type: "AssetDeleteV1", Data: json.RawMessage(`{"assetId":"` + rpOld + `"}`), Ack: "AssetDeleteV1|1"})
	var b bytes.Buffer
	if err := p.write(&b, raw, nil); !errors.Is(err, errRetirementUnresolved) || b.Len() != 0 {
		t.Fatal("unresolved event leaked")
	}
}

func TestRetirementTerminalStream(t *testing.T) {
	makeWriter := func() retirementStreamWriter {
		return retirementStreamWriter{
			owner: rpOwner,
			resolve: func(_, id string) retirementDecision {
				if id == rpOld {
					return retirementUnresolved
				}
				return retirementUnrelated
			},
			terminal: func(_, id string) string {
				if id == rpOld {
					return rpNew
				}
				return ""
			},
		}
	}
	line := func(typ, id, ack string) []byte {
		return encodeLine(syncLine{Type: typ, Data: json.RawMessage(`{"assetId":"` + id + `"}`), Ack: ack})
	}
	old := line("AssetDeleteV1", rpOld, "AssetDeleteV1|1")
	oldAlias := line("AssetDeleteV1", hiddenID(rpOld), "AssetDeleteV1|1")
	next := line("AssetDeleteV1", rpNew, "AssetDeleteV1|2")
	nextAlias := line("AssetDeleteV1", hiddenID(rpNew), "AssetDeleteV1|2")
	t.Run("pair releases only retired copy non-destructively", func(t *testing.T) {
		p := makeWriter()
		var b bytes.Buffer
		if err := p.write(&b, old, [][]byte{oldAlias}); err != nil || b.Len() != 0 {
			t.Fatal("old released before successor", err)
		}
		if err := p.write(&b, next, [][]byte{nextAlias}); err != nil {
			t.Fatal(err)
		}
		if err := p.finish(); err != nil {
			t.Fatal(err)
		}
		var items []syncLine
		for _, raw := range strings.Split(strings.TrimSpace(b.String()), "\n") {
			var l syncLine
			if err := json.Unmarshal([]byte(raw), &l); err != nil {
				t.Fatal(err)
			}
			items = append(items, l)
		}
		if len(items) != 6 || items[0].Type != "PartnerAssetDeleteV1" || !bytes.Contains(items[0].Data, []byte(hiddenID(rpOld))) || items[1].Type != "SyncAckV1" || items[2].Type != "PartnerAssetDeleteV1" || items[2].Ack != "AssetDeleteV1|1" || items[3].Type != "AssetDeleteV1" || items[3].Ack != hiddenAckPrefix+"own-delete-alias|"+rpNew || !bytes.Contains(items[3].Data, []byte(hiddenID(rpNew))) || items[4].Type != "SyncAckV1" || items[5].Type != "AssetDeleteV1" || items[5].Ack != "AssetDeleteV1|2" {
			t.Fatal("wrong retirement or successor events", b.String())
		}
	})
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"end of stream", nil},
		{"partner successor", line("PartnerAssetDeleteV1", rpNew, "PartnerAssetDeleteV1|2")},
		{"synthetic successor", line("AssetDeleteV1", hiddenID(rpNew), "io-hidden|2")},
		{"wrong ACK namespace", line("AssetDeleteV1", rpNew, "PartnerAssetDeleteV1|2")},
		{"unrelated own delete", line("AssetDeleteV1", rpNext, "AssetDeleteV1|3")},
		{"stream complete", line("SyncCompleteV1", "", "SyncCompleteV1|3")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := makeWriter()
			var b bytes.Buffer
			if err := p.write(&b, old, [][]byte{oldAlias}); err != nil {
				t.Fatal(err)
			}
			var err error
			if tc.raw != nil {
				err = p.write(&b, tc.raw, nil)
			}
			if err == nil {
				err = p.finish()
			}
			if !errors.Is(err, errRetirementUnresolved) || b.Len() != 0 {
				t.Fatal("unproved pair released", err)
			}
		})
	}
}

func TestRetirementOwnDeleteAliasCheckpointOrdering(t *testing.T) {
	p := retirementStreamWriter{owner: rpOwner, resolve: func(string, string) retirementDecision {
		return retirementUnrelated
	}}
	line := func(id, ack string) []byte {
		return encodeLine(syncLine{Type: "AssetDeleteV1", Data: json.RawMessage(`{"assetId":"` + id + `"}`), Ack: ack})
	}
	var b bytes.Buffer
	for i, id := range []string{rpNew, rpNext} {
		ack := []string{"AssetDeleteV1|1", "AssetDeleteV1|2"}[i]
		if err := p.write(&b, line(id, ack), [][]byte{line(hiddenID(id), ack)}); err != nil {
			t.Fatal(err)
		}
	}
	var items []syncLine
	for _, raw := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		var l syncLine
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			t.Fatal(err)
		}
		items = append(items, l)
	}
	wantTypes := []string{"AssetDeleteV1", "SyncAckV1", "AssetDeleteV1", "SyncAckV1", "AssetDeleteV1", "SyncAckV1", "AssetDeleteV1"}
	wantACKs := []string{hiddenAckPrefix + "own-delete-alias|" + rpNew, hiddenAckPrefix + "retirement-fence", "AssetDeleteV1|1", hiddenAckPrefix + "retirement-fence", hiddenAckPrefix + "own-delete-alias|" + rpNext, hiddenAckPrefix + "retirement-fence", "AssetDeleteV1|2"}
	if len(items) != len(wantTypes) {
		t.Fatal("missing boundary fences", b.String())
	}
	for i, item := range items {
		if item.Type != wantTypes[i] || item.Ack != wantACKs[i] {
			t.Fatalf("unexpected type/ACK at %d: %s", i, b.String())
		}
	}
	for i, id := range []string{hiddenID(rpNew), rpNew, hiddenID(rpNext), rpNext} {
		if !bytes.Contains(items[2*i].Data, []byte(id)) {
			t.Fatal("unexpected own delete order", b.String())
		}
	}
}
