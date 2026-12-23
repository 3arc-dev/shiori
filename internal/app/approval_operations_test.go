package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestUnifiedApprovalOperations(t *testing.T) {
	o := approvalOwnerFixture(t)
	project := o.request("", true).ProjectID
	settings := map[string]any{"patterns": []string{"shell git status", "mcp shiori read_session .*", "tool Read .*"}, "judge": map[string]any{"projects": map[string]any{project: map[string]any{"patterns": []string{"shell pwd"}, "exclusions": []string{"^tool Read .*private"}}}}}
	data, _ := json.Marshal(map[string]any{"autoApprove": settings})
	writeApprovalRules(t, o.engine.store.Root(), string(data))
	lines, ok := o.staticLines(parseApprovalShell("git status && bash -c 'pwd | git status'"), approvalRules{})
	if !ok || !slices.Equal(lines, []int{1, 4}) {
		t.Fatalf("nested calls: %v, %v", lines, ok)
	}
	for _, cmd := range []string{"git status && bash -c 'pwd | whoami'", "git status > file", "bash -c 'pwd && echo $(whoami)'", "git status && cd /tmp && pwd"} {
		if _, ok := o.staticLines(parseApprovalShell(cmd), approvalRules{}); ok {
			t.Fatalf("allowed %q", cmd)
		}
	}
	rules, ok := o.currentRules(approvalRules{})
	if !ok {
		t.Fatal("failed loading rules")
	}
	for input, want := range map[string]bool{"mcp shiori read_session {}": true, "mcp shiori read_session_extra {}": false, "tool Read {\"file_path\":\"private\"}": false, "tool Read {}": true, "tool git status": false} {
		if _, ok := rules.toolMatch(input); ok != want {
			t.Errorf("%s: %t", input, ok)
		}
	}
}

func TestApprovalSecretPrecedesRulesAndRedacts(t *testing.T) {
	f, o, _ := approvalIntegrationFixture(t)
	writeApprovalRules(t, f.store.Root(), `{"autoApprove":{"patterns":["shell .*","tool .*","mcp .*"]}}`)
	token := "ghp_" + strings.Repeat("Ab71fEz4V3gL", 3)
	cmd := "echo " + token
	if !approvalSecret(cmd) {
		t.Fatal("fixture was not detected")
	}
	if err := f.turn.handle(approvalIntegrationRequest(cmd)); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.pending) != 1 || len(f.turn.judging) != 0 {
		t.Fatal("secret did not go directly to manual review")
	}
	events := approvalIntegrationEvents(t, f)
	e := events[len(events)-1]
	if e["approvalReason"] != secretReason || e["command"] != nil || e["approvalOperations"] != nil {
		t.Fatal("secret exposed in permission")
	}
	f.answer(t, "cancel")
	for _, name := range []string{"Read", "mcp__shiori__read_session", "Bash"} {
		event := hookEvent(o, hookInput{Name: name, Input: map[string]any{"arg": token}, Cwd: o.started.Run.Cwd})
		if event["approvalSource"] != "secret" || event["autoApproved"] == true {
			t.Fatal("secret reached tool rule")
		}
	}
	b := newEventBuffer()
	b.add("tool", domain.Event{"type": "tool", "name": "Read", "input": map[string]any{"key": token}})
	raw, _ := json.Marshal([]any{b.pending, approvalIntegrationEvents(t, f)})
	if bytes.Contains(raw, []byte(token)) {
		t.Fatal("secret leaked into history")
	}
}

func TestApprovalHookRoundTrip(t *testing.T) {
	for _, tc := range []struct{ provider, event, shell, mcp string }{
		{"claude", "PermissionRequest", "Bash", "mcp__shiori__read_session"},
		{"pi", "tool_call", "bash", "mcp__shiori__read_session"},
		{"cursor", "PreToolUse", "run_terminal_command", "shiori__read_session"},
	} {
		t.Run(tc.provider, func(t *testing.T) { testApprovalHookRoundTrip(t, tc.provider, tc.event, tc.shell, tc.mcp) })
	}
}

