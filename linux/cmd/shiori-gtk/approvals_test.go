package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestLegacyDaemonFallbackOnlyRetriesLimitedReads(t *testing.T) {
	for _, tc := range []struct {
		method string
		args   params
		code   string
		want   int
	}{
		{"threads.get", params{"id": "s", "turnLimit": 1}, "invalid_params", 2},
		{"threads.get", params{"id": "s"}, "invalid_params", 1},
		{"threads.get", params{"id": "s", "turnLimit": 6}, "conflict", 1},
		{"threads.answerPermission", params{"id": "s"}, "invalid_params", 1},
	} {
		calls := 0
		call := func(_ context.Context, method string, args, _ any) error {
			calls++
			p := args.(params)
			if method != tc.method || p["id"] != "s" || calls > 1 && len(p) != 1 {
				t.Fatal("unexpected fallback", method, args)
			}
			return &socketclient.RPCError{Code: tc.code}
		}
		if err := callCore(t.Context(), call, tc.method, tc.args, nil); err == nil || calls != tc.want {
			t.Fatal(tc, calls, err)
		}
	}
}

func TestApprovalActionsRequireCurrentRequestAndTypedPopupChoice(t *testing.T) {
	request := domain.Event{"type": "permission", "requestId": "r", "approvalDanger": 90.0, "approvalDangerThreshold": 50.0,
		"options": []any{params{"optionId": "yes", "kind": "allow_once"}, params{"optionId": "deny", "kind": "reject_once"}, params{"optionId": "always", "kind": "allow_always"}, params{"optionId": "untyped", "name": "Allow once"}}}
	s := session{Thread: domain.Thread{ID: "a", Status: "waiting_permission", Turns: []domain.Turn{{ID: "t", Events: []domain.Event{
		request, {"type": "permission", "requestId": "auto", "autoApprovedReason": " Model "}, {"type": "permission", "requestId": "done", "decision": "accept"},
	}}}}, CurrentTurnID: "t"}
	w := window{sel: s.ID, detail: &s, sessions: []session{s}}
	w.answering = map[permissionID]bool{}
	cards := w.requestCards()
	if len(cards) != 1 || !w.canSubmitAnswer(cards[0], "always") || w.canSubmitAnswer(cards[0], "missing") {
		t.Fatal(cards)
	}
	card := cards[0]
	w.sel = "other"
	w.waiting = map[string]*waitingSession{s.ID: {summary: s, requests: s.pendingRequests()}}
	popup := w.requestCards()[0]
	if w.canSubmitAnswer(card, "always") || w.canSubmitAnswer(popup, "always") || w.canSubmitAnswer(popup, "untyped") || !w.canSubmitAnswer(popup, "yes") || !w.canSubmitAnswer(popup, "deny") {
		t.Fatal("popup choice not scoped")
	}
	w.answering[card.id] = true
	if w.canSubmitAnswer(popup, "deny") {
		t.Fatal("duplicate response")
	}
	w.answering[card.id] = false
	if len(w.requestCards()) != 0 {
		t.Fatal("acknowledged response reappeared")
	}
	delete(w.answering, card.id)
	w.sessions[0].ReadOnly = true
	if len(w.requestCards()) != 0 || w.canSubmitAnswer(popup, "yes") {
		t.Fatal("offered a local approval for a read-only session")
	}
	w.sessions[0].ReadOnly = false
	no := false
	w.sessions[0].CanAnswerPermission = &no
	if w.canSubmitAnswer(popup, "yes") {
		t.Fatal("capability ignored")
	}
	if approvalGone(s, nil, card.id) {
		t.Fatal("pending conflict suppressed")
	}
	s.Turns[0].Events = []domain.Event{{"type": "permission", "requestId": "second"}}
	if !approvalGone(s, nil, card.id) {
		t.Fatal("another request kept stale conflict alive")
	}
	s.ID = "ab"
	if approvalGone(s, nil, card.id) {
		t.Fatal("unrelated session suppressed an error")
	}
	s.CurrentTurnID = "new"
	if len(s.pendingRequests()) != 0 {
		t.Fatal("answered an earlier turn")
	}
}

