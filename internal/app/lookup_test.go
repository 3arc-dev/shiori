package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
)

// enableAllProvidersForTest temporarily clears the default disable list so the
// legacy agy machinery keeps its coverage with fake binaries. The production
// default is covered by TestModelsSkipsDisabledProvider.
func enableAllProvidersForTest(t *testing.T) {
	t.Helper()
	previous := domain.DisabledProviders
	domain.DisabledProviders = nil
	t.Cleanup(func() { domain.DisabledProviders = previous })
}

func TestLookupModelCacheRefreshAndQuota(t *testing.T) {
	enableAllProvidersForTest(t)
	t.Setenv("SHIORI_CLAUDE_BIN", filepath.Join(t.TempDir(), "missing"))
	root := t.TempDir()
	t.Setenv("SHIORI_TEST_LOOKUP_TRACE", filepath.Join(root, "trace"))
	t.Setenv("SHIORI_WEBHOOK_SECRET", "synthetic-fixture-key")
	program := "#!/bin/sh\ntest -z \"$SHIORI_WEBHOOK_SECRET\" || exit 2\nprintf '%s\\n' \"$1\" >> \"$SHIORI_TEST_LOOKUP_TRACE\"\n"
	program += `case "$1" in
models) printf 'agy-test\tTest model\n-bad\tbad\nagy-test\tduplicate\n' ;;
--mode) printf '%s\n' 'SHIORI_MODELS [{"id":"openai-codex/codex-test","efforts":["off","high","max"],"defaultEffort":"high"},{"id":"other/pi-test"}]'  ;;
--json) printf '[{"provider":"fixture"}]\n' ;;
*) exit 2 ;;
esac`
	bin := filepath.Join(root, "binary")
	if err := os.WriteFile(bin, []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GROK_HOME", root)
	if err := os.Mkdir(filepath.Join(root, "agent-host"), 0700); err != nil {
		t.Fatal(err)
	}
	cache := `{"models":{
 "0001":{"name":"grok-4.7","parameterDefinitions":[{"id":"reasoning_effort","parameterType":{"enumParameter":{"values":[{"value":"low"},{"value":"xhigh"},{"value":"unknown"}]}}}],
 "variants":[{"isDefaultNonMaxConfig":true,"parameterValues":[{"id":"reasoning_effort","value":"xhigh"}]}]},
 "0002":{"name":"grok-4.6"},"0003":{"name":"unlisted"}}}`
	if err := os.WriteFile(filepath.Join(root, "agent-host", "models_cache.json"), []byte(cache), 0600); err != nil {
		t.Fatal(err)
	}
	cursorBin := filepath.Join(root, "grok-bin")
	cursorProgram := "#!/bin/sh\ntest -z \"$SHIORI_WEBHOOK_SECRET\" || exit 2\nprintf 'cursor-%s\\n' \"$1\" >> \"$SHIORI_TEST_LOOKUP_TRACE\"\nprintf 'You are logged in with cursor.com.\\n\\nDefault model: grok-4.7\\n\\nAvailable models:\\n  - default\\n  * grok-4.7 (default)\\n  - grok-4.6\u200b\\n  - -bad\\n'\n"
	if err := os.WriteFile(cursorBin, []byte(cursorProgram), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SHIORI_AGY_BIN", "SHIORI_PI_BIN", "SHIORI_QUOTA_BIN"} {
		t.Setenv(name, bin)
	}
	t.Setenv("SHIORI_GROK_BIN", cursorBin)
	t.Setenv("SHIORI_CODEX_BIN", fakeCodex(t, "codex-test"))
	var lookup Lookup
	want := ModelsResult{
		Codex:  []ModelOption{{ID: "codex-test", Label: "codex-test", Efforts: []string{"low", "ultra", "persistent"}, DefaultEffort: "low"}},
		Pi:     []ModelOption{{ID: "openai-codex/codex-test", Label: "openai-codex/codex-test", Efforts: []string{"off", "high", "max"}, DefaultEffort: "high"}, {ID: "other/pi-test", Label: "other/pi-test"}},
		Agy:    []ModelOption{{ID: "agy-test", Label: "Test model"}},
		Claude: claudeModels(nil, nil),
		Cursor: []ModelOption{{ID: "default", Label: "default"}, {ID: "grok-4.7", Label: "grok-4.7 (default)", Efforts: []string{"low", "xhigh"}, DefaultEffort: "xhigh"}, {ID: "grok-4.6", Label: "grok-4.6", Efforts: []string{}}},
	}
	for _, refresh := range []bool{false, false, true} {
		got, err := lookup.Models(context.Background(), refresh)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("bad models (refresh %t): %+v %v", refresh, got, err)
		}
	}
	if rows, err := lookup.Quota(context.Background(), ""); err != nil || len(rows) != 1 || !strings.Contains(string(rows[0]), "fixture") {
		t.Fatalf("bad quota: %v", err)
	}
	trace, err := os.ReadFile(os.Getenv("SHIORI_TEST_LOOKUP_TRACE"))
	if err != nil || strings.Count(string(trace), "models\n") != 4 || strings.Count(string(trace), "--mode\n") != 2 || strings.Count(string(trace), "--json\n") != 1 {
		t.Fatalf("bad refresh / command count: %q %v", trace, err)
	}
}

