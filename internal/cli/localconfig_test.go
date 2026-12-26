package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/socketclient"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestOpencodeGoKeyConfig(t *testing.T) {
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if opencodeGoKeyConfigured(root) {
		t.Fatal("expected unconfigured with no config.json")
	}

	// Setting the key preserves existing sections.
	configPath := filepath.Join(root, "local", "config.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`{"webhook":{"url":"https://example.com/hook"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := setOpencodeGoKey(store, " test-key "); err != nil {
		t.Fatal(err)
	}
	if !opencodeGoKeyConfigured(root) {
		t.Fatal("expected configured after set")
	}
	var config map[string]any
	if err := json.Unmarshal(mustRead(t, configPath), &config); err != nil {
		t.Fatal(err)
	}
	if got := config["webhook"].(map[string]any)["url"]; got != "https://example.com/hook" {
		t.Fatalf("webhook section must survive: %v", config)
	}
	if got := config["opencodeGo"].(map[string]any)["apiKey"]; got != "test-key" {
		t.Fatalf("expected stored key, got %v", config["opencodeGo"])
	}

	// Clearing the key removes the opencodeGo section and keeps webhook settings.
	if err := setOpencodeGoKey(store, ""); err != nil {
		t.Fatal(err)
	}
	if opencodeGoKeyConfigured(root) {
		t.Fatal("expected unconfigured after clear")
	}
	// Decode into a fresh map so keys from the previous read do not linger.
	var afterClear map[string]any
	if err := json.Unmarshal(mustRead(t, configPath), &afterClear); err != nil {
		t.Fatal(err)
	}
	config = afterClear
	if _, ok := config["opencodeGo"]; ok {
		t.Fatalf("opencodeGo section should be removed: %v", config)
	}
	if got := config["webhook"].(map[string]any)["url"]; got != "https://example.com/hook" {
		t.Fatalf("webhook section must survive clear: %v", config)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Test reading, saving, and clearing the key over the UI socket (_serve-ui).
func TestE2EOpencodeGoKeyOverUISocket(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "shiori-core")
	build := exec.Command("go", "build", "-o", bin, "../../cmd/shiori")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	root := t.TempDir()
	env := append(os.Environ(), "SHIORI_STATE_DIR="+root)
	client, err := socketclient.LaunchCore(bin, env)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var got struct{ Configured bool }
	if err := client.Call(ctx, "opencodeGo.key.get", struct{}{}, &got); err != nil || got.Configured {
		t.Fatalf("expected unconfigured initially: %+v %v", got, err)
	}
	if err := client.Call(ctx, "opencodeGo.key.set", map[string]string{"apiKey": " e2e-key "}, &got); err != nil || !got.Configured {
		t.Fatalf("expected configured after set: %+v %v", got, err)
	}
	data, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"apiKey": "e2e-key"`) {
		t.Fatalf("config.json should hold trimmed key: %s", data)
	}
	if err := client.Call(ctx, "opencodeGo.key.set", map[string]string{"apiKey": ""}, &got); err != nil || got.Configured {
		t.Fatalf("expected unconfigured after clear: %+v %v", got, err)
	}
}

func TestApprovalSettingsOverUIAPI(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	if err := os.WriteFile(path, []byte(`{"opencodeGo":{"apiKey":"test-key"},"autoApprove":{"commands":["pwd"],"judge":{"enabled":false,"futureField":{"value":1}},"futureField":[1,2]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := commandLine{store: store}
	methods := c.uiMethods(nil, func(error) {})
	get, set := methods["approvalSettings.get"], methods["approvalSettings.set"]
	ctx := context.Background()

	result, rpcErr := get(ctx, nil)
	settings, ok := result.(app.ApprovalSettings)
	if rpcErr != nil || !ok || settings.MCP == nil || len(settings.Commands) != 1 || settings.Commands[0] != "pwd" {
		t.Fatalf("could not load existing approval settings: %+v, %v", result, rpcErr)
	}

	before := string(mustRead(t, path))
	for _, params := range []string{
		`{}`,
		`{"settings":{"mcp":[],"commands":["["]}}`,
		`{"settings":{"mcp":[{"server":"shiori","tool":""}],"commands":[]}}`,
	} {
		if _, rpcErr := set(ctx, json.RawMessage(params)); rpcErr == nil || rpcErr.Code != "invalid_params" {
			t.Fatalf("invalid approval settings were accepted: %s (%v)", params, rpcErr)
		}
	}
	if string(mustRead(t, path)) != before {
		t.Fatal("invalid approval settings changed the file")
	}

	if _, rpcErr := set(ctx, json.RawMessage(`{"settings":{"mcp":[{"server":"shiori","tool":"read_session"}],"commands":["ls"]}}`)); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	addExact := methods["approvalSettings.addExactCommands"]
	for range 2 {
		if _, rpcErr := addExact(ctx, json.RawMessage(`{"commands":["printf 'v1.2|[ok]'","pwd"]}`)); rpcErr != nil {
			t.Fatal(rpcErr)
		}
	}
	result, rpcErr = get(ctx, nil)
	settings, ok = result.(app.ApprovalSettings)
	if rpcErr != nil || !ok || len(settings.MCP) != 1 || settings.MCP[0].Tool != "read_session" || len(settings.Commands) != 1 || settings.Commands[0] != "ls" {
		t.Fatalf("could not reload saved approval settings: %+v, %v", result, rpcErr)
	}
	wantExact := []string{"printf 'v1.2|[ok]'", "pwd"}
	if !slices.Equal(settings.ExactCommands, wantExact) {
		t.Fatalf("exact rules were changed or duplicated: %q", settings.ExactCommands)
	}
	if _, rpcErr := set(ctx, json.RawMessage(`{"settings":{"mcp":[],"commands":[],"exactCommands":[]},"previousExactCommands":[]}`)); rpcErr == nil {
		t.Fatal("stale settings overwrote newly added commands")
	}
	if _, rpcErr := set(ctx, json.RawMessage(`{"settings":{"mcp":[],"commands":[]}}`)); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	settings, err = app.ReadApprovalSettings(store.Root())
	if err != nil || len(settings.Commands) != 0 || len(settings.MCP) != 0 {
		t.Fatalf("approval settings were not cleared: %+v, %v", settings, err)
	}
	if !slices.Equal(settings.ExactCommands, wantExact) {
		t.Fatalf("legacy client removed exact rules: %q", settings.ExactCommands)
	}
	if _, rpcErr := set(ctx, json.RawMessage(`{"settings":{"mcp":[],"commands":[],"exactCommands":[]},"previousExactCommands":["printf 'v1.2|[ok]'","pwd"]}`)); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	settings, err = app.ReadApprovalSettings(store.Root())
	if err != nil || len(settings.ExactCommands) != 0 {
		t.Fatalf("exact rules were not removed: %+v, %v", settings, err)
	}
	if !opencodeGoKeyConfigured(store.Root()) {
		t.Fatal("saving approval settings removed the OpenCodeGo key")
	}
	var saved struct {
		AutoApprove map[string]json.RawMessage `json:"autoApprove"`
	}
	if err := json.Unmarshal(mustRead(t, path), &saved); err != nil {
		t.Fatal(err)
	}
	var judge struct {
		Enabled     bool `json:"enabled"`
		FutureField struct {
			Value int `json:"value"`
		} `json:"futureField"`
	}
	var future []int
	if json.Unmarshal(saved.AutoApprove["judge"], &judge) != nil || judge.Enabled || judge.FutureField.Value != 1 || json.Unmarshal(saved.AutoApprove["futureField"], &future) != nil || !slices.Equal(future, []int{1, 2}) {
		t.Fatalf("unknown approval settings were lost: %s", mustRead(t, path))
	}
}

func TestDefaultPermissionModesOverUIAPI(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	if err := os.WriteFile(path, []byte(`{"opencodeGo":{"apiKey":"test-key"},"autoApprove":{"commands":["pwd"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := commandLine{store: store}
	methods := c.uiMethods(nil, func(error) {})
	get, set := methods["defaultPermissionModes.get"], methods["defaultPermissionModes.set"]
	ctx := context.Background()

	result, rpcErr := get(ctx, nil)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	gotModes := result.(map[string]any)["modes"].(map[string]string)
	if len(gotModes) != 0 {
		t.Fatalf("expected empty modes initially, got %v", gotModes)
	}

	before := string(mustRead(t, path))
	for _, params := range []string{
		`{}`,
		`{"modes":{"unknown":"inherit"}}`,
		`{"modes":{"agy":"agy_turbo"}}`,
		`{"modes":{"codex":"sandbox_danger_full_access"}}`,
		`{"modes":{"claude":"claude_bypass"}}`,
		`{"modes":{"cursor":"cursor_force"}}`,
		`{"modes":{"agy":"sandbox_workspace_write"}}`,
		`{"modes":{"agy":"read_only"}}`,
	} {
		if _, rpcErr := set(ctx, json.RawMessage(params)); rpcErr == nil || rpcErr.Code != "invalid_params" {
			t.Fatalf("invalid defaultPermissionModes accepted: %s (%v)", params, rpcErr)
		}
	}
	if string(mustRead(t, path)) != before {
		t.Fatal("invalid defaultPermissionModes modified local/config.json")
	}

	result, rpcErr = set(ctx, json.RawMessage(`{"modes":{"agy":"allow_all","codex":"inherit"}}`))
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	gotModes = result.(map[string]any)["modes"].(map[string]string)
	if len(gotModes) != 1 || gotModes["agy"] != "allow_all" {
		t.Fatalf("unexpected normalized modes: %v", gotModes)
	}

	result, rpcErr = get(ctx, nil)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	gotModes = result.(map[string]any)["modes"].(map[string]string)
	if len(gotModes) != 1 || gotModes["agy"] != "allow_all" {
		t.Fatalf("reloaded modes mismatch: %v", gotModes)
	}

	// Resetting every mode to inherit removes defaultPermissionModes and preserves other settings.
	if _, rpcErr := set(ctx, json.RawMessage(`{"modes":{"agy":"inherit"}}`)); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var raw map[string]any
	if err := json.Unmarshal(mustRead(t, path), &raw); err != nil {
		t.Fatal(err)
	}
	if _, exists := raw["defaultPermissionModes"]; exists {
		t.Fatalf("defaultPermissionModes key should be removed when empty: %v", raw)
	}
	if !opencodeGoKeyConfigured(store.Root()) {
		t.Fatal("saving defaultPermissionModes removed opencodeGo key")
	}
}

func TestUnifiedRulesMigrationAndConflict(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	if err := os.WriteFile(path, []byte(`{"autoApprove":{"exactCommands":["cat file.go"],"commands":["^git status$"],"mcp":[{"server":"shiori","tool":"read_session"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	methods := (&commandLine{store: store}).uiMethods(nil, func(error) {})
	read := func() app.ApprovalSettings {
		t.Helper()
		got, e := methods["approvalSettings.get"](t.Context(), nil)
		if e != nil {
			t.Fatal(e)
		}
		return got.(app.ApprovalSettings)
	}
	original := read()
	if !slices.Equal(original.Patterns, []string{"shell ^git status$", `shell cat file\.go`, "mcp shiori read_session .*"}) {
		t.Fatalf("migration: %+v", original)
	}
	next := append(slices.Clone(original.Patterns), "tool Read .*")
	args, _ := json.Marshal(map[string]any{"settings": map[string]any{"patterns": next, "previousPatterns": original.Patterns, "commands": []string{}, "mcp": []string{}, "exactCommands": []string{}}, "previousExactCommands": original.ExactCommands, "judge": map[string]any{"projects": map[string]any{"project-1": map[string]any{"patterns": []string{"shell pwd"}}}}})
	if _, e := methods["autoApproval.set"](t.Context(), args); e != nil {
		t.Fatal(e)
	}
	saved := read()
	if len(saved.Commands)+len(saved.ExactCommands)+len(saved.MCP) != 0 || !slices.Equal(saved.Patterns, next) {
		t.Fatalf("unexpected saved rules: %+v", saved)
	}
	if _, e := methods["autoApproval.set"](t.Context(), args); e == nil {
		t.Fatal("accepted stale update")
	}
	add := methods["approvalSettings.addExactCommands"]
	if _, e := add(t.Context(), json.RawMessage(`{"commands":["git  \"log\"","git log"]}`)); e != nil {
		t.Fatal(e)
	}
	if _, e := add(t.Context(), json.RawMessage(`{"commands":["pwd","pwd && whoami"]}`)); e == nil {
		t.Fatal("accepted a compound command as one exact rule")
	}
	if got := read().Patterns; !slices.Equal(got, append(next, "shell git log")) {
		t.Fatalf("expected one normalized rule and no partial save: %v", got)
	}
	for _, name := range []string{"autoApproval.history", "autoApproval.matches", "autoApproval.organize"} {
		if methods[name] == nil || (&commandLine{store: store}).remoteMutationMethods(nil, methods)[name] != nil {
			t.Fatal(name)
		}
	}
}

func TestGTKConfigBackup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("GTK preferences require Linux")
	}
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := state.Open(root); err != nil {
		t.Fatal(err)
	}
	path, err := state.GTKPreferencesPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SaveGTKPreferences(map[string]any{
		"Language": "ja", "FontSize": 14, "Notify": true, "Prefix": "b",
		"Light": "dayfox", "Dark": "nightfox", "Fixed": "private-import", "FontFamily": "private-missing-font",
		"HiddenProviders": map[string]bool{"pi": true}, "HiddenQuotas": map[string]bool{"codex": false},
		"ProjectPins": map[string]bool{"private-project": true}, "keyboard": "# private comment", "lastModel": "private-model",
	}); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	run := func(input string, args ...string) error {
		out.Reset()
		return Run(t.Context(), append([]string{"config"}, args...), strings.NewReader(input), &out, &out)
	}
	if err := run("", "export"); err != nil {
		t.Fatal(err)
	}
	var exported backup
	if err := json.Unmarshal([]byte(out.String()), &exported); err != nil || strings.Contains(out.String(), "private") || portableSnapshot(exported) {
		t.Fatal("invalid export, leaked data or changed sync scope", err, out.String())
	}
	got, _ := json.Marshal(exported["linux"])
	if string(got) != `{"Dark":"nightfox","FontSize":14,"HiddenProviders":{"pi":true},"HiddenQuotas":{"codex":false},"Language":"ja","Light":"dayfox","NotifyCompletion":true,"NotifyDraft":true,"NotifyPermission":true,"Prefix":"b"}` {
		t.Fatal(string(got))
	}
	original, _ := os.ReadFile(path)
	for _, fields := range []string{
		`"FontFamily":"private-missing-font"`, `"Fixed":"private-import"`, `"Light":""`, `"Language":"fr"`, `"FontSize":10`,
		`"HiddenProviders":{"pi":true,"codex":true,"claude":true,"cursor":true,"agy":true}`,
		`"HiddenQuotas":{"codex":null}`, `"HiddenProviders":{"other":false}`, `"Prefix":"ctrl+b"`, `"keyboard":"app.quit ctrl+q"`,
	} {
		if run(`{"daemon":{"enabled":true},"linux":{`+fields+`}}`, "import", "--confirm") == nil {
			t.Fatal("accepted", fields)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(original) {
		t.Fatal("invalid backup touched GTK preferences")
	}
	if config, err := readPreferences(filepath.Join(root, "local", "config.json")); err != nil || config["daemon"] != nil {
		t.Fatal("validation ran after writing other preferences", err)
	}
	if err := run(`{"linux":{"FontFamily":"Sans","Fixed":"","Language":"en","NotifyDraft":false,"HiddenQuotas":{"grokbot":true}}}`, "import", "--confirm"); err != nil {
		t.Fatal(err)
	}
	merged, err := readPreferences(path)
	if err != nil || string(merged["Fixed"]) != `""` || string(merged["Language"]) != `"en"` || string(merged["HiddenQuotas"]) != `{"grokbot":true}` ||
		string(merged["NotifyDraft"]) != "false" || string(merged["NotifyPermission"]) != "true" || merged["Notify"] != nil ||
		string(merged["lastModel"]) != `"private-model"` || string(merged["keyboard"]) != `"# private comment"` || string(merged["FontSize"]) != "14" {
		t.Fatal("GTK preference merge lost local data", err)
	}
	if err := os.WriteFile(path, []byte(`{"FontSize":12,"FontSize":13}`), 0600); err != nil {
		t.Fatal(err)
	}
	if run(`{"linux":{"FontSize":14}}`, "import", "--confirm") == nil {
		t.Fatal("overwrote malformed local settings")
	}
}

func TestConfigBackup(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if runtime.GOOS == "darwin" {
		old := macDefaultsSuite
		suite := "dev.3arc.shiori.test." + rand.Text()
		macDefaultsSuite = suite
		t.Cleanup(func() {
			macDefaultsSuite = old
			if err := exec.Command("/usr/bin/defaults", "delete", suite).Run(); err != nil {
				t.Error(err)
			}
		})
		for k, v := range map[string]string{"fontFamily": "private-uninstalled", "themePreferences": "private-corrupt", "fontSize": "private"} {
			if err := exec.Command("/usr/bin/defaults", "write", suite, k, "-string", v).Run(); err != nil {
				t.Fatal(err)
			}
		}
	}
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	local := filepath.Join(root, "local")
	if _, err := state.Open(root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(local, "config.json")
	original := `{"daemon":{"enabled":true,"binary":"private"},"mobileNotifications":{"includeProject":false,"endpoint":"private"},"autoApprove":{"enabled":true},"opencodeGo":{"apiKey":"private"},"defaultPermissionModes":{"codex":"plan"}}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "auto-archive.json"), []byte(`{"keep":2,"hours":24}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	run := func(input string, args ...string) error {
		out.Reset()
		return Run(t.Context(), append([]string{"config"}, args...), strings.NewReader(input), &out, &out)
	}
	if err := run("", "export"); err != nil {
		t.Fatal(err)
	}
	var got backup
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatal(err)
	}
	if got["macOS"] != nil {
		t.Fatal("invalid preferences exported")
	}
	data, _ := json.Marshal(got)
	if string(data) != `{"autoArchive":{"hours":24,"keep":2},"daemon":{"enabled":true},"mobileNotifications":{"includeProject":false}}` {
		t.Fatal(string(data))
	}
	change := `{"daemon":{"enabled":false}}`
	if run(change, "import") == nil {
		t.Fatal("missing confirmation")
	}
	if run(change, "import", "--confirm", "--confirm", "--") == nil {
		t.Fatal("duplicate confirmation")
	}
	for _, bad := range []string{
		"null", change + "{}", strings.Repeat(" ", 64<<10) + change,
		`{"daemon":{"enabled":true,"enabled":false}}`,
		`{"daemon":{},"daemon":{"enabled":true}}`,
		`{"macOS":{"dark":"import-foo"}}`,
		`{"macOS":{"fixed":"private"}}`,
		`{"macOS":{"hiddenProviders":["pi","codex","claude","agy","cursor"]}}`,
		`{"macOS":{"hiddenQuotaTools":["private"]}}`,
		`{"daemon":{"enabled":null}}`,
		`{"daemon":{"enabled":false},"macOS":{"fontSize":21}}`,
		`{"daemon":{"enabled":false},"autoApprove":{"enabled":false}}`,
		`{"autoArchive":{"hours":0,"keep":1}}`,
		`{"macOS":{"uiLanguage":"invalid"}}`,
	} {
		if run(bad, "import", "--confirm") == nil {
			t.Fatal(bad)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != original {
		t.Fatal("invalid import modified config")
	}
	if err := run(change, "import", "--confirm"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	result, _ := json.Marshal(fields)
	var expected map[string]any
	if err := json.Unmarshal([]byte(strings.Replace(original, "true", "false", 1)), &expected); err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(expected)
	if string(result) != string(want) {
		t.Fatal(string(result))
	}

	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if run(`{"mobileNotifications":{"enabled":true}}`, "import", "--confirm", "-") == nil {
		t.Fatal("enabled without endpoint")
	}
	archive := filepath.Join(local, "auto-archive.json")
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	if err := run("", "export"); err != nil || strings.Contains(out.String(), "autoArchive") {
		t.Fatal(err, out.String())
	}
	for _, bad := range []string{`{}`, `{"keep":2,"hours":24,"unknown":true}`, "broken"} {
		if err := os.WriteFile(archive, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if run("", "export") == nil {
			t.Fatal(bad)
		}
	}
	t.Chdir(root)
	file := "-backup.json"
	if err := os.WriteFile(file, []byte(`{"autoArchive":{"keep":4,"hours":48}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run("", "import", "--confirm", "--", file); err != nil {
		t.Fatal(err)
	}
	if err := run("", "export"); err != nil || !strings.Contains(out.String(), "48") {
		t.Fatal(err, out.String())
	}
	if runtime.GOOS != "darwin" {
		return
	}
	theme := `{"mode":"automatic","dark":"nightfox","light":"dayfox","fixed":"nightfox","imports":[],"favorites":["private"],"recent":[]}`
	if err := exec.Command("/usr/bin/defaults", "write", macDefaultsSuite, "themePreferences", "-data", hex.EncodeToString([]byte(theme))).Run(); err != nil {
		t.Fatal(err)
	}
	mac := `{"dark":"nightfox","fixed":"dayfox","fontFamily":"","fontSize":14,"hiddenProviders":["pi"],"hiddenQuotaTools":["agy"],"light":"dayfox","notifyDraft":false,"themeMode":"fixed"}`
	if err := run(`{"macOS":`+mac+"}", "import", "-", "--confirm"); err != nil {
		t.Fatal(err)
	}
	if err := run("", "export"); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatal(err)
	}
	actual, _ := json.Marshal(got["macOS"])
	if string(actual) != mac {
		t.Fatal(string(actual))
	}

	const readTheme = `function run(argv) {
    const domain = $.NSUserDefaults.standardUserDefaults.persistentDomainForName(argv[0])
    return ObjC.unwrap($.NSString.alloc.initWithDataEncoding(domain.objectForKey("themePreferences"), $.NSUTF8StringEncoding))
}`
	saved, err := exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e", readTheme, macDefaultsSuite).Output()
	if err != nil || !strings.Contains(string(saved), `"favorites":["private"]`) {
		t.Fatal("lost theme favorites", err)
	}
}

func TestSettings(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if runtime.GOOS == "darwin" {
		old := macDefaultsSuite
		macDefaultsSuite = "dev.3arc.shiori.test." + rand.Text()
		t.Cleanup(func() {
			exec.Command("/usr/bin/defaults", "delete", macDefaultsSuite).Run()
			macDefaultsSuite = old
		})
	}
	var out strings.Builder
	run := func(args ...string) error {
		out.Reset()
		err := Run(t.Context(), append([]string{"settings"}, args...), nil, &out, &out)
		if strings.Contains(out.String(), "private") || err != nil && strings.Contains(err.Error(), "private") {
			t.Fatal("leaked private data")
		}
		return err
	}
	check := func(key, value, scope string, args ...string) {
		t.Helper()
		if err := run(args...); err != nil {
			t.Fatal(err)
		}
		var got map[string]setting
		if json.Unmarshal([]byte(out.String()), &got) != nil || string(got[key].Value) != value || got[key].Scope != scope || args[0] != "list" && len(got) != 1 {
			t.Fatalf("%v: %s", args, out.String())
		}
	}
	check("autoArchive.keep", "5", "sync-opt-in", "list")
	if _, err := os.Stat(filepath.Join(root, "layout.json")); !os.IsNotExist(err) {
		t.Fatal("list initialized state")
	}
	check("autoArchive.hours", "8760", "sync-opt-in", "set", "autoArchive.hours", "8760")
	check("autoArchive.keep", "1000", "sync-opt-in", "set", "autoArchive.keep", "1000")
	path := filepath.Join(root, "local", "config.json")
	if err := os.WriteFile(path, []byte(`{"daemon":{"binary":"private"},"mobileNotifications":{"endpoint":"private"},"opencodeGo":{"apiKey":"private"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	check("daemon.enabled", "true", "machine", "set", "daemon.enabled", "true")
	var config map[string]map[string]any
	if json.Unmarshal(mustRead(t, path), &config) != nil || config["daemon"]["binary"] != "private" {
		t.Fatal("lost sibling")
	}
	check("mobileNotifications.enabled", "false", "machine", "list")
	for _, args := range [][]string{{"get", "opencodeGo.apiKey"}, {"set", "mobileNotifications.endpoint", "private"}, {"set", "mobileNotifications.enabled", " true "}, {"set", "autoArchive.keep", "1001"}, {"set", "autoArchive.hours", "0"}, {"set", "autoArchive.hours", "8761"}, {"set", "autoArchive.keep", "1.5"}, {"set", "daemon.enabled", "1"}} {
		if run(args...) == nil {
			t.Fatal(args)
		}
	}
	check("autoArchive.hours", "8760", "sync-opt-in", "get", "autoArchive.hours")
	if err := os.WriteFile(path, []byte(`{"mobileNotifications":{"enabled":true,"endpoint":"private"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if run("set", "mobileNotifications.includeProject", "true") == nil {
		t.Fatal("accepted an invalid active endpoint")
	}
	if err := os.WriteFile(path, []byte(`{"mobileNotifications":null}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"get", "mobileNotifications.enabled"}, {"set", "mobileNotifications.enabled", "false"}} {
		if err := run(args...); err == nil || !strings.Contains(err.Error(), "Invalid local settings section") {
			t.Fatalf("unexpected diagnostic: %v", err)
		}
	}
	if err := os.WriteFile(path, []byte(`{"mobileNotifications":{"enabled":true,"endpoint":123}}`), 0600); err != nil {
		t.Fatal(err)
	}
	check("mobileNotifications.enabled", "false", "machine", "set", "mobileNotifications.enabled", "false")
	if err := os.WriteFile(path, []byte(`{"mobileNotifications":{"includeProject":123,"endpoint":"https://example.com/private"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if run("set", "mobileNotifications.enabled", "true") == nil {
		t.Fatal("enabled notifications with a malformed project switch")
	}
	for _, key := range []string{"enabled", "includeProject"} {
		if err := os.WriteFile(path, []byte(`{"mobileNotifications":{"enabled":`+strconv.FormatBool(key == "includeProject")+`,"endpoint":" https://example.com/private "}}`), 0600); err != nil {
			t.Fatal(err)
		}
		check("mobileNotifications."+key, "true", "machine", "set", "mobileNotifications."+key, "true")
		var saved map[string]map[string]any
		if json.Unmarshal(mustRead(t, path), &saved) != nil || saved["mobileNotifications"]["endpoint"] != "https://example.com/private" {
			t.Fatal("endpoint not normalized")
		}
	}
	if runtime.GOOS == "linux" {
		check("linux.FontFamily", `""`, "machine", "get", "linux.FontFamily")
		if err := state.SaveGTKPreferences(map[string]any{"Notify": false, "FontFamily": "private-missing-font", "Fixed": "private", "keyboard": "private"}); err != nil {
			t.Fatal(err)
		}
		check("linux.FontFamily", "null", "machine", "get", "linux.FontFamily")
		check("linux.Fixed", "null", "machine", "list")
		check("linux.Language", `"ja"`, "machine", "set", "linux.Language", "ja")
		check("linux.NotifyDraft", "false", "machine", "get", "linux.NotifyDraft")
		if run("set", "linux.FontSize", "21") == nil || run("set", "linux.Language", "private") == nil {
			t.Fatal("invalid GTK preference accepted")
		}
	} else if runtime.GOOS == "darwin" {
		if err := exec.Command("/usr/bin/defaults", "write", macDefaultsSuite, "fontSize", "-string", "private").Run(); err != nil {
			t.Fatal(err)
		}
		check("macOS.fontSize", "null", "machine", "get", "macOS.fontSize")
		check("macOS.fontSize", "17", "sync-eligible", "set", "macOS.fontSize", "17")
		check("macOS.hiddenProviders", "[]", "machine", "get", "macOS.hiddenProviders")
	}
	archive := filepath.Join(root, "local", "auto-archive.json")
	bad := `{"keep":1,"hours":3,"extra":"private"}`
	if err := os.WriteFile(archive, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	if run("set", "autoArchive.keep", "3") == nil || string(mustRead(t, archive)) != bad {
		t.Fatal("overwrote extended preferences")
	}
}
