package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestCodexNewPermissionReplacesStaleRequestForSameApp(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-codex-perm-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var thread domain.Thread
	var generation uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, generation, err = tx.SaveDraft(state.DraftInput{Draft: domain.Draft{Provider: "codex", Prompt: "test"}, Cwd: root}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	started, err := StartCLI(store, thread.ID, generation)
	if err != nil {
		t.Fatal(err)
	}
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	turn := &codexTurn{ctx: context.Background(), store: store, started: started, process: &runner.CodexAppServer{In: write}, buffer: newEventBuffer(), pending: map[string]permissionRequest{}}
	request := func(id, server, app string) acpMessage {
		return acpMessage{ID: json.RawMessage(id), Params: map[string]any{"serverName": server, "_meta": map[string]any{"tool_params": map[string]any{"app": app}}}}
	}
	for _, msg := range []acpMessage{request("1", "cua_repl", "dev.example.one"), request("2", "cua_repl", "dev.example.two"), request("3", "cua_repl", "dev.example.one")} {
		if err := turn.permission(msg); err != nil {
			t.Fatal(err)
		}
	}
	var response struct {
		ID     int `json:"id"`
		Result struct {
			Action string `json:"action"`
		} `json:"result"`
	}
	if err := json.NewDecoder(read).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.ID != 1 || response.Result.Action != "cancel" {
		t.Fatalf("old response: %+v", response)
	}
	var saved domain.Thread
	if err := store.Read(func(tx *state.Tx) error { var err error; saved, err = tx.Get(thread.ID, nil); return err }); err != nil {
		t.Fatal(err)
	}
	events := saved.Turns[0].Events
	var old, current, other domain.Event
	for _, event := range events {
		if event["type"] != "permission" {
			continue
		}
		if event["decision"] == "cancelled" {
			old = event
		} else if event["decision"] == nil && current == nil {
			current = event
		} else if event["decision"] == nil {
			other = event
		}
	}
	if old == nil || current == nil || other == nil || len(turn.pending) != 2 {
		t.Fatalf("permissions = %#v, pending = %#v", events, turn.pending)
	}
	if err := turn.answer(permissionAnswer{id: old["requestId"].(string), option: "accept"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stale answer: %v", err)
	}
}

func TestCodexThreadParamsKeepSandboxAndEnableOnlyMCPElicitations(t *testing.T) {
	model := "model-test"
	command := runner.Command{Provider: "codex", Cwd: "/tmp/project", AdditionalDirs: []string{"/tmp/extra"}, Model: &model, Fast: true, PermissionMode: "sandbox_workspace_write"}
	params := codexThreadParams(command, false)
	if params["config"] != nil {
		t.Fatalf("Computer Use tool exposure enabled without opt-in: %#v", params)
	}
	command.Env = []string{"SHIORI_CODEX_COMPUTER_USE=1"}
	if object(codexThreadParams(command, false)["config"])["features.code_mode_only_strict_3p_tools"] != true {
		t.Fatal("Computer Use opt-in did not enable tool exposure")
	}
	if params["sandbox"] != "workspace-write" || params["model"] != model || params["serviceTier"] != "fast" {
		t.Fatalf("params: %#v", params)
	}
	turn := codexTurnParams(runner.Command{Cwd: "/tmp/project", AdditionalDirs: []string{"/tmp/extra"}}, "resumed-session", nil)
	if turn["threadId"] != "resumed-session" || !reflect.DeepEqual(turn["runtimeWorkspaceRoots"], []string{"/tmp/project", "/tmp/extra"}) {
		t.Fatalf("roots on resumed turn: %#v", turn)
	}
	granular := params["approvalPolicy"].(map[string]any)["granular"].(map[string]bool)
	if !granular["mcp_elicitations"] || granular["sandbox_approval"] || granular["rules"] || granular["request_permissions"] || granular["skill_approval"] {
		t.Fatalf("approval policy: %#v", granular)
	}
	withRules := codexThreadParams(command, true)
	if !withRules["approvalPolicy"].(map[string]any)["granular"].(map[string]bool)["sandbox_approval"] || withRules["sandbox"] != params["sandbox"] {
		t.Fatalf("shell approval did not preserve the sandbox: %#v", withRules)
	}
}

func TestCodexCanRetryHistoricalComputerUseTimeout(t *testing.T) {
	f := newCodexPermissionFixture(t)
	session := "codex-thread-1"
	f.turn.session = &session
	message := "Computer Use approval timed out"
	f.turn.add("", domain.Event{"type": "error", "subtype": domain.ComputerUseApprovalTimeout, "message": message})
	if err := f.turn.flush(&state.End{TurnID: f.turn.started.Run.TurnID, Status: "error", ExitCode: 1, Error: &message}); err != nil {
		t.Fatal(err)
	}
	saved := f.turn.final
	var retry state.Started
	if err := f.store.Update(func(tx *state.Tx) error {
		now := time.Now()
		if _, _, err := tx.SaveUIDraft(state.DraftInput{ID: f.thread, Draft: domain.Draft{Provider: "codex", Prompt: "unsent follow-up"}}, now); err != nil {
			return err
		}
		var err error
		retry, err = tx.RetryComputerUse(f.thread, saved.Turns[0].ID, f.turn.started.Run.Owner, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if retry.Thread.Status != "running" || len(retry.Thread.Turns) != 2 || retry.Thread.ProviderSessionID == nil || *retry.Thread.ProviderSessionID != session ||
		retry.Thread.Draft == nil || retry.Thread.Draft.Prompt != "unsent follow-up" ||
		retry.Prompt == "" || retry.Prompt == saved.Turns[0].Prompt || retry.Thread.Turns[0].Error != saved.Error {
		t.Fatalf("unexpected retry: %+v", retry.Thread)
	}
	if err := f.store.Update(func(tx *state.Tx) error {
		_, err := tx.RetryComputerUse(f.thread, saved.Turns[0].ID, f.turn.started.Run.Owner, time.Now())
		return err
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("retry from an outdated turn: %v", err)
	}
}

func TestCodexQuotaErrorPreservesValidatedReset(t *testing.T) {
	f := newCodexPermissionFixture(t)
	msgText := "usage limit reached; retry at 2026-11-29T03:00:00Z"
	msg := acpMessage{Method: "turn/completed", Params: map[string]any{"turn": map[string]any{"status": "failed", "error": map[string]any{"message": msgText, "codexErrorInfo": "usageLimitExceeded"}}}}
	if err := f.turn.handle(msg); err != nil {
		t.Fatal(err)
	}
	thread, err := f.turn.finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	if thread.ErrorKind != domain.ErrorKindUsageLimit || thread.ErrorResetAt != "2026-11-29T03:00:00Z" || thread.Error != msgText {
		t.Fatalf("classification: %+v", thread)
	}
}

func TestCodexComputerPermissionRequiresExactMetadataAndRejectsStaleAnswer(t *testing.T) {
	turn := &codexTurn{ctx: context.Background(), pending: map[string]permissionRequest{}}
	var params map[string]any
	if err := json.Unmarshal([]byte(`{"serverName":"node_repl","mode":"form","requestedSchema":{"type":"object","properties":{}},"_meta":{"codex_approval_kind":"mcp_tool_call","connector_id":"computer-use","tool_params":{"app":"dev.example.test"}}}`), &params); err != nil {
		t.Fatal(err)
	}
	if !turn.isComputerPermission(params) {
		t.Fatal("valid request was rejected")
	}
	object(object(params["_meta"])["tool_params"])["element_index"] = 1
	if !turn.isComputerPermission(params) {
		t.Fatal("computer action with element index was rejected")
	}
	object(object(params["_meta"])["tool_params"])["app"] = "App Name"
	if turn.isComputerPermission(params) {
		t.Fatal("display name was accepted as a bundle ID")
	}
	object(object(params["_meta"])["tool_params"])["app"] = "dev.example.test"
	params["serverName"] = "unrelated"
	if turn.isComputerPermission(params) {
		t.Fatal("unrelated MCP server was accepted")
	}
	params["serverName"] = "node_repl"
	object(params["_meta"])["connector_id"] = "other"
	if turn.isComputerPermission(params) {
		t.Fatal("unrelated request was accepted")
	}
	if err := turn.answer(permissionAnswer{id: "not-pending", option: "accept"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stale answer: %v", err)
	}
}

func TestCodexSubagentMCPRequiresApprovalForEachToolCall(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.turn.threadID = "session"
	f.turn.activeTurnID = "current-turn"
	var request acpMessage
	if err := json.Unmarshal([]byte(`{"method":"mcpServer/elicitation/request","id":0,"params":{"threadId":"session","turnId":"current-turn","serverName":"shiori","mode":"form","requestedSchema":{"type":"object","properties":{}},"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"spawn_subsession","tool_params":{"prompt":"Run the test","request_id":"delegate-1"}}}}`), &request); err != nil {
		t.Fatal(err)
	}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	var saved domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error { var err error; saved, err = tx.Get(f.thread, nil); return err }); err != nil {
		t.Fatal(err)
	}
	events := saved.Turns[0].Events
	if saved.Status != "waiting_permission" || !slices.ContainsFunc(events, func(event domain.Event) bool {
		return event["type"] == "permission" && event["title"] == "shiori: spawn_subsession — Run the test" && event["decision"] == nil
	}) {
		t.Fatalf("approval was not persisted: %+v", saved)
	}
	f.answer(t, "accept")
	f.response(t, 0, "accept")

	request.ID = json.RawMessage("1")
	meta := object(request.Params["_meta"])
	meta["tool_name"] = "wait_subsessions"
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	f.answer(t, "decline")
	f.response(t, 1, "decline")
	if !f.turn.needsPermission {
		t.Fatal("decline was not recorded")
	}

	request.ID = json.RawMessage("2")
	request.Params["turnId"] = "old-turn"
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	var rejected map[string]any
	if err := f.decoder.Decode(&rejected); err != nil {
		t.Fatal(err)
	}
	if rejected["id"] != float64(2) || object(rejected["error"])["code"] != float64(-32601) || len(f.turn.pending) != 0 {
		t.Fatalf("stale elicitation was accepted: %#v", rejected)
	}
}

func TestCodexStopClearsPendingSubagentPermission(t *testing.T) {
	f := newCodexPermissionFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.turn.ctx = ctx
	defer cancel()
	if err := f.turn.shioriPermission(acpMessage{ID: json.RawMessage("1")}, "spawn_subsession"); err != nil {
		t.Fatal(err)
	}
	cancel()
	saved, err := f.turn.finish(ctx.Err())
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != "stopped" || !slices.ContainsFunc(saved.Turns[0].Events, func(event domain.Event) bool {
		return event["type"] == "permission" && event["decision"] == "cancelled"
	}) {
		t.Fatalf("expected a stopped thread and cancelled permission: %+v", saved)
	}
}

func TestCodexCleanupFailureSavesAnswerAndBlocksAnotherRun(t *testing.T) {
	f := newCodexPermissionFixture(t)
	run := f.turn.started.Run
	child := run.Owner
	child.PID, child.PGID = 900001, 900001 // An identity for the fixture, never signaled.
	now := time.Now()
	if err := f.store.Update(func(tx *state.Tx) error {
		return tx.Attach(f.thread, run.ID, child)
	}); err != nil {
		t.Fatal(err)
	}
	f.turn.turnStatus = "completed"
	f.turn.add("answer", domain.Event{"type": "text", "text": "Final answer"})
	saved, err := f.turn.finish(runner.ErrReapUnconfirmed)
	if err != nil {
		t.Fatal(err)
	}
	turn := saved.Turns[0]
	if saved.Status != "error" || turn.ErrorKind != domain.ErrorKindInternal ||
		!strings.Contains(turn.Error, "Codex completed the turn") || !slices.ContainsFunc(turn.Events, func(event domain.Event) bool {
		return event["type"] == "text" && event["text"] == "Final answer"
	}) {
		t.Fatalf("expected a cleanup error and the answer, got %+v", turn)
	}
	childPath := filepath.Join(f.store.Root(), "local", "children", run.ID+".json")
	reopened, err := state.Open(f.store.Root())
	if err != nil {
		t.Fatal(err)
	}
	var generation uint64
	if err := reopened.Update(func(tx *state.Tx) error {
		if err := tx.Recover(now); err != nil {
			return err
		}
		if err := tx.Delete(f.thread, now); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("delete before cleanup: %v", err)
		}
		_, gen, err := tx.SaveDraft(state.DraftInput{ID: f.thread, Cwd: f.store.Root(), Draft: domain.Draft{Provider: "codex", Prompt: "Next"}}, now)
		generation = gen
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := StartCLI(reopened, f.thread, generation); err == nil {
		t.Fatal("a new run started before cleanup was confirmed")
	}
	if err := os.Remove(childPath); err != nil {
		t.Fatalf("the child record must survive until orphan recovery removes it: %v", err)
	}
	if err := reopened.Update(func(tx *state.Tx) error { return tx.Recover(now) }); err != nil {
		t.Fatal(err)
	}
	if _, err := StartCLI(reopened, f.thread, generation); err != nil {
		t.Fatalf("could not start after cleanup was confirmed: %v", err)
	}
}

type codexPermissionFixture struct {
	turn    *codexTurn
	store   *state.Store
	thread  string
	decoder *json.Decoder
}

func newCodexPermissionFixture(t *testing.T) *codexPermissionFixture {
	t.Helper()
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var thread domain.Thread
	var generation uint64
	if err := store.Update(func(tx *state.Tx) error {
		var e error
		thread, generation, e = tx.SaveDraft(state.DraftInput{Draft: domain.Draft{Provider: "codex", Prompt: "test"}, Cwd: root}, time.Now())
		return e
	}); err != nil {
		t.Fatal(err)
	}
	started, err := StartCLI(store, thread.ID, generation)
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// Keep asynchronous webhook writes out of the temporary permission store.
	turn := &codexTurn{notificationJob: &uiRun{notificationStopped: true}, ctx: context.Background(), store: store, started: started, process: &runner.CodexAppServer{In: w}, parser: provider.NewCodexAppServerParser(), buffer: newEventBuffer(), pending: map[string]permissionRequest{}, shellApprovals: true}
	t.Cleanup(func() {
		r.Close()
		w.Close()
	})
	return &codexPermissionFixture{turn: turn, store: store, thread: thread.ID, decoder: json.NewDecoder(r)}
}

func (f *codexPermissionFixture) request(t *testing.T, id, server, bundle string, sensitive bool) {
	t.Helper()
	meta := map[string]any{"tool_params": map[string]any{"app": bundle}}
	if sensitive {
		meta["codex_sensitive_action"] = true
	}
	if err := f.turn.permission(acpMessage{ID: json.RawMessage(id), Params: map[string]any{"serverName": server, "_meta": meta}}); err != nil {
		t.Fatal(err)
	}
}

func (f *codexPermissionFixture) answer(t *testing.T, decision string) {
	t.Helper()
	if len(f.turn.pending) != 1 {
		t.Fatalf("expected one pending request, got %d", len(f.turn.pending))
	}
	for id, pending := range f.turn.pending {
		for public, private := range pending.optionIDs {
			if private == decision {
				if err := f.turn.answer(permissionAnswer{id: id, option: public}); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("decision %s unavailable", decision)
	}
}

func (f *codexPermissionFixture) response(t *testing.T, wantID float64, wantAction string) {
	t.Helper()
	var response map[string]any
	if err := f.decoder.Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response["id"] != wantID || object(response["result"])["action"] != wantAction {
		t.Fatalf("unexpected response: %#v", response)
	}
}

func TestCodexReadSessionApproval(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.turn.threadID = "codex-session"
	f.turn.activeTurnID = "current-turn"
	var target domain.Thread
	var generation uint64
	if err := f.store.Update(func(tx *state.Tx) error {
		var err error
		target, generation, err = tx.SaveDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "codex", Prompt: "Review the design"}, Cwd: f.store.Root(),
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	started, err := StartCLI(f.store, target.ID, generation)
	if err != nil {
		t.Fatal(err)
	}
	const answer = "Review complete"
	if err := f.store.Update(func(tx *state.Tx) error {
		events := []state.Event{{ID: "answer", Value: domain.Event{"type": "text", "text": answer}}}
		return tx.SaveOutput(target.ID, started.Run.ID, events, nil, &state.End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	ref := "#" + domain.ShortIDs([]string{f.thread, target.ID})[target.ID]
	var request acpMessage
	if err := json.Unmarshal([]byte(`{"method":"mcpServer/elicitation/request","id":1,"params":{"threadId":"codex-session","turnId":"current-turn","serverName":"shiori","mode":"form","requestedSchema":{"type":"object","properties":{}},"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"read_session"}}}`), &request); err != nil {
		t.Fatal(err)
	}
	object(request.Params["_meta"])["tool_params"] = map[string]any{"session": ref}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	for _, pending := range f.turn.pending {
		if pending.event["title"] != "shiori: read_session — "+ref {
			t.Fatalf("unexpected approval title: %v", pending.event["title"])
		}
	}
	f.answer(t, "accept")
	f.response(t, 1, "accept")
	refJSON, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	result, rpcErr := handleReadSessionMCP(map[string]json.RawMessage{"session": refJSON}, f.store, f.thread, f.turn.started.Run.ID)
	if rpcErr != nil || object(result)["isError"] != false {
		t.Fatalf("read_session returned %v, %v", result, rpcErr)
	}
	content := object(result)["content"].([]map[string]string)
	if len(content) != 1 || !strings.Contains(content[0]["text"], answer) {
		t.Fatalf("read_session did not return the answer: %v", content)
	}
}

func TestCodexApprovalIsScopedToTurnServerAndBundle(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.request(t, "1", "cua_repl", "dev.example.app", false)
	for requestID, p := range f.turn.pending {
		if len(p.optionIDs) != 2 {
			t.Fatalf("expected allow and deny options: %+v", p.event)
		}
		if err := f.turn.answer(permissionAnswer{id: requestID, option: "accept"}); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("private option ID accepted: %v", err)
		}
	}
	f.answer(t, "accept")
	f.response(t, 1, "accept")

	// Second non-sensitive request for same server + bundle is auto-approved for this turn.
	f.request(t, "2", "cua_repl", "dev.example.app", false)
	if len(f.turn.pending) != 0 {
		t.Fatalf("same bundle in same turn should auto-approve: %+v", f.turn.pending)
	}
	f.response(t, 2, "accept")

	// Sensitive request requires explicit approval even after bundle was approved.
	f.request(t, "3", "cua_repl", "dev.example.app", true)
	if len(f.turn.pending) != 1 {
		t.Fatalf("sensitive request must require approval")
	}
	f.answer(t, "decline")
	f.response(t, 3, "decline")
}

func TestCodexRejectsRevokedAnswerWithoutConsumingPermission(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.request(t, "1", "cua_repl", "dev.example.app", false)
	var a permissionAnswer
	for id, p := range f.turn.pending {
		for option, decision := range p.optionIDs {
			if decision == "accept" {
				a = permissionAnswer{id: id, option: option, deviceID: "revoked", ctx: t.Context()}
			}
		}
	}
	if err := f.turn.answer(a); !errors.Is(err, state.ErrRemoteForbidden) {
		t.Fatalf("revoked decision: %v", err)
	}
	f.answer(t, "decline")
	f.response(t, 1, "decline")
}

func TestCodexRejectsCancelledAnswerOrRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	turn := &codexTurn{ctx: context.Background(), pending: map[string]permissionRequest{"p": {}}}
	if err := turn.answer(permissionAnswer{id: "p", option: "accept", ctx: ctx}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("cancelled answer: %v", err)
	}
	turn.ctx = ctx
	if err := turn.answer(permissionAnswer{id: "p", option: "accept"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("cancelled run: %v", err)
	}
	if len(turn.pending) != 1 {
		t.Fatal("invalid answer changed the pending request")
	}
}

func TestCodexComputerPermissionAcceptsUnderscoreInBundleID(t *testing.T) {
	turn := &codexTurn{}
	params := map[string]any{"serverName": "cua_repl", "mode": "form", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}}, "_meta": map[string]any{"connector_id": "computer-use", "codex_approval_kind": "mcp_tool_call", "tool_params": map[string]any{"app": "dev.example.test_app"}}}
	if !turn.isComputerPermission(params) {
		t.Fatal("valid bundle ID containing underscore was rejected")
	}
}

func TestCodexServerRequestResolvedKeepsOtherApprovalPending(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.request(t, "1", "cua_repl", "dev.example.first", false)
	f.request(t, "2", "cua_repl", "dev.example.second", false)
	var first string
	for id, pending := range f.turn.pending {
		if string(pending.id) == "1" {
			first = id
		}
	}
	msg := acpMessage{Method: "serverRequest/resolved", Params: map[string]any{"requestId": float64(1)}}
	if err := f.turn.handle(msg); err != nil {
		t.Fatal(err)
	}
	if err := f.turn.answer(permissionAnswer{id: first, option: "accept"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("answered a resolved request: %v", err)
	}
	var saved domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error { var err error; saved, err = tx.Get(f.thread, nil); return err }); err != nil {
		t.Fatal(err)
	}
	if saved.Status != "waiting_permission" || !slices.ContainsFunc(saved.Turns[0].Events, func(event domain.Event) bool {
		return event["requestId"] == first && event["decision"] == "cancelled"
	}) {
		t.Fatalf("expected first approval cancelled while still waiting: %+v", saved)
	}
	f.answer(t, "decline")
	f.response(t, 2, "decline")
}

func TestCodexCompletedToolCancelsOnlyMatchingPermission(t *testing.T) {
	f := newCodexPermissionFixture(t)
	for _, tc := range []struct{ id, callID, bundle string }{{"1", "call-one", "dev.example.first"}, {"2", "call-two", "dev.example.second"}} {
		if err := f.turn.permission(acpMessage{ID: json.RawMessage(tc.id), Params: map[string]any{"serverName": "cua_repl", "_meta": map[string]any{"callId": tc.callID, "tool_params": map[string]any{"app": tc.bundle}}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.turn.handle(acpMessage{Method: "item/completed", Params: map[string]any{"item": map[string]any{"type": "mcpToolCall", "id": "call-one"}}}); err != nil {
		t.Fatal(err)
	}
	f.response(t, 1, "cancel")
	if !f.turn.needsPermission || len(f.turn.pending) != 1 {
		t.Fatalf("needsPermission=%v pending=%d", f.turn.needsPermission, len(f.turn.pending))
	}
	for _, p := range f.turn.pending {
		if string(p.id) != "2" {
			t.Fatalf("wrong pending request: %s", p.id)
		}
	}
}

func TestCodexPrivateIDsAndReusedProviderRequest(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.turn.activeTurnID = "turn-1"
	request := acpMessage{ID: json.RawMessage(`7`), Method: "mcpServer/elicitation/request", Params: map[string]any{
		"serverName": "cua_repl", "_meta": map[string]any{"callId": "secret-call-id", "tool_params": map[string]any{"app": "dev.example.secret"}},
	}}
	if err := f.turn.permission(request); err != nil {
		t.Fatal(err)
	}
	var firstID, firstOption string
	for id, p := range f.turn.pending {
		firstID = id
		for option := range p.optionIDs {
			firstOption = option
		}
	}
	if err := f.turn.handle(acpMessage{Method: "item/completed", Params: map[string]any{"item": map[string]any{"type": "mcpToolCall", "id": "secret-call-id"}}}); err != nil {
		t.Fatal(err)
	}
	f.response(t, 7, "cancel")
	f.turn.activeTurnID = "turn-2"
	if err := f.turn.permission(request); err != nil {
		t.Fatal(err)
	}
	for id, p := range f.turn.pending {
		if id == firstID {
			t.Fatal("provider request ID was reused publicly")
		}
		if _, exists := p.optionIDs[firstOption]; exists {
			t.Fatal("option ID was reused")
		}
		if err := f.turn.answer(permissionAnswer{id: firstID, option: firstOption}); !errors.Is(err, domain.ErrConflict) {
			t.Fatal("stale answer accepted")
		}
	}
	var thread domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error { var err error; thread, err = tx.Get(f.thread, nil); return err }); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(thread.Turns[0].Events)
	if strings.Contains(string(data), "secret-call-id") {
		t.Fatalf("private callId exposed: %s", data)
	}
}

func TestCodexRecognizedCommandUsesOpaqueManualOption(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.turn.threadID, f.turn.activeTurnID = "session", "turn"
	request := acpMessage{ID: json.RawMessage(`9`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "private-item", "command": "pwd"}}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	for _, p := range f.turn.pending {
		if p.event["command"] != "pwd" {
			t.Fatalf("command hidden: %+v", p.event)
		}
	}
	f.answer(t, "accept")
	assertCommandDecision(t, f, 9, "accept")
}

func TestCodexCompletedCommandCancelsPrivateItem(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.turn.threadID, f.turn.activeTurnID = "session", "turn"
	request := acpMessage{ID: json.RawMessage(`9`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "secret-item-id", "command": "pwd"}}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	if err := f.turn.handle(acpMessage{Method: "item/completed", Params: map[string]any{"item": map[string]any{"type": "commandExecution", "id": "secret-item-id"}}}); err != nil {
		t.Fatal(err)
	}
	assertCommandDecision(t, f, 9, "decline")
	if len(f.turn.pending) != 0 {
		t.Fatal("completed command remained pending")
	}
}

func codexOwnerFixture(t *testing.T) (*codexPermissionFixture, *approvalOwner) {
	t.Helper()
	owner := approvalOwnerFixture(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	turn := &codexTurn{ctx: context.Background(), store: owner.engine.store, started: owner.started, process: &runner.CodexAppServer{In: w}, parser: provider.NewCodexAppServerParser(), buffer: newEventBuffer(), pending: map[string]permissionRequest{}, owner: owner, shellApprovals: true, threadID: "session", activeTurnID: "turn"}
	return &codexPermissionFixture{turn: turn, store: owner.engine.store, thread: owner.started.Thread.ID, decoder: json.NewDecoder(r)}, owner
}

func TestCodexJudgeCancellationRejectsUnpublishedAndLateAnswers(t *testing.T) {
	f, owner := codexOwnerFixture(t)
	owner.engine.credentials.managed = func(ctx context.Context, _, _ string) (string, error) { <-ctx.Done(); return "", ctx.Err() }
	request := acpMessage{ID: json.RawMessage(`9`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "item-a", "command": "pwd"}}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.judging) != 1 {
		t.Fatal("judge did not start")
	}
	var id, option string
	var generation uint64
	for id = range f.turn.judging {
		generation = f.turn.judging[id]
		for public, private := range f.turn.pending[id].optionIDs {
			if private == "accept" {
				option = public
			}
		}
	}
	if err := f.turn.answer(permissionAnswer{id: id, option: option}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("unpublished answer accepted: %v", err)
	}
	if err := f.turn.handle(acpMessage{Method: "serverRequest/resolved", Params: map[string]any{"requestId": float64(9)}}); err != nil {
		t.Fatal(err)
	}
	if err := f.turn.finishJudging(approvalJudgeCompletion{RequestID: id, Generation: generation}); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.pending) != 0 || len(f.turn.judging) != 0 {
		t.Fatal("cancelled request revived")
	}
	var saved domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error { var err error; saved, err = tx.Get(f.thread, nil); return err }); err != nil {
		t.Fatal(err)
	}
	for _, event := range saved.Turns[0].Events {
		if event["requestId"] == id {
			t.Fatal("unpublished request became visible")
		}
	}
}

func TestCodexJudgeFallbackPublishesOnlyOnce(t *testing.T) {
	f, owner := codexOwnerFixture(t)
	owner.engine.credentials.managed = func(ctx context.Context, _, _ string) (string, error) { <-ctx.Done(); return "", ctx.Err() }
	request := acpMessage{ID: json.RawMessage(`9`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "item-a", "command": "pwd"}}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	var result approvalJudgeCompletion
	for id, gen := range f.turn.judging {
		result = approvalJudgeCompletion{RequestID: id, Generation: gen}
	}
	if result.RequestID == "" {
		t.Fatal("judge did not start")
	}
	if err := f.turn.finishJudging(result); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.judging) != 0 || len(f.turn.pending) != 1 {
		t.Fatal("manual fallback missing")
	}
	if err := f.turn.finishJudging(result); err != nil {
		t.Fatal(err)
	}
	var saved domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error { var err error; saved, err = tx.Get(f.thread, nil); return err }); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range saved.Turns[0].Events {
		if event["requestId"] == result.RequestID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("manual request published %d times", count)
	}
	f.answer(t, "decline")
	assertCommandDecision(t, f, 9, "decline")
}

func TestCodexFinishCancelsJudgingBeforeFinalSave(t *testing.T) {
	f, owner := codexOwnerFixture(t)
	owner.engine.credentials.managed = func(ctx context.Context, _, _ string) (string, error) { <-ctx.Done(); return "", ctx.Err() }
	request := acpMessage{ID: json.RawMessage(`9`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "item-a", "command": "pwd"}}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	var stale approvalJudgeCompletion
	for id, gen := range f.turn.judging {
		stale = approvalJudgeCompletion{RequestID: id, Generation: gen}
	}
	if stale.RequestID == "" {
		t.Fatal("judge did not start")
	}
	if _, err := f.turn.finish(nil); err != nil {
		t.Fatal(err)
	}
	if !owner.stopped || len(f.turn.pending) != 0 {
		t.Fatal("judge was not stopped")
	}
	if err := f.turn.finishJudging(stale); err != nil {
		t.Fatal(err)
	}
}

func TestCodexJudgeResultHandledByOwnerLoop(t *testing.T) {
	f, owner := codexOwnerFixture(t)
	owner.engine.credentials.managed = func(ctx context.Context, _, _ string) (string, error) { <-ctx.Done(); return "", ctx.Err() }
	request := acpMessage{ID: json.RawMessage(`9`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "item-a", "command": "pwd"}}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	for id, gen := range f.turn.judging {
		owner.results <- approvalJudgeCompletion{RequestID: id, Generation: gen}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	f.turn.ctx = ctx
	if _, err := f.turn.nextWithSteer(nil, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("loop: %v", err)
	}
	if len(f.turn.judging) != 0 || len(f.turn.pending) != 1 {
		t.Fatal("loop did not publish fallback")
	}
}

func TestCodexJudgeSupersessionDiscardsLateResult(t *testing.T) {
	f, owner := codexOwnerFixture(t)
	owner.engine.credentials.managed = func(ctx context.Context, _, _ string) (string, error) { <-ctx.Done(); return "", ctx.Err() }
	request := acpMessage{ID: json.RawMessage(`1`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "item-a", "command": "pwd"}}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	var stale approvalJudgeCompletion
	for id, gen := range f.turn.judging {
		stale = approvalJudgeCompletion{RequestID: id, Generation: gen}
	}
	request.ID = json.RawMessage(`2`)
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	assertCommandDecision(t, f, 1, "decline")
	if err := f.turn.finishJudging(stale); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.judging) != 0 || len(f.turn.pending) != 1 {
		t.Fatal("replacement not published for manual review")
	}
	f.answer(t, "accept")
	assertCommandDecision(t, f, 2, "accept")
}

func TestCodexAvailableDecisionsAndOpaqueDecision(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.turn.threadID, f.turn.activeTurnID = "session", "turn"
	request := acpMessage{ID: json.RawMessage(`1`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "item-a", "command": "pwd", "availableDecisions": []any{"accept", "acceptWithExecpolicyAmendment", "cancel"}}}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	var public string
	for id, p := range f.turn.pending {
		for option, private := range p.optionIDs {
			if private == "cancel" {
				public = option
				if err := f.turn.answer(permissionAnswer{id: id, option: option}); err != nil {
					t.Fatal(err)
				}
				break
			}
		}
	}
	assertCommandDecision(t, f, 1, "cancel")
	var thread domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error { var err error; thread, err = tx.Get(f.thread, nil); return err }); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range thread.Turns[0].Events {
		if event["type"] == "permission" && event["decision"] == public {
			found = true
		}
	}
	if public == "" || public == "cancel" || !found {
		t.Fatalf("decision not opaque: %s", public)
	}
	request.ID = json.RawMessage(`2`)
	request.Params["itemId"] = "item-b"
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	f.answer(t, "accept")
	assertCommandDecision(t, f, 2, "accept")
}

func TestCodexCwdAndUnsupportedMetadataHandling(t *testing.T) {
	for _, tc := range []struct {
		name     string
		params   map[string]any
		tracked  bool
		rejected bool
	}{
		{"matching cwd", map[string]any{"cwd": "matching"}, true, false},
		{"different cwd", map[string]any{"cwd": t.TempDir()}, false, false},
		{"non-string cwd", map[string]any{"cwd": map[string]any{}}, false, false},
		{"unsupported additionalPermissions", map[string]any{"additionalPermissions": map[string]any{"network": true}}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, owner := codexOwnerFixture(t)
			owner.engine.observe = func(GuardRequest) GuardObservation { return GuardObservation{} }
			params := map[string]any{"threadId": "session", "turnId": "turn", "itemId": "item-a", "command": "pwd", "availableDecisions": []any{"accept", "cancel"}}
			for key, value := range tc.params {
				if text, ok := value.(string); ok && text == "matching" {
					value = f.turn.started.Run.Cwd
				}
				params[key] = value
			}
			if err := f.turn.handle(acpMessage{ID: json.RawMessage(`1`), Method: codexCommandApprovalMethod, Params: params}); err != nil {
				t.Fatal(err)
			}
			if tc.rejected {
				if len(f.turn.pending) != 0 {
					t.Fatalf("unsupported request queued: %+v", f.turn.pending)
				}
				assertCommandDecision(t, f, 1, "cancel")
				return
			}
			if len(f.turn.pending) != 1 {
				t.Fatalf("expected 1 pending request, got %d", len(f.turn.pending))
			}
			for _, p := range f.turn.pending {
				if p.tracked != tc.tracked {
					t.Fatalf("tracked=%v want %v", p.tracked, tc.tracked)
				}
				if len(p.optionIDs) != 2 {
					t.Fatalf("expected allow and cancel options, got %v", p.optionIDs)
				}
			}
			f.answer(t, "cancel")
			assertCommandDecision(t, f, 1, "cancel")
		})
	}
}

func TestCodexManualAllowTracksOnlyMatchingCompletion(t *testing.T) {
	f, owner := codexOwnerFixture(t)
	owner.engine.observe = func(GuardRequest) GuardObservation { return GuardObservation{} }
	for _, tc := range []struct{ id, item string }{{"1", "item-a"}, {"2", "item-b"}} {
		request := acpMessage{ID: json.RawMessage(tc.id), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": tc.item, "command": "pwd"}}
		if err := f.turn.handle(request); err != nil {
			t.Fatal(err)
		}
	}
	var first string
	for id, pending := range f.turn.pending {
		if pending.itemID == "item-a" {
			first = id
			for public, private := range pending.optionIDs {
				if private == "accept" {
					if err := f.turn.answer(permissionAnswer{id: id, option: public}); err != nil {
						t.Fatal(err)
					}
					break
				}
			}
		}
	}
	assertCommandDecision(t, f, 1, "accept")
	if first == "" || owner.pending[first] == nil {
		t.Fatal("allow did not await outcome")
	}
	if err := f.turn.handle(acpMessage{Method: "item/completed", Params: map[string]any{"item": map[string]any{"type": "commandExecution", "id": "other", "status": "completed"}}}); err != nil {
		t.Fatal(err)
	}
	if owner.pending[first] == nil {
		t.Fatal("unrelated completion settled approval")
	}
	if err := f.turn.handle(acpMessage{Method: "item/completed", Params: map[string]any{"item": map[string]any{"type": "commandExecution", "id": "item-a", "status": "completed"}}}); err != nil {
		t.Fatal(err)
	}
	if owner.pending[first] != nil || len(f.turn.pending) != 1 {
		t.Fatal("matching completion failed or changed other request")
	}
}

func TestCodexEmptyMCPFormIsManual(t *testing.T) {
	for _, tc := range []struct{ server, tool string }{
		{"github", "create_issue"},
		{"shiori", "create_draft"},
		{"shiori", "another_tool"},
	} {
		t.Run(tc.server+"/"+tc.tool, func(t *testing.T) {
			checkManualMCPForm(t, tc.server, tc.tool)
		})
	}
}

func checkManualMCPForm(t *testing.T, server, tool string) {
	t.Helper()
	f := newCodexPermissionFixture(t)
	f.turn.threadID, f.turn.activeTurnID = "session", "turn"
	request := acpMessage{ID: json.RawMessage(`3`), Method: "mcpServer/elicitation/request", Params: map[string]any{"threadId": "session", "turnId": "turn", "serverName": server, "mode": "form", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}}, "_meta": map[string]any{"codex_approval_kind": "mcp_tool_call", "tool_name": tool, "callId": "secret-call"}}}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.pending) != 1 {
		t.Fatalf("%s: %s: expected 1 pending request, got %d", server, tool, len(f.turn.pending))
	}
	for _, pending := range f.turn.pending {
		if pending.event["title"] != server+": "+tool || len(pending.optionIDs) != 2 {
			t.Fatalf("unexpected manual MCP event: %+v", pending.event)
		}
	}
	f.answer(t, "accept")
	f.response(t, 3, "accept")
	request.ID = json.RawMessage(`4`)
	request.Params["requestedSchema"] = map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "string"}}}
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err := f.decoder.Decode(&response); err != nil || object(response["error"])["code"] != float64(-32601) {
		t.Fatalf("unsupported form: %v %v", response, err)
	}
}

func TestCodexSteerSendsRPCAppendsEventAndDequeues(t *testing.T) {
	f := newCodexPermissionFixture(t)
	lines := make(chan string, 4)
	f.turn.lines = lines
	f.turn.threadID = "codex-thread-1"
	f.turn.activeTurnID = "codex-turn-1"

	var queued domain.QueuedMessage
	if err := f.store.Update(func(tx *state.Tx) error {
		var err error
		queued, err = tx.Enqueue(f.thread, "Add tests as well", nil, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	reqDone := make(chan map[string]any, 1)
	go func() {
		var req map[string]any
		if err := f.decoder.Decode(&req); err == nil {
			reqDone <- req
			idBytes, _ := json.Marshal(req["id"])
			lines <- `{"id":` + string(idBytes) + `,"result":{"turnId":"codex-turn-1"}}`
		}
	}()

	err, fatal := f.turn.steer(steerRequest{
		messageID: queued.ID,
		prompt:    queued.Prompt,
	})
	if err != nil || fatal {
		t.Fatalf("steer failed: err=%v fatal=%v", err, fatal)
	}

	req := <-reqDone
	if req["method"] != "turn/steer" {
		t.Fatalf("unexpected method: %#v", req)
	}
	params := object(req["params"])
	if params["threadId"] != "codex-thread-1" || params["expectedTurnId"] != "codex-turn-1" {
		t.Fatalf("unexpected steer params: %#v", params)
	}
	inputs, _ := params["input"].([]any)
	if len(inputs) != 1 || object(inputs[0])["type"] != "text" || object(inputs[0])["text"] != "Add tests as well" {
		t.Fatalf("unexpected steer input: %#v", inputs)
	}

	var saved domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error {
		var err error
		saved, err = tx.Get(f.thread, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(saved.QueuedMessages) != 0 {
		t.Fatalf("expected queued message dequeued, got %+v", saved.QueuedMessages)
	}
	foundSteer := false
	for _, ev := range saved.Turns[0].Events {
		if ev["type"] == "raw" && ev["subtype"] == "steer" && ev["prompt"] == "Add tests as well" {
			foundSteer = true
		}
	}
	if !foundSteer {
		t.Fatalf("expected steer event in turn events, got %#v", saved.Turns[0].Events)
	}
}

func TestCodexSteerRejectsRevokedRemoteQueue(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.turn.threadID = "codex-thread-1"
	f.turn.activeTurnID = "codex-turn-1"
	var queued domain.QueuedMessage
	if err := f.store.Update(func(tx *state.Tx) error {
		var err error
		queued, err = tx.EnqueueRemote(f.thread, "next", "gone", time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err, fatal := f.turn.steer(steerRequest{messageID: queued.ID, prompt: queued.Prompt})
	if !errors.Is(err, state.ErrRemoteForbidden) || fatal {
		t.Fatalf("steer: %v fatal=%v", err, fatal)
	}
	if err := f.store.Read(func(tx *state.Tx) error { _, err := tx.QueuedMessage(f.thread, queued.ID); return err }); err != nil {
		t.Fatal(err)
	}
}

func TestCodexSteerRPCErrorKeepsTurnAliveAndQueueIntact(t *testing.T) {
	f := newCodexPermissionFixture(t)
	lines := make(chan string, 4)
	f.turn.lines = lines
	f.turn.threadID = "codex-thread-1"
	f.turn.activeTurnID = "codex-turn-1"

	var queued domain.QueuedMessage
	if err := f.store.Update(func(tx *state.Tx) error {
		var err error
		queued, err = tx.Enqueue(f.thread, "Follow-up the server will reject", nil, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	go func() {
		var req map[string]any
		if err := f.decoder.Decode(&req); err == nil {
			idBytes, _ := json.Marshal(req["id"])
			lines <- `{"id":` + string(idBytes) + `,"error":{"code":-32600,"message":"activeTurnNotSteerable"}}`
		}
	}()

	err, fatal := f.turn.steer(steerRequest{
		messageID: queued.ID,
		prompt:    queued.Prompt,
	})
	if err == nil || fatal {
		t.Fatalf("expected non-fatal RPC error, got err=%v fatal=%v", err, fatal)
	}

	var saved domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error {
		var err error
		saved, err = tx.Get(f.thread, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(saved.QueuedMessages) != 1 || saved.QueuedMessages[0].ID != queued.ID {
		t.Fatalf("expected queued message preserved on RPC error, got %+v", saved.QueuedMessages)
	}
}

func TestCodexAutoSteerSurvivesCorruptQueueAndBacksOffOnRPCRejection(t *testing.T) {
	f := newCodexPermissionFixture(t)
	lines := make(chan string, 4)
	f.turn.lines = lines
	f.turn.threadID = "codex-thread-1"
	f.turn.activeTurnID = "codex-turn-1"

	queueDir := filepath.Join(f.store.Root(), "local", "queues")
	if err := os.MkdirAll(queueDir, 0700); err != nil {
		t.Fatal(err)
	}
	queuePath := filepath.Join(queueDir, f.thread+".json")
	if err := os.WriteFile(queuePath, []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.turn.steerSubagentResults(); err != nil {
		t.Fatalf("corrupt queue must not fail active turn: %v", err)
	}

	raw, err := json.Marshal(map[string]any{
		"version": 1,
		"messages": []domain.QueuedMessage{{
			ID:        "subagent-result-1",
			Prompt:    "child done",
			CreatedAt: domain.Timestamp(time.Now()),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(queuePath, raw, 0600); err != nil {
		t.Fatal(err)
	}

	calls := 0
	go func() {
		for {
			var req map[string]any
			if err := f.decoder.Decode(&req); err != nil {
				return
			}
			calls++
			idBytes, _ := json.Marshal(req["id"])
			if calls == 1 {
				lines <- `{"id":` + string(idBytes) + `,"error":{"code":-32600,"message":"activeTurnNotSteerable"}}`
			} else {
				lines <- `{"id":` + string(idBytes) + `,"result":{"turnId":"codex-turn-1"}}`
			}
		}
	}()

	if err := f.turn.steerSubagentResults(); err != nil {
		t.Fatalf("first auto steer failed turn: %v", err)
	}
	if !f.turn.steerBlocked || calls != 1 {
		t.Fatalf("expected steerBlocked after RPC rejection, blocked=%v calls=%d", f.turn.steerBlocked, calls)
	}
	if err := f.turn.steerSubagentResults(); err != nil {
		t.Fatalf("blocked auto steer failed: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected no repeated RPC while blocked, got %d calls", calls)
	}

	f.turn.steerBlocked = false
	if err := f.turn.steerSubagentResults(); err != nil {
		t.Fatalf("retry auto steer failed: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected retry RPC after unblock, got %d calls", calls)
	}
}

func TestCodexTurnPreservesEffort(t *testing.T) {
	for _, level := range []string{"max", "ultra", "persistent"} {
		if !domain.ValidEffort(level) || codexTurnParams(runner.Command{Effort: &level}, "id", nil)["effort"] != level {
			t.Fatalf("lost effort %s", level)
		}
	}
}

func TestReadThreadShortRefIncludesPendingEvents(t *testing.T) {
	f := newCodexPermissionFixture(t)
	job := &uiRun{started: f.turn.started, pending: []state.Event{
		{ID: "e1", Value: domain.Event{"type": "text", "text": "partial"}},
	}}
	ui := &UI{store: f.store, active: map[string]*uiRun{f.thread: job}}
	thread, _, _, err := ui.ReadThread("#:" + strings.ToUpper(f.thread[:3]))
	if err != nil {
		t.Fatal(err)
	}
	if thread.ID != f.thread || !slices.ContainsFunc(thread.Turns[0].Events, func(event domain.Event) bool {
		return event["text"] == "partial"
	}) {
		t.Fatal("short reference did not return the active session with its pending text")
	}
}

func TestReadThreadIncludesPendingContinuationWithOwnerDraft(t *testing.T) {
	f := newCodexPermissionFixture(t)
	first := f.turn.started.Run
	if err := f.turn.flush(&state.End{TurnID: first.TurnID, Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	var started state.Started
	if err := f.store.Update(func(tx *state.Tx) error {
		now := time.Now()
		thread, gen, err := tx.SaveUIDraft(state.DraftInput{ID: f.thread, Draft: domain.Draft{Provider: "codex", Prompt: "owner draft"}}, now)
		if err != nil {
			return err
		}
		next := state.Continuation{TurnID: first.TurnID, Provider: thread.Provider, PermissionMode: thread.PermissionMode, Prompt: "remote message"}
		started, err = tx.StartContinuation(thread, gen, next, first.Owner, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	job := &uiRun{started: started, pending: []state.Event{{ID: "e1", Value: domain.Event{"type": "text", "text": "still streaming"}}}}
	ui := &UI{store: f.store, active: map[string]*uiRun{f.thread: job}}
	thread, _, _, err := ui.ReadThread(f.thread)
	if err != nil {
		t.Fatal(err)
	}
	if thread.Draft == nil || thread.Draft.Prompt != "owner draft" || len(thread.Turns) != 2 ||
		!slices.ContainsFunc(thread.Turns[1].Events, func(e domain.Event) bool { return e["text"] == "still streaming" }) {
		t.Fatal("live read lost the pending reply or the owner's independent draft")
	}
}

func TestDiskFullFinalization(t *testing.T) {
	f := newCodexPermissionFixture(t)
	ui, err := NewUI(t.Context(), f.store, func(err error) { t.Log(err) })
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	job := &uiRun{started: f.turn.started, done: make(chan struct{}), pending: []state.Event{{ID: "e1", Value: domain.Event{"type": "text", "text": "partial"}}}}
	ui.active[f.thread] = job
	visible := make(chan struct{}, 1)
	f.store.SetUpdateObserver(func() {
		select {
		case visible <- struct{}{}:
		default:
		}
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ui.finishJob(job, nil, job.started.Thread, errors.Join(domain.ErrStorage, &os.PathError{Op: "open", Path: "runs/tmp", Err: syscall.ENOSPC}))
	}()
	select {
	case <-done:
		t.Fatal("finalization abandoned while the persisted turn is still running")
	case <-visible:
	case <-time.After(5 * time.Second):
		t.Fatal("missing error notification")
	}
	thread, _, _, err := ui.ReadThread(f.thread)
	if err != nil || thread.Status != "error" || !strings.Contains(thread.Error, "disk space") || thread.Turns[0].Status != "error" {
		t.Fatalf("pending error: %+v %v", thread, err)
	}
	err = f.store.Update(func(tx *state.Tx) error {
		_, _, err := tx.SaveUIDraft(state.DraftInput{ID: f.thread, Draft: domain.Draft{Provider: "codex", Prompt: "next"}}, time.Now())
		return err
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("follow-up before saving: %v", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not retry")
	}
	reopened, err := state.Open(f.store.Root())
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Read(func(tx *state.Tx) error {
		got, err := tx.Get(f.thread, nil)
		if err != nil {
			return err
		}
		if got.Status != "error" || !slices.ContainsFunc(got.Turns[0].Events, func(e domain.Event) bool { return e["text"] == "partial" }) {
			t.Fatalf("saved turn: %+v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCodexForkVerifiesBoundaryBeforeSending(t *testing.T) {
	for _, last := range []string{"selected", "later"} {
		t.Run(last, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "shiori-fork-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(root)
			store, err := state.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			setupCodexFixture(t, "TestForkCodexProcess", last, filepath.Join(root, "sent"))
			var thread domain.Thread
			var gen uint64
			if err := store.Update(func(tx *state.Tx) error {
				thread, gen, err = tx.SaveUIDraft(state.DraftInput{Draft: domain.Draft{Provider: "codex", Prompt: "try another direction"}, Cwd: root}, time.Now())
				return err
			}); err != nil {
				t.Fatal(err)
			}
			started, err := StartCLI(store, thread.ID, gen)
			if err != nil {
				t.Fatal(err)
			}
			started.CodexFork = &state.CodexCheckpoint{ThreadID: "parent", TurnID: "selected"}
			started.ForkContext = "history marker\n"
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			final, err := ExecuteStartedCLI(ctx, store, started, nil, func(err error) { t.Log(err) })
			if err != nil || final.Status != "idle" {
				t.Fatalf("run: %v %s %s", err, final.Status, final.Error)
			}
			sent, err := os.ReadFile(filepath.Join(root, "sent"))
			if err != nil {
				t.Fatal(err)
			}
			expected := "forked"
			if last != "selected" {
				expected = "fresh"
			}
			if *final.ProviderSessionID != expected || !strings.Contains(string(sent), "try another direction") || strings.Contains(string(sent), "history marker") != (expected == "fresh") {
				t.Fatalf("wrong fork: %s", sent)
			}
		})
	}
}

func TestForkCodexProcess(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 {
		t.Skip("fixture process")
	}
	last, sent := args[0], args[1]
	in := json.NewDecoder(os.Stdin)
	for {
		var req struct {
			ID     json.RawMessage
			Method string
			Params map[string]any
		}
		if in.Decode(&req) != nil {
			os.Exit(0)
		}
		p := req.Params
		var result string
		switch req.Method {
		case "initialize":
			result = "{}"
		case "initialized":
			continue
		case "thread/fork":
			if p["threadId"] != "parent" || p["lastTurnId"] != "selected" {
				panic("unexpected fork boundary")
			}
			result = fmt.Sprintf(`{"thread":{"id":"forked","turns":[{"id":%q}]}}`, last)
		case "thread/start":
			for _, key := range []string{"threadId", "lastTurnId"} {
				if _, ok := p[key]; ok {
					panic("unexpected " + key)
				}
			}
			result = `{"thread":{"id":"fresh"}}`
		case "turn/start":
			data, err := json.Marshal(p)
			if err != nil {
				panic(err)
			}
			if err := os.WriteFile(sent, data, 0600); err != nil {
				panic(err)
			}
			result = `{"turn":{"id":"new-turn"}}`
		default:
			panic(req.Method)
		}
		fmt.Printf("{\"id\":%s,\"result\":%s}\n", req.ID, result)
		if req.Method == "turn/start" {
			fmt.Printf(`{"method":"turn/completed","params":{"threadId":%q,"turn":{"id":"new-turn","status":"completed"}}}`+"\n", p["threadId"])
		}
	}
}