func TestApprovalDanger(t *testing.T) {
	for _, tc := range []struct {
		danger, threshold any
		text              string
		warn              bool
	}{
		{0.0, 0.0, "Danger 0/100  ·  Threshold 0", false},
		{90.0, 0.0, "Danger 90/100  ·  Threshold 0", true},
		{89.0, 50.0, "Danger 89/100  ·  Threshold 50", false},
		{90.0, 90.0, "Danger 90/100  ·  Threshold 90", true},
		{100.0, 100.0, "Danger 100/100  ·  Threshold 100", true},
		{nil, 50.0, "", false},
		{90.0, nil, "", false},
		{90.5, 50.0, "", false},
		{101.0, 50.0, "", false},
		{90.0, -1.0, "", false},
		{90.0, "50", "", false},
	} {
		e := domain.Event{"approvalDanger": tc.danger, "approvalDangerThreshold": tc.threshold}
		if score, warn := approvalScore(e); score != tc.text || warn != tc.warn || approvalText(e) != tc.text {
			t.Fatal(e, score, warn, approvalText(e))
		}
	}
	for _, e := range []domain.Event{{"approvalSource": "secret"}, {"masked": true}} {
		e["approvalDanger"], e["approvalDangerThreshold"] = 100.0, 0.0
		e["command"] = "private-value"
		if text, warn := approvalScore(e); text != "" || warn || strings.Contains(approvalText(e), "private-value") {
			t.Fatal("leaked masked metadata")
		}
	}
}

func TestApprovalTestHelp(t *testing.T) {
	prev := japanese
	defer func() { japanese = prev }()
	for ja, note := range map[bool]string{false: "directory scope is unknown and the test result is provisional", true: "ディレクトリの範囲が不明なため、テスト結果は仮判定"} {
		japanese = ja
		if !strings.Contains(approvalTestHelp(""), note) || strings.Contains(approvalTestHelp("project"), note) {
			t.Fatal(approvalTestHelp(""), approvalTestHelp("project"))
		}
	}
}

func TestApprovalPreview(t *testing.T) {
	prev := japanese
	defer func() { japanese = prev }()
	danger, threshold := 49, 50
	p := approvalPreview{Allow: true, Route: "model", Danger: &danger, DangerThreshold: &threshold}
	if text := p.text(); text != "Allow  ·  Model\nDanger 49/100  ·  Threshold 50" {
		t.Fatal(text)
	}
	japanese = true
	danger, p.Allow = 50, false
	p.Reason = "Danger was at or above the configured threshold."
	if text := p.text(); text != "手動確認  ·  モデル判定\n危険度 50/100  ·  閾値 50\n危険度が設定した閾値以上でした。" {
		t.Fatal(text)
	}
	p.Route, p.Reason = "local", "An exclusion requires manual approval."
	if text := p.text(); text != "手動確認  ·  ローカル判定\n除外対象には手動承認が必要です。" {
		t.Fatal(text)
	}
}

func TestPermissionLabelPreservesScope(t *testing.T) {
	prev := japanese
	defer func() { japanese = prev }()
	for _, ja := range []bool{false, true} {
		japanese = ja
		turn := permissionLabel(domain.Event{"kind": "allow_once", "name": "Allow for this turn"})
		one := permissionLabel(domain.Event{"kind": "allow_once", "name": "Allow"})
		if turn != approvalMessage("Allow for this turn") || one != tr("Allow once") || one == turn {
			t.Fatal("ambiguous approval scope", one, turn)
		}
		if label := permissionLabel(domain.Event{"kind": "reject_once", "name": "Stop and report"}); label != "Stop and report" {
			t.Fatal(label)
		}
	}
}

func TestUnknownApprovalSendRecoveryPreservesInput(t *testing.T) {
	s := session{Thread: domain.Thread{ID: "abc", Draft: &domain.Draft{Prompt: "retain this"}}}
	e := editSession(s)
	if !e.submit() {
		t.Fatal("submission blocked")
	}
	e.failed(&socketclient.RPCError{Code: "conflict", Message: "conflict"})
	s.CrashRecovery = &domain.CrashRecovery{Reason: "approval_outcome_unknown"}
	e.observe(s)
	if !strings.Contains(e.problem, "Mark reviewed") || e.value.Prompt != "retain this" {
		t.Fatalf("%+v", e)
	}
	old := japanese
	t.Cleanup(func() { japanese = old })
	japanese = true
	c := domain.CrashRecovery{Reason: "retry_limit", MaxAttempts: 3, Error: "limit"}
	if !strings.Contains(recoveryText(&c), "3回") {
		t.Fatal(recoveryText(&c))
	}
	c.Reason, c.Error = "resume_failed", "Provider diagnostics"
	if recoveryText(&c) != c.Error {
		t.Fatal("lost provider diagnostics")
	}
}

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
	edit.DangerThreshold = 100
	check(enabled, edit)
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

