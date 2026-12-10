package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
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
		switch {
		case event["bundleId"] == "dev.example.one" && event["decision"] == "cancelled":
			old = event
		case event["bundleId"] == "dev.example.one" && event["decision"] == nil:
			current = event
		case event["bundleId"] == "dev.example.two" && event["decision"] == nil:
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
	if len(f.turn.approvedApps) != 0 {
		t.Fatal("shiori approval must not be reused")
	}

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
	turn := &codexTurn{ctx: context.Background(), store: store, started: started, process: &runner.CodexAppServer{In: w}, parser: provider.NewCodexAppServerParser(), buffer: newEventBuffer(), pending: map[string]permissionRequest{}}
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
	for id := range f.turn.pending {
		if err := f.turn.answer(permissionAnswer{id: id, option: decision}); err != nil {
			t.Fatal(err)
		}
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
	if len(f.turn.approvedApps) != 0 {
		t.Fatal("history approval must apply only to this call")
	}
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
	f.request(t, "1", "cua_repl", "dev.example.Test_App", false)
	for _, pending := range f.turn.pending {
		options := pending.event["options"].([]any)
		if object(options[0])["name"] != "Allow for this turn" {
			t.Fatal("approval card does not explain its turn scope")
		}
	}
	f.answer(t, "accept")
	f.response(t, 1, "accept")
	// macOS bundle identifiers are compared case-insensitively for the same server.
	f.request(t, "2", "cua_repl", "DEV.EXAMPLE.test_app", false)
	if len(f.turn.pending) != 0 {
		t.Fatal("same app did not reuse the decision")
	}
	f.response(t, 2, "accept")
	var thread domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error { var err error; thread, err = tx.Get(f.thread, nil); return err }); err != nil {
		t.Fatal(err)
	}
	foundAuto := false
	for _, e := range thread.Turns[0].Events {
		if e["type"] == "permission" && e["bundleId"] == "DEV.EXAMPLE.test_app" && e["decision"] == "accept" && e["autoApproved"] == true {
			foundAuto = true
		}
	}
	if !foundAuto {
		t.Fatal("automatic approval was not recorded")
	}
	for _, tc := range []struct{ id, server, bundle string }{{"3", "node_repl", "dev.example.Test_App"}, {"4", "cua_repl", "dev.example.other"}} {
		f.request(t, tc.id, tc.server, tc.bundle, false)
		if len(f.turn.pending) != 1 {
			t.Fatalf("different app/server was automatically approved: %+v", tc)
		}
		f.answer(t, "decline")
		var response map[string]any
		if err := f.decoder.Decode(&response); err != nil {
			t.Fatal(err)
		}
		if object(response["result"])["action"] != "decline" {
			t.Fatalf("unexpected response: %#v", response)
		}
	}
	otherTurn := newCodexPermissionFixture(t)
	otherTurn.request(t, "5", "cua_repl", "dev.example.Test_App", false)
	if len(otherTurn.turn.pending) != 1 {
		t.Fatal("approval leaked to another turn")
	}
}

func TestCodexDeclineAndSensitiveApprovalAreNotReused(t *testing.T) {
	for _, tc := range []struct {
		name, firstDecision string
		sensitive           bool
	}{
		{"decline", "decline", false},
		{"sensitive approval", "accept", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCodexPermissionFixture(t)
			f.request(t, "1", "cua_repl", "dev.example.app", tc.sensitive)
			f.answer(t, tc.firstDecision)
			f.response(t, 1, tc.firstDecision)
			f.request(t, "2", "cua_repl", "dev.example.app", false)
			if len(f.turn.pending) != 1 {
				t.Fatal("decision was reused without an app approval")
			}
		})
	}
	f := newCodexPermissionFixture(t)
	f.request(t, "3", "cua_repl", "dev.example.app", false)
	f.answer(t, "accept")
	f.response(t, 3, "accept")
	f.request(t, "4", "cua_repl", "dev.example.app", true)
	if len(f.turn.pending) != 1 {
		t.Fatal("sensitive action was automatically approved")
	}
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
	f.answer(t, "accept")
	f.response(t, 2, "accept")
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
		queued, err = tx.EnqueueRemote(f.thread, "next", time.Now())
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
