package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

// handoffOutput runs the handoff CLI and returns stdout, stderr, and the exit error.
func (f fixture) handoffOutput(args ...string) (string, string, error) {
	f.t.Helper()
	cmd := f.command(args...)
	var out, log bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &log
	err := cmd.Run()
	return out.String(), log.String(), err
}

// runCompletedThread creates a parent thread with a completed codex turn.
func runCompletedThread(t *testing.T, f fixture, prompt string) string {
	t.Helper()
	var started struct{ SessionID string }
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "codex", prompt), &started); err != nil {
		t.Fatal(err)
	}
	if body := strings.TrimSpace(string(f.call("wait", started.SessionID, "--timeout", "5"))); body != "reply "+prompt {
		t.Fatalf("parent did not complete: %q", body)
	}
	return started.SessionID
}

func handoffChildID(t *testing.T, diag string) string {
	t.Helper()
	for _, line := range strings.Split(diag, "\n") {
		if strings.HasPrefix(line, "session: ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "session: "))
		}
	}
	t.Fatalf("stderr misses the child thread line: %s", diag)
	return ""
}

func readThreadJSON(t *testing.T, f fixture, id string) domain.Thread {
	t.Helper()
	var thread domain.Thread
	if err := json.Unmarshal(f.call("show", id, "--json"), &thread); err != nil {
		t.Fatal(err)
	}
	return thread
}

func TestHandoffCodexToPiWithMemo(t *testing.T) {
	f := newFixture(t)
	parentID := runCompletedThread(t, f, "Parent task")

	body, diag, err := f.handoffOutput("handoff", parentID,
		"--provider", "pi", "--model", "pi-model", "--effort", "xhigh", "Next instruction")
	if err != nil {
		t.Fatalf("handoff failed: %v %s", err, diag)
	}
	if !strings.Contains(body, "pi reply ") || !strings.Contains(body, parentID) || !strings.Contains(body, "Next instruction") {
		t.Fatalf("unexpected child answer: %q", body)
	}
	if !strings.Contains(diag, "memo turn: ") {
		t.Fatalf("stderr misses the memo turn marker: %s", diag)
	}
	childID := handoffChildID(t, diag)

	// The parent records a memo turn and a handoffTo link.
	parent := readThreadJSON(t, f, parentID)
	if len(parent.Turns) != 2 {
		t.Fatalf("memo turn missing: %d turns", len(parent.Turns))
	}
	memo := parent.Turns[1]
	if !strings.Contains(memo.Prompt, "Prepare a handoff memo") || !strings.Contains(memo.Prompt, "(provider: pi)") {
		t.Fatalf("memo prompt: %q", memo.Prompt)
	}
	if memo.Status != "completed" {
		t.Fatalf("memo turn status: %s", memo.Status)
	}
	if len(parent.HandoffTo) != 1 || parent.HandoffTo[0] != childID {
		t.Fatalf("parent links: %+v", parent.HandoffTo)
	}

	// The child has completed its pi turn and holds a handoffFrom link and the package.
	child := readThreadJSON(t, f, childID)
	if child.Provider != "pi" || child.HandoffFrom != parentID || child.Status != "idle" {
		t.Fatalf("unexpected child: %+v", child)
	}
	pkg := child.Turns[0].Prompt
	for _, want := range []string{
		"## 1. Handoff memo from the previous provider",
		"reply Prepare a handoff memo",
		"## 2. Recent turns (verbatim, oldest first)",
		"Prompt:\nParent task",
		"## 3. Full transcript",
		"## 4. Working directory status",
		"## 5. Next instructions\nNext instruction",
	} {
		if !strings.Contains(pkg, want) {
			t.Fatalf("package misses %q:\n%s", want, pkg)
		}
	}

	// The record, mirror, and transcript are local files.
	handoffs := filepath.Join(f.root, "state", "local", "handoffs")
	var record struct {
		Records []state.HandoffRecord `json:"records"`
	}
	if data, err := os.ReadFile(filepath.Join(handoffs, parentID+".json")); err != nil {
		t.Fatal(err)
	} else if err := json.Unmarshal(data, &record); err != nil || len(record.Records) != 1 ||
		record.Records[0].Status != "child_created" || record.Records[0].TranscriptPath == "" {
		t.Fatalf("unexpected record: %s %v", data, err)
	}
	var mirror struct{ ParentID string }
	if data, err := os.ReadFile(filepath.Join(handoffs, "children", childID+".json")); err != nil {
		t.Fatal(err)
	} else if json.Unmarshal(data, &mirror) != nil || mirror.ParentID != parentID {
		t.Fatalf("unexpected mirror: %s", data)
	}
	transcripts, err := filepath.Glob(filepath.Join(handoffs, "transcripts", parentID+"-*.json"))
	if err != nil || len(transcripts) != 1 {
		t.Fatalf("transcript files: %v %v", transcripts, err)
	}
	if data, err := os.ReadFile(transcripts[0]); err != nil {
		t.Fatal(err)
	} else if !bytes.Contains(data, []byte(parentID)) {
		t.Fatalf("transcript misses the parent: %s", transcripts[0])
	}

	// Keep secrets out of the handoff package and transcript.
	if strings.Contains(pkg, "synthetic-fixture-token") || strings.Contains(pkg, "SHIORI_WEBHOOK_SECRET") {
		t.Fatal("secret leaked into the package")
	}
	if data, err := os.ReadFile(transcripts[0]); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(data), "synthetic-fixture-token") {
		t.Fatal("secret leaked into the transcript")
	}

	// The fake provider starts three times: parent, memo, and child.
	trace := f.readTrace()
	if strings.Count(trace, "app-server\n") != 2 || strings.Count(trace, "--mode\n") != 1 {
		t.Fatalf("unexpected provider launches: %s", trace)
	}

	// In text mode, show writes handoff links to stderr.
	_, showDiag, err := f.handoffOutput("show", parentID)
	if err != nil {
		t.Fatalf("show failed: %v", err)
	}
	if !strings.Contains(showDiag, "handoffTo: "+childID) {
		t.Fatalf("show misses the link line: %s", showDiag)
	}
	_, childDiag, err := f.handoffOutput("show", childID)
	if err != nil {
		t.Fatalf("show failed: %v", err)
	}
	if !strings.Contains(childDiag, "handoffFrom: "+parentID) {
		t.Fatalf("show misses the from line: %s", childDiag)
	}
}