func testApprovalHookRoundTrip(t *testing.T, provider, event, shell, mcp string) {
	root, err := os.MkdirTemp("/tmp", "sh-hook-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var thread domain.Thread
	var gen uint64
	if err = store.Update(func(tx *state.Tx) error {
		var e error
		thread, gen, e = tx.SaveDraft(state.DraftInput{Draft: domain.Draft{Provider: provider, Prompt: "fixture"}, Cwd: root}, time.Now())
		return e
	}); err != nil {
		t.Fatal(err)
	}
	started, err := StartCLI(store, thread.ID, gen)
	if err != nil {
		t.Fatal(err)
	}
	if preToolHooksEnabled(store, started) {
		t.Fatal("unexpected hook on unconfigured session")
	}
	writeApprovalRules(t, root, `{"autoApprove":{"patterns":["tool Read .*","mcp shiori read_session .*","shell git status"]}}`)
	if !preToolHooksEnabled(store, started) {
		t.Fatal("missing hook")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	stop, err := startApprovalHooks(ctx, store, started, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	call := func(name string) string {
		input := map[string]any{"file_path": "src/main.go"}
		if name == shell {
			input = map[string]any{"command": "git status"}
		}
		req, _ := json.Marshal(hookInput{Event: event, Name: name, Input: input, Cwd: started.Run.Cwd})
		if provider == "claude" {
			req = append([]byte(`{"session_id":"fixture","permission_mode":"default","transcript_path":"unused",`), req[1:]...)
		}
		var out bytes.Buffer
		args := []string{root, started.Thread.ID, started.Run.ID}
		if provider == "cursor" {
			args = append(args, "grok")
		}
		if err := ServeApprovalHook(ctx, args, bytes.NewReader(req), &out); err != nil {
			t.Error(err)
		}
		return out.String()
	}
	field := "behavior"
	if provider == "cursor" {
		field = "decision"
	}
	for _, name := range []string{"Read", shell, mcp} {
		if result := call(name); !strings.Contains(result, `"`+field+`":"allow"`) {
			t.Fatalf("static %s: %s", name, result)
		}
	}
	writeApprovalRules(t, root, `{}`)
	for _, tc := range []struct {
		name     string
		option   int
		behavior string
	}{
		{"Edit", 1, "deny"}, {shell, 0, "allow"},
	} {
		done := make(chan string, 1)
		go func() { done <- call(tc.name) }()
		for {
			if err := store.Read(func(tx *state.Tx) error { var e error; thread, e = tx.Get(started.Thread.ID, nil); return e }); err != nil {
				t.Fatal(err)
			}
			if thread.Status == "waiting_permission" {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal("missing manual card")
			case <-time.After(15 * time.Millisecond):
			}
		}
		events := thread.Turns[0].Events
		card := events[len(events)-1]
		opt := object(card["options"].([]any)[tc.option])
		ui := &UI{store: store}
		if tc.option == 0 {
			ui.active = map[string]*uiRun{thread.ID: {started: started}}
		}
		if err := ui.Answer(ctx, thread.ID, started.Run.TurnID, str(card["requestId"]), str(opt["optionId"])); err != nil {
			t.Fatal(err)
		}
		if result := <-done; !strings.Contains(result, `"`+field+`":"`+tc.behavior+`"`) {
			t.Fatal(result)
		}
	}
}

func TestApprovalMigrationPreservesBoundaries(t *testing.T) {
	legacy := ApprovalSettings{
		ExactCommands: []string{"echo 'a\nshell pwd'"},
		Commands:      []string{"printf 'a\n[b]'"},
		MCP:           []MCPApprovalRule{{Server: "my_server", Tool: "read_file"}},
	}
	patterns := legacy.UnifiedPatterns()
	if len(strings.Split(strings.Join(patterns, "\n"), "\n")) != len(patterns) {
		t.Error("editor split one rule across lines")
	}
	rules, err := (ApprovalSettings{Patterns: patterns}).compile()
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"shell echo 'a\nshell pwd'", "shell printf 'a\nb'"} {
		if _, ok := rules.match([]string{op}); !ok {
			t.Fatal("lost multiline operation")
		}
	}
	server, name, ok := acpMCPName(map[string]any{"title": "Run mcp_my_server_read_file"}, "", rules)
	if !ok || server != "my_server" || name != "read_file" {
		t.Error("lost server/tool boundary")
	}
	if ops := parseApprovalShell("/usr/bin/bash -c 'pwd' extra").operations(); len(ops) != 0 {
		t.Error("shell wrapper with positional arguments produced reusable operations")
	}
}

func TestNormalizedShellRules(t *testing.T) {
	o := approvalOwnerFixture(t)
	rules := ApprovalSettings{Patterns: []string{"shell git status", "shell cat 'a b[.]txt'", "shell echo ''", "shell pwd"}}
	data, _ := json.Marshal(map[string]any{"autoApprove": rules})
	writeApprovalRules(t, o.engine.store.Root(), string(data))
	for _, tc := range []struct {
		cmd   string
		allow bool
	}{
		{`git   "status"`, true},
		{`bash -c 'git sta"tus" && cat a\ b.txt' | pwd`, true},
		{`cat "a b.txt"`, true},
		{`cat a b.txt`, false},
		{`echo ""`, true},
		{`echo`, false},
		{`'git' status`, false},
		{`git "status" && rm file`, false},
		{`git "status" && pwd > file`, false},
		{`cat "$HOME"`, false},
	} {
		r := GuardRequest{Command: tc.cmd, Static: rules, Settings: state.DefaultJudgeSettings()}
		preview, err := PreviewApproval(t.Context(), nil, r)
		_, allowed := o.staticLines(parseApprovalShell(tc.cmd), approvalRules{})
		if err != nil || preview.Allow != tc.allow || allowed != tc.allow {
			t.Errorf("%q: live=%v preview=%v err=%v, want %v", tc.cmd, allowed, preview.Allow, err, tc.allow)
		}
	}
	for _, pattern := range []string{`^git "status"$`, `^shell git "status"$`, `^git status$`, `^shell git status$`} {
		s := state.DefaultJudgeSettings()
		s.Exclusions = []string{pattern}
		stop := sessionChecks(GuardRequest{Command: `pwd && git "status"`}, s)
		if stop.Reason != "An exclusion requires manual approval." {
			t.Errorf("missed exclusion %q", pattern)
		}
	}
}

func TestApprovalSecretAcrossQuotedParts(t *testing.T) {
	f, o, _ := approvalIntegrationFixture(t)
	writeApprovalRules(t, f.store.Root(), `{"autoApprove":{"patterns":["shell .*"]}}`)
	token := "ghp_" + strings.Repeat("Ab71fEz4V3gL", 3)
	cmd := "echo " + token[:14] + "''" + token[14:]
	if approvalSecret(cmd) {
		t.Fatal("fixture must require decoding")
	}
	if err := f.turn.handle(approvalIntegrationRequest(cmd)); err != nil {
		t.Fatal(err)
	}
	events := approvalIntegrationEvents(t, f)
	if len(f.turn.pending) != 1 || len(f.turn.judging) != 0 || events[len(events)-1]["approvalReason"] != secretReason {
		t.Fatal("decoded secret did not go directly to manual review")
	}
	f.answer(t, "cancel")
	if _, ok := NormalizeApprovalCommand(cmd); ok {
		t.Error("generated rule for secret")
	}
	thread := domain.Thread{Turns: []domain.Turn{{Events: []domain.Event{historyPermission("old", "manual", "allowed", "shell "+cmd)}}}}
	if entry := ApprovalHistory(thread)[0]; entry.Source != "secret" || len(entry.Suggestions) > 0 || len(entry.Operations) > 0 {
		t.Error("historical credential exposed")
	}
	for _, input := range []any{cmd, map[string]any{"command": cmd}, map[string]any{"CommandLine": cmd + " > file"}, cmd + " $HOME"} {
		b := newEventBuffer()
		b.add("tool", domain.Event{"type": "tool", "name": "command_execution", "input": input})
		if b.pending[0].Value["masked"] != true {
			t.Error("decoded credential exposed in tool history")
		}
	}
	event := hookEvent(o, hookInput{Name: "Bash", Input: map[string]any{"command": cmd}, Cwd: o.started.Run.Cwd})
	if event["approvalSource"] != "secret" || event["commandCandidates"] != nil {
		t.Error("hook exposed decoded secret")
	}
}

func TestNormalizedRulePreservesProviderCommand(t *testing.T) {
	f, o, _ := approvalIntegrationFixture(t)
	writeApprovalRules(t, f.store.Root(), `{"autoApprove":{"patterns":["shell git status"]}}`)
	const raw = `bash -c 'git   "status"'`
	if err := f.turn.handle(approvalIntegrationRequest(raw)); err != nil {
		t.Fatal(err)
	}
	assertCommandDecision(t, f, 9, "accept")
	events := approvalIntegrationEvents(t, f)
	hook := hookEvent(o, hookInput{Name: "Bash", Input: map[string]any{"command": raw}, Cwd: o.started.Run.Cwd})
	for _, event := range []domain.Event{events[len(events)-1], hook} {
		ops := approvalHistoryList[string](event["approvalOperations"])
		if event["autoApproved"] != true || event["command"] != raw || !slices.Equal(ops, []string{"shell git status"}) {
			t.Errorf("approval did not preserve both representations: %v", event)
		}
	}
}

func TestGrokApprovalBoundaries(t *testing.T) {
	o := approvalOwnerFixture(t)
	writeApprovalRules(t, o.engine.store.Root(), `{"autoApprove":{"patterns":["shell .*","tool .*","mcp shiori read_session .*"]}}`)
	h := hookInput{Event: "PreToolUse", Cwd: o.started.Run.Cwd, Name: "use_tool", Input: map[string]any{"tool_name": "shiori__read_session", "tool_input": map[string]any{"session": "#152"}}}
	if e := hookEvent(o, h); e["autoApproved"] != true || reviewToolOperation(e) != `mcp shiori read_session {"session":"#152"}` {
		t.Fatal(e)
	}
	h.Truncated = true
	if e := hookEvent(o, h); e["autoApproved"] == true || reviewToolOperation(e) != "" {
		t.Fatal(e)
	}
	h.Truncated = false
	h.Input = map[string]any{"tool_input_file": "args.json", "tool_name": "shiori__read_session"}
	if e := hookEvent(o, h); e["autoApproved"] == true || reviewToolOperation(e) != "" {
		t.Fatal(e)
	}
	h.Name = "run_terminal_command"
	h.Input = map[string]any{"command": "git push origin main"}
	if e := hookEvent(o, h); e["autoApproved"] == true || reviewToolOperation(e) != "" {
		t.Fatal(e)
	}
}

func TestNormalizeRejectsInterleavedRedirect(t *testing.T) {
	if rule, ok := NormalizeApprovalCommand("git 2>&1 status"); ok {
		t.Fatalf("redirect became rule %q", rule)
	}
}
