package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestWaitSubagentsFirstTurnAndPermission(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var parent domain.Thread
	var gen uint64
	if err := store.Update(func(tx *state.Tx) error {
		var e error
		parent, gen, e = tx.SaveDraft(state.DraftInput{Cwd: t.TempDir(), Draft: domain.Draft{Provider: "pi", Prompt: "parent"}}, time.Now())
		return e
	}); err != nil {
		t.Fatal(err)
	}
	parentRun, err := StartCLI(store, parent.ID, gen)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var reservation state.SubagentRecord
	var child state.Started
	if err := store.Update(func(tx *state.Tx) error {
		var e error
		reservation, gen, e = tx.ReserveSubagent(parent.ID, parentRun.Run.ID, state.SubagentRequest{Prompt: "child", RequestID: "one"}, owner, time.Now())
		if e != nil {
			return e
		}
		child, e = tx.StartSubagent(reservation, gen, owner, time.Now())
		return e
	}); err != nil {
		t.Fatal(err)
	}
	args := map[string]json.RawMessage{"ids": json.RawMessage(`["` + reservation.ChildID + `"]`), "timeout_seconds": json.RawMessage(`2`)}
	instant := map[string]json.RawMessage{"ids": args["ids"], "timeout_seconds": json.RawMessage(`0`)}
	value, rpcErr := handleWaitSubagentsMCP(context.Background(), instant, store, parent.ID, parentRun.Run.ID)
	if rpcErr != nil || !strings.Contains(value.(map[string]any)["content"].([]map[string]string)[0]["text"], `"status":"running"`) {
		t.Fatalf("immediate result: %v, %v", value, rpcErr)
	}
	timeoutArgs := map[string]json.RawMessage{"ids": args["ids"], "timeout_seconds": json.RawMessage(`1`)}
	waitStart := time.Now()
	timeoutValue, timeoutErr := handleWaitSubagentsMCP(context.Background(), timeoutArgs, store, parent.ID, parentRun.Run.ID)
	if elapsed := time.Since(waitStart); timeoutErr != nil || elapsed < 900*time.Millisecond || elapsed > 3*time.Second || !strings.Contains(timeoutValue.(map[string]any)["content"].([]map[string]string)[0]["text"], `"status":"running"`) {
		t.Fatalf("timeout: %v %v (%s)", timeoutValue, timeoutErr, elapsed)
	}

	done := make(chan SubsessionResult, 1)
	go func() {
		result, rpcErr := handleWaitSubagentsMCP(context.Background(), args, store, parent.ID, parentRun.Run.ID)
		if rpcErr != nil {
			t.Error(rpcErr)
			return
		}
		content := result.(map[string]any)["content"].([]map[string]string)[0]["text"]
		var decoded struct {
			Subsessions []SubsessionResult `json:"subsessions"`
		}
		if err := json.Unmarshal([]byte(content), &decoded); err != nil || len(decoded.Subsessions) != 1 {
			t.Errorf("result %s: %v", content, err)
			return
		}
		done <- decoded.Subsessions[0]
	}()
	time.Sleep(100 * time.Millisecond)
	permission := state.Event{ID: "permission", Value: domain.Event{"type": "permission", "requestId": "request", "title": "Allow?", "options": []any{}}}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(reservation.ChildID, child.Run.ID, []state.Event{permission}, nil, nil, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got.Status != "waiting_permission" || got.TurnID != reservation.FirstTurnID {
			t.Fatalf("result: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("wait did not return")
	}
	permission.Value["decision"] = "allow"
	text := state.Event{ID: "text", Value: domain.Event{"type": "text", "text": "first answer"}}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(reservation.ChildID, child.Run.ID, []state.Event{permission, text}, nil, &state.End{TurnID: child.Run.TurnID, Status: "completed"}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	results, err := WaitSubsessions(context.Background(), store, []string{reservation.ChildID}, 0, nil)
	if err != nil || len(results) != 1 || results[0].Answer != "first answer" || results[0].Status != "completed" {
		t.Fatalf("results %+v %v", results, err)
	}
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wait_subsessions","arguments":{"ids":["` + reservation.ChildID + `"],"timeout_seconds":0}}}`
	var out bytes.Buffer
	if err := ServeDraftMCP(context.Background(), []string{store.Root(), parent.ID, parentRun.Run.ID}, strings.NewReader(request), &out); err != nil || !strings.Contains(out.String(), "first answer") {
		t.Fatalf("MCP response %s: %v", out.String(), err)
	}
}

func TestSubagentResultsSharedAnswerLimit(t *testing.T) {
	results := []SubsessionResult{{Answer: strings.Repeat("a", maxSubagentAnswerBytes-1)}, {Answer: "\u65e5\u672c"}}
	subagentResultsContent(results)
	if len(results[0].Answer)+len(results[1].Answer) > maxSubagentAnswerBytes || !results[1].Truncated || !utf8.ValidString(results[1].Answer) {
		t.Fatalf("bad truncation: %+v", results[1])
	}
}

func TestWaitSubagentsInvalidArguments(t *testing.T) {
	for _, args := range []map[string]json.RawMessage{{}, {"ids": json.RawMessage(`[]`)}, {"ids": json.RawMessage(`["a"]`), "timeout_seconds": json.RawMessage(`null`)}, {"ids": json.RawMessage(`["a","a"]`)}} {
		if _, err := handleWaitSubagentsMCP(context.Background(), args, nil, "", ""); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
