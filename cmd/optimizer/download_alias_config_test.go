package main

import (
	"strings"
	"testing"
)

func TestProxyDownloadReuseConfig(t *testing.T) {
	clearConfigEnv(t)
	tasks := writeTestTasksFile(t)
	base := []string{"-mode", "proxy", "-immich_url", "http://immich.example", "-tasks_file", tasks}
	parse := func(args ...string) string {
		t.Helper()
		c, err := parseConfig(append(append([]string(nil), base...), args...))
		if err != nil {
			t.Fatal(err)
		}
		return c.ProxyDownloadReuse
	}
	if got := parse(); got != "off" {
		t.Fatalf("default: %q", got)
	}
	for _, v := range []string{"observe", "reuse", "off"} {
		t.Setenv("IO_PROXY_DOWNLOAD_REUSE", v)
		if got := parse(); got != v {
			t.Fatalf("env: %q", got)
		}
	}
	t.Setenv("IO_PROXY_DOWNLOAD_REUSE", "reuse")
	if got := parse("-proxy_download_reuse", "off"); got != "off" {
		t.Fatal("flag does not override environment")
	}
	for _, v := range []string{"true", "invalid", "REUSE", "reuse,observe"} {
		t.Setenv("IO_PROXY_DOWNLOAD_REUSE", v)
		if _, err := parseConfig(base); err == nil || !strings.Contains(err.Error(), "proxy_download_reuse") {
			t.Fatal("invalid setting accepted")
		}
	}
	t.Setenv("IO_PROXY_DOWNLOAD_REUSE", "")
	t.Setenv("IO_RESEARCH_DOWNLOAD_ALIASES", "true")
	t.Setenv("IO_RESEARCH_UPLOAD_ALIAS_SHADOW", "true")
	t.Setenv("IO_RESEARCH_REUSE_DOWNLOADS", "true")
	if got := parse(); got != "off" {
		t.Fatal("legacy research environment enabled the feature")
	}
	// Disabling conversions remains a native pass-through setting, not a
	// startup error; the runtime gates reject the optional feature.
	c, err := parseConfig(append(append([]string(nil), base...), "-proxy_download_reuse", "reuse", "-proxy_convert_downloads=false", "-proxy_convert_uploads=false"))
	if err != nil || c.ProxyConvertDownloads || c.ProxyConvertUploads {
		t.Fatal("pass-through settings changed")
	}
}
