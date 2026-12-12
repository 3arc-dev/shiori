package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func TestACPMaskedApprovalCannotBeAccepted(t *testing.T) {
	turn := &acpTurn{ctx: context.Background(), permissions: map[string]permissionRequest{"public-request": {masked: true, optionIDs: map[string]string{"public-allow": "private-allow"}, event: domain.Event{"options": []any{map[string]any{"optionId": "public-allow", "kind": "allow_once"}}}}}}
	if err := turn.answer(permissionAnswer{id: "public-request", option: "public-allow"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("masked approval accepted")
	}
	if err := turn.answer(permissionAnswer{id: "private-request", option: "private-allow"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("private IDs accepted")
	}
}

func TestACPMaskedRequestWithoutDenyCancels(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	turn := &acpTurn{acp: &acpSession{process: &runner.ACPProcess{In: w}}, permissions: map[string]permissionRequest{}}
	m := acpMessage{ID: json.RawMessage(`2`), Params: map[string]any{"toolCall": map[string]any{"kind": "execute", "rawInput": map[string]any{"command": "echo synthetic-secret"}}, "options": []any{map[string]any{"optionId": "private-id", "kind": "allow_once"}}}}
	if err := turn.permission(m, true); err != nil {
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
		t.Fatal("masked request without deny did not cancel")
	}
}

func TestACPToolSecretProjection(t *testing.T) {
	turn := &acpTurn{buffer: newEventBuffer(), loopGuard: newCommandLoopGuard(0)}
	secret := "synthetic-private-token"
	turn.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": secret, "title": secret, "status": secret, "rawInput": map[string]any{"command": secret}, "rawOutput": secret, "content": []any{map[string]any{"text": secret}}}, secret)
	turn.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": secret, "status": "completed", "rawOutput": secret}, secret)
	turn.update(map[string]any{"sessionUpdate": "unknown", "text": secret}, secret)
	if len(turn.buffer.pending) != 2 {
		t.Fatalf("tool correlation failed: %d", len(turn.buffer.pending))
	}
	raw, err := json.Marshal(turn.buffer.pending)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("synthetic secret appeared in public events")
	}
	if turn.buffer.pending[0].Value["status"] != "completed" {
		t.Fatal("tool update lost correlation")
	}
}

func TestACPProviderErrorDoesNotLeak(t *testing.T) {
	secret := "synthetic-private-error"
	turn := &acpTurn{job: &uiRun{}, buffer: newEventBuffer(), ctx: context.Background()}
	end, _ := acpFinish(turn, &acpError{Code: -1, Message: secret})
	raw, err := json.Marshal([]any{end, turn.buffer.pending})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("provider error leaked")
	}
}

func TestACPQuotaClassificationKeepsOnlyValidatedReset(t *testing.T) {
	turn := &acpTurn{job: &uiRun{}, buffer: newEventBuffer(), ctx: context.Background()}
	end, _ := acpFinish(turn, &acpError{Code: -32000, Message: "RESOURCE_EXHAUSTED: quota exceeded synthetic-secret; retry at 2026-11-29T05:00:00Z"})
	if end.ErrorKind != domain.ErrorKindUsageLimit || end.ResetAt != "2026-11-29T05:00:00Z" || end.Error == nil || *end.Error != "Provider error" {
		t.Fatalf("classification: %+v", end)
	}
	encoded, _ := json.Marshal([]any{end, turn.buffer.pending})
	if strings.Contains(string(encoded), "synthetic-secret") {
		t.Fatal("raw provider message exposed")
	}
	turn = &acpTurn{job: &uiRun{}, buffer: newEventBuffer(), ctx: context.Background()}
	end, _ = acpFinish(turn, &acpError{Code: -32000, Message: "quota exceeded; try again at synthetic-secret"})
	if end.ResetAt != "" {
		t.Fatalf("unvalidated reset: %q", end.ResetAt)
	}
}

