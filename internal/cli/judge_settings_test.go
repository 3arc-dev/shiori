package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/state"
)

func TestJudgeSettingsRPCPreservesRulesAndBindsKeys(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	if err = os.WriteFile(path, []byte(`{"autoApprove":{"commands":["pwd"],"future":123,"judge":{"futureField":42}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	originalPut, originalDelete := judgePut, judgeDelete
	values := map[string]string{}
	seq := 0
	judgePut = func(root, key string) (string, error) {
		seq++
		ref := strings.Repeat("x", seq)
		values[ref] = key
		return ref, nil
	}
	judgeDelete = func(root, ref string) error { delete(values, ref); return nil }
	t.Cleanup(func() { judgePut, judgeDelete = originalPut, originalDelete })
	c := commandLine{store: store}
	methods := c.uiMethods(nil, func(error) {})
	call := func(method, params string) judgeSettingsResult {
		t.Helper()
		result, rpcErr := methods[method](context.Background(), json.RawMessage(params))
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		return result.(judgeSettingsResult)
	}
	initial := call("judgeSettings.get", `{}`)
	if initial.Settings.Enabled || initial.Settings.TimeoutSeconds != 30 || initial.Settings.DangerThreshold != 50 || initial.KeyConfigured {
		t.Fatalf("defaults: %+v", initial)
	}
	call("judgeSettings.set", `{"settings":{"preset":"custom","baseURL":"https://example.invalid/v1","model":"fixture"}}`)
	got := call("judgeKey.set", `{"key":"synthetic-secret","preset":"custom","baseURL":"https://example.invalid/v1"}`)
	if !got.KeyConfigured {
		t.Fatal("key missing")
	}
	output, _ := json.Marshal(got)
	if strings.Contains(string(output), "synthetic-secret") || strings.Contains(string(output), `"ref"`) {
		t.Fatal("credential exposed")
	}
	if _, err := methods["judgeKey.set"](context.Background(), json.RawMessage(`{"key":"other","preset":"custom","baseURL":"https://other.invalid/v1"}`)); err == nil {
		t.Fatal("accepted mismatched destination")
	}
	got = call("judgeSettings.set", `{"settings":{"model":"next"}}`)
	if !got.KeyConfigured {
		t.Fatal("lost key on unrelated edit")
	}
	got = call("judgeSettings.set", `{"settings":{"baseURL":"https://other.invalid/v1"}}`)
	if got.KeyConfigured || len(values) != 0 {
		t.Fatal("destination change retained key")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"commands"`, `"pwd"`, `"future"`, `"futureField"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("lost %s: %s", want, data)
		}
	}
	if strings.Contains(string(data), "synthetic-secret") {
		t.Fatal("key persisted in config")
	}
	if _, err := methods["judgeSettings.set"](context.Background(), json.RawMessage(`{"settings":{"exclusions":["["]}}`)); err == nil {
		t.Fatal("accepted invalid regex")
	}
	call("judgeKey.clear", `{}`)
	remote := c.remoteMutationMethods(nil, methods)
	for _, name := range []string{"autoApproval.set", "autoApproval.test", "judgeSettings.get", "judgeSettings.set", "judgeKey.set", "judgeKey.clear"} {
		if methods[name] == nil || remote[name] != nil {
			t.Fatalf("incorrect local/remote registration: %s", name)
		}
		if c.readMethods(nil, func(error) {})[name] != nil {
			t.Fatalf("%s exposed on read socket", name)
		}
	}
}

func TestJudgeSettingsConcurrentOldClientUpdate(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := commandLine{store: store}
	methods := c.uiMethods(nil, func(error) {})
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() {
		<-start
		_, err := methods["judgeSettings.set"](context.Background(), json.RawMessage(`{"settings":{"model":"fixture"}}`))
		if err != nil {
			done <- err
			return
		}
		done <- nil
	}()
	go func() {
		<-start
		_, err := methods["approvalSettings.set"](context.Background(), json.RawMessage(`{"settings":{"mcp":[],"commands":["pwd"]}}`))
		if err != nil {
			done <- err
			return
		}
		done <- nil
	}()
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(store.Root(), "local", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"fixture"`) || !strings.Contains(string(raw), `"pwd"`) {
		t.Fatalf("concurrent update lost: %s", raw)
	}
}

func TestJudgePresetSwitchAndMismatch(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = setJudgeSettings(store, json.RawMessage(`{"baseURL":"https://example.invalid/v1"}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := setJudgeSettings(store, json.RawMessage(`{"preset":"openRouter"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.Settings.BaseURL != state.JudgeOpenRouterURL {
		t.Fatalf("unexpected preset: %+v", got.Settings)
	}
	if _, err = setJudgeSettings(store, json.RawMessage(`{"baseURL":"https://example.invalid/v1"}`)); err == nil {
		t.Fatal("accepted mismatched preset URL")
	}
}

func TestJudgeProjectOverrideReplacementAndStrictDecode(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	if err = os.WriteFile(path, []byte(`{"autoApprove":{"judge":{"baseURL":"https://example.invalid/v1","projects":{"project-1":{"enabled":true,"model":"prior","future":7}}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := setJudgeSettings(store, json.RawMessage(`{"projects":{"project-1":{"enabled":false}}}`))
	if err != nil {
		t.Fatal(err)
	}
	override := result.Settings.Projects["project-1"]
	if override.Enabled == nil || *override.Enabled || override.Model != nil {
		t.Fatalf("override not replaced: %+v", override)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"future"`) || strings.Contains(string(data), `"prior"`) {
		t.Fatalf("wrong persisted override: %s", data)
	}
	for _, raw := range []string{`{"enabled":true,"enabled":false}`, `{"projects":{"project-1":{"enabled":null}}}`, `{"projects":{"project-1":{"enabled":true,"enabled":false}}}`} {
		if _, err := setJudgeSettings(store, json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted invalid settings: %s", raw)
		}
	}
}

func TestJudgeKeyOperationsOutsideLockAndFailedCleanup(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = setJudgeSettings(store, json.RawMessage(`{"baseURL":"https://example.invalid/v1"}`))
	if err != nil {
		t.Fatal(err)
	}
	originalPut, originalDelete := judgePut, judgeDelete
	t.Cleanup(func() { judgePut, judgeDelete = originalPut, originalDelete })
	entered, release := make(chan struct{}), make(chan struct{})
	judgePut = func(root, key string) (string, error) { close(entered); <-release; return "first", nil }
	judgeDelete = func(root, ref string) error { return nil }
	done := make(chan error, 1)
	go func() { _, err := setJudgeKey(store, "synthetic", "https://example.invalid/v1", "custom"); done <- err }()
	<-entered
	// A settings update must complete while key storage is blocked.
	_, err = setJudgeSettings(store, json.RawMessage(`{"baseURL":"https://other.invalid/v1"}`))
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	if err = <-done; err == nil {
		t.Fatal("accepted stale destination")
	}
	judgePut = func(root, key string) (string, error) { return "second", nil }
	if _, err = setJudgeKey(store, "synthetic", "https://other.invalid/v1", "custom"); err != nil {
		t.Fatal(err)
	}
	result, err := readJudgeSettings(store)
	if err != nil || !result.KeyConfigured || result.Settings.Enabled {
		t.Fatalf("binding status: %+v %v", result, err)
	}
	judgeDelete = func(root, ref string) error { return os.ErrPermission }
	if _, err = clearJudgeKey(store); err == nil || !strings.Contains(err.Error(), "could not be deleted") {
		t.Fatalf("cleanup failure hidden: %v", err)
	}
}

func TestJudgeKeyRetainedAfterUncertainPublication(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = setJudgeSettings(store, json.RawMessage(`{"baseURL":"https://example.invalid/v1"}`)); err != nil {
		t.Fatal(err)
	}
	put, del, update := judgePut, judgeDelete, judgeUpdateConfig
	t.Cleanup(func() { judgePut, judgeDelete, judgeUpdateConfig = put, del, update })
	deleted := false
	judgePut = func(root, key string) (string, error) { return "published", nil }
	judgeDelete = func(root, ref string) error { deleted = true; return nil }
	judgeUpdateConfig = func(s *state.Store, fn func(map[string]json.RawMessage) error) error {
		if err := s.UpdateLocalConfig(fn); err != nil {
			return err
		}
		return os.ErrPermission
	}
	if _, err = setJudgeKey(store, "synthetic", "https://example.invalid/v1", "custom"); err == nil {
		t.Fatal("missing write error")
	}
	got, err := readJudgeSettings(store)
	if err != nil || !got.KeyConfigured || deleted {
		t.Fatalf("published credential deleted: %+v %v", got, err)
	}
}

func TestJudgeKeyRotationReportsDeletionFailure(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = setJudgeSettings(store, json.RawMessage(`{"baseURL":"https://example.invalid/v1"}`)); err != nil {
		t.Fatal(err)
	}
	put, del := judgePut, judgeDelete
	t.Cleanup(func() { judgePut, judgeDelete = put, del })
	seq := 0
	values := map[string]bool{}
	judgePut = func(root, key string) (string, error) {
		seq++
		ref := strings.Repeat("r", seq)
		values[ref] = true
		return ref, nil
	}
	judgeDelete = func(root, ref string) error { delete(values, ref); return nil }
	if _, err = setJudgeKey(store, "synthetic-1", "https://example.invalid/v1", "custom"); err != nil {
		t.Fatal(err)
	}
	if _, err = setJudgeKey(store, "synthetic-2", "https://example.invalid/v1", "custom"); err != nil {
		t.Fatal(err)
	}
	if values["r"] || !values["rr"] {
		t.Fatal("rotation retained old or lost new credential")
	}
	judgeDelete = func(root, ref string) error { return os.ErrPermission }
	if _, err = setJudgeKey(store, "synthetic-3", "https://example.invalid/v1", "custom"); err == nil || !strings.Contains(err.Error(), "previous credential could not be deleted") {
		t.Fatalf("rotation cleanup failure hidden: %v", err)
	}
	got, err := readJudgeSettings(store)
	if err != nil || !got.KeyConfigured {
		t.Fatalf("new binding missing: %+v %v", got, err)
	}
}

func TestJudgeProjectOverrideNormalizesDestination(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	result, err := setJudgeSettings(store, json.RawMessage(`{"preset":"openRouter","projects":{"project-1":{"preset":"openRouter","baseURL":"https://example.invalid/v1"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	preset := result.Settings.Projects["project-1"].Preset
	if preset == nil || *preset != "custom" {
		t.Fatalf("preset not normalized: %+v", result.Settings.Projects["project-1"])
	}
	result, err = readJudgeSettings(store)
	if err != nil {
		t.Fatal(err)
	}
	preset = result.Settings.Projects["project-1"].Preset
	if preset == nil || *preset != "custom" {
		t.Fatal("normalized preset not persisted")
	}
}

func TestAutoApprovalSetAtomic(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	initial := `{"other":1,"autoApprove":{"future":2,"exactCommands":["pwd"],
		"judge":{"futureJudge":3,"projects":{"p":{"futureProject":4}}}}}`
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	methods := (&commandLine{store: store}).uiMethods(nil, func(error) {})
	ctx := context.Background()
	params := `{"settings":{"mcp":[],"commands":["ls"],"exactCommands":["date"]},
		"previousExactCommands":["pwd"],"judge":{"enabled":true,"preset":"session",
		"provider":"codex","consentProvider":"codex","model":"fixture","effort":"low",
		"prompt":"Global","projects":{"p":{"prompt":"Local"}}}}`
	for _, invalid := range []string{
		strings.Replace(params, `["pwd"]`, `[]`, 1),
		strings.Replace(params, `"previousExactCommands":["pwd"],`, "", 1),
		strings.Replace(params, `"ls"`, `"["`, 1),
		strings.Replace(params, `"consentProvider":"codex"`, `"consentProvider":"pi"`, 1),
	} {
		if _, rpcErr := methods["autoApproval.set"](ctx, json.RawMessage(invalid)); rpcErr == nil {
			t.Fatalf("accepted invalid update: %s", invalid)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != initial {
			t.Fatalf("partial update: %s, %v", data, err)
		}
	}
	result, rpcErr := methods["autoApproval.set"](ctx, json.RawMessage(params))
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if got := result.(judgeSettingsResult); got.KeyConfigured || got.Settings.Provider != "codex" || !got.Settings.Enabled {
		t.Fatalf("unexpected response: %+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"other": 1`, `"future": 2`, `"futureJudge": 3`, `"futureProject": 4`, `"ls"`, `"date"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %s in %s", want, data)
		}
	}
	generation, err := os.ReadFile(filepath.Join(store.Root(), "local", "judge-generation.json"))
	var counter struct{ Generation int }
	if err != nil || json.Unmarshal(generation, &counter) != nil || counter.Generation != 1 {
		t.Fatalf("expected one config update: %s, %v", generation, err)
	}
	saved, err := readJudgeSettings(store)
	if err != nil {
		t.Fatal(err)
	}
	effective, err := saved.Settings.Effective("p")
	if err != nil || effective.Prompt != "Global\n\nLocal" || effective.Effort != "low" {
		t.Fatalf("saved judge: %+v, %v", effective, err)
	}
	status, rpcErr := methods["judgeStatus.get"](ctx, json.RawMessage(`{}`))
	encoded, _ := json.Marshal(status)
	if rpcErr != nil || string(encoded) != `{"enabled":true,"available":true}` {
		t.Fatalf("status: %s, %v", encoded, rpcErr)
	}
}

func TestAutoApprovalPreviewDoesNotRunOrSave(t *testing.T) {
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	methods := (&commandLine{store: store}).uiMethods(nil, func(error) {})
	initial, problem := methods["judgeSettings.get"](t.Context(), json.RawMessage("{}"))
	if problem != nil || initial.(judgeSettingsResult).Settings.Preset != "session" {
		t.Fatalf("fresh settings: %+v %v", initial, problem)
	}
	target := filepath.Join(root, "not-executed")
	t.Chdir(root)
	cmd := "touch not-executed"
	params, _ := json.Marshal(map[string]any{"settings": map[string]any{"mcp": []any{}, "commands": []any{}, "exactCommands": []string{cmd}}, "judge": map[string]any{"preset": "session"}, "projectID": "", "command": cmd})
	result, problem := methods["autoApproval.test"](t.Context(), params)
	encoded, _ := json.Marshal(result)
	if problem != nil || !strings.Contains(string(encoded), `"allow":true`) {
		t.Fatalf("%s %v", encoded, problem)
	}
	for _, path := range []string{target, filepath.Join(root, "local", "config.json")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("preview wrote %s", path)
		}
	}
}

func setJudgeSettings(store *state.Store, patch json.RawMessage) (judgeSettingsResult, error) {
	return updateJudgeSettings(store, patch, nil, nil)
}

func TestJudgeSettingsRevisionAndFirstPatch(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	methods := (&commandLine{store: store}).uiMethods(nil, func(error) {})
	call := func(method, params string) judgeSettingsResult {
		t.Helper()
		result, problem := methods[method](t.Context(), json.RawMessage(params))
		if problem != nil {
			t.Fatal(problem)
		}
		return result.(judgeSettingsResult)
	}
	initial := call("judgeSettings.get", "{}")
	saved := call("judgeSettings.set", `{"expectedRevision":"`+initial.Revision+`","settings":{"provider":"codex","model":"fixture","consentProvider":"codex","enabled":true}}`)
	if initial.Revision == "" || saved.Settings.Preset != "session" || saved.Revision == initial.Revision || call("judgeSettings.get", "{}").Revision != saved.Revision {
		t.Fatalf("first save: %+v", saved)
	}
	combined := call("autoApproval.set", `{"expectedRevision":"`+saved.Revision+`","previousExactCommands":[],"settings":{"mcp":[],"commands":[]},"judge":{"projects":{"p":{"prompt":"local"}},"exclusions":["pwd"]}}`)
	if combined.Revision == saved.Revision || combined.Revision != call("judgeSettings.get", "{}").Revision {
		t.Fatal("combined save revision mismatch")
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for method, fields := range map[string]string{
		"judgeSettings.set": `"settings":{"projects":{}}`,
		"autoApproval.set":  `"previousExactCommands":[],"settings":{"mcp":[],"commands":["date"]},"judge":{"exclusions":[]}`,
	} {
		if _, problem := methods[method](t.Context(), json.RawMessage(`{"expectedRevision":"`+saved.Revision+`",`+fields+`}`)); problem == nil || problem.Code != "conflict" {
			t.Fatalf("%s: %v", method, problem)
		}
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Fatal("conflict modified config")
	}
	if _, problem := methods["judgeSettings.set"](t.Context(), json.RawMessage(`{"settings":{"exclusions":["[private"]}}`)); problem == nil || !strings.Contains(problem.Message, "invalid judge exclusion") || strings.Contains(problem.Message, "private") {
		t.Fatalf("validation error: %v", problem)
	}
}
