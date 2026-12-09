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
