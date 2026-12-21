package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestRemoteQueueChecksTurnAndRevalidatesBeforeStart(t *testing.T) {
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.SaveProject("", domain.Project{Name: "test", Cwd: root})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRemoteDevices([]state.RemoteDevice{{ID: "device", TokenHash: "fixture", Scope: domain.RemoteExecute}}); err != nil {
		t.Fatal(err)
	}
	ui, err := NewUI(context.Background(), store, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	var thread domain.Thread
	var generation uint64
	var started state.Started
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, generation, err = tx.SaveUIDraft(state.DraftInput{Draft: domain.Draft{Provider: "codex", Prompt: "first"}, Cwd: root, PermissionMode: "sandbox_workspace_write"}, time.Now())
		if err != nil {
			return err
		}
		started, err = tx.StartUI(thread.ID, generation, ui.owner, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ui.active[thread.ID] = &uiRun{started: started}
	if _, err := ui.EnqueueRemote(thread.ID, "wrong-turn", "wrong", "device"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("wrong turn: %v", err)
	}
	msg, err := ui.EnqueueRemote(thread.ID, started.Run.TurnID, "next", "device")
	if err != nil || !msg.Remote {
		t.Fatalf("enqueue: %+v %v", msg, err)
	}
	t.Run("disabled provider audits both steer routes", func(t *testing.T) {
		previous := domain.DisabledProviders
		domain.DisabledProviders = []string{"codex"}
		defer func() { domain.DisabledProviders = previous }()
		for _, external := range []bool{false, true} {
			if external {
				delete(ui.active, thread.ID)
			}
			if _, err := ui.SteerQueued(t.Context(), thread.ID, msg.ID); !errors.Is(err, state.ErrRemoteForbidden) {
				t.Fatalf("external=%v: %v", external, err)
			}
		}
		data, err := os.ReadFile(store.RemoteAudit().Path)
		if err != nil || strings.Count(string(data), "queue.steer") != 2 {
			t.Fatalf("expected two audited steer denials, got %s %v", data, err)
		}
		ui.active[thread.ID] = &uiRun{started: started}
	})
	if err := store.Update(func(tx *state.Tx) error {
		_, err := tx.RemoveProject(project.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ui.EnqueueRemote(thread.ID, started.Run.TurnID, "denied", "device"); !errors.Is(err, state.ErrRemoteForbidden) {
		t.Fatalf("revoked enqueue: %v", err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(thread.ID, started.Run.ID, nil, nil, &state.End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	delete(ui.active, thread.ID)
	ui.drainQueue(thread.ID)
	if ui.active[thread.ID] != nil {
		t.Fatal("revoked queue started automatically")
	}
	err = store.Update(func(tx *state.Tx) error { _, _, err := tx.StartNextQueued(thread.ID, ui.owner, time.Now()); return err })
	if !errors.Is(err, state.ErrRemoteForbidden) {
		t.Fatalf("revoked start: %v", err)
	}
	if err := store.Read(func(tx *state.Tx) error {
		got, err := tx.Get(thread.ID, nil)
		if err == nil && (got.Running() || len(got.QueuedMessages) != 1 || got.QueuedMessages[0].ID != msg.ID) {
			t.Fatalf("queue changed: %+v", got)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	again, err := store.SaveProject("", domain.Project{Name: "test", Cwd: root})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRemoteProjectExecution(again.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		_, _, err := tx.SaveUIDraft(state.DraftInput{ID: thread.ID, Draft: domain.Draft{
			Provider: "codex", Prompt: "unsent Mac draft", Attachments: []domain.Attachment{{Text: "keep"}},
		}}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		next, ok, err := tx.StartNextQueued(thread.ID, ui.owner, time.Now())
		if err == nil && (!ok || next.Prompt != "next") {
			t.Fatalf("start: %+v %v", next, ok)
		}
		if err == nil && (next.Thread.Draft == nil || next.Thread.Draft.Prompt != "unsent Mac draft" || len(next.Thread.Draft.Attachments) != 1) {
			t.Fatalf("starting the remote queue lost the existing draft: %+v", next.Thread.Draft)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "_provider-child" {
		if err := runner.ProviderChild(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func setupFakePi(t *testing.T, gatePath string) {
	t.Helper()
	binDir := t.TempDir()
	script := `#!/bin/sh
if [ -n "` + gatePath + `" ]; then
  while [ ! -f "` + gatePath + `" ]; do
    sleep 0.02
  done
fi
cat >/dev/null
exit 0
`
	piPath := filepath.Join(binDir, "pi")
	if err := os.WriteFile(piPath, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func waitForThread(t *testing.T, store *state.Store, id string, cond func(domain.Thread) bool) domain.Thread {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var thread domain.Thread
		if err := store.Read(func(tx *state.Tx) error {
			var err error
			thread, err = tx.Get(id, nil)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if cond(thread) {
			return thread
		}
		time.Sleep(20 * time.Millisecond)
	}
	var last domain.Thread
	_ = store.Read(func(tx *state.Tx) error {
		last, _ = tx.Get(id, nil)
		return nil
	})
	t.Fatalf("condition not met before timeout; status=%s turns=%d queued=%d err=%q", last.Status, len(last.Turns), len(last.QueuedMessages), last.Error)
	return last
}

func TestUIQueueAutoDrainsOnIdle(t *testing.T) {
	root := t.TempDir()
	gate := filepath.Join(root, "release")
	setupFakePi(t, gate)

	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ui, err := NewUI(context.Background(), store, func(err error) { t.Logf("warn: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()

	var thread domain.Thread
	var gen uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, gen, err = tx.SaveUIDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "pi", Prompt: "turn-1"},
			Cwd:   root,
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := ui.Send(thread.ID, gen); err != nil {
		t.Fatal(err)
	}

	// Queue two items while the first turn is running.
	if _, turnID, err := ui.Enqueue(thread.ID, "turn-2", nil); err != nil || turnID != "" {
		t.Fatalf("expected queued without immediate start, turnID=%q err=%v", turnID, err)
	}
	if _, turnID, err := ui.Enqueue(thread.ID, "turn-3", nil); err != nil || turnID != "" {
		t.Fatalf("expected queued without immediate start, turnID=%q err=%v", turnID, err)
	}

	// Open the gate and let turns 1, 2, and 3 finish in order.
	if err := os.WriteFile(gate, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}

	final := waitForThread(t, store, thread.ID, func(th domain.Thread) bool {
		return th.Status == "idle" && len(th.Turns) == 3 && len(th.QueuedMessages) == 0
	})
	if final.Turns[0].Prompt != "turn-1" || final.Turns[1].Prompt != "turn-2" || final.Turns[2].Prompt != "turn-3" {
		t.Fatalf("unexpected turn prompts: %+v", final.Turns)
	}
}

func TestUIQueuePausesOnStopAndResumesWithSendQueued(t *testing.T) {
	root := t.TempDir()
	gate := filepath.Join(root, "release")
	setupFakePi(t, gate)

	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ui, err := NewUI(context.Background(), store, func(err error) { t.Logf("warn: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()

	var thread domain.Thread
	var gen uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, gen, err = tx.SaveUIDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "pi", Prompt: "turn-1"},
			Cwd:   root,
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := ui.Send(thread.ID, gen); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ui.Enqueue(thread.ID, "turn-2", nil); err != nil {
		t.Fatal(err)
	}

	// Stopping the turn pauses automatic dispatch and leaves the queue intact.
	if err := ui.Stop(thread.ID); err != nil {
		t.Fatal(err)
	}
	stopped := waitForThread(t, store, thread.ID, func(th domain.Thread) bool {
		return th.Status == "stopped"
	})
	if len(stopped.QueuedMessages) != 1 || stopped.QueuedMessages[0].Prompt != "turn-2" {
		t.Fatalf("expected queued message preserved on stop: %+v", stopped.QueuedMessages)
	}

	// Open the gate and call SendQueued to run the second turn.
	if err := os.WriteFile(gate, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ui.SendQueued(thread.ID); err != nil {
		t.Fatal(err)
	}
	final := waitForThread(t, store, thread.ID, func(th domain.Thread) bool {
		return th.Status == "idle" && len(th.Turns) == 2 && len(th.QueuedMessages) == 0
	})
	if final.Turns[1].Prompt != "turn-2" {
		t.Fatalf("unexpected resumed prompt: %q", final.Turns[1].Prompt)
	}
}

func setupFakeCodexAppServer(t *testing.T, steerLogPath, releasePath string) {
	t.Helper()
	setupCodexFixture(t, "TestQueueCodexProcess", steerLogPath, releasePath)
}

func setupCodexFixture(t *testing.T, testName, first, second string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "codex")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run='^%s$' -- %q %q\n", exe, testName, first, second)
	if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CODEX_BIN", bin)
}

func TestQueueCodexProcess(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 {
		t.Skip("fixture process")
	}
	steerLog, release := args[0], args[1]
	in := json.NewDecoder(os.Stdin)
	emit := func(format string, args ...any) { fmt.Fprintf(os.Stdout, format+"\n", args...) }
	counter := 0
	for {
		var req struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
		}
		if in.Decode(&req) != nil {
			os.Exit(0)
		}
		var params struct{ ThreadID, ExpectedTurnID string }
		if req.Params != nil {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				panic(err)
			}
		}
		switch req.Method {
		case "initialize":
			emit(`{"id":%s,"result":{}}`, req.ID)
		case "thread/start", "thread/resume":
			if params.ThreadID == "" {
				params.ThreadID = "codex-session-1"
			}
			emit(`{"id":%s,"result":{"thread":{"id":%q}}}`, req.ID, params.ThreadID)
		case "turn/start":
			counter++
			turn := fmt.Sprintf("codex-turn-%d", counter)
			emit(`{"id":%s,"result":{"turn":{"id":%q}}}`, req.ID, turn)
			emit(`{"method":"turn/started","params":{"threadId":%q,"turn":{"id":%q}}}`, params.ThreadID, turn)
			emit(`{"method":"item/agentMessage/delta","params":{"threadId":%q,"itemId":"msg-before-%d","delta":"before-steer"}}`, params.ThreadID, counter)
			complete := func() {
				emit(`{"method":"turn/completed","params":{"threadId":%q,"turn":{"id":%q,"status":"completed"}}}`, params.ThreadID, turn)
			}
			if _, err := os.Stat(release); counter == 1 && os.IsNotExist(err) {
				go func() {
					for {
						if _, err := os.Stat(release); !os.IsNotExist(err) {
							break
						}
						time.Sleep(20 * time.Millisecond)
					}
					emit(`{"method":"item/agentMessage/delta","params":{"threadId":%q,"itemId":"msg-after-1","delta":"after-steer"}}`, params.ThreadID)
					complete()
				}()
			} else {
				complete()
			}
		case "turn/steer":
			f, err := os.OpenFile(steerLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				panic(err)
			}
			if err := json.NewEncoder(f).Encode(req.Params); err != nil {
				panic(err)
			}
			f.Close()
			emit(`{"id":%s,"result":{"turnId":%q}}`, req.ID, params.ExpectedTurnID)
		}
	}
}

func TestUIQueueSteerCodexInActiveTurn(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-steer-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	steerLog := filepath.Join(root, "steers.jsonl")
	release := filepath.Join(root, "release")
	setupFakeCodexAppServer(t, steerLog, release)

	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ui, err := NewUI(context.Background(), store, func(err error) { t.Logf("warn: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()

	var thread domain.Thread
	var gen uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, gen, err = tx.SaveUIDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "codex", Prompt: "initial-turn"},
			Cwd:   root,
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	turn1ID, err := ui.Send(thread.ID, gen)
	if err != nil {
		t.Fatal(err)
	}

	// Wait for the first turn to start and persist its session ID.
	waitForThread(t, store, thread.ID, func(th domain.Thread) bool {
		return th.Status == "running" && th.ProviderSessionID != nil
	})

	q1, _, err := ui.Enqueue(thread.ID, "after-turn-msg", nil)
	if err != nil {
		t.Fatal(err)
	}
	q2, _, err := ui.Enqueue(thread.ID, "steer-now-msg", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Apply the second queued item to the active turn via turn/steer.
	res, err := ui.SteerQueued(context.Background(), thread.ID, q2.ID)
	if err != nil {
		t.Fatalf("SteerQueued failed: %v", err)
	}
	if res.Mode != "steer" || res.TurnID != turn1ID {
		t.Fatalf("unexpected steer result: %+v (want mode=steer turn=%s)", res, turn1ID)
	}

	// Only the first item remains queued, and the first turn records the steer event.
	mid := waitForThread(t, store, thread.ID, func(th domain.Thread) bool {
		return len(th.QueuedMessages) == 1 && th.QueuedMessages[0].ID == q1.ID
	})
	if len(mid.Turns) != 1 {
		t.Fatalf("expected still in turn 1, got %d turns", len(mid.Turns))
	}
	foundSteer := false
	for _, ev := range mid.Turns[0].Events {
		if ev["type"] == "raw" && ev["subtype"] == "steer" && ev["prompt"] == "steer-now-msg" {
			foundSteer = true
		}
	}
	if !foundSteer {
		t.Fatalf("expected steer event recorded in turn 1, got %#v", mid.Turns[0].Events)
	}

	// Finish the first turn so the remaining item starts automatically as turn 2.
	if err := os.WriteFile(release, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	final := waitForThread(t, store, thread.ID, func(th domain.Thread) bool {
		return th.Status == "idle" && len(th.Turns) == 2 && len(th.QueuedMessages) == 0
	})
	if final.Turns[1].Prompt != "after-turn-msg" {
		t.Fatalf("unexpected turn 2 prompt: %q", final.Turns[1].Prompt)
	}
	logged, err := os.ReadFile(steerLog)
	if err != nil || len(logged) == 0 {
		t.Fatalf("expected turn/steer RPC to be logged, err=%v data=%q", err, string(logged))
	}
}

func TestUIQueueSteerNonCodexInterruptsAndStartsSelected(t *testing.T) {
	root := t.TempDir()
	gate := filepath.Join(root, "release")
	setupFakePi(t, gate)

	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ui, err := NewUI(context.Background(), store, func(err error) { t.Logf("warn: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()

	var thread domain.Thread
	var gen uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, gen, err = tx.SaveUIDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "pi", Prompt: "turn-1"},
			Cwd:   root,
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := ui.Send(thread.ID, gen); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ui.Enqueue(thread.ID, "queued-1", nil); err != nil {
		t.Fatal(err)
	}
	q2, _, err := ui.Enqueue(thread.ID, "queued-2", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Applying the second item now interrupts turn 1 and starts queued-2 as turn 2.
	res, err := ui.SteerQueued(context.Background(), thread.ID, q2.ID)
	if err != nil {
		t.Fatalf("SteerQueued failed: %v", err)
	}
	if res.Mode != "interrupt" || res.TurnID == "" {
		t.Fatalf("unexpected steer result: %+v", res)
	}

	// Open the gate so queued-2 finishes as turn 2 and queued-1 finishes as turn 3.
	if err := os.WriteFile(gate, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	final := waitForThread(t, store, thread.ID, func(th domain.Thread) bool {
		return th.Status == "idle" && len(th.Turns) == 3 && len(th.QueuedMessages) == 0
	})
	if final.Turns[0].Status != "stopped" {
		t.Fatalf("expected turn 1 stopped, got %q", final.Turns[0].Status)
	}
	if final.Turns[1].Prompt != "queued-2" || final.Turns[2].Prompt != "queued-1" {
		t.Fatalf("unexpected turn prompts: %q, %q", final.Turns[1].Prompt, final.Turns[2].Prompt)
	}
}

func TestExternalCodexSteersQueuedAndAutomaticallyReportsResults(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-ext-steer-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	logPath, release := filepath.Join(root, "steers"), filepath.Join(root, "release")
	setupFakeCodexAppServer(t, logPath, release)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ui, err := NewUI(context.Background(), store, func(err error) { t.Log(err) })
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	var thread domain.Thread
	var gen uint64
	if err := store.Update(func(tx *state.Tx) error {
		var e error
		thread, gen, e = tx.SaveUIDraft(state.DraftInput{Draft: domain.Draft{Provider: "codex", Prompt: "initial"}, Cwd: root}, time.Now())
		return e
	}); err != nil {
		t.Fatal(err)
	}
	started, err := StartCLI(store, thread.ID, gen)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := ExecuteStartedCLI(ctx, store, started, nil, func(err error) { t.Log(err) }); done <- e }()
	defer func() { cancel(); <-done }()
	waitForThread(t, store, thread.ID, func(th domain.Thread) bool { return th.ProviderSessionID != nil })
	regular, _, err := ui.Enqueue(thread.ID, "ordinary", nil)
	if err != nil {
		t.Fatal(err)
	}
	manual, _, err := ui.Enqueue(thread.ID, "manual", nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ui.SteerQueued(context.Background(), thread.ID, manual.ID)
	if err != nil || result.Mode != "steer" || result.TurnID != started.Run.TurnID {
		t.Fatalf("external steer: %+v %v", result, err)
	}
	// Write the same queue format used for a completed child, behind the normal item.
	queuePath := filepath.Join(root, "local", "queues", thread.ID+".json")
	if err := store.Update(func(_ *state.Tx) error {
		data, err := os.ReadFile(queuePath)
		if err != nil {
			return err
		}
		var queue struct {
			Version  int                    `json:"version"`
			Messages []domain.QueuedMessage `json:"messages"`
		}
		if err = json.Unmarshal(data, &queue); err != nil {
			return err
		}
		queue.Messages = append(queue.Messages, domain.QueuedMessage{ID: "subagent-result-test", Prompt: "child result", CreatedAt: domain.Timestamp(time.Now())})
		data, err = json.Marshal(queue)
		if err != nil {
			return err
		}
		return os.WriteFile(queuePath, data, 0600)
	}); err != nil {
		t.Fatal(err)
	}
	current := waitForThread(t, store, thread.ID, func(th domain.Thread) bool {
		return len(th.QueuedMessages) == 1 && th.QueuedMessages[0].ID == regular.ID && len(th.Turns[0].Events) > 1
	})
	found := false
	for _, ev := range current.Turns[0].Events {
		if ev["queueMessageId"] == "subagent-result-test" {
			found = true
		}
	}
	if !found {
		t.Fatalf("automatic result not recorded: %#v", current.Turns[0].Events)
	}
	if err := os.WriteFile(release, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
}
