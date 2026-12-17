package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/miguelangel-nubla/immich-optimizer/internal/audit"
	"github.com/miguelangel-nubla/immich-optimizer/internal/domain/entity"
)

func TestReuseDeliveryFallback(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{false: "selected bytes", true: "missing candidate falls back"}[missing], func(t *testing.T) {
			dir := t.TempDir()
			body, ct := uploadBody(t, "download.png", "actual C")
			spool := filepath.Join(dir, "spool")
			if err := os.WriteFile(spool, body.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			_, p, err := mime.ParseMediaType(ct)
			if err != nil {
				t.Fatal(err)
			}
			s := newTestServer(t, "http://127.0.0.1:1", &fakeConverter{})
			targets, _, _, err := s.extractTargets(spool, p["boundary"])
			if err != nil || len(targets) != 1 {
				t.Fatalf("extract: %v", err)
			}
			target := targets[0]
			defer os.Remove(target.srcPath)
			regPath, reusePath := filepath.Join(dir, "regular.webp"), filepath.Join(dir, "reuse.webp")
			if err := os.WriteFile(regPath, []byte("regular D"), 0600); err != nil {
				t.Fatal(err)
			}
			if !missing {
				if err := os.WriteFile(reusePath, []byte("stored B"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			regMarker := &entity.Marker{V: entity.MarkerVersion, SHA1: sha1Hex("actual C"), OutputSHA1: sha1Hex("regular D"), Task: "regular", OutputName: "download.webp"}
			reuseMarker := *regMarker
			reuseMarker.OutputSHA1 = sha1Hex("stored B")
			reuseMarker.Task = "download-derivative-reuse"
			reg := &entity.ConvertResult{DeliverPath: regPath, DeliverName: "download.webp", Marker: regMarker, Release: func() { _ = os.Remove(regPath) }}
			reuse := *reg
			reuse.DeliverPath = reusePath
			reuse.Marker = &reuseMarker
			reuse.Release = func() { _ = os.Remove(reusePath); reg.Release() }
			target.res, target.regular = &reuse, reg
			path, ct, err := s.buildOutgoingWithReuseFallback(context.Background(), spool, p["boundary"], targets)
			if err != nil {
				t.Fatal(err)
			}
			defer os.Remove(path)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			_, q, err := mime.ParseMediaType(ct)
			if err != nil {
				t.Fatal(err)
			}
			r := multipart.NewReader(bytes.NewReader(data), q["boundary"])
			var actual, metadata string
			for {
				part, err := r.NextPart()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				content, err := io.ReadAll(part)
				if err != nil {
					t.Fatal(err)
				}
				switch part.FormName() {
				case "assetData":
					actual = string(content)
				case "metadata":
					metadata = string(content)
				}
			}
			want, task := "stored B", "download-derivative-reuse"
			if missing {
				want, task = "regular D", "regular"
			}
			if actual != want || !strings.Contains(metadata, sha1Hex(want)) || !strings.Contains(metadata, task) {
				t.Fatal("bytes and marker did not agree")
			}
			if (target.regular == nil) != missing {
				t.Fatal("fallback state incorrect")
			}
			if _, err := os.Stat(regPath); err != nil {
				t.Fatal("regular result released too early")
			}
			if data, err := os.ReadFile(target.srcPath); err != nil || string(data) != "actual C" {
				t.Fatal("original input changed")
			}
			target.res.Release()
			for _, p := range []string{regPath, reusePath} {
				if _, err := os.Stat(p); !os.IsNotExist(err) {
					t.Fatal("output not cleaned")
				}
			}
		})
	}
}

func TestReuseDeliveryAuditAndMarker(t *testing.T) {
	up := newUpstream(t)
	path := filepath.Join(t.TempDir(), "audit.log")
	log, err := audit.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := newTestServer(t, up.srv.URL, &fakeConverter{}, func(c *Config) { c.Audit = log })
	m := &entity.Marker{SHA1: sha1Hex("actual C"), OutputSHA1: sha1Hex("stored B"), Task: "download-derivative-reuse"}
	target := &targetPart{fileName: "download.png", regular: &entity.ConvertResult{}, res: &entity.ConvertResult{Outcome: entity.OutcomeOptimized, OriginalSize: 100, OutputSize: 40, Marker: m}}
	targets := []*targetPart{target}
	result := jobResult{status: http.StatusOK, body: []byte(`{"id":"asset-b","status":"duplicate"}`)}
	// No request, including GET/PUT of the old marker, is needed.
	s.markDuplicate(context.Background(), nil, jobSpec{}, targets, result)
	if up.count() != 0 || up.checks != 0 {
		t.Fatal("existing marker touched")
	}
	s.auditUpload(targets, result)
	s.auditUpload(targets, jobResult{status: http.StatusServiceUnavailable})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatal("expected two audit entries")
	}
	for i, line := range lines {
		var e audit.Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		want := "duplicate"
		if i == 1 {
			want = "upload_failed"
		}
		if e.Event != want || e.Task != m.Task || e.OriginalSHA1 != m.SHA1 || e.ConvertedSHA1 != m.OutputSHA1 || e.OriginalBytes != 100 || e.ConvertedBytes != 40 {
			t.Fatalf("wrong audit entry: %+v", e)
		}
	}
}