func TestHandoffMemoFailureFallsBack(t *testing.T) {
	f := newFixture(t)
	t.Setenv("SHIORI_TEST_MEMO_FAIL", "1")
	parentID := runCompletedThread(t, f, "Parent task")

	body, diag, err := f.handoffOutput("handoff", parentID,
		"--provider", "pi", "--model", "m", "--effort", "high", "Next instruction")
	if err != nil {
		t.Fatalf("handoff should survive memo failure: %v %s", err, diag)
	}
	if !strings.Contains(diag, "Could not create the handoff memo") {
		t.Fatalf("fallback notice missing: %s", diag)
	}
	if !strings.Contains(body, "pi reply ") {
		t.Fatalf("child did not run: %q", body)
	}
	childID := handoffChildID(t, diag)
	child := readThreadJSON(t, f, childID)
	if !strings.Contains(child.Turns[0].Prompt, "memo turn ended with status error") {
		t.Fatalf("fallback reason missing:\n%s", child.Turns[0].Prompt)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.Turns) != 2 || parent.Turns[1].Status != "error" {
		t.Fatalf("memo turn was not persisted as error: %+v", parent.Turns)
	}
}

func TestHandoffNoMemo(t *testing.T) {
	f := newFixture(t)
	parentID := runCompletedThread(t, f, "Parent task")

	_, diag, err := f.handoffOutput("handoff", parentID, "--no-memo",
		"--provider", "pi", "--model", "m", "--effort", "high", "Next instruction")
	if err != nil {
		t.Fatalf("handoff failed: %v %s", err, diag)
	}
	childID := handoffChildID(t, diag)
	child := readThreadJSON(t, f, childID)
	if !strings.Contains(child.Turns[0].Prompt, "because --no-memo was specified") {
		t.Fatalf("no-memo reason missing:\n%s", child.Turns[0].Prompt)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.Turns) != 1 {
		t.Fatalf("memo turn must not run: %d turns", len(parent.Turns))
	}
	if trace := f.readTrace(); strings.Count(trace, "app-server\n") != 1 {
		t.Fatalf("memo unexpectedly ran: %s", trace)
	}
}