func TestApprovalWriteKeepsThresholdIndependentOfStaleRules(t *testing.T) {
	saved := state.DefaultJudgeSettings()
	saved.Preset = "session"
	local := saved
	local.Provider = "codex" // First visible provider, not an explicit selection.
	local.DangerThreshold = 0
	changes := judgeChanges(saved, candidateJudge(local), "codex")
	if len(changes) != 1 || changes["dangerThreshold"] != 0 {
		t.Fatal(changes)
	}
	baseline := approvalRules{[]string{"shell git status"}, []string{"git status"}}
	method, args := approvalWrite(changes, "rev", baseline, baseline.Patterns)
	if method != "judgeSettings.set" || args["expectedRevision"] != "rev" || args["previousExactCommands"] != nil || args["settings"].(params)["dangerThreshold"] != 0 {
		t.Fatal(method, args)
	}
	for _, tc := range []struct {
		patch  params
		method string
	}{{nil, "approvalSettings.set"}, {changes, "autoApproval.set"}} {
		method, args := approvalWrite(tc.patch, "rev", baseline, []string{})
		if method != tc.method || !slices.Equal(args["previousExactCommands"].([]string), baseline.ExactCommands) || args["settings"].(params)["patterns"].([]string) == nil {
			t.Fatal(method, args)
		}
	}
	local.Model = "new"
	if judgeChanges(saved, local, "codex")["provider"] != "codex" {
		t.Fatal("first chosen model omitted its provider")
	}
}

func TestProjectThresholdPatch(t *testing.T) {
	zero := 0
	global := state.DefaultJudgeSettings()
	inherited, overridden := global, global
	inherited.Projects = map[string]state.JudgeProjectOverride{"p": {}}
	overridden.Projects = map[string]state.JudgeProjectOverride{"p": {DangerThreshold: &zero}}
	for _, tc := range []struct {
		from, to state.JudgeSettings
		want     int
	}{{inherited, overridden, 0}, {overridden, inherited, 50}} {
		patch := judgeChanges(tc.from, tc.to, "")
		merged, err := rebaseJudgePatch(patch, tc.from, tc.from)
		if err != nil {
			t.Fatal(err)
		}
		result := global
		result.Projects = merged["projects"].(map[string]state.JudgeProjectOverride)
		effective, err := result.Effective("p")
		if err != nil || effective.DangerThreshold != tc.want {
			t.Fatal(effective.DangerThreshold, err)
		}
	}
}

func TestApprovalConflictMergesEditsWithoutChangingDestinations(t *testing.T) {
	original := state.DefaultJudgeSettings()
	original.Preset, original.Provider = "session", "codex"
	old := []string{"stay", "remove"}
	original.Exclusions = old
	original.Projects = map[string]state.JudgeProjectOverride{"p": {Patterns: old, Exclusions: &old}}
	edited := original
	empty := []string{}
	edited.Projects = map[string]state.JudgeProjectOverride{"p": {Patterns: []string{"stay", "local"}, Exclusions: &empty}}
	edited.Exclusions = []string{"stay", "other"}
	latest := original
	latest.Exclusions = []string{"remote", "stay", "remove"}
	note := "keep latest"
	latest.Projects = map[string]state.JudgeProjectOverride{"p": {Patterns: latest.Exclusions, Prompt: &note, Exclusions: &old}, "q": {}}
	patch := judgeChanges(original, edited, "")
	next, err := rebaseJudgePatch(patch, original, latest)
	if err != nil {
		t.Fatal(err)
	}
	p := next["projects"].(map[string]state.JudgeProjectOverride)
	if !slices.Equal(next["exclusions"].([]string), []string{"remote", "stay", "other"}) || len(p) != 2 || !slices.Equal(p["p"].Patterns, []string{"remote", "stay", "local"}) || p["p"].Exclusions == nil || len(*p["p"].Exclusions) != 0 || textValue(p["p"].Prompt) != note {
		t.Fatal(next)
	}
	latest.Provider = "claude"
	if _, err := rebaseJudgePatch(patch, original, latest); err == nil {
		t.Fatal("destination changed without fresh consent")
	}
}

func TestApprovalAuditRestrictsReviewerMetadata(t *testing.T) {
	event := domain.Event{"approvalSource": "model", "masked": true, "command": "hidden content", "model": "private-name", "timestamp": "private-time", "outcome": "private-execution", "latencyMs": float64(86400001)}
	if text := approvalText(event); text != "redacted" {
		t.Fatal("exposed private or invalid audit fields", text)
	}
	event["model"], event["latencyMs"], event["outcome"] = "sonnet", float64(0), "response_sent"
	event["timestamp"] = "2026-12-20T10:11:12Z"
	if text := approvalText(event); text != localTimestamp(str(event, "timestamp"))+"\nsonnet  ·  0 ms  ·  Response sent" {
		t.Fatal(text)
	}
	event["approvalSource"] = "secret"
	if text := approvalText(event); strings.Contains(text, "sonnet") || strings.Contains(text, "0 ms") {
		t.Fatal(text)
	}
}