func TestACPPermissionSecretIDsAndOptionsAreOwnerOnly(t *testing.T) {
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
	secret := "synthetic-provider-secret"
	m := acpMessage{ID: json.RawMessage(`"synthetic-provider-secret"`), Params: map[string]any{"requestId": secret, "title": secret, "toolCall": map[string]any{"toolCallId": secret, "kind": "execute", "title": secret, "rawInput": map[string]any{"command": "git push"}}, "options": []any{map[string]any{"optionId": secret, "name": secret, "kind": "allow_once"}, map[string]any{"optionId": "private-always", "kind": "allow_always"}, map[string]any{"optionId": "private-deny", "name": secret, "kind": "reject_once"}}}}
	if err := turn.permission(m, true); err != nil {
		t.Fatal(err)
	}
	var publicID, deny string
	for id, pending := range turn.permissions {
		publicID = id
		data, e := json.Marshal(pending.event)
		if e != nil {
			t.Fatal(e)
		}
		if strings.Contains(string(data), secret) || strings.Contains(string(data), "private-deny") {
			t.Fatal("private data exposed")
		}
		if pending.event["masked"] != true {
			t.Fatal("expected masked event")
		}
		for _, v := range pending.event["options"].([]any) {
			if object(v)["kind"] == "reject_once" {
				deny = str(object(v)["optionId"])
			} else {
				t.Fatal("masked request exposed a non-deny option")
			}
		}
	}
	if publicID == "" || deny == "" {
		t.Fatal("missing public identifiers")
	}
	if err := turn.answer(permissionAnswer{id: secret, option: secret}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("stale private identifiers accepted")
	}
	if err := turn.answer(permissionAnswer{id: publicID, option: "synthetic-forged-allow"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("masked public allow bypassed handler")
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

func TestACPMetadataAndToolCorrelationRemainPrivate(t *testing.T) {
	title := "Existing title"
	turn := &acpTurn{title: &title, buffer: newEventBuffer(), loopGuard: newCommandLoopGuard(0)}
	turn.update(map[string]any{"sessionUpdate": "session_info_update", "title": "synthetic-secret"}, "")
	turn.update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{map[string]any{"name": "plan", "description": "synthetic-secret"}, map[string]any{"name": "synthetic-secret", "description": "x"}, map[string]any{"name": "plan"}, map[string]any{"name": "compact"}}}, "")
	if turn.title == nil || *turn.title != "Existing title" {
		t.Fatal("existing title changed")
	}
	if turn.commands == nil || len(*turn.commands) != 2 || (*turn.commands)[0].Name != "plan" || (*turn.commands)[1].Name != "compact" || (*turn.commands)[0].Description != "" {
		t.Fatalf("unexpected command projection: %#v", turn.commands)
	}
	turn.update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{map[string]any{"name": "synthetic-secret"}}}, "")
	if turn.commands == nil || len(*turn.commands) != 2 {
		t.Fatal("unknown commands cleared known commands")
	}
	id := "synthetic-private-tool-id"
	turn.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id}, "")
	first := turn.toolCalls[id]
	if first == nil || first.toolCallID != id {
		t.Fatal("private correlation lost")
	}
	turn.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed"}, "")
	if first != turn.toolCalls[id] || first.toolCallID != id || first.status != "completed" {
		t.Fatal("completion correlation lost")
	}
	public, _ := json.Marshal(turn.buffer.pending)
	if strings.Contains(string(public), id) {
		t.Fatal("private tool ID leaked")
	}
}

func TestACPErrorRetainsPrivateSessionFallback(t *testing.T) {
	rpc := &acpError{Code: -32602, Message: "unknown session synthetic-secret"}
	if !missingSession.MatchString(rpc.Message) || strings.Contains(rpc.Error(), "synthetic-secret") {
		t.Fatal("private fallback classification lost or leaked")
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
	m := acpMessage{ID: json.RawMessage(`1`), Params: map[string]any{"toolCall": map[string]any{"toolCallId": "fixture-private-item", "kind": "execute", "rawInput": map[string]any{"command": "git status --short"}}, "options": []any{map[string]any{"optionId": "private-allow", "kind": "allow_once"}, map[string]any{"optionId": "private-always", "kind": "allow_always"}, map[string]any{"optionId": "private-deny", "kind": "reject_once"}}}}
	if err := turn.permission(m, true); err != nil {
		t.Fatal(err)
	}
	var id, allow string
	for k, p := range turn.permissions {
		id = k
		if len(p.optionIDs) != 2 {
			t.Fatal("unanswerable always option exposed")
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
			if p.event["masked"] != true || len(p.optionIDs) != 1 || owner.pending[pendingID] != nil {
				t.Fatal("mismatched cwd was routed or exposed")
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

func TestACPApprovalMaskedOwnerBypassRejected(t *testing.T) {
	owner := approvalOwnerFixture(t)
	if err := owner.answer(context.Background(), "unregistered-public-id", "private-item", func() error { t.Fatal("sent masked approval"); return nil }); err == nil {
		t.Fatal("owner allowed unregistered masked request")
	}
}

func TestACPApprovalLateAfterStopDoesNotPublish(t *testing.T) {
	turn := &acpTurn{ctx: context.Background(), stopped: true, judging: map[string]bool{"opaque": true}, permissions: map[string]permissionRequest{"opaque": {event: domain.Event{"options": []any{}}}}}
	if err := turn.finishApproval(approvalJudgeCompletion{RequestID: "opaque", Generation: 1}); err != nil {
		t.Fatal(err)
	}
}