func TestHandoffParentAgySkipsMemoAndChildAgyRuns(t *testing.T) {
	f := newFixture(t)
	socket, uiCmd, _ := f.ui()
	d := socket.draft("", "agy", "Parent task")
	socket.call("threads.send", d, "", nil)
	socket.thread(d.ID, "idle")
	parentID := d.ID

	// An agy parent skips the memo turn. The trace should show no new ACP run.
	_, diag, err := f.handoffOutput("handoff", parentID,
		"--provider", "codex", "--model", "m", "--effort", "high", "Next instruction")
	if err != nil {
		t.Fatalf("handoff failed: %v %s", err, diag)
	}
	childID := handoffChildID(t, diag)
	child := readThreadJSON(t, f, childID)
	if !strings.Contains(child.Turns[0].Prompt, "the parent session uses agy, which does not support automatic memos") {
		t.Fatalf("agy reason missing:\n%s", child.Turns[0].Prompt)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.Turns) != 1 {
		t.Fatalf("agy parent must not gain a memo turn: %d", len(parent.Turns))
	}
	if trace := f.readTrace(); strings.Count(trace, "acp\n") != 1 {
		t.Fatalf("agy was launched during handoff: %s", trace)
	}

	// The CLI starts the agy child through an ACP session.
	agyParent := runCompletedThread(t, f, "Codex task")
	body, diag, err := f.handoffOutput("handoff", agyParent,
		"--provider", "agy", "--model", "agy-model", "Next instruction")
	if err != nil {
		t.Fatalf("handoff to agy failed: %v %s", err, diag)
	}
	agyChildID := handoffChildID(t, diag)
	if !strings.Contains(body, "ACP answer") || !strings.Contains(diag, "session: "+agyChildID) {
		t.Fatalf("unexpected agy child answer: %q", body)
	}
	agyChild := readThreadJSON(t, f, agyChildID)
	if agyChild.Provider != "agy" || agyChild.Status != "idle" || len(agyChild.Turns) != 1 {
		t.Fatalf("agy child must have run over ACP: %+v", agyChild)
	}
	if agyChild.ProviderSessionID == nil || *agyChild.ProviderSessionID != "test-acp-session" {
		t.Fatalf("agy child session: %+v", agyChild.ProviderSessionID)
	}
	if !strings.Contains(agyChild.Turns[0].Prompt, "Handoff memo") {
		t.Fatalf("agy child package prompt: %q", agyChild.Turns[0].Prompt)
	}
	if agyChild.HandoffFrom != agyParent {
		t.Fatalf("agy child link: %q", agyChild.HandoffFrom)
	}
	// --json returns the completed thread as JSON.
	body, _, err = f.handoffOutput("handoff", agyParent, "--new",
		"--provider", "agy", "--model", "agy-model", "--json", "Try again")
	if err != nil {
		t.Fatalf("handoff to agy (json) failed: %v", err)
	}
	var secondThread domain.Thread
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &secondThread); err != nil {
		t.Fatalf("--json must return the executed thread: %q", body)
	}
	if secondThread.ID == agyChildID || secondThread.Provider != "agy" || secondThread.Status != "idle" {
		t.Fatalf("--json thread: %+v", secondThread)
	}
	// Closing the UI core stops the agy parent session.
	_ = socket.conn.Close()
	if err := waitForExit(t, uiCmd); err != nil {
		t.Fatalf("closing UI: %v", err)
	}
	// Expect one agy parent UI session and two CLI child runs.
	if trace := f.readTrace(); strings.Count(trace, "acp\n") != 3 {
		t.Fatalf("unexpected ACP launch count: %s", trace)
	}
}