func TestApprovalConflictPreservesExclusionInheritance(t *testing.T) {
	old, remote := []string{"foo"}, []string{"foo", "bar"}
	saved := state.DefaultJudgeSettings()
	saved.Exclusions = []string{"production"}
	saved.Projects = map[string]state.JudgeProjectOverride{"p": {Exclusions: &old}}
	edited, latest := saved, saved
	edited.Projects = map[string]state.JudgeProjectOverride{"p": {}}
	patch := judgeChanges(saved, edited, "")
	if next, err := rebaseJudgePatch(patch, saved, latest); err != nil || next["projects"].(map[string]state.JudgeProjectOverride)["p"].Exclusions != nil {
		t.Fatal("lost inherited exclusions", next, err)
	}
	latest.Projects = map[string]state.JudgeProjectOverride{"p": {Exclusions: &remote}}
	if _, err := rebaseJudgePatch(patch, saved, latest); err == nil {
		t.Fatal("silently merged a concurrent change to inherited exclusions")
	}
}

func TestMatchHistorySplitsOversizedSnapshots(t *testing.T) {
	entries := []params{{"id": "first"}, {"id": "last"}}
	for _, fail := range []bool{false, true} {
		rpc := func(method string, args, result any, done func(error)) {
			batch := args.(params)["entries"].([]params)
			if len(batch) > 1 {
				done(&socketclient.RPCError{Code: "request_too_large"})
				return
			}
			id := batch[0]["id"].(string)
			if id == "last" && fail {
				done(&socketclient.RPCError{Code: "invalid_params"})
				return
			}
			out := result.(*matchResult)
			out.MatchedIDs = []string{id}
			if id == "last" {
				out.DeniedIDs = []string{id}
			}
			done(nil)
		}
		calls := 0
		matchHistory(rpc, entries, []string{"test"}, func(got matchResult, err error) {
			calls++
			if fail {
				if err == nil || len(got.MatchedIDs) > 0 {
					t.Fatal("returned partial matches", got, err)
				}
			} else if err != nil || !slices.Equal(got.MatchedIDs, []string{"first", "last"}) || !slices.Equal(got.DeniedIDs, []string{"last"}) {
				t.Fatal(got, err)
			}
		})
		if calls != 1 {
			t.Fatal(calls)
		}
	}
}

func TestAssistantModelKeepsHTTPReviewerSeparate(t *testing.T) {
	saved := state.DefaultJudgeSettings()
	saved.Preset, saved.Provider, saved.Model, saved.Effort = "session", "codex", "example", "high"
	http := saved
	changeReviewer(&http, "openRouter")
	http.Model = "reviewer"
	edited := http
	p, m, e := assistantFields(&edited)
	if *p != "codex" || *m != "example" || *e != "high" {
		t.Fatal(edited)
	}
	*p, *m, *e = "claude", "assistant", "low"
	patch := judgeChanges(http, edited, "")
	if len(patch) != 3 || patch["assistantProvider"] != "claude" || patch["assistantModel"] != "assistant" || patch["assistantEffort"] != "low" || edited.Model != "reviewer" {
		t.Fatal(patch, edited)
	}
	changeReviewer(&edited, "session")
	if edited.Provider != "claude" || edited.Model != "assistant" || edited.Effort != "low" || edited.BaseURL != "" {
		t.Fatal(edited)
	}
}

func TestPromptConsentIndependentOfReview(t *testing.T) {
	saved := state.DefaultJudgeSettings()
	saved.Preset, saved.Provider, saved.Model = "session", "codex", "example"
	saved.Enabled, saved.ConsentProvider = true, "codex"
	enabled := saved
	enabled.SuggestNext = true
	if suggestionConsent(saved, &enabled) != "codex" || enabled.SuggestConsentProvider != "codex" {
		t.Fatal("review consent must not authorize prompt suggestions")
	}
	patch := judgeChanges(saved, enabled, "")
	if len(patch) != 2 || patch["suggestNext"] != true || patch["suggestConsentProvider"] != "codex" {
		t.Fatal(patch)
	}
	disabled := enabled
	disabled.SuggestNext = false
	if suggestionConsent(enabled, &disabled) != "" || disabled.SuggestConsentProvider != "codex" || suggestionConsent(disabled, &enabled) != "codex" {
		t.Fatal("keep consent for overrides and reconfirm on global enable")
	}
	override := disabled
	override.Provider = "claude"
	if suggestionConsent(disabled, &override) != "claude" {
		t.Fatal("session overrides require consent for the new provider")
	}
	changed := enabled
	changed.Model = "another"
	if suggestionConsent(enabled, &changed) != "" {
		t.Fatal("model-only change")
	}
	changed.Provider = "claude"
	changed = candidateJudge(changed)
	target := suggestionConsent(enabled, &changed)
	dests, err := needsConsent(enabled, changed)
	if target != "claude" || err != nil || !slices.Equal(dests, []string{"Claude Code"}) {
		t.Fatal("both consents required on provider change", dests, err)
	}
}
