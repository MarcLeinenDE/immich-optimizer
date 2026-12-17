package proxy

import (
	"crypto/sha1"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/downloadalias"
	"github.com/miguelangel-nubla/immich-optimizer/internal/domain/entity"
)

func TestReuseAssessment(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*downloadalias.Candidate, *downloadalias.Digests, *downloadalias.Digests, *entity.Marker, *entity.ConvertResult)
		want   reuseAssessment
	}{
		{"different output", nil, reuseNeedsPolicy},
		{"same bytes", func(_ *downloadalias.Candidate, b, d *downloadalias.Digests, _ *entity.Marker, r *entity.ConvertResult) {
			*d = *b
			r.OutputSize = b.Size
			r.Marker.OutputSize = b.Size
			r.Marker.OutputSHA1 = b.SHA1
		}, reuseSameBytes},
		{"keep", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, _ *entity.Marker, r *entity.ConvertResult) {
			r.Outcome = entity.OutcomeUnchanged
		}, reuseFallback},
		{"unchecked", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, _ *entity.Marker, r *entity.ConvertResult) {
			r.Checked = false
		}, reuseFallback},
		{"no marker", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, _ *entity.Marker, r *entity.ConvertResult) {
			r.Marker = nil
		}, reuseFallback},
		{"changed config", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, _ *entity.Marker, r *entity.ConvertResult) {
			r.Marker.ConfigSHA256 = strings.Repeat("b", 64)
		}, reuseFallback},
		{"changed task", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, _ *entity.Marker, r *entity.ConvertResult) {
			r.Marker.Task = "other"
		}, reuseFallback},
		{"changed command", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, _ *entity.Marker, r *entity.ConvertResult) {
			r.Marker.TaskCommand = "other"
		}, reuseFallback},
		{"motion", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, _ *entity.Marker, r *entity.ConvertResult) {
			r.Marker.MotionPhotos = "drop_video"
		}, reuseFallback},
		{"gain map", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, m *entity.Marker, _ *entity.ConvertResult) {
			m.GainMaps = "drop"
		}, reuseFallback},
		{"pending marker", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, m *entity.Marker, _ *entity.ConvertResult) {
			m.State = "pending"
		}, reuseFallback},
		{"wrong stored hash", func(_ *downloadalias.Candidate, b, _ *downloadalias.Digests, _ *entity.Marker, _ *entity.ConvertResult) {
			b.SHA1 = strings.Repeat("e", 40)
		}, reuseFallback},
		{"wrong output hash", func(_ *downloadalias.Candidate, _, d *downloadalias.Digests, _ *entity.Marker, _ *entity.ConvertResult) {
			d.SHA1 = strings.Repeat("e", 40)
		}, reuseFallback},
		{"larger than regular but already stored", func(_ *downloadalias.Candidate, b, _ *downloadalias.Digests, m *entity.Marker, _ *entity.ConvertResult) {
			b.Size = 90
			m.OutputSize = 90
		}, reuseNeedsPolicy},
		{"stored not smaller than upload", func(_ *downloadalias.Candidate, b, _ *downloadalias.Digests, m *entity.Marker, _ *entity.ConvertResult) {
			b.Size = 100
			m.OutputSize = 100
		}, reuseFallback},
		{"regular not smaller than upload", func(_ *downloadalias.Candidate, _, d *downloadalias.Digests, _ *entity.Marker, r *entity.ConvertResult) {
			d.Size = 100
			r.OutputSize = 100
			r.Marker.OutputSize = 100
		}, reuseFallback},
		{"larger than regular with changed task", func(_ *downloadalias.Candidate, b, _ *downloadalias.Digests, m *entity.Marker, r *entity.ConvertResult) {
			b.Size = 90
			m.OutputSize = 90
			r.Marker.Task = "other"
		}, reuseFallback},
		{"wrong output format", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, _ *entity.Marker, r *entity.ConvertResult) {
			r.DeliverName = "file.png"
			r.Marker.OutputName = "file.png"
		}, reuseFallback},
		{"old schema", func(_ *downloadalias.Candidate, _, _ *downloadalias.Digests, m *entity.Marker, _ *entity.ConvertResult) {
			m.V = 0
		}, reuseFallback},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := sha1.Sum([]byte("B"))
			b := downloadalias.Digests{SHA1: hex.EncodeToString(h[:]), SHA256: strings.Repeat("b", 64), Size: 40}
			d := downloadalias.Digests{SHA1: strings.Repeat("d", 40), SHA256: strings.Repeat("d", 64), Size: 80}
			c := downloadalias.Candidate{Asset: downloadalias.Asset{Name: "asset.webp", Stored: h}, Metadata: downloadalias.Metadata{SHA1: strings.Repeat("c", 40), StoredSHA1: b.SHA1, Size: 100}}
			source := &entity.Marker{V: entity.MarkerVersion, OutputSHA1: b.SHA1, OutputSize: b.Size, OutputName: "asset.webp", Task: "test", TaskCommand: "some command", ConfigSHA256: strings.Repeat("a", 64)}
			m := &entity.Marker{V: entity.MarkerVersion, SHA1: c.Metadata.SHA1, Size: 100, OutputSHA1: d.SHA1, OutputSize: d.Size, OutputName: "file.webp", Task: source.Task, TaskCommand: source.TaskCommand, ConfigSHA256: source.ConfigSHA256, Source: string(entity.SourceProxy)}
			r := &entity.ConvertResult{Outcome: entity.OutcomeOptimized, Checked: true, OriginalSize: 100, OutputSize: d.Size, DeliverName: m.OutputName, Marker: m}
			if tt.change != nil {
				tt.change(&c, &b, &d, source, r)
			}
			if got := assessReuse(c, b, d, source, r); got != tt.want {
				t.Fatalf("got %s want %s", got, tt.want)
			}
		})
	}
}