func TestHandoffRejections(t *testing.T) {
	f := newFixture(t)
	parentID := runCompletedThread(t, f, "Parent task")

	cases := []struct {
		name    string
		args    []string
		message string
	}{
		{"same provider", []string{"handoff", parentID, "--provider", "codex", "--model", "m", "--effort", "high", "Instruction"}, "run --session"},
		{"missing model", []string{"handoff", parentID, "--provider", "pi", "--effort", "high", "Instruction"}, "--model"},
		{"invalid effort", []string{"handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "bogus", "Instruction"}, "--effort"},
		{"turns zero", []string{"handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "high", "--turns", "0", "Instruction"}, "--turns"},
		{"turns too many", []string{"handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "high", "--turns", "51", "Instruction"}, "--turns"},
		{"turns not numeric", []string{"handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "high", "--turns", "abc", "Instruction"}, "--turns"},
		{"empty instruction", []string{"handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "high", " "}, "next instruction"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			_, diag, err := f.handoffOutput(item.args...)
			if err == nil {
				t.Fatalf("accepted: %v", item.args)
			}
			if !strings.Contains(diag, item.message) {
				t.Fatalf("message %q missing: %s", item.message, diag)
			}
		})
	}

	// Reject threads that have never run.
	link := strings.TrimSpace(string(f.call("draft", "--provider", "codex", "Never run")))
	unexecuted := strings.TrimPrefix(link, "shiori://thread/")
	if _, diag, err := f.handoffOutput("handoff", unexecuted, "--provider", "pi", "--model", "m", "--effort", "high", "Instruction"); err == nil ||
		!strings.Contains(diag, "Specify a session that has already run") {
		t.Fatalf("unexecuted parent accepted: %v %s", err, diag)
	}

	// Reject a parent with an unsent draft.
	f.call("draft", "--session", parentID, "Unsent draft")
	if _, diag, err := f.handoffOutput("handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "high", "Instruction"); err == nil ||
		!strings.Contains(diag, "has an unsent draft") {
		t.Fatalf("parent with an unsent draft accepted: %v %s", err, diag)
	}

	// Reject a running parent. Set its history to running without creating a run record.
	running := runCompletedThread(t, f, "Another parent")
	f.call("draft", "--session", running, "Next draft")
	store, err := state.Open(filepath.Join(f.root, "state"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		generation, err := tx.DraftGeneration(running)
		if err != nil {
			return err
		}
		owner, err := runner.Identify(os.Getpid())
		if err != nil {
			return err
		}
		_, err = tx.StartCLI(running, generation, owner, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, diag, err := f.handoffOutput("handoff", running, "--provider", "pi", "--model", "m", "--effort", "high", "Instruction"); err == nil ||
		!strings.Contains(diag, "The parent session is running") {
		t.Fatalf("running parent accepted: %v %s", err, diag)
	}
}

func TestHandoffIdempotentNewCancelAndArgumentMismatch(t *testing.T) {
	f := newFixture(t)
	parentID := runCompletedThread(t, f, "Parent task")
	args := []string{"handoff", parentID, "--no-memo",
		"--provider", "pi", "--model", "m", "--effort", "high", "Instruction A"}

	_, firstDiag, err := f.handoffOutput(args...)
	if err != nil {
		t.Fatalf("first handoff failed: %v %s", err, firstDiag)
	}
	firstChild := handoffChildID(t, firstDiag)

	// Retrying succeeds without creating another child.
	body, diag, err := f.handoffOutput(args...)
	if err != nil {
		t.Fatalf("re-run failed: %v %s", err, diag)
	}
	if body != "" || !strings.Contains(diag, "Handoff already completed: "+firstChild) {
		t.Fatalf("unexpected already result: %q %s", body, diag)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.HandoffTo) != 1 {
		t.Fatalf("children duplicated: %+v", parent.HandoffTo)
	}
	if trace := f.readTrace(); strings.Count(trace, "--mode\n") != 1 {
		t.Fatalf("child re-ran on already: %s", trace)
	}

	// A completed handoff also reports completion if the retry supplies different arguments.
	changed := append(append([]string{}, args[:len(args)-1]...), "Instruction B")
	if _, diag, err := f.handoffOutput(changed...); err != nil ||
		!strings.Contains(diag, "Handoff already completed") {
		t.Fatalf("changed arguments after completion: %v %s", err, diag)
	}

	// --cancel requires a handoff in progress.
	if _, diag, err := f.handoffOutput("handoff", parentID, "--cancel"); err == nil ||
		!strings.Contains(diag, "No handoff is in progress to cancel") {
		t.Fatalf("cancel without a record succeeded: %v %s", err, diag)
	}

	// --new creates a second child.
	renewed := append(append([]string{}, args[:len(args)-1]...), "--new", "Instruction B")
	if _, diag, err := f.handoffOutput(renewed...); err != nil {
		t.Fatalf("--new failed: %v %s", err, diag)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.HandoffTo) != 2 || parent.HandoffTo[0] != firstChild {
		t.Fatalf("--new did not append: %+v", parent.HandoffTo)
	}

	// Write an interrupted record to verify retry handling and --cancel.
	handoffs := filepath.Join(f.root, "state", "local", "handoffs")
	record := map[string]any{"version": 1, "records": []any{map[string]any{
		"status": "memo_pending", "provider": "pi", "model": "other-model", "effort": "high",
		"turns": 5, "prompt": "Recorded instruction", "childThreadId": "pending-child-fixture",
		"at": "2026-01-01T00:00:00.000Z",
	}}}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(handoffs, parentID+".json"), append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if _, diag, err := f.handoffOutput(args...); err == nil || !strings.Contains(diag, "The arguments differ from the previous handoff") {
		t.Fatalf("mismatched restart accepted: %v %s", err, diag)
	}
	if _, diag, err := f.handoffOutput("handoff", parentID, "--cancel"); err != nil ||
		!strings.Contains(diag, "Handoff canceled") {
		t.Fatalf("cancel failed: %v %s", err, diag)
	}
	// Starting over works after cancellation. The manually written record replaced history, so only one child remains.
	if _, diag, err := f.handoffOutput(args...); err != nil {
		t.Fatalf("handoff after cancel failed: %v %s", err, diag)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.HandoffTo) != 1 || parent.HandoffTo[0] == firstChild {
		t.Fatalf("unexpected children after restart: %+v", parent.HandoffTo)
	}
}

type handoffReply struct {
	ID              string `json:"id"`
	MemoTurnID      string `json:"memoTurnId"`
	MemoFailed      bool   `json:"memoFailed"`
	DraftGeneration uint64 `json:"draftGeneration"`
}

func handoffSocketParams(parentID string) map[string]any {
	return map[string]any{"id": parentID, "provider": "pi", "model": "m", "effort": "high",
		"fast": false, "noMemo": false, "turns": 5, "newChild": false, "prompt": "Next instruction"}
}

func TestHandoffSocketSyncCancelStopAndConcurrency(t *testing.T) {
	f := newFixture(t)
	parentID := runCompletedThread(t, f, "Parent task")
	otherParent := runCompletedThread(t, f, "Another parent")

	socket, uiCmd, _ := f.ui()

	// The synchronous handler returns after the memo and leaves the child as a draft, including for codex and pi.
	id := socket.send("threads.handoff", handoffSocketParams(parentID), 1)
	reply := socket.receive()
	if reply.ID != id || reply.Error != nil {
		t.Fatalf("threads.handoff failed: %+v", reply.Error)
	}
	var result handoffReply
	if err := json.Unmarshal(reply.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.MemoTurnID == "" || result.DraftGeneration == 0 {
		t.Fatalf("unexpected response: %+v", result)
	}
	child := socket.thread(result.ID, "draft")
	if child.Provider != "pi" || child.HandoffFrom != parentID {
		t.Fatalf("unexpected child: %+v", child)
	}
	if child.Draft == nil || !strings.Contains(child.Draft.Prompt, "## 1. Handoff memo") {
		t.Fatalf("child draft misses the package: %+v", child.Draft)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.Turns) != 2 || parent.Turns[1].ID != result.MemoTurnID {
		t.Fatalf("memo turn not persisted: %+v", parent.Turns)
	}
	// The two parent runs and one memo run produce three starts. The pi child stays a draft.
	if trace := f.readTrace(); strings.Count(trace, "app-server\n") != 3 || strings.Contains(trace, "--mode") {
		t.Fatalf("unexpected launches (child must stay a draft): %s", trace)
	}

	// A repeat handoff returns a conflict.
	socket.call("threads.handoff", handoffSocketParams(parentID), "conflict", nil)

	// Canceling with no active handoff returns invalid_params.
	socket.call("threads.handoff", map[string]any{"id": parentID, "cancel": true}, "invalid_params", nil)

	// Cancel an interrupted handoff.
	handoffs := filepath.Join(f.root, "state", "local", "handoffs")
	record := map[string]any{"version": 1, "records": []any{map[string]any{
		"status": "memo_pending", "provider": "pi", "model": "m", "effort": "high",
		"turns": 5, "prompt": "Next instruction", "childThreadId": "pending-socket-fixture",
		"at": "2026-01-01T00:00:00.000Z",
	}}}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(handoffs, otherParent+".json"), append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	var cancelled handoffReply
	socket.call("threads.handoff", map[string]any{"id": otherParent, "cancel": true}, "", &cancelled)
	if cancelled.ID != otherParent {
		t.Fatalf("unexpected cancel response: %+v", cancelled)
	}

	_ = socket.conn.Close()
	if err := waitForExit(t, uiCmd); err != nil {
		t.Fatalf("closing UI: %v", err)
	}

	// Block the fake provider to keep the memo running while testing interruption and concurrent handoffs.
	os.Setenv("SHIORI_TEST_BLOCK_PROVIDER", "1")
	defer os.Unsetenv("SHIORI_TEST_BLOCK_PROVIDER")
	socket, uiCmd, _ = f.ui()
	blocked := socket.send("threads.handoff", handoffSocketParams(otherParent), 1)
	socket.thread(otherParent, "running")

	// A concurrent CLI handoff is rejected with a diagnostic.
	if _, diag, err := f.handoffOutput("handoff", otherParent,
		"--provider", "pi", "--model", "m", "--effort", "high", "Next instruction"); err == nil ||
		!strings.Contains(diag, "The handoff memo turn is running") {
		t.Fatalf("concurrent handoff accepted: %v %s", err, diag)
	}

	// Stopping the memo with threads.stop returns a conflict from the handoff.
	socket.call("threads.stop", map[string]string{"id": otherParent}, "", nil)
	reply = socket.receive()
	if reply.ID != blocked || reply.Error == nil || reply.Error.Code != "conflict" ||
		!strings.Contains(reply.Error.Message, "The handoff memo was interrupted") {
		t.Fatalf("unexpected stop reply: %+v", reply.Error)
	}
	socket.thread(otherParent, "stopped")

	// Retry to create a child package without the memo.
	var recovered handoffReply
	socket.call("threads.handoff", handoffSocketParams(otherParent), "", &recovered)
	if !recovered.MemoFailed || recovered.ID == "" {
		t.Fatalf("unexpected recovery response: %+v", recovered)
	}
	second := socket.thread(recovered.ID, "draft")
	if second.Draft == nil || !strings.Contains(second.Draft.Prompt, "memo turn ended with status stopped") {
		t.Fatalf("fallback package missing:\n%s", second.Draft.Prompt)
	}

	_ = socket.conn.Close()
	if err := waitForExit(t, uiCmd); err != nil {
		t.Fatalf("closing UI: %v", err)
	}
}
