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
		historyPermission("1", "manual", "allowed", "shell head -20 src/a.go"),
		historyPermission("2", "manual", "allowed", "shell head -30 docs/a.md"),
		historyPermission("3", "manual", "allowed", "shell git diff --stat"),
		historyPermission("4", "manual", "allowed", "shell git diff --check"),
		historyPermission("5", "manual", "allowed", "shell head -10 private/b.go"),
		historyPermission("6", "manual", "denied", "shell head -10 denied/b.go"),
		historyPermission("7", "manual", "allowed", "shell head -10 sensitive/ghp_"+strings.Repeat("Ab71fEz4V3gL", 3)+".go"),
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
	for op, want := range map[string]bool{"head -10 docs/b.md": true, "head -20 docs/a.go": false, "head -20 src/../a.go": false, "git add -A": false, "git diff --stat": true, "git diff --check --stat": false} {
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
	if got := organizeCandidates([]ApprovalHistoryEntry{{Source: "manual", Outcome: "allowed", Operations: []string{"shell git add src/a.go"}}}, []string{"shell git add src/a.go"}, nil); len(got) > 0 {
		t.Fatal(got)
	}
}
