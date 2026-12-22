package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
)

// runAgyOutput returns stdout and stderr from an agy CLI run.
func runAgyOutput(f fixture, args ...string) (string, string, error) {
	f.t.Helper()
	cmd := f.command(args...)
	var out, log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &log
	err := cmd.Run()
	return out.String(), log.String(), err
}

// waitForThreadStatus polls show --json until the thread has the requested status.
func waitForThreadStatus(t *testing.T, f fixture, id, status string) domain.Thread {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		thread := readThreadJSON(t, f, id)
		if thread.Status == status {
			return thread
		}
		if time.Now().After(deadline) {
			t.Fatalf("thread status = %s, want %s: %+v", thread.Status, status, thread)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestAgyCLIRunExecutesOverACP verifies that a foreground run --provider agy
// uses the same ACP session path as the UI and fires the webhook on completion.
func TestAgyCLIRunExecutesOverACP(t *testing.T) {
	f := newFixture(t)
	var webhookMu sync.Mutex
	var webhookPayload map[string]any
	server := webhookTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		webhookMu.Lock()
		webhookPayload = body
		webhookMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))

	out, diag, err := runAgyOutput(f, "run", "--provider", "agy", "--cwd", f.root,
		"--notify-webhook", server.URL, "hello agy")
	if err != nil {
		t.Fatalf("agy run failed: %v %s", err, diag)
	}
	if body := strings.TrimSpace(out); body != "ACP answer" {
		t.Fatalf("agy run body: %q", body)
	}
	if !strings.Contains(diag, "session: ") {
		t.Fatalf("stderr misses the thread line: %s", diag)
	}
	id := handoffChildID(t, diag)
	thread := readThreadJSON(t, f, id)
	if thread.Provider != "agy" || thread.Status != "idle" || len(thread.Turns) != 1 {
		t.Fatalf("unexpected agy thread: %+v", thread)
	}
	if thread.ProviderSessionID == nil || *thread.ProviderSessionID != "test-acp-session" {
		t.Fatalf("agy session: %+v", thread.ProviderSessionID)
	}
	if thread.Turns[0].Status != "completed" {
		t.Fatalf("turn status: %+v", thread.Turns[0])
	}
	trace := f.readTrace()
	if strings.Count(trace, "acp\n") != 1 || !strings.Contains(trace, "session/new\n") || !strings.Contains(trace, "session/prompt\n") {
		t.Fatalf("agy was not launched over ACP once: %s", trace)
	}

	// Continuing with --session restores the existing session via session/load.
	out, diag, err = runAgyOutput(f, "run", "--provider", "agy", "--session", id, "hello again")
	if err != nil {
		t.Fatalf("agy continuation failed: %v %s", err, diag)
	}
	if body := strings.TrimSpace(out); body != "ACP answer" {
		t.Fatalf("agy continuation body: %q", body)
	}
	thread = readThreadJSON(t, f, id)
	if thread.Status != "idle" || len(thread.Turns) != 2 {
		t.Fatalf("agy continuation thread: %+v", thread)
	}
	trace = f.readTrace()
	if strings.Count(trace, "acp\n") != 2 || !strings.Contains(trace, "session/load\n") {
		t.Fatalf("agy continuation did not reuse the session: %s", trace)
	}

	// The webhook fires once for the foreground run and once for the follow-up.
	deadline := time.Now().Add(5 * time.Second)
	for {
		webhookMu.Lock()
		payload := webhookPayload
		webhookMu.Unlock()
		if payload != nil || time.Now().After(deadline) {
			if payload == nil {
				t.Fatal("webhook was not delivered")
			}
			if payload["provider"] != "agy" || payload["sessionStatus"] != "idle" {
				t.Fatalf("webhook payload: %v", payload)
			}
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestAgyBackgroundRunAnswersPermissions verifies that shiori answer resolves
// permission requests from a background worker so the run can finish.
func TestAgyBackgroundRunAnswersPermissions(t *testing.T) {
	f := newFixture(t)
	var started struct {
		ThreadID string `json:"sessionId"`
		Status   string `json:"status"`
		Provider string `json:"provider"`
	}
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "agy", "--cwd", f.root, "permissions"), &started); err != nil {
		t.Fatal(err)
	}
	if started.Provider != "agy" || started.Status != "running" {
		t.Fatalf("background start: %+v", started)
	}
	checkAgyAnswers(t, f, started.ThreadID)
}

func startTestDaemon(t *testing.T, f fixture) (*socketapi.Client, *os.Process) {
	t.Helper()
	cmd := f.command("daemon")
	var log safeBuffer
	cmd.Stderr = &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	root := os.Getenv("SHIORI_STATE_DIR")
	deadline := time.Now().Add(10 * time.Second)
	for {
		client, err := socketapi.DialUI(t.Context(), root)
		if err != nil && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		if err != nil {
			t.Fatalf("dial daemon: %v %s", err, log.String())
		}
		t.Cleanup(func() { client.Close() })
		return client, cmd.Process
	}
}

func TestAgyDaemonRunAnswersPermissions(t *testing.T) {
	f := newFixture(t)
	client, _ := startTestDaemon(t, f)
	var draft testMutation
	if err := client.Call(t.Context(), "threads.createDraft", map[string]any{"cwd": f.root, "draft": map[string]string{"provider": "agy", "prompt": "permissions"}}, &draft); err != nil {
		t.Fatal(err)
	}
	if err := client.Call(t.Context(), "threads.send", draft, nil); err != nil {
		t.Fatal(err)
	}
	checkAgyAnswers(t, f, draft.ID)
}

func checkAgyAnswers(t *testing.T, f fixture, id string) {
	t.Helper()
	waiting := waitForBothPermissions(t, func() domain.Thread { return waitForThreadStatus(t, f, id, "waiting_permission") })
	turn := waiting.Turns[len(waiting.Turns)-1]
	// Provider request and option IDs are private; the card exposes fresh
	// opaque public IDs for both allow and deny options.
	allowOptions := map[string]string{}
	seen := map[string]bool{}
	for _, event := range turn.Events {
		if event["type"] != "permission" || event["decision"] != nil {
			continue
		}
		requestID, _ := event["requestId"].(string)
		if requestID == "p1" || requestID == "p2" {
			t.Fatalf("private provider ID leaked in permission card: %v", event)
		}
		options, _ := event["options"].([]any)
		allowOnce := 0
		rejectOnce := 0
		for _, raw := range options {
			option, _ := raw.(map[string]any)
			id, _ := option["optionId"].(string)
			kind, _ := option["kind"].(string)
			if kind == "allow_once" {
				allowOnce++
				allowOptions[requestID] = id
			}
			if kind == "reject_once" {
				rejectOnce++
			}
		}
		if allowOnce != 1 || rejectOnce != 1 || allowOptions[requestID] == "" || allowOptions[requestID] == "allow" {
			t.Fatalf("permission card must expose opaque allow and deny options: %v", event)
		}
		seen[requestID] = true
	}
	if len(seen) != 2 {
		t.Fatalf("permission requests missing: %v", seen)
	}
	for requestID, optionID := range allowOptions {
		f.call("answer", id, requestID, optionID)
		if _, _, err := runAgyOutput(f, "answer", id, requestID, optionID); err == nil {
			t.Fatal("duplicate answer accepted")
		}
	}
	final := waitForThreadStatus(t, f, id, "idle")
	last := final.Turns[len(final.Turns)-1]
	if last.Status != "completed" {
		t.Fatalf("turn did not complete: %+v", last)
	}
	decided := map[string]string{}
	for _, event := range last.Events {
		if event["type"] == "permission" {
			requestID, _ := event["requestId"].(string)
			decided[requestID], _ = event["decision"].(string)
		}
	}
	for requestID, optionID := range allowOptions {
		if decided[requestID] != optionID {
			t.Fatalf("permission decisions: %v", decided)
		}
	}
	if len(decided) != 2 {
		t.Fatalf("permission decisions incomplete: %v", decided)
	}
	trace := f.readTrace()
	if strings.Count(trace, "permission p1 selected allow") != 1 || strings.Count(trace, "permission p2 selected allow") != 1 {
		t.Fatalf("answers did not reach the ACP process: %s", trace)
	}
	if strings.Count(trace, "acp\n") != 1 {
		t.Fatalf("unexpected ACP launch count: %s", trace)
	}
}

// optionIDForKind returns the opaque public option ID of the requested kind
// from a permission card. Provider option IDs must never appear in the card.
func optionIDForKind(t *testing.T, event domain.Event, kind string) string {
	t.Helper()
	options, _ := event["options"].([]any)
	for _, raw := range options {
		option, _ := raw.(map[string]any)
		id, _ := option["optionId"].(string)
		if k, _ := option["kind"].(string); k == kind {
			if id == "" {
				t.Fatalf("missing opaque option ID: %v", event)
			}
			return id
		}
	}
	t.Fatalf("option %s missing: %v", kind, event)
	return ""
}

// The fake ACP server sends two separate requests. The first one already
// changes the thread status to waiting_permission.
func waitForBothPermissions(t *testing.T, read func() domain.Thread) domain.Thread {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for {
		thread := read()
		count := 0
		for _, e := range thread.Turns[len(thread.Turns)-1].Events {
			if e["type"] == "permission" && e["decision"] == nil {
				count++
			}
		}
		if count >= 2 {
			return thread
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d pending permission requests", count)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestCLIRunUsesDaemon(t *testing.T) {
	f := newFixture(t)
	hits := make(chan struct{}, 8)
	server := webhookTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits <- struct{}{}; w.WriteHeader(http.StatusNoContent) }))
	startTestDaemon(t, f)
	t.Setenv("SHIORI_AGY_BIN", f.root+"/missing")
	var start struct{ SessionID string }
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "agy", "--notify-webhook", server.URL, "--on-done", "echo done > hook.txt", "permissions"), &start); err != nil {
		t.Fatal(err)
	}
	checkAgyAnswers(t, f, start.SessionID)
	select {
	case <-hits:
	case <-time.After(5 * time.Second):
		t.Fatal("missing webhook")
	}
	out, diag, err := runAgyOutput(f, "run", "--session", start.SessionID, "continue")
	if err != nil || strings.TrimSpace(out) != "ACP answer" || strings.Contains(diag, "running directly") {
		t.Fatalf("continuation: %q %s %v", out, diag, err)
	}
	if data, err := os.ReadFile(f.root + "/hook.txt"); err != nil || string(data) != "done\n" {
		t.Fatalf("hook: %s %v", data, err)
	}
}

