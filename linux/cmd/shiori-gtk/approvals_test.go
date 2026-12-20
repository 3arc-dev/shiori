package main

import (
	"slices"
	"testing"

	"github.com/3arc-dev/shiori/internal/state"
)

func TestPreviewIncludesEffectiveRules(t *testing.T) {
	base := []string{"shell global", "shell project"}
	got := mergeRules(base, []string{"shell project", "shell .*", "shell .*"})
	if !slices.Equal(got, []string{"shell global", "shell project", "shell .*"}) {
		t.Fatal(got)
	}
}

func TestReviewerConsent(t *testing.T) {
	disabled := state.DefaultJudgeSettings()
	disabled.Preset = "session"
	disabled.Provider, disabled.Model = "codex", "model-one"
	if got := candidateJudge(disabled); got.ConsentProvider != "" {
		t.Fatal("recorded consent while disabled")
	}
	check := func(prev, next state.JudgeSettings, want ...string) {
		t.Helper()
		got, err := needsConsent(candidateJudge(prev), candidateJudge(next))
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("destinations %q, %v, want %q", got, err, want)
		}
	}
	enabled := disabled
	enabled.Enabled = true
	check(disabled, enabled, "Codex")
	edit := enabled
	edit.Model, edit.Prompt = "model-two", "New project notes"
	check(enabled, edit)
	edit.Provider = "claude"
	check(enabled, edit, "Claude Code")
	project := disabled
	on, off := true, false
	project.Projects = map[string]state.JudgeProjectOverride{"p": {Enabled: &on}}
	check(disabled, project, "Codex")
	check(project, project)
	excluded := enabled
	excluded.Projects = map[string]state.JudgeProjectOverride{"p": {Enabled: &off}}
	inherited := enabled
	inherited.Projects = map[string]state.JudgeProjectOverride{"p": {}}
	check(excluded, inherited, "Codex")
	check(enabled, inherited)
	endpoint := "https://review.example.org/v1"
	edit = enabled
	edit.Projects = map[string]state.JudgeProjectOverride{"p": {BaseURL: &endpoint}}
	check(enabled, edit, endpoint)
	check(edit, edit)
}
