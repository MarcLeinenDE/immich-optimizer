package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/internal/adapter/downloadalias"
)

// runAliasRecovery is an explicit one-shot maintenance command. It does not
// start any server or load normal optimizer modes, keys, tasks, or env config.
func runAliasRecovery(parent context.Context, args []string, out, diagnostics io.Writer) error {
	fs := flag.NewFlagSet("download-alias-recover", flag.ContinueOnError)
	fs.SetOutput(diagnostics)
	var upstream, undoneDir, keyFile string
	var assets, records int
	var timeout time.Duration
	fs.StringVar(&upstream, "immich_url", "", "Direct trusted Immich base URL")
	fs.StringVar(&undoneDir, "undone_dir", "", "Existing optimizer undone directory (absolute path)")
	fs.StringVar(&keyFile, "api_key_file", "", "File containing exactly one owner-scoped Immich API key")
	fs.IntVar(&assets, "max_assets", 100000, "Maximum assets inspected (1..100000)")
	fs.IntVar(&records, "max_records", 100000, "Maximum download metadata records inspected (1..100000)")
	fs.DurationVar(&timeout, "timeout", 15*time.Minute, "Whole maintenance context deadline (positive, at most 1h)")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 0 || upstream == "" || keyFile == "" || !filepath.IsAbs(undoneDir) ||
		assets < 1 || assets > 100000 || records < 1 || records > 100000 || timeout <= 0 || timeout > time.Hour {
		return errors.New("invalid recovery arguments; use download-alias-recover -help")
	}
	if st, err := os.Stat(undoneDir); err != nil || !st.IsDir() {
		return errors.New("existing undone directory required")
	}
	key, err := readRecoveryKey(keyFile)
	if err != nil {
		return err
	}
	h := http.Header{}
	h.Set("X-Api-Key", key)
	native, err := downloadalias.NewNative(upstream, h, nil)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	index := downloadalias.NewDirectIndex(filepath.Join(undoneDir, ".download-alias-index"))
	report, err := index.RestoreFromNative(ctx, native, assets, records)
	if err != nil {
		return fmt.Errorf("recovery incomplete (published hints=%d, ambiguous=%d): %w", report.Hints, report.Ambiguous, err)
	}
	_, err = fmt.Fprintf(out, "Recovery complete: hints=%d ambiguous=%d (untrusted cache hints, not verified backups)\n", report.Hints, report.Ambiguous)
	return err
}

func readRecoveryKey(path string) (string, error) {
	// Operator-selected secret file, never a flag value or log field.
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("unable to open recovery key file")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4096 {
		return "", errors.New("invalid recovery key file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(raw) > 4096 {
		return "", errors.New("invalid recovery key file")
	}
	key := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if key == "" {
		return "", errors.New("empty recovery key")
	}
	for _, r := range key {
		if r <= 32 || r >= 127 || r == ',' {
			return "", errors.New("recovery requires exactly one API key")
		}
	}
	return key, nil
}

func runAliasPrune(ctx context.Context, args []string, out, diagnostics io.Writer) error {
	fs := flag.NewFlagSet("download-alias-prune", flag.ContinueOnError)
	fs.SetOutput(diagnostics)
	var undoneDir string
	var age time.Duration
	var apply bool
	fs.StringVar(&undoneDir, "undone_dir", "", "Existing optimizer undone directory (absolute path)")
	fs.DurationVar(&age, "older_than", 90*24*time.Hour, "Age since last cache record write; minimum 24h")
	fs.BoolVar(&apply, "apply", false, "Actually remove eligible local hints; default is preview")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 0 || !filepath.IsAbs(undoneDir) || age < 24*time.Hour {
		return errors.New("invalid prune arguments")
	}
	if st, err := os.Stat(undoneDir); err != nil || !st.IsDir() {
		return errors.New("existing undone directory required")
	}
	index := downloadalias.NewDirectIndex(filepath.Join(undoneDir, ".download-alias-index"))
	report, err := index.PruneBefore(ctx, time.Now().Add(-age), apply)
	if err != nil {
		return fmt.Errorf("local cache prune incomplete (removed=%d): %w", report.Removed, err)
	}
	_, err = fmt.Fprintf(out, "Local hint retention: apply=%t eligible=%d removed=%d ambiguous=%d skipped=%d\n", apply, report.Eligible, report.Removed, report.Ambiguous, report.Skipped)
	return err
}