func TestRunDoesNotRetryAfterConnectionLoss(t *testing.T) {
	f := newFixture(t)
	f.call("status", "--json")
	listener, cleanup, err := socketapi.ListenUI(os.Getenv("SHIORI_STATE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			defer conn.Close()
			var b [128]byte
			_, _ = conn.Read(b[:])
		}
	}()
	_, diag, err := runAgyOutput(f, "run", "--provider", "agy", "once")
	if err == nil || !strings.Contains(diag, "check shiori show") || f.readTrace() != "" {
		t.Fatalf("unexpected retry: %s %v %s", diag, err, f.readTrace())
	}
}

func TestDaemonForegroundInterruption(t *testing.T) {
	for _, cause := range []string{"interrupt", "disconnect"} {
		t.Run(cause, func(t *testing.T) {
			f := newFixture(t)
			_, daemon := startTestDaemon(t, f)
			id := strings.TrimPrefix(strings.TrimSpace(string(f.call("draft", "--provider", "agy", "seed"))), "shiori://thread/")
			cmd := f.command("run", "--session", id, "permissions")
			var log safeBuffer
			cmd.Stderr = &log
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			waitForThreadStatus(t, f, id, "waiting_permission")
			if cause == "interrupt" {
				if err := cmd.Process.Signal(os.Interrupt); err != nil {
					t.Fatal(err)
				}
			} else if err := daemon.Kill(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("interrupted run succeeded")
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("CLI still waiting: %s", log.String())
			}
			if cause == "interrupt" {
				waitForThreadStatus(t, f, id, "stopped")
			} else if !strings.Contains(log.String(), "outcome unknown") {
				t.Fatalf("unexpected diagnostic: %s", log.String())
			}
		})
	}
}