func TestLookupQuotaSelectsOnlyRequestedTool(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "quota-bin")
	script := `#!/bin/sh
test "$#" -eq 3 && test "$1" = "--json" && test "$2" = "--only" && test "$3" = "codex" || exit 1
printf '[{"tool":"codex","window":"weekly","remaining":30}]\n'
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_QUOTA_BIN", bin)
	var lookup Lookup
	if rows, err := lookup.Quota(context.Background(), "codex"); err != nil || len(rows) != 1 {
		t.Fatalf("expected codex quota: %v %v", rows, err)
	}
	if _, err := lookup.Quota(context.Background(), "codex,opencode"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("expected single tool validation, got %v", err)
	}
}

func TestLookupOutputLimitAndDeadline(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "binary")
	script := `#!/bin/sh
case "$1" in
large) /bin/dd if=/dev/zero bs=1048576 count=2 2>/dev/null ;;
slow) /bin/sleep 10 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := lookupCommandTimeout(context.Background(), bin, 4*time.Second, "large"); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("expected output limit: %v", err)
	}
	at := time.Now()
	if _, err := lookupCommandTimeout(context.Background(), bin, 200*time.Millisecond, "slow"); err == nil || time.Since(at) > 3*time.Second {
		t.Fatalf("deadline did not stop lookup: %v, %s", err, time.Since(at))
	}
}

