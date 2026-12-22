package app

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/provider"
)

func TestNativeQuota(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHIORI_STATE_DIR", root)
	t.Setenv("SHIORI_AGY_BIN", "")
	t.Setenv("PATH", root)
	t.Setenv("SHIORI_CODEX_BIN", "codex")
	t.Setenv("SHIORI_QUOTA_BIN", "")
	for name, script := range map[string]string{
		"codex": `read init
echo '{"id":1,"result":{}}'
read initialized
read method
case "$method" in
 *account/rateLimits/read*) echo '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":25,"windowDurationMins":10080,"resetsAt":1900000000},"secondary":{"usedPercent":5,"windowDurationMins":300}}}}';;
esac`,
		"agy": `if [ "$1" = "--version" ]; then echo 'agy 1.1.11'; exit; fi
[ "$*" = "-p /usage --output-format json" ] || exit 1
echo '{"command":{"data":{"groups":[{"buckets":[{"id":"gemini-weekly","remaining_fraction":0.4,"reset_time":"2030-01-01T00:00:00Z"},{"id":"3p-5h","disabled":true}]}]}}}'`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	rows := CollectQuota(context.Background(), []string{"codex", "agy"}, "")
	if len(rows) != 4 || rows[0].Window != "5h" || rows[1].Window != "weekly" || rows[1].Reset.Unix() != 1900000000 || *rows[1].Remaining != 75 || rows[2].Note != "disabled" || rows[2].Remaining != nil || *rows[3].Remaining != 40 {
		t.Fatalf("%+v", rows)
	}
	t.Setenv("SHIORI_CODEX_BIN", filepath.Join(root, "missing"))
	dir := filepath.Join(root, ".codex/sessions/2026")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	history := `bad json
{"timestamp":"2026-01-01T00:00:00Z","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":10,"window_minutes":90}}}}
{"timestamp":"2026-01-02T00:00:00Z","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":101}}}}`
	if err := os.WriteFile(filepath.Join(dir, "saved.jsonl"), []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	rows = CollectQuota(context.Background(), []string{"codex"}, "")
	if len(rows) != 1 || rows[0].Window != "90m" || *rows[0].Remaining != 90 || !strings.HasPrefix(rows[0].Note, "last seen at ") {
		t.Fatalf("%+v", rows)
	}
}

type quotaTransport struct{ t *testing.T }

func (q quotaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.String() != "https://opencode.ai/inference/go/v1/usage" || req.Header.Get("Authorization") != "Bearer configured" {
		q.t.Error("unexpected quota request")
	}
	body := `{"usage":{"rolling":{"percent":15.5,"resetsAt":1900000000},"weekly":{"percent":30,"resetsAt":1900000000},"monthly":{"percent":99,"resetsAt":1900000000}}}`
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestOpenCodeQuota(t *testing.T) {
	original := http.DefaultTransport
	http.DefaultTransport = quotaTransport{t}
	t.Cleanup(func() { http.DefaultTransport = original })
	t.Setenv("OPENCODE_API_KEY", "environment")
	rows := CollectQuota(context.Background(), []string{"opencode"}, "configured")
	if len(rows) != 3 || *rows[0].Remaining != 84.5 || rows[2].Window != "monthly" {
		t.Fatalf("%+v", rows)
	}
	reset := time.Date(2026, 3, 31, 0, 0, 0, 0, time.UTC)
	rows[2].Reset = &reset
	rows[2].enrich(reset.Add(-31 * 12 * time.Hour))
	if *rows[2].TimeLeft != 50 {
		t.Fatal(*rows[2].TimeLeft)
	}
}

func TestQuotaBinUsesProviderPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", "")
	for _, name := range []string{"agy", "grok"} {
		bin := filepath.Join(dir, name)
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if got := quotaBin([]string{"PATH=" + dir}, name); got != bin {
			t.Fatalf("got %q, want %q", got, bin)
		}
	}
}

func TestQuotaWithoutHomeIgnoresLocalGrok(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, key := range []string{"HOME", "PATH", "SHIORI_GROK_BIN", "XDG_STATE_HOME"} {
		t.Setenv(key, "")
	}
	if err := os.MkdirAll(".grok/bin", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".grok/bin/grok", []byte("#!/bin/sh\necho ran > marker\n"), 0700); err != nil {
		t.Fatal(err)
	}
	CollectQuota(t.Context(), []string{"grokbot"}, "")
	if _, err := os.Stat("marker"); !os.IsNotExist(err) {
		t.Fatal("executed local grok without HOME")
	}
}

func TestNativeQuotaProviderOverrides(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	t.Setenv("HOME", root)
	t.Setenv("PATH", root)
	t.Setenv("XDG_STATE_HOME", root)
	local := filepath.Join(root, "local")
	if err := os.Mkdir(local, 0700); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"SHIORI_CODEX_BIN", "SHIORI_AGY_BIN", "SHIORI_GROK_BIN"} {
		t.Setenv(key, filepath.Join(root, "environment"))
	}
	for _, name := range []string{"configured", "environment"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("#!/bin/sh\necho \"$1\" >> \"$0.log\"\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	config := strings.ReplaceAll(`{"codex":"BIN","agy":"BIN","cursor":"BIN"}`, "BIN", filepath.Join(root, "configured"))
	for _, name := range []string{"configured", "environment"} {
		if err := os.WriteFile(filepath.Join(local, "provider-paths.json"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		CollectQuota(t.Context(), []string{"codex", "agy", "grokbot"}, "")
		data, err := os.ReadFile(filepath.Join(root, name+".log"))
		for _, arg := range []string{"app-server", "--version", "usage"} {
			if err != nil || !strings.Contains(string(data), arg+"\n") {
				t.Fatalf("%s missing %s: %q %v", name, arg, data, err)
			}
		}
		config = "{}"
	}
}

func fakeAgyEditor(t *testing.T, root string) string {
	t.Helper()
	t.Setenv("SHIORI_STATE_DIR", root)
	editor := filepath.Join(root, "Contents/Resources/app/bin/antigravity")
	if err := os.MkdirAll(filepath.Dir(editor), 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "editor-ran")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\necho ran > \""+marker+"\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Error("editor was executed")
		}
	})
	link := filepath.Join(root, "agy")
	if err := os.Symlink(editor, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func TestAgyQuotaRejectsEditor(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	fakeAgyEditor(t, root)
	dir := t.TempDir()
	cli := filepath.Join(dir, "agy")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+":"+dir)
	t.Setenv("SHIORI_AGY_BIN", "agy")
	if _, err := agyQuota(t.Context()); err != provider.ErrAgyEditor {
		t.Fatalf("explicit editor: %v", err)
	}
	t.Setenv("SHIORI_AGY_BIN", "")
	fallback := t.TempDir()
	if err := os.Symlink(cli, filepath.Join(fallback, "agy")); err != nil {
		t.Fatal(err)
	}
	if got, err := agyQuotaBin(t.Context(), providerEnv(), fallback, root); err != nil || got != cli {
		t.Fatalf("later CLI: %q %v", got, err)
	}
	if got, err := agyQuotaBin(t.Context(), []string{"PATH=" + root}, dir, root); err != nil || got != cli {
		t.Fatalf("fallback CLI: %q %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := agyQuotaBin(ctx, nil, "", root); err != context.Canceled {
		t.Fatalf("canceled bundle search: %v", err)
	}
	for _, path := range []string{"", root} {
		if _, err := agyQuotaBin(t.Context(), []string{"PATH=" + path}, "", root); err != provider.ErrAgyEditor {
			t.Fatalf("editor via PATH %q or bundle: %v", path, err)
		}
	}
}
