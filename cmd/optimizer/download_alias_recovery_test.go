package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAliasRecoveryCommand(t *testing.T) {
	const secret = "synthetic-recovery-key"
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-Api-Key") != secret {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case http.MethodGet + " /api/users/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "11111111-1111-4111-8111-111111111111"})
		case http.MethodPost + " /api/search/metadata":
			_ = json.NewEncoder(w).Encode(map[string]any{"assets": map[string]any{"items": []any{}, "nextCursor": nil}})
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer s.Close()
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	if err := os.WriteFile(key, []byte(secret+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-immich_url", s.URL, "-undone_dir", dir, "-api_key_file", key}
	for _, tc := range []struct {
		name  string
		extra []string
	}{
		{"asset cap", []string{"-max_assets", "100001"}},
		{"record cap", []string{"-max_records", "0"}},
		{"timeout", []string{"-timeout", "0s"}},
		{"unexpected argument", []string{"unused"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls.Load()
			var out, diag bytes.Buffer
			if err := runAliasRecovery(context.Background(), append(append([]string(nil), args...), tc.extra...), &out, &diag); err == nil {
				t.Fatal("invalid accepted")
			}
			if calls.Load() != before || strings.Contains(out.String()+diag.String(), secret) {
				t.Fatal("invalid command had side effects")
			}
		})
	}
	var out, diag bytes.Buffer
	if err := runAliasRecovery(context.Background(), args, &out, &diag); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || !strings.Contains(out.String(), "hints=0 ambiguous=0") || strings.Contains(out.String()+diag.String(), secret) {
		t.Fatal("unexpected recovery result")
	}
	for _, bad := range []string{"", "first\nsecond", "first,second", "first\rsecond", strings.Repeat("x", 4097)} {
		if err := os.WriteFile(key, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		before := calls.Load()
		if err := runAliasRecovery(context.Background(), args, &out, &diag); err == nil || calls.Load() != before {
			t.Fatal("invalid key reached server")
		}
	}
	before := calls.Load()
	if err := runAliasRecovery(context.Background(), []string{"-help"}, &out, &diag); err != nil || calls.Load() != before {
		t.Fatal("help failed")
	}
}

func TestAliasPruneCommand(t *testing.T) {
	var out, diag bytes.Buffer
	ctx := context.Background()
	dir := t.TempDir()
	if err := runAliasPrune(ctx, []string{"-undone_dir", dir}, &out, &diag); err != nil || !strings.Contains(out.String(), "apply=false eligible=0 removed=0") {
		t.Fatal("preview failed")
	}
	if _, err := os.Stat(filepath.Join(dir, ".download-alias-index")); !os.IsNotExist(err) {
		t.Fatal("preview created cache")
	}
	if err := runAliasPrune(ctx, []string{"-undone_dir", dir, "-older_than", "1h", "-apply"}, &out, &diag); err == nil {
		t.Fatal("invalid age accepted")
	}
	if err := runAliasPrune(ctx, []string{"-undone_dir", dir, "-apply"}, &out, &diag); err != nil || !strings.Contains(out.String(), "apply=true eligible=0 removed=0") {
		t.Fatal("apply failed")
	}
}