func TestLookupModelsFailureDoesNotCache(t *testing.T) {
	enableAllProvidersForTest(t)
	t.Setenv("SHIORI_CLAUDE_BIN", filepath.Join(t.TempDir(), "missing"))
	root := t.TempDir()
	failBin := filepath.Join(root, "fail")
	okBin := filepath.Join(root, "ok")
	failScript := "#!/bin/sh\necho boom >&2\nexit 1\n"
	if err := os.WriteFile(failBin, []byte(failScript), 0700); err != nil {
		t.Fatal(err)
	}
	okScript := `#!/bin/sh
case "$1" in
models) printf 'agy-ok\tAgy OK\n' ;;
--mode) printf '%s\n' 'SHIORI_MODELS [{"id":"openai-codex/codex-ok"},{"id":"other/pi-ok"}]'  ;;
*) exit 2 ;;
esac
`
	if err := os.WriteFile(okBin, []byte(okScript), 0700); err != nil {
		t.Fatal(err)
	}
	var lookup Lookup
	t.Setenv("SHIORI_AGY_BIN", failBin)
	t.Setenv("SHIORI_PI_BIN", failBin)
	t.Setenv("SHIORI_GROK_BIN", failBin)
	t.Setenv("SHIORI_CODEX_BIN", filepath.Join(root, "missing"))
	t.Setenv("CODEX_HOME", root)
	if _, err := lookup.Models(context.Background(), false); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable when all fail, got %v", err)
	}
	editor := fakeAgyEditor(t, root)
	t.Setenv("SHIORI_AGY_BIN", editor)
	if _, err := lookup.Models(t.Context(), false); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("all failed with editor: %v", err)
	}
	t.Setenv("SHIORI_PI_BIN", okBin)
	t.Setenv("SHIORI_GROK_BIN", okBin)
	result, err := lookup.Models(t.Context(), false)
	if err != nil || result.Errors["agy"] != provider.ErrAgyEditor.Error() || lookup.cached {
		t.Fatalf("editor failure: %+v %v", result, err)
	}
	t.Setenv("SHIORI_AGY_BIN", failBin)
	t.Setenv("SHIORI_GROK_BIN", failBin)
	t.Setenv("SHIORI_CODEX_BIN", fakeCodex(t, "codex-ok"))
	// Partial failure returns available models without caching incomplete data.
	t.Setenv("SHIORI_PI_BIN", okBin)
	partial, err := lookup.Models(context.Background(), false)
	if err != nil || len(partial.Agy) != 0 || len(partial.Pi) != 2 || len(partial.Codex) != 1 {
		t.Fatalf("unexpected partial models: %+v %v", partial, err)
	}
	// A partial failure returns an error with stderr for each failed provider.
	if !strings.Contains(partial.Errors["agy"], "boom") || !strings.Contains(partial.Errors["cursor"], "boom") {
		t.Fatalf("expected per-provider errors with stderr on partial failure: %+v", partial.Errors)
	}
	// Once agy and pi succeed while cursor binary is absent, refresh=false caches the available list.
	t.Setenv("SHIORI_AGY_BIN", okBin)
	t.Setenv("SHIORI_GROK_BIN", filepath.Join(root, "missing-grok"))
	full, err := lookup.Models(context.Background(), false)
	if err != nil || len(full.Agy) != 1 || len(full.Pi) != 2 || len(full.Codex) != 1 || len(full.Claude) == 0 {
		t.Fatalf("expected full models after recovery: %+v %v", full, err)
	}
	// Cached full list survives subsequent failures unless refresh=true.
	t.Setenv("SHIORI_AGY_BIN", failBin)
	t.Setenv("SHIORI_PI_BIN", failBin)
	t.Setenv("SHIORI_GROK_BIN", failBin)
	cached, err := lookup.Models(context.Background(), false)
	if err != nil || !reflect.DeepEqual(cached, full) {
		t.Fatalf("expected cached models, got %+v %v", cached, err)
	}
	t.Setenv("SHIORI_CODEX_BIN", filepath.Join(root, "missing"))
	if _, err := lookup.Models(context.Background(), true); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable on refresh failure, got %v", err)
	}
}

