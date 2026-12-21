package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestACPApprovalCommandRequiresStructuredExecuteInputAndOneAllowOnceOption(t *testing.T) {
	tool := map[string]any{
		"kind":       "execute",
		"title":      "shell",
		"toolCallId": "cmd-1",
		"rawInput":   map[string]any{"CommandLine": "cat xxxx | grep xxx", "Cwd": "/tmp"},
	}
	allow := []any{map[string]any{"optionId": "allow", "kind": "allow_once"}, map[string]any{"optionId": "deny", "kind": "reject_once"}}
	if id, command, ok := acpApprovalCommand(tool, allow); !ok || id != "allow" || command != "cat xxxx | grep xxx" {
		t.Fatalf("structured execute request was not accepted: id=%q command=%q ok=%t", id, command, ok)
	}
	for _, tc := range []struct {
		name    string
		tool    map[string]any
		options []any
	}{
		{"missing raw input", map[string]any{"kind": "execute"}, allow},
		{"conflicting command fields", map[string]any{"kind": "execute", "rawInput": map[string]any{"CommandLine": "cat xxxx", "command": "grep xxx"}}, allow},
		{"unsupported argument", map[string]any{"kind": "execute", "rawInput": map[string]any{"CommandLine": "cat xxxx", "otherCommand": "ls"}}, allow},
		{"wrong kind", map[string]any{"kind": "read", "rawInput": map[string]any{"CommandLine": "cat xxxx"}}, allow},
		{"multiple allow-once options", tool, append(allow, map[string]any{"optionId": "other-allow", "kind": "allow_once"})},
		{"wrong option kind", tool, []any{map[string]any{"optionId": "allow", "kind": "allow_always"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, ok := acpApprovalCommand(tc.tool, tc.options); ok {
				t.Fatal("unsupported approval request was accepted")
			}
		})
	}
}

func TestACPApprovalCollisionCancelled(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	turn := &acpTurn{acp: &acpSession{process: &runner.ACPProcess{In: w}}, permissions: map[string]permissionRequest{}}
	for _, other := range []string{"reject_once", "allow_always"} {
		message := acpMessage{ID: json.RawMessage(`1`), Params: map[string]any{"options": []any{map[string]any{"optionId": "private-secret", "kind": "allow_once"}, map[string]any{"optionId": "private-secret", "kind": other}}}}
		if err := turn.permission(message, true); err != nil {
			t.Fatal(err)
		}
		var response struct {
			Result struct {
				Outcome struct {
					Outcome string `json:"outcome"`
				} `json:"outcome"`
			} `json:"result"`
		}
		if err := json.NewDecoder(r).Decode(&response); err != nil {
			t.Fatal(err)
		}
		if response.Result.Outcome.Outcome != "cancelled" {
			t.Fatal("ambiguous options did not cancel")
		}
	}
}

func TestACPApprovalRejectsPrivateIDs(t *testing.T) {
	turn := &acpTurn{ctx: context.Background(), permissions: map[string]permissionRequest{"public-request": {optionIDs: map[string]string{"public-allow": "private-allow"}, event: domain.Event{"options": []any{map[string]any{"optionId": "public-allow", "kind": "allow_once"}}}}}}
	if err := turn.answer(permissionAnswer{id: "private-request", option: "private-allow"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("private IDs accepted")
	}
	if err := turn.answer(permissionAnswer{id: "public-request", option: "private-allow"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("private option ID accepted")
	}
}

func TestACPQuotaClassificationKeepsValidatedReset(t *testing.T) {
	turn := &acpTurn{job: &uiRun{}, buffer: newEventBuffer(), ctx: context.Background()}
	msg := "RESOURCE_EXHAUSTED: quota exceeded; retry at 2026-11-29T05:00:00Z"
	end, _ := acpFinish(turn, &acpError{Code: -32000, Message: msg})
	if end.ErrorKind != domain.ErrorKindUsageLimit || end.ResetAt != "2026-11-29T05:00:00Z" || end.Error == nil || *end.Error != msg {
		t.Fatalf("classification: %+v", end)
	}
	turn = &acpTurn{job: &uiRun{}, buffer: newEventBuffer(), ctx: context.Background()}
	end, _ = acpFinish(turn, &acpError{Code: -32000, Message: "quota exceeded; try again at invalid-time"})
	if end.ResetAt != "" {
		t.Fatalf("unvalidated reset: %q", end.ResetAt)
	}
}

func TestACPPermissionOpaqueIDsTranslateToProviderOptions(t *testing.T) {
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var started state.Started
	if err := store.Update(func(tx *state.Tx) error {
		th, gen, e := tx.SaveUIDraft(state.DraftInput{Draft: domain.Draft{Provider: "agy", Prompt: "fixture"}, Cwd: root}, time.Now())
		if e != nil {
			return e
		}
		started, e = tx.StartUI(th.ID, gen, owner, time.Now())
		return e
	}); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	turn := &acpTurn{host: &acpHost{store: store, warn: func(error) {}}, job: &uiRun{started: started, done: make(chan struct{})}, acp: &acpSession{process: &runner.ACPProcess{In: writer}}, buffer: newEventBuffer(), loopGuard: newCommandLoopGuard(0), ctx: context.Background(), permissions: map[string]permissionRequest{}}
	m := acpMessage{ID: json.RawMessage(`"private-req-id"`), Params: map[string]any{"requestId": "private-req-id", "title": "Run git push", "toolCall": map[string]any{"toolCallId": "private-tool-id", "kind": "execute", "title": "Run git push", "rawInput": map[string]any{"command": "git push"}}, "options": []any{map[string]any{"optionId": "private-allow", "name": "Allow", "kind": "allow_once"}, map[string]any{"optionId": "private-always", "name": "Allow always", "kind": "allow_always"}, map[string]any{"optionId": "private-deny", "name": "Deny", "kind": "reject_once"}}}}
	if err := turn.permission(m, true); err != nil {
		t.Fatal(err)
	}
	var publicID, allow, deny string
	for id, pending := range turn.permissions {
		publicID = id
		if id == "private-req-id" {
			t.Fatal("private request ID leaked")
		}
		for _, v := range pending.event["options"].([]any) {
			optID := str(object(v)["optionId"])
			switch object(v)["kind"] {
			case "allow_once":
				allow = optID
			case "reject_once":
				deny = optID
			}
		}
	}
	if publicID == "" || allow == "" || deny == "" || allow == "private-allow" || deny == "private-deny" {
		t.Fatalf("missing opaque identifiers: id=%q allow=%q deny=%q", publicID, allow, deny)
	}
	if err := turn.answer(permissionAnswer{id: "private-req-id", option: "private-allow"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("private identifiers accepted")
	}
	if err := turn.answer(permissionAnswer{id: publicID, option: "private-allow"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("private option ID accepted")
	}
	if err := turn.answer(permissionAnswer{id: publicID, option: deny}); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			Outcome struct {
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		} `json:"result"`
	}
	if err := json.NewDecoder(reader).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.Result.Outcome.OptionID != "private-deny" {
		t.Fatal("deny was not translated")
	}
}

func TestACPErrorRetainsSessionFallback(t *testing.T) {
	rpc := &acpError{Code: -32602, Message: "unknown session abc"}
	if !missingSession.MatchString(rpc.Error()) {
		t.Fatal("session fallback classification lost")
	}
}

func TestACPApprovalOwnerManualAndCompletion(t *testing.T) {
	owner := approvalOwnerFixture(t)
	// Force the production fail-closed guard: no synthetic isolation evidence.
	owner.engine.observe = func(GuardRequest) GuardObservation { return GuardObservation{} }
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	turn := &acpTurn{host: &acpHost{store: owner.engine.store, warn: func(error) {}}, job: &uiRun{started: owner.started, done: make(chan struct{})}, acp: &acpSession{process: &runner.ACPProcess{In: writer}}, owner: owner, buffer: newEventBuffer(), loopGuard: newCommandLoopGuard(0), ctx: context.Background(), permissions: map[string]permissionRequest{}}
	defer turn.job.stopNotifications() // Finish permission store access before TempDir cleanup.
	m := acpMessage{ID: json.RawMessage(`1`), Params: map[string]any{"toolCall": map[string]any{"toolCallId": "fixture-private-item", "kind": "execute", "rawInput": map[string]any{"command": "git status --short"}}, "options": []any{map[string]any{"optionId": "private-allow", "kind": "allow_once"}, map[string]any{"optionId": "private-always", "kind": "allow_always"}, map[string]any{"optionId": "private-deny", "kind": "reject_once"}}}}
	if err := turn.permission(m, true); err != nil {
		t.Fatal(err)
	}
	var id, allow string
	for k, p := range turn.permissions {
		id = k
		if len(p.optionIDs) != 3 {
			t.Fatalf("expected 3 options, got %d", len(p.optionIDs))
		}
		for _, opt := range p.event["options"].([]any) {
			if object(opt)["kind"] == "allow_once" {
				allow = str(object(opt)["optionId"])
			}
		}
	}
	if id == "" || allow == "" || id == "1" || allow == "private-allow" {
		t.Fatal("missing opaque identifiers")
	}
	second := acpMessage{ID: json.RawMessage(`2`), Params: map[string]any{"toolCall": map[string]any{"toolCallId": "other-private-item", "kind": "execute", "rawInput": map[string]any{"command": "git status --short"}}, "options": []any{map[string]any{"optionId": "other-allow", "kind": "allow_once"}, map[string]any{"optionId": "other-deny", "kind": "reject_once"}}}}
	if err := turn.permission(second, true); err != nil {
		t.Fatal(err)
	}
	if len(turn.permissions) != 2 {
		t.Fatal("multiple pending requests lost")
	}
	mismatch := acpMessage{ID: json.RawMessage(`3`), Params: map[string]any{"toolCall": map[string]any{"toolCallId": "different-cwd-item", "kind": "execute", "rawInput": map[string]any{"command": "pwd", "cwd": t.TempDir()}}, "options": []any{map[string]any{"optionId": "hidden-allow", "kind": "allow_once"}, map[string]any{"optionId": "visible-deny", "kind": "reject_once"}}}}
	if err := turn.permission(mismatch, true); err != nil {
		t.Fatal(err)
	}
	for pendingID, p := range turn.permissions {
		if p.itemID == "different-cwd-item" {
			if p.tracked || len(p.optionIDs) != 2 || owner.pending[pendingID] != nil {
				t.Fatal("mismatched cwd was routed through owner")
			}
		}
	}
	if err := turn.answer(permissionAnswer{id: id, option: allow}); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			Outcome struct {
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		} `json:"result"`
	}
	if err := json.NewDecoder(reader).Decode(&response); err != nil || response.Result.Outcome.OptionID != "private-allow" {
		t.Fatal("provider answer mismatch")
	}
	if owner.pending[id] == nil {
		t.Fatal("response incorrectly treated as completion")
	}
	if err := turn.completeApproval("unrelated"); err != nil {
		t.Fatal(err)
	}
	if owner.pending[id] == nil {
		t.Fatal("unrelated completion resolved approval")
	}
	if err := turn.completeApproval("fixture-private-item"); err != nil {
		t.Fatal(err)
	}
	if owner.pending[id] != nil {
		t.Fatal("matching completion not resolved")
	}
	if len(turn.permissions) != 2 {
		t.Fatal("unrelated request was lost")
	}
	if err := turn.cancelPermissions(false); err != nil {
		t.Fatal(err)
	}
}

func TestACPApprovalRejectsUnpublishedAndLate(t *testing.T) {
	turn := &acpTurn{ctx: context.Background(), judging: map[string]bool{"opaque": true}, permissions: map[string]permissionRequest{"opaque": {itemID: "private", optionIDs: map[string]string{"allow": "private-allow"}, event: domain.Event{"options": []any{map[string]any{"optionId": "allow", "kind": "allow_once"}}}}}}
	if err := turn.answer(permissionAnswer{id: "opaque", option: "allow"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("unpublished request accepted")
	}
	delete(turn.permissions, "opaque")
	if err := turn.finishApproval(approvalJudgeCompletion{RequestID: "opaque", Generation: 1}); err != nil {
		t.Fatal(err)
	}
}

func TestACPApprovalJudgingWithdrawalIgnoresLateResult(t *testing.T) {
	owner := approvalOwnerFixture(t)
	entered := make(chan struct{}, 1)
	owner.engine.credentials.managed = func(ctx context.Context, _, _ string) (string, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return "", ctx.Err()
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	turn := &acpTurn{host: &acpHost{store: owner.engine.store, warn: func(error) {}}, job: &uiRun{started: owner.started, done: make(chan struct{})}, acp: &acpSession{process: &runner.ACPProcess{In: writer}}, owner: owner, buffer: newEventBuffer(), loopGuard: newCommandLoopGuard(0), ctx: context.Background(), permissions: map[string]permissionRequest{}}
	m := acpMessage{ID: json.RawMessage(`1`), Params: map[string]any{"toolCall": map[string]any{"toolCallId": "private-item", "kind": "execute", "rawInput": map[string]any{"command": "pwd"}}, "options": []any{map[string]any{"optionId": "private-allow", "kind": "allow_once"}, map[string]any{"optionId": "private-deny", "kind": "reject_once"}}}}
	if err := turn.permission(m, true); err != nil {
		t.Fatal(err)
	}
	var id, allow string
	for k, p := range turn.permissions {
		id = k
		for _, v := range p.event["options"].([]any) {
			if object(v)["kind"] == "allow_once" {
				allow = str(object(v)["optionId"])
			}
		}
	}
	if !turn.judging[id] || len(turn.buffer.pending) != 0 {
		t.Fatal("judging request was published")
	}
	if err := turn.answer(permissionAnswer{id: id, option: allow}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("unpublished approval accepted")
	}
	generation := owner.pending[id].generation
	if err := turn.completeApproval("private-item"); err != nil {
		t.Fatal(err)
	}
	if len(turn.permissions) != 0 || owner.pending[id] != nil {
		t.Fatal("withdrawal did not cancel")
	}
	if err := turn.finishApproval(approvalJudgeCompletion{RequestID: id, Generation: generation}); err != nil {
		t.Fatal(err)
	}
	if len(turn.buffer.pending) != 0 {
		t.Fatal("late result was published")
	}
}

func TestACPApprovalDeclaredCwd(t *testing.T) {
	actual := t.TempDir()
	other := t.TempDir()
	turn := &acpTurn{job: &uiRun{started: state.Started{Run: state.Run{Cwd: actual}}}}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(actual, link); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		value any
		want  bool
	}{{actual, true}, {link, true}, {other, false}, {"relative", false}, {filepath.Join(actual, "missing"), false}, {42, false}}
	for _, tc := range cases {
		tool := map[string]any{"rawInput": map[string]any{"Cwd": tc.value}}
		if got := turn.approvalCwdMatches(tool); got != tc.want {
			t.Errorf("cwd %v: got %v", tc.value, got)
		}
	}
}

func TestACPApprovalUnregisteredOwnerBypassRejected(t *testing.T) {
	owner := approvalOwnerFixture(t)
	if err := owner.answer(context.Background(), "unregistered-public-id", "private-item", func() error { t.Fatal("sent unregistered approval"); return nil }); err == nil {
		t.Fatal("owner allowed unregistered request")
	}
}

func TestACPApprovalLateAfterStopDoesNotPublish(t *testing.T) {
	turn := &acpTurn{ctx: context.Background(), stopped: true, judging: map[string]bool{"opaque": true}, permissions: map[string]permissionRequest{"opaque": {event: domain.Event{"options": []any{}}}}}
	if err := turn.finishApproval(approvalJudgeCompletion{RequestID: "opaque", Generation: 1}); err != nil {
		t.Fatal(err)
	}
}

func TestACPApprovalCommandAcceptsAntigravityMetadataAndRejectsBypassSandbox(t *testing.T) {
	allow := []any{map[string]any{"optionId": "allow", "kind": "allow_once"}, map[string]any{"optionId": "deny", "kind": "reject_once"}}
	tool := map[string]any{
		"kind": "execute",
		"rawInput": map[string]any{
			"CommandLine":                "touch /tmp/test.txt",
			"WaitMsBeforeAsync":          5000,
			"toolSummary":                "Create test file",
			"NotificationTimeoutSeconds": 30,
			"IsDaemon":                   false,
			"BypassSandbox":              false,
		},
	}
	if id, cmd, ok := acpApprovalCommand(tool, allow); !ok || id != "allow" || cmd != "touch /tmp/test.txt" {
		t.Fatalf("Antigravity metadata rejected: id=%q cmd=%q ok=%t", id, cmd, ok)
	}
	bypassTool := map[string]any{
		"kind": "execute",
		"rawInput": map[string]any{
			"CommandLine":   "git status",
			"BypassSandbox": true,
			"toolSummary":   "Git status",
		},
	}
	if _, _, ok := acpApprovalCommand(bypassTool, allow); ok {
		t.Fatal("BypassSandbox=true was accepted for auto-approval")
	}
	if reason := acpExecuteFallbackReason(bypassTool, allow); reason != "Commands running outside the sandbox require manual approval." {
		t.Fatalf("unexpected bypass reason: %q", reason)
	}
}

func TestACPApprovalMCPAutoApprovesMatchingRuleAndExplainsManualFallback(t *testing.T) {
	owner := approvalOwnerFixture(t)
	s := state.DefaultJudgeSettings()
	s.Enabled = true
	s.Preset = "session"
	s.Provider = "codex"
	s.ConsentProvider = "codex"
	s.Model = "fixture"
	data, _ := json.Marshal(map[string]any{
		"autoApprove": map[string]any{
			"mcp":   []MCPApprovalRule{{Server: "shiori", Tool: "read_session"}},
			"judge": s,
		},
	})
	writeApprovalRules(t, owner.engine.store.Root(), string(data))
	rules, err := loadApprovalRules(owner.engine.store.Root())
	if err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	turn := &acpTurn{
		host:        &acpHost{store: owner.engine.store, warn: func(error) {}},
		job:         &uiRun{started: owner.started, done: make(chan struct{})},
		acp:         &acpSession{process: &runner.ACPProcess{In: writer}},
		owner:       owner,
		approvals:   rules,
		buffer:      newEventBuffer(),
		loopGuard:   newCommandLoopGuard(0),
		ctx:         context.Background(),
		permissions: map[string]permissionRequest{},
	}
	defer turn.job.stopNotifications()
	options := []any{
		map[string]any{"optionId": "private-allow", "name": "Allow", "kind": "allow_once"},
		map[string]any{"optionId": "private-deny", "name": "Deny", "kind": "reject_once"},
	}
	// Matching MCP rule is auto-approved immediately.
	matched := acpMessage{
		ID: json.RawMessage(`10`),
		Params: map[string]any{
			"toolCall": map[string]any{"toolCallId": "mcp-1", "kind": "other", "title": "Run mcp_shiori_read_session"},
			"options":  options,
		},
	}
	if err := turn.permission(matched, true); err != nil {
		t.Fatal(err)
	}
	if len(turn.permissions) != 0 {
		t.Fatalf("matched MCP tool left pending permission: %+v", turn.permissions)
	}
	var response struct {
		Result struct {
			Outcome struct {
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		} `json:"result"`
	}
	if err := json.NewDecoder(reader).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.Result.Outcome.OptionID != "private-allow" {
		t.Fatalf("matched MCP tool was not auto-approved: %+v", response)
	}
	var thread domain.Thread
	if err := turn.host.store.Read(func(tx *state.Tx) error {
		var err error
		thread, err = tx.Get(owner.started.Thread.ID, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	events := thread.Turns[0].Events
	event := events[len(events)-1]
	if event["autoApproved"] != true || event["autoApprovedReason"] != "allowed_list" || event["title"] != "Run mcp_shiori_read_session" {
		t.Fatalf("missing MCP allowlist event: %+v", event)
	}
	if _, _, ok := acpMCPName(map[string]any{"kind": "other", "title": "mcp_shiori_read_session"}, "", rules); !ok {
		t.Fatal("bare MCP title no longer matches")
	}

	// Unmatched MCP tool falls back to manual with an explanation because auto-approval is enabled.
	unmatched := acpMessage{
		ID: json.RawMessage(`11`),
		Params: map[string]any{
			"toolCall": map[string]any{"toolCallId": "mcp-2", "kind": "other", "title": "Run mcp_shiori_read_session_extra"},
			"options":  options,
		},
	}
	if err := turn.permission(unmatched, true); err != nil {
		t.Fatal(err)
	}
	if len(turn.permissions) != 1 {
		t.Fatalf("expected 1 pending permission, got %d", len(turn.permissions))
	}
	for _, pending := range turn.permissions {
		if str(pending.event["approvalReason"]) == "" {
			t.Fatalf("unmatched MCP manual prompt missing approvalReason: %+v", pending.event)
		}
	}

	// BypassSandbox execute request also falls back to manual with a specific sandbox reason.
	bypass := acpMessage{
		ID: json.RawMessage(`12`),
		Params: map[string]any{
			"toolCall": map[string]any{
				"toolCallId": "exec-bypass",
				"kind":       "execute",
				"title":      "Run command",
				"rawInput":   map[string]any{"CommandLine": "git status", "BypassSandbox": true},
			},
			"options": options,
		},
	}
	if err := turn.permission(bypass, true); err != nil {
		t.Fatal(err)
	}
	var foundBypass bool
	for _, pending := range turn.permissions {
		if pending.itemID == "exec-bypass" {
			foundBypass = true
			if pending.event["approvalReason"] != "Commands running outside the sandbox require manual approval." {
				t.Fatalf("unexpected bypass approvalReason: %+v", pending.event)
			}
		}
	}
	if !foundBypass {
		t.Fatal("bypass execute request not queued as manual permission")
	}

	// Mismatched explicit serverName must not fall back to title matching, and file kinds must not match MCP rules.
	if server, _, ok := acpMCPName(map[string]any{"kind": "other", "serverName": "other", "toolName": "delete", "title": "shiori: read_session"}, "", rules); ok && server != "other" {
		t.Fatal("explicit mismatched serverName fell back to title match")
	}
	if _, _, ok := acpMCPName(map[string]any{"kind": "edit", "title": "shiori: read_session"}, "", rules); ok {
		t.Fatal("file edit kind matched MCP rule")
	}
}

func TestACPAndHookApprovalPrepareTimeoutReason(t *testing.T) {
	owner := approvalOwnerFixture(t)
	settings := state.JudgeSettings{
		Enabled:         true,
		Preset:          "session",
		Provider:        "codex",
		ConsentProvider: "codex",
		Model:           "gpt-6-luna",
		TimeoutSeconds:  30,
		MinConfidence:   0.95,
	}
	auto, err := json.Marshal(map[string]any{"judge": settings})
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.engine.store.UpdateLocalConfig(func(m map[string]json.RawMessage) error {
		m["autoApprove"] = auto
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 20, 16, 41, 38, 0, time.UTC)
	var nowCalls int
	owner.engine.now = func() time.Time {
		nowCalls++
		if nowCalls%2 == 1 {
			return base
		}
		return base.Add(48 * time.Second)
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	turn := &acpTurn{
		host:        &acpHost{store: owner.engine.store, warn: func(error) {}},
		job:         &uiRun{started: owner.started, done: make(chan struct{})},
		acp:         &acpSession{process: &runner.ACPProcess{In: writer}},
		owner:       owner,
		buffer:      newEventBuffer(),
		loopGuard:   newCommandLoopGuard(0),
		ctx:         context.Background(),
		permissions: map[string]permissionRequest{},
	}
	defer turn.job.stopNotifications()

	m := acpMessage{
		ID: json.RawMessage(`21`),
		Params: map[string]any{
			"toolCall": map[string]any{
				"toolCallId": "rg-files-timeout",
				"kind":       "execute",
				"title":      "rg --files app/scripts app/docs app -d 2",
				"rawInput":   map[string]any{"CommandLine": "rg --files app/scripts app/docs app -d 2"},
			},
			"options": []any{
				map[string]any{"optionId": "allow", "kind": "allow_once", "name": "Allow"},
				map[string]any{"optionId": "deny", "kind": "reject_once", "name": "Deny"},
			},
		},
	}
	if err := turn.permission(m, true); err != nil {
		t.Fatal(err)
	}
	if len(turn.permissions) != 1 || len(turn.judging) != 0 {
		t.Fatalf("expected manual fallback without judging: permissions=%d judging=%d", len(turn.permissions), len(turn.judging))
	}
	for _, pending := range turn.permissions {
		if got := pending.event["approvalReason"]; got != prepareTimeoutReason {
			t.Fatalf("acp approvalReason = %q, want %q", got, prepareTimeoutReason)
		}
	}

	// Hook events run explainManual before owner.begin; prepare failure must still overwrite the generic fallback reason.
	hookEv := hookEvent(owner, hookInput{
		Event: "PermissionRequest",
		Name:  "Bash",
		Input: map[string]any{"command": "rg --files app/scripts app/docs app -d 2"},
		Cwd:   owner.started.Run.Cwd,
	})
	waiting, err := owner.begin(context.Background(), "22222222-2222-4222-8222-222222222222", "hook-timeout", hookEv, true)
	if err != nil || waiting {
		t.Fatalf("hook begin: waiting=%t err=%v", waiting, err)
	}
	if got := hookEv["approvalReason"]; got != prepareTimeoutReason {
		t.Fatalf("hook approvalReason = %q, want %q", got, prepareTimeoutReason)
	}
}
