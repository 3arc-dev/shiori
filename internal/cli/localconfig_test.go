package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