func TestQuotaInjectsConfiguredOpenCodeGoKey(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "local"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "local", "config.json"), []byte(`{"opencodeGo":{"apiKey":"cfg-key"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "quota-bin")
	script := "#!/bin/sh\nprintf '[{\"provider\":\"%s\"}]\\n' \"$OPENCODE_API_KEY\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	os.Unsetenv("OPENCODE_API_KEY")
	t.Setenv("SHIORI_QUOTA_BIN", bin)
	var lookup Lookup
	lookup.root = root
	rows, err := lookup.Quota(context.Background(), "opencode")
	if err != nil || len(rows) != 1 || !strings.Contains(string(rows[0]), "cfg-key") {
		t.Fatalf("expected configured key injected into quota env: %v %v", rows, err)
	}
	// When the key is empty, omit the environment variable so ai-quota uses OpenCode's credentials.
	if err := os.WriteFile(filepath.Join(root, "local", "config.json"), []byte(`{"opencodeGo":{"apiKey":""}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rows, err = lookup.Quota(context.Background(), "")
	if err != nil || len(rows) != 1 || strings.Contains(string(rows[0]), "cfg-key") {
		t.Fatalf("expected no injection without configured key: %v %v", rows, err)
	}
}

func TestModelsSkipsDisabledProvider(t *testing.T) {
	t.Setenv("SHIORI_CLAUDE_BIN", filepath.Join(t.TempDir(), "missing"))
	// Explicitly disable agy because all providers are enabled by default.
	previous := domain.DisabledProviders
	domain.DisabledProviders = []string{"agy"}
	t.Cleanup(func() { domain.DisabledProviders = previous })
	root := t.TempDir()
	agyMarker := filepath.Join(root, "agy-ran")
	agyBin := filepath.Join(root, "agy")
	if err := os.WriteFile(agyBin, []byte("#!/bin/sh\nprintf ran > \""+agyMarker+"\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	okScript := "#!/bin/sh\ncase \"$1\" in\n--mode) printf '%s\\n' 'SHIORI_MODELS [{\"id\":\"other/pi-ok\"}]'  ;;\nmodels) printf 'auto - Auto\n' ;;\n*) exit 2 ;;\nesac\n"
	okBin := filepath.Join(root, "ok")
	if err := os.WriteFile(okBin, []byte(okScript), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_AGY_BIN", agyBin)
	t.Setenv("SHIORI_PI_BIN", okBin)
	t.Setenv("SHIORI_GROK_BIN", okBin)
	var lookup Lookup
	got, err := lookup.Models(context.Background(), false)
	if err != nil || len(got.Agy) != 0 || len(got.Pi) != 1 {
		t.Fatalf("unexpected models: %+v %v", got, err)
	}
	if _, err := os.Stat(agyMarker); !os.IsNotExist(err) {
		t.Fatalf("disabled provider binary was executed: %v", err)
	}
	// The skipped result still caches: no agy process is started on later calls either.
	if _, err := lookup.Models(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(agyMarker); !os.IsNotExist(err) {
		t.Fatalf("disabled provider binary was executed on cache hit: %v", err)
	}
}

func fakeCodex(t *testing.T, id string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "codex")
	script := `#!/bin/sh
[ "$1" = app-server ] || exit 1
read -r line
printf '%s\n' '{"id":1,"result":{}}'
read -r line
read -r line
printf '%s\n' '{"id":2,"result":{"data":[{"id":"` + id + `","displayName":"` + id + `","defaultReasoningEffort":"low","supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"ultra"},{"reasoningEffort":"persistent"},{"reasoningEffort":"unknown"}]},{"id":"hidden","hidden":true}]}}'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCodexIndependentLookup(t *testing.T) {
	t.Setenv("SHIORI_CLAUDE_BIN", filepath.Join(t.TempDir(), "missing"))
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	t.Setenv("SHIORI_PI_BIN", filepath.Join(root, "missing-pi"))
	t.Setenv("SHIORI_GROK_BIN", filepath.Join(root, "missing-grok"))
	t.Setenv("SHIORI_AGY_BIN", filepath.Join(root, "missing-agy"))
	t.Setenv("SHIORI_CODEX_BIN", fakeCodex(t, "server-model"))
	var l Lookup
	got, err := l.Models(context.Background(), true)
	if err != nil || !reflect.DeepEqual(got.Codex, []ModelOption{{ID: "server-model", Label: "server-model", Efforts: []string{"low", "ultra", "persistent"}, DefaultEffort: "low"}}) {
		t.Fatalf("server: %+v %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(root, "models_cache.json"), []byte(`{"models":[{"slug":"cache-model","display_name":"Cache","default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"medium"},{"effort":"max"}]},{"slug":"hidden","visibility":"hide"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CODEX_BIN", filepath.Join(root, "missing-codex"))
	got, err = l.Models(context.Background(), true)
	if err != nil || !reflect.DeepEqual(got.Codex, []ModelOption{{ID: "cache-model", Label: "Cache", Efforts: []string{"medium", "max"}, DefaultEffort: "medium"}}) {
		t.Fatalf("cache: %+v %v", got, err)
	}
}

func TestGrokModelsUnauthenticated(t *testing.T) {
	root := t.TempDir()
	unauthBin := filepath.Join(root, "grok-unauth")
	unauthScript := "#!/bin/sh\nprintf 'You are not authenticated.\\n\\nDefault model: default\\n\\nAvailable models:\\n  * default (default)\\n'\n"
	if err := os.WriteFile(unauthBin, []byte(unauthScript), 0700); err != nil {
		t.Fatal(err)
	}
	piBin := filepath.Join(root, "pi")
	if err := os.WriteFile(piBin, []byte("#!/bin/sh\nprintf 'provider model\\nother pi-ok\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_GROK_BIN", unauthBin)
	t.Setenv("SHIORI_PI_BIN", piBin)
	t.Setenv("SHIORI_AGY_BIN", filepath.Join(root, "missing-agy"))
	t.Setenv("SHIORI_CODEX_BIN", fakeCodex(t, "codex-ok"))
	var l Lookup
	got, err := l.Models(context.Background(), true)
	if err != nil {
		t.Fatalf("Models() error = %v", err)
	}
	if len(got.Cursor) != 0 || !strings.Contains(got.Errors["cursor"], "grok login") {
		t.Fatalf("unauthenticated grok should report error without models: models=%+v errors=%+v", got.Cursor, got.Errors)
	}
}

func TestGrokQuotaLiveAndCacheFallback(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("SHIORI_QUOTA_BIN", "")

	liveGrok := filepath.Join(root, "grok-live")
	liveScript := `#!/bin/sh
if [ "$1" = "usage" ] && [ "$2" = "--json" ]; then
  printf '{"status":"ok","plan":"Premium","period":"weekly","usedPercent":40.5,"resetsAt":"2026-12-18T09:40:50Z"}\n'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(liveGrok, []byte(liveScript), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_GROK_BIN", liveGrok)
	var l Lookup
	rows, err := l.Quota(context.Background(), "grokbot")
	if err != nil || len(rows) != 1 {
		t.Fatalf("live grok quota = %v, %v", rows, err)
	}
	var got quotaLimit
	if err := json.Unmarshal(rows[0], &got); err != nil {
		t.Fatal(err)
	}
	if got.Tool != "grokbot" || got.Window != "weekly" || got.Remaining == nil || *got.Remaining != 59.5 || got.Note != "live" {
		t.Fatalf("unexpected live quota row: %+v", got)
	}

	// When grok usage fails, fall back to the optional grokbot.json cache.
	failGrok := filepath.Join(root, "grok-fail")
	if err := os.WriteFile(failGrok, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_GROK_BIN", failGrok)
	cachePath := filepath.Join(root, "state", "ai-quota", "grokbot.json")
	if err := os.MkdirAll(filepath.Dir(cachePath), 0700); err != nil {
		t.Fatal(err)
	}
	cacheBody := `{"checked_at":"2026-12-14T08:00:00Z","resets_at":"2099-12-18T09:40:50Z","remaining_percent":25}`
	if err := os.WriteFile(cachePath, []byte(cacheBody), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err = l.Quota(context.Background(), "grokbot")
	if err != nil || len(rows) != 1 {
		t.Fatalf("fallback grok quota = %v, %v", rows, err)
	}
	if err := json.Unmarshal(rows[0], &got); err != nil {
		t.Fatal(err)
	}
	if got.Tool != "grokbot" || got.Remaining == nil || *got.Remaining != 25 || !strings.Contains(got.Note, "bot read") {
		t.Fatalf("unexpected fallback quota row: %+v", got)
	}
}

func TestClaudeModelEfforts(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/sh
 read -r line
 printf '%s\n' '{"response":{"request_id":"1","subtype":"success","response":{"models":[{"value":"opus-test","resolvedModel":"opus-test","supportedEffortLevels":["high"]},{"value":"default","resolvedModel":"opus-test"},{"value":"opus","resolvedModel":"opus-test","supportsEffort":true,"supportedEffortLevels":["low","max"]},{"value":"opus","resolvedModel":"opus-old","supportedEffortLevels":["high"]},{"value":"plan","resolvedModel":"opus"},{"value":"other","supportsEffort":false}]}}}'
 read -r line
 case "$line" in *'"opus"'*set_model*) ;; *) exit 1 ;; esac
 printf '%s\n' '{"response":{"request_id":"2","subtype":"success"}}'
 read -r line
 printf '%s\n' '{"response":{"request_id":"3","subtype":"success","response":{"applied":{"effort":"low"}}}}'
 `
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CLAUDE_BIN", bin)
	models, err := lookupClaude(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	options := claudeModels(models, []ModelOption{{ID: "anthropic/opus-test"}, {ID: "anthropic/opus-old"}})
	var ids []string
	for _, option := range options {
		ids = append(ids, option.ID)
	}
	if !reflect.DeepEqual(ids, []string{"default", "opus", "plan", "other", "sonnet", "haiku", "fable", "opusplan", "opus-old"}) {
		t.Fatalf("unexpected Claude options: %v", ids)
	}
	if options[1].ResolvedModel != "opus-test" || options[1].DefaultEffort != "low" || !reflect.DeepEqual(options[1].Efforts, []string{"low", "max"}) || options[3].Efforts == nil || len(options[3].Efforts) != 0 {
		t.Fatalf("%+v", options)
	}
	// A closed control channel must not cache the incomplete defaults.
	truncated, _, _ := strings.Cut(script, " case ")
	if err := os.WriteFile(bin, []byte(truncated), 0700); err != nil {
		t.Fatal(err)
	}
	models, err = lookupClaude(context.Background())
	if err == nil || len(models) != 4 || models[1].DefaultEffort != "" {
		t.Fatalf("incomplete settings: %+v %v", models, err)
	}
}

func TestClaudeBuiltInAliasTarget(t *testing.T) {
	for _, reported := range []bool{false, true} {
		bin := filepath.Join(t.TempDir(), "claude")
		models := `{"value":"plan","resolvedModel":"sonnet"}`
		want := ModelOption{ID: "sonnet", Label: "Sonnet"}
		if reported {
			models += `,{"value":"sonnet","displayName":"Live Sonnet","supportsEffort":false}`
			want.Label = "Live Sonnet"
			want.Efforts = []string{}
		}
		script := `#!/bin/sh
read -r line
echo '{"response":{"request_id":"1","subtype":"success","response":{"models":[` + models + `]}}}'
`
		if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SHIORI_CLAUDE_BIN", bin)
		live, err := lookupClaude(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		var got []ModelOption
		for _, m := range claudeModels(live, []ModelOption{{ID: "anthropic/sonnet"}}) {
			if m.ID == "sonnet" {
				got = append(got, m)
			}
		}
		if !reflect.DeepEqual(got, []ModelOption{want}) {
			t.Errorf("reported=%t: got %#v, want %#v", reported, got, want)
		}
	}
}

func TestModelProcessStopsWrapperChild(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		t.Run(map[bool]string{false: "close", true: "timeout"}[timeout], func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "codex")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 5 &\necho $!\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SHIORI_CODEX_BIN", bin)
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			_, scanner, stop, err := modelProcess(ctx, "codex")
			if err != nil {
				t.Fatal(err)
			}
			if !scanner.Scan() {
				stop()
				t.Fatalf("missing child PID: %v", scanner.Err())
			}
			pid, err := strconv.Atoi(scanner.Text())
			if err != nil {
				stop()
				t.Fatal(err)
			}
			start := time.Now()
			if timeout {
				scanner.Scan()
			}
			stop()
			if time.Since(start) > 2*time.Second {
				t.Fatal("scanner blocked past deadline")
			}
			if !timeout && ctx.Err() != nil {
				t.Fatal("close waited for deadline")
			}
			for deadline := time.Now().Add(time.Second); syscall.Kill(pid, 0) != syscall.ESRCH; {
				if time.Now().After(deadline) {
					t.Fatal("wrapper child survived cleanup")
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
