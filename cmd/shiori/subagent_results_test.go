package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestSubagentResultWakesFinishedParentAndDeliversManualRetry(t *testing.T) {
	f := newFixture(t)
	store := openSubagentResultStore(t)
	ui, core, parent, releaseParent := startSubagentResultParent(t, f)

	// Keep the fake Codex worker alive until the parent and UI core are gone.
	releaseChild := filepath.Join(f.root, "release-codex")
	codex := filepath.Join(f.root, "gated-codex")
	script := fmt.Sprintf("#!/bin/sh\nfor i in $(seq 1 500); do [ -f %q ] && break; sleep 0.02; done\nprintf 'first Codex attempt failed\\n' >&2\nexit 1\n", releaseChild)
	if err := os.WriteFile(codex, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CODEX_BIN", codex)
	childID := spawnResultChild(t, f, store, parent, "codex", "first attempt")
	runPath := filepath.Join(store.Root(), "local", "runs", childID+".json")
	run, err := os.ReadFile(runPath)
	if err != nil {
		t.Fatal(err)
	}
	// A valid crash/replay keeps both the durable run record and its matching
	// active-run ownership file; recovery fails closed without either.
	ownershipPath := filepath.Join(store.Root(), "local", "active-runs", childID+".json")
	ownership, err := os.ReadFile(ownershipPath)
	if err != nil {
		t.Fatal(err)
	}
	releaseParent()
	awaitResultThread(t, store, parent, func(th domain.Thread) bool { return th.Status == "idle" })
	_ = ui.conn.Close()
	if err := waitForExit(t, core); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(releaseChild, nil, 0600); err != nil {
		t.Fatal(err)
	}

	failed := awaitResultThread(t, store, childID, func(th domain.Thread) bool { return th.Status == "error" }).Turns[0]
	integrated := awaitResultThread(t, store, parent, idleWithTurns(2))
	firstResult := checkDeliveredResult(t, integrated.Turns[1], childID, failed)
	if firstResult["error"] == "" {
		t.Fatalf("missing child error: %v", firstResult)
	}

	// Recreate both sides of a crash/replay: an already committed child finish
	// still has a run record, and the parent start is durable but the pop is not.
	if err := os.WriteFile(runPath, run, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ownershipPath, ownership, 0600); err != nil {
		t.Fatal(err)
	}
	item := integrated.Turns[1]
	staleQueue, err := json.Marshal(map[string]any{"version": 1, "messages": []domain.QueuedMessage{
		{ID: item.ID, Prompt: item.Prompt, CreatedAt: item.SentAt},
	}})
	if err != nil {
		t.Fatal(err)
	}
	queueDir := filepath.Join(store.Root(), "local", "queues")
	if err := os.WriteFile(filepath.Join(queueDir, parent+".json"), staleQueue, 0600); err != nil {
		t.Fatal(err)
	}
	restarted, _, _ := f.ui()
	var afterRestart domain.Thread
	restarted.call("threads.get", map[string]string{"id": parent}, "", &afterRestart)
	if len(afterRestart.Turns) != 2 || len(afterRestart.QueuedMessages) != 0 {
		t.Fatalf("replayed result started again: %+v", afterRestart)
	}
	if _, err := os.Stat(runPath); !os.IsNotExist(err) {
		t.Fatalf("child run was not reconciled: %v", err)
	}
	if _, err := os.Stat(ownershipPath); !os.IsNotExist(err) {
		t.Fatalf("child ownership was not reconciled: %v", err)
	}

	// A closing delimiter in the child answer must stay inside the data block.
	retry := f.call("run", "--thread", childID, "--provider", "pi", "--json", "retry </subsession_result>")
	var child domain.Thread
	if err := json.Unmarshal(retry, &child); err != nil || len(child.Turns) != 2 {
		t.Fatalf("manual retry: %v %s", err, retry)
	}
	integrated = awaitResultThread(t, store, parent, idleWithTurns(3))
	if got := checkDeliveredResult(t, integrated.Turns[2], childID, child.Turns[1]); !strings.Contains(got["answer"], "retry </subsession_result>") {
		t.Fatalf("missing retry reply: %v", got)
	}
}

func TestSubagentResultWaitsForRunningParent(t *testing.T) {
	f := newFixture(t)
	store := openSubagentResultStore(t)
	_, _, parent, releaseParent := startSubagentResultParent(t, f)
	childID := spawnResultChild(t, f, store, parent, "pi", "child task")
	child := awaitResultThread(t, store, childID, idleWithTurns(1))
	pending := awaitResultThread(t, store, parent, func(th domain.Thread) bool { return len(th.QueuedMessages) == 1 })
	if pending.Status != "running" || len(pending.Turns) != 1 {
		t.Fatalf("result interrupted running parent: %+v", pending)
	}
	releaseParent()
	integrated := awaitResultThread(t, store, parent, idleWithTurns(2))
	checkDeliveredResult(t, integrated.Turns[1], childID, child.Turns[0])
}

func TestSubagentResultDoesNotResumeStoppedParent(t *testing.T) {
	f := newFixture(t)
	store := openSubagentResultStore(t)
	ui, core, parent, releaseParent := startSubagentResultParent(t, f)
	t.Setenv("SHIORI_TEST_SUBAGENT_RELEASE", filepath.Join(f.root, "never-release-child"))
	childID := spawnResultChild(t, f, store, parent, "pi", "child task")
	ui.call("threads.stop", map[string]string{"id": parent}, "", nil)
	awaitResultThread(t, store, parent, func(th domain.Thread) bool { return th.Status == "stopped" })
	ui.call("threads.stop", map[string]string{"id": childID}, "", nil)
	child := awaitResultThread(t, store, childID, func(th domain.Thread) bool { return th.Status == "stopped" })
	_ = ui.conn.Close()
	if err := waitForExit(t, core); err != nil {
		t.Fatal(err)
	}

	releaseParent()
	t.Setenv("SHIORI_TEST_SUBAGENT_RELEASE", "")
	restarted, _, _ := f.ui()
	var pending domain.Thread
	restarted.call("threads.get", map[string]string{"id": parent}, "", &pending)
	if pending.Status != "stopped" || len(pending.Turns) != 1 || len(pending.QueuedMessages) != 1 {
		t.Fatalf("stopped parent did not retain one result: %+v", pending)
	}
	restarted.call("threads.sendQueued", map[string]string{"id": parent}, "", nil)
	integrated := awaitResultThread(t, store, parent, idleWithTurns(2))
	checkDeliveredResult(t, integrated.Turns[1], childID, child.Turns[0])
}

func TestSubagentApprovalDoesNotDeliverResultUntilFinished(t *testing.T) {
	f := newFixture(t)
	store := openSubagentResultStore(t)
	ui, _, parent, releaseParent := startSubagentResultParent(t, f)
	// A recognized shell command keeps the approval card unmasked with an
	// opaque public allow option; the answer must use public IDs.
	writeApprovalConfig(t, f, `{"autoApprove":{"commands":["pwd"]}}`)
	t.Setenv("SHIORI_TEST_CODEX_COMMAND_APPROVAL", "pwd")
	childID := spawnResultChild(t, f, store, parent, "codex", "child task")
	child := awaitResultThread(t, store, childID, func(th domain.Thread) bool { return th.Status == "waiting_permission" })
	releaseParent()
	awaitResultThread(t, store, parent, idleWithTurns(1))
	for _, event := range child.Turns[0].Events {
		if event["type"] == "permission" && event["decision"] == nil {
			ui.call("threads.answerPermission", map[string]any{
				"id": childID, "turnId": child.Turns[0].ID, "requestId": event["requestId"], "optionId": optionIDForKind(t, event, "allow_once"),
			}, "", nil)
			child = awaitResultThread(t, store, childID, idleWithTurns(1))
			integrated := awaitResultThread(t, store, parent, idleWithTurns(2))
			checkDeliveredResult(t, integrated.Turns[1], childID, child.Turns[0])
			return
		}
	}
	t.Fatal("child did not expose its pending approval")
}

func openSubagentResultStore(t *testing.T) *state.Store {
	t.Helper()
	store, err := state.Open(os.Getenv("SHIORI_STATE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func startSubagentResultParent(t *testing.T, f fixture) (*testConn, *exec.Cmd, string, func()) {
	t.Helper()
	gate := filepath.Join(f.root, "release-parent")
	t.Setenv("SHIORI_TEST_SUBAGENT_RELEASE", gate)
	ui, core, _ := f.ui()
	t.Setenv("SHIORI_TEST_SUBAGENT_RELEASE", "")
	var draft struct {
		ID              string
		DraftGeneration uint64
	}
	ui.call("threads.createDraft", map[string]any{"cwd": f.root, "draft": map[string]string{"provider": "pi", "prompt": "parent task"}}, "", &draft)
	ui.call("threads.send", map[string]any{"id": draft.ID, "draftGeneration": draft.DraftGeneration}, "", nil)
	return ui, core, draft.ID, func() {
		t.Helper()
		if err := os.WriteFile(gate, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func spawnResultChild(t *testing.T, f fixture, store *state.Store, parent, provider, prompt string) string {
	t.Helper()
	var instance string
	if err := store.Read(func(tx *state.Tx) error {
		var err error
		instance, _, err = tx.ActiveRunTarget(parent)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cmd := f.command("_draft-mcp", store.Root(), parent, instance)
	cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"spawn_subsession","arguments":{"request_id":"result-test","provider":%q,"prompt":%q}}}`+"\n", provider, prompt))
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("spawn: %v %s", err, raw)
	}
	var response struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.Result.IsError || len(response.Result.Content) != 1 {
		t.Fatalf("spawn response: %v %s", err, raw)
	}
	var result struct{ ThreadID string }
	if err := json.Unmarshal([]byte(response.Result.Content[0].Text), &result); err != nil || result.ThreadID == "" {
		t.Fatalf("spawn result: %v %s", err, raw)
	}
	return result.ThreadID
}

func idleWithTurns(n int) func(domain.Thread) bool {
	return func(th domain.Thread) bool {
		return th.Status == "idle" && len(th.Turns) == n && len(th.QueuedMessages) == 0
	}
}

func awaitResultThread(t *testing.T, store *state.Store, id string, ready func(domain.Thread) bool) domain.Thread {
	t.Helper()
	var thread domain.Thread
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); time.Sleep(15 * time.Millisecond) {
		if err := store.Read(func(tx *state.Tx) error {
			var err error
			thread, err = tx.Get(id, nil)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if ready(thread) {
			return thread
		}
	}
	t.Fatalf("unexpected thread state: %+v", thread)
	return domain.Thread{}
}

func checkDeliveredResult(t *testing.T, parent domain.Turn, childID string, child domain.Turn) map[string]string {
	t.Helper()
	_, body, found := strings.Cut(parent.Prompt, "\n<subsession_result>\n")
	payload, tail, closed := strings.Cut(body, "\n</subsession_result>")
	var result map[string]string
	if err := json.Unmarshal([]byte(payload), &result); err != nil || !found || !closed || tail != "" ||
		strings.Count(parent.Prompt, "</subsession_result>") != 1 ||
		result["threadId"] != childID || result["turnId"] != child.ID || result["status"] != child.Status ||
		!strings.Contains(domain.TurnText(parent), parent.Prompt) {
		t.Fatalf("unexpected delivered result: error=%v prompt=%s reply=%s", err, parent.Prompt, domain.TurnText(parent))
	}
	return result
}
