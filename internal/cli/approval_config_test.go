package cli

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestApprovalConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	t.Setenv("SHIORI_DISABLED_PROVIDERS", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := macDefaultsSuite
	macDefaultsSuite = "dev.3arc.shiori.test." + rand.Text()
	t.Cleanup(func() { macDefaultsSuite = old })
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "local", "config.json")
	const initial = `{"autoApprove":{"commands":["pwd"],"judge":{"future":"private"}},"opencodeGo":{"apiKey":"private"}}`
	run := func(input string, success bool, args ...string) string {
		t.Helper()
		var out strings.Builder
		err := Run(t.Context(), append([]string{"config"}, args...), strings.NewReader(input), &out, &out)
		if (err == nil) != success {
			t.Fatalf("%v: %v %s", args, err, out.String())
		}
		if strings.Contains(out.String(), "private") || err != nil && strings.Contains(err.Error(), "private") {
			t.Fatal("leaked private input")
		}
		return out.String()
	}
	empty := run("", true, "export", "--include-approvals")
	run(empty, true, "import", "--confirm", "--confirm-approvals")
	run(strings.Repeat(" ", 64<<10)+"{}", false, "import", "--confirm", "--confirm-approvals")
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	const patch = `{"daemon":{"enabled":true},"autoApprove":{"patterns":["shell ls"],"judge":{"enabled":true,"preset":"session","provider":"codex","model":"fixture","timeoutSeconds":12,"dangerThreshold":0,"projects":{"project-1":{"preset":"openRouter","patterns":["shell pwd"]}}}}}`
	run(patch, false, "import", "--confirm")
	run(patch, false, "import", "--confirm", "--confirm-approvals")
	run(patch, false, "import", "--confirm", "--confirm-approvals", "--allow-review", "codex")
	for _, bad := range []string{`"consentProvider":"codex"`, `"apiKey":"private"`, `"candidates":[]`, `"evidence":[]`, `"timeoutSeconds":31`, `"dangerThreshold":-1`, `"provider":"pi","provider":"codex"`, `"projects":{"project-1":{"patterns":[".*"]}}`} {
		run(`{"autoApprove":{"judge":{`+bad+`}}}`, false, "import", "--confirm", "--confirm-approvals", "--allow-review", "codex")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != initial {
		t.Fatal("rejected import modified local configuration")
	}
	args := []string{"import", "--confirm", "--confirm-approvals", "--allow-review", "codex", "--allow-review=" + state.JudgeOpenRouterURL}
	run(patch, true, args...)
	if got := run("", true, "export"); strings.Contains(got, "autoApprove") {
		t.Fatal("approval export was not requested")
	}
	snapshot := run("", true, "export", "--include-approvals")
	if strings.Contains(snapshot, "consentProvider") || strings.Contains(snapshot, "judgeCredential") || !strings.Contains(snapshot, "shell ls") {
		t.Fatal(snapshot)
	}
	run(`{"autoApprove":{"judge":{"provider":"pi"}}}`, false, args...)
	run(`{"autoApprove":{"judge":{"enabled":false,"projects":{},"prompt":"other"}}}`, true, "import", "--confirm", "--confirm-approvals")
	run(snapshot, true, args...)
	got, err := readJudgeSettings(store)
	if err != nil || !got.Settings.Enabled || got.Settings.ConsentProvider != "codex" || got.Settings.DangerThreshold != 0 || got.Settings.TimeoutSeconds != 12 || got.Settings.Prompt != "" || len(got.Settings.Projects) != 1 {
		t.Fatal(got, err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "future") || strings.Contains(string(data), "commands") {
		t.Fatal("lost unknown field or retained legacy rule")
	}
	run("pwd", false, "test-approval", "--allow-review", "pi")
	if got := run("ls\r\n", true, "test-approval", "--allow-review", "codex"); !strings.Contains(got, `"route": "static"`) {
		t.Fatal(got)
	}

	put, del := judgePut, judgeDelete
	t.Cleanup(func() { judgePut, judgeDelete = put, del })
	var key string
	judgePut = func(_, v string) (string, error) { key = v; return "private-ref", nil }
	judgeDelete = func(_, ref string) error {
		if ref == "private-ref" {
			key = ""
		}
		return nil
	}
	run(`{"autoApprove":{"judge":{"preset":"openRouter","enabled":false,"projects":{}}}}`, true, "import", "--confirm", "--confirm-approvals")
	run("private-key\nprivate", false, "judge-key", "set", "openRouter", state.JudgeOpenRouterURL)
	run("private-key\n", true, "judge-key", "set", "openRouter", state.JudgeOpenRouterURL)
	if key != "private-key" || !strings.Contains(run("", true, "approvals"), `"keyConfigured": true`) {
		t.Fatal("missing key binding")
	}
	run("", true, "export", "--include-approvals")
	run("", false, "judge-key", "clear")
	run("", true, "judge-key", "clear", "--confirm")
	if key != "" {
		t.Fatal("clear did not delete key")
	}
	run("private-key", true, "judge-key", "set", "openRouter", state.JudgeOpenRouterURL)
	run(snapshot, true, args...)
	if key != "" {
		t.Fatal("changed destination kept key")
	}
	rules, err := app.ReadApprovalSettings(root)
	if err != nil || !slices.Equal(rules.UnifiedPatterns(), []string{"shell ls"}) {
		t.Fatal("unexpected restored rules")
	}
	token := "ghp_" + strings.Repeat("Ab71fEz4V3gL", 3)
	if err := os.WriteFile(path, []byte(`{"autoApprove":{"patterns":["shell echo `+token+`"]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if run("", false, "approvals") != "" || run("", false, "export", "--include-approvals") != "" {
		t.Fatal("partial export with detected secret")
	}
}

func TestApprovalImportPreservesLocalSuggestionConsent(t *testing.T) {
	for _, preset := range []string{"session", "openRouter"} {
		config := preferences{"autoApprove": []byte(`{"judge":{"preset":"session","provider":"pi","model":"local","suggestNext":true,"suggestConsentProvider":"pi"}}`)}
		update := judgeUpdate{}
		err := update.importApprovals(config, preferences{"judge": []byte(`{"preset":"` + preset + `","provider":"codex","model":"imported"}`)})
		if err != nil {
			t.Fatal(err)
		}
		_, _, got, _, err := judgeSections(config)
		if err != nil || got.SuggestConsentProvider != "pi" || got.SuggestNext != (preset == "openRouter") {
			t.Fatal(preset, got, err)
		}
		if preset == "openRouter" {
			if provider, model, _ := got.Assistant(); provider != "pi" || model != "local" {
				t.Fatal(provider, model)
			}
			err = update.importApprovals(config, preferences{"judge": []byte(`{"preset":"session","provider":"","model":""}`)})
			if err != nil {
				t.Fatal(err)
			}
			_, _, got, _, err = judgeSections(config)
			if err != nil || got.Provider != "pi" || got.Model != "local" || !got.SuggestNext {
				t.Fatal(got, err)
			}
		}
	}
}
