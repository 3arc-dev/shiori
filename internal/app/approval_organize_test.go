package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestOrganizeApprovals(t *testing.T) {
	dir := t.TempDir()
	bin, log := filepath.Join(dir, "codex"), filepath.Join(dir, "prompt")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ncat >\"$TEST_PROMPT\"\nprintf '%s' \"$TEST_RESPONSE\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CODEX_BIN", bin)
	t.Setenv("TEST_PROMPT", log)
	t.Setenv("TEST_RESPONSE", "[[2,1],[3,4]]")
	settings := state.JudgeSettings{Enabled: true, Preset: "session", Provider: "codex", ConsentProvider: "codex", Model: "test", TimeoutSeconds: 5, MinConfidence: 0.95, Exclusions: []string{"private"}}
	thread := domain.Thread{Turns: []domain.Turn{{Events: []domain.Event{
		historyPermission("1", "manual", "allowed", "shell git add src/a.go"),
		historyPermission("2", "manual", "allowed", "shell git add docs/a.md"),
		historyPermission("3", "manual", "allowed", "shell git diff --stat"),
		historyPermission("4", "manual", "allowed", "shell git diff --check"),
		historyPermission("5", "manual", "allowed", "shell git add private/b.go"),
		historyPermission("6", "manual", "denied", "shell git add denied/b.go"),
		historyPermission("7", "manual", "allowed", "shell git add sensitive/ghp_"+strings.Repeat("Ab71fEz4V3gL", 3)+".go"),
	}}}}
	entries := ApprovalHistory(thread)
	var patterns []string
	for _, e := range entries {
		patterns = append(patterns, e.Suggestions...)
	}
	patterns = append(patterns, "shell git diff --untrusted")
	if entries[6].Source != "secret" {
		t.Fatal("secret fixture was not redacted")
	}
	unconfirmed := settings
	unconfirmed.ConsentProvider = ""
	if _, err := OrganizeApprovals(t.Context(), unconfirmed, entries, patterns, nil); err == nil {
		t.Fatal("missing consent")
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("called model without consent")
	}
	got, err := OrganizeApprovals(t.Context(), settings, entries, patterns, nil)
	if err != nil || len(got) != 4 || !slices.Equal(got[2:], patterns[4:]) {
		t.Fatalf("%q %v", got, err)
	}
	data, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(data), "docs/") {
		t.Fatal("missing prompt")
	}
	for _, forbidden := range []string{"private/", "denied/", "ghp_", "sensitive/", "untrusted\"", "--untrusted", "src/a.go"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatal("unexpected prompt data", forbidden)
		}
	}
	rules, err := (ApprovalSettings{Patterns: got}).compile()
	if err != nil {
		t.Fatal(err)
	}
	for op, want := range map[string]bool{"git add docs/b.md src/c.go docs/d.md": true, "git add docs/a.go": false, "git add src/../a.go": false, "git add -A": false, "git diff --stat": true, "git diff --check --stat": false} {
		if _, ok := rules.match([]string{"shell " + op}); ok != want {
			t.Fatal(op)
		}
	}
	for _, response := range []string{"[[0,1]]", "[[1,9]]", "[[1,2],[1,2]]", "[[1,3]]", "null", `["shell .*"]`} {
		t.Setenv("TEST_RESPONSE", response)
		if _, err := OrganizeApprovals(t.Context(), settings, entries, patterns, nil); err == nil {
			t.Fatal(response)
		}
	}
	t.Setenv("TEST_RESPONSE", "[[1,2]]")
	entries[5].Operations = []string{"shell git add docs/a.md src/a.go", "shell pwd"}
	if _, err := OrganizeApprovals(t.Context(), settings, entries, patterns, []string{"shell pwd"}); err == nil {
		t.Fatal("newly matched a denied chain")
	}
}

func TestInterpreterSuggestionsKeepScriptPaths(t *testing.T) {
	for _, op := range []string{"shell zsh /tmp/a.sh", "shell mise exec -- ruby macos/build.rb"} {
		if got := approvalSuggestion(op); got != strings.ReplaceAll(op, ".", `\.`) {
			t.Fatal(got)
		}
	}
}
