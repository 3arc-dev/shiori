package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestSubsessionCLI(t *testing.T) {
	f := newFixture(t)
	store, err := state.Open(os.Getenv("SHIORI_STATE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	var parent domain.Thread
	var generation uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		parent, generation, err = tx.SaveDraft(state.DraftInput{
			Cwd: f.root, Draft: domain.Draft{Provider: "pi", Prompt: "parent task"},
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	started, err := app.StartCLI(store, parent.ID, generation)
	if err != nil {
		t.Fatal(err)
	}

	spawn := func(parentRef string) map[string]string {
		t.Helper()
		cmd := f.command("subsession", "spawn", "--parent", parentRef, "--request-id", "cli-request", "--json", "child task")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("subsession spawn: %v: %s", err, stderr.String())
		}
		var result map[string]string
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatalf("subsession spawn output: %v: %s", err, out)
		}
		if result["sessionId"] == "" || result["shortId"] == "" || result["status"] == "" {
			t.Fatalf("subsession spawn result = %s", out)
		}
		return result
	}
	first := spawn("#" + parent.ShortID)
	if retry := spawn(parent.ID); retry["sessionId"] != first["sessionId"] {
		t.Fatalf("same request spawned a second child: first=%v retry=%v", first, retry)
	}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(parent.ID, started.Run.ID, nil, nil, &state.End{TurnID: started.Run.TurnID, Status: "stopped"}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	if out, err := f.command("subsession", "spawn", "--parent", parent.ID, "another child").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "Specify a running parent session") {
		t.Fatalf("spawn from inactive parent: %v: %s", err, out)
	}
	waitForSubagentTurn(t, store, first["sessionId"])
	f.call("run", "--session", first["sessionId"], "follow up")

	cmd := f.command("subsession", "wait", first["shortId"], "--timeout", "0", "--json")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("subsession wait: %v", err)
	}
	var response struct {
		Subsessions []struct {
			ThreadID string `json:"sessionId"`
			TurnID   string `json:"turnId"`
			Status   string `json:"status"`
			Answer   string `json:"answer"`
		} `json:"subsessions"`
	}
	if err := json.Unmarshal(out, &response); err != nil || len(response.Subsessions) != 1 {
		t.Fatalf("subsession wait output: %v: %s", err, out)
	}
	result := response.Subsessions[0]
	if result.ThreadID != first["sessionId"] || result.TurnID == "" || result.Status != "completed" || !strings.Contains(result.Answer, "child task") {
		t.Fatalf("subsession wait result = %+v", result)
	}
}

func TestSubagentMCPStartsWorkerInMCPStateRoot(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.root, "mcp-state")
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var parent domain.Thread
	var generation uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		parent, generation, err = tx.SaveDraft(state.DraftInput{
			Cwd: f.root, Draft: domain.Draft{Provider: "pi", Prompt: "parent"},
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	started, err := app.StartCLI(store, parent.ID, generation)
	if err != nil {
		t.Fatal(err)
	}
	call := func(request string, id string, instance string) []byte {
		t.Helper()
		cmd := f.command("_draft-mcp", root, id, instance)
		cmd.Stdin = strings.NewReader(request + "\n")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("MCP: %v: %s", err, out)
		}
		return out
	}
	const request = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"spawn_subsession","arguments":{"prompt":"child task","request_id":"request-one"}}}`
	decode := func(out []byte, failed bool) map[string]string {
		t.Helper()
		var response struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		if err := json.Unmarshal(out, &response); err != nil || response.Result.IsError != failed || len(response.Result.Content) != 1 {
			t.Fatalf("MCP spawn response = %s, err = %v", out, err)
		}
		var result map[string]string
		if err := json.Unmarshal([]byte(response.Result.Content[0].Text), &result); err != nil || result["sessionId"] == "" {
			t.Fatalf("MCP spawn response = %s, err = %v", out, err)
		}
		return result
	}
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`
	if out := call(initialize, parent.ID, started.Run.ID); !strings.Contains(string(out), `"instructions":`) ||
		!strings.Contains(string(out), "Shiori sidebar") {
		t.Fatalf("missing delegation guidance in MCP initialize: %s", out)
	}
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	out := call(list, parent.ID, started.Run.ID)
	var catalog struct {
		Result struct {
			Tools []struct {
				Name        string
				Annotations struct{ ReadOnlyHint bool }
			}
		}
	}
	if err := json.Unmarshal(out, &catalog); err != nil {
		t.Fatalf("parent tools = %s, err = %v", out, err)
	}
	readOnlyByTool := make(map[string]bool, len(catalog.Result.Tools))
	for _, tool := range catalog.Result.Tools {
		readOnlyByTool[tool.Name] = tool.Annotations.ReadOnlyHint
	}
	if readOnly, found := readOnlyByTool["spawn_subsession"]; !found || readOnly || !readOnlyByTool["wait_subsessions"] {
		t.Fatalf("parent tools must expose spawn and mark only wait as read-only among delegation tools: %s", out)
	}
	for _, oldName := range []string{"spawn_subagent", "wait_subagents"} {
		if _, found := readOnlyByTool[oldName]; found {
			t.Fatalf("old tool %s is still listed: %s", oldName, out)
		}
		oldRequest := strings.Replace(request, "spawn_subsession", oldName, 1)
		if out := call(oldRequest, parent.ID, started.Run.ID); !strings.Contains(string(out), "Unknown tool: "+oldName) {
			t.Fatalf("old tool %s is still callable: %s", oldName, out)
		}
	}
	failedRequest := strings.Replace(request, "request-one", "request-failed", 1)
	var launches int
	var failedChildID string
	for range 2 {
		var out bytes.Buffer
		err := app.ServeDraftMCPWithSubagents(context.Background(), []string{root, parent.ID, started.Run.ID},
			strings.NewReader(failedRequest+"\n"), &out, func(string, state.SubagentRecord, uint64) (bool, error) {
				launches++
				return true, errors.New("worker executable missing")
			})
		if err != nil {
			t.Fatal(err)
		}
		result := decode(out.Bytes(), true)
		if result["error"] != "worker executable missing" || (failedChildID != "" && failedChildID != result["sessionId"]) || launches != 1 {
			t.Fatalf("failed spawn/replay = %+v, worker launches = %d", result, launches)
		}
		failedChildID = result["sessionId"]
	}
	result := decode(call(request, parent.ID, started.Run.ID), false)
	childID := result["sessionId"]
	if retry := decode(call(request, parent.ID, started.Run.ID), false); retry["sessionId"] != childID {
		t.Fatalf("retry = %+v, want %s", retry, childID)
	}
	if out := call(list, childID, started.Run.ID); strings.Contains(string(out), `"name":"spawn_subsession"`) {
		t.Fatalf("child tools = %s", out)
	}
	waitForSubagentTurn(t, store, childID)
	if !strings.Contains(f.readTrace(), "--mode") {
		t.Fatalf("fake worker provider trace = %s", f.readTrace())
	}

	// Drop the worker's acknowledgement pipe before it can respond.
	reserver, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var reservation state.SubagentRecord
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		reservation, generation, err = tx.ReserveSubagent(parent.ID, started.Run.ID,
			state.SubagentRequest{Prompt: "second task", RequestID: "request-two"}, reserver, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	requestRead, requestWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer requestRead.Close()
	defer requestWrite.Close()
	ackRead, ackWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = ackRead.Close()
	defer ackWrite.Close()
	job := map[string]any{"id": reservation.ChildID, "generation": generation, "root": root, "reservation": reservation}
	if err := json.NewEncoder(requestWrite).Encode(job); err != nil {
		t.Fatal(err)
	}
	_ = requestWrite.Close()
	worker := f.command("_run-worker")
	worker.ExtraFiles = []*os.File{requestRead, ackWrite}
	if out, err := worker.CombinedOutput(); err != nil {
		t.Fatalf("worker with closed acknowledgement pipe: %v: %s", err, out)
	}
	waitForSubagentTurn(t, store, reservation.ChildID)
}

func waitForSubagentTurn(t *testing.T, store *state.Store, childID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var child domain.Thread
		if err := store.Read(func(tx *state.Tx) error {
			var err error
			child, err = tx.Get(childID, nil)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !child.Running() && len(child.Turns) == 1 {
			data, err := os.ReadFile(filepath.Join(store.Root(), "local", "subagents", childID+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var record state.SubagentRecord
			if err := json.Unmarshal(data, &record); err != nil || record.Status != "started" || record.FirstTurnID != child.Turns[0].ID {
				t.Fatalf("record = %s, err = %v", data, err)
			}
			if child.Turns[0].Status != "completed" {
				t.Fatalf("turn = %+v", child.Turns[0])
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("child did not finish: %+v", child)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
