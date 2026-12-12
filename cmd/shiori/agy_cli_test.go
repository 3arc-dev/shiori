package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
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
	if !strings.Contains(diag, "thread: ") {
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

	// Continuing with --thread restores the existing session via session/load.
	out, diag, err = runAgyOutput(f, "run", "--provider", "agy", "--thread", id, "hello again")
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
			if payload["provider"] != "agy" || payload["threadStatus"] != "idle" {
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
		ThreadID string `json:"threadId"`
		Status   string `json:"status"`
		Provider string `json:"provider"`
	}
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "agy", "--cwd", f.root, "permissions"), &started); err != nil {
		t.Fatal(err)
	}
	if started.Provider != "agy" || started.Status != "running" {
		t.Fatalf("background start: %+v", started)
	}
	waiting := waitForThreadStatus(t, f, started.ThreadID, "waiting_permission")
	turn := waiting.Turns[len(waiting.Turns)-1]
	// Provider request and option IDs are private; the card only exposes fresh
	// opaque public IDs. Requests without a recognized shell command are masked
	// and deny-only: the safe deny option is the single answerable choice.
	denyOptions := map[string]string{}
	seen := map[string]bool{}
	for _, event := range turn.Events {
		if event["type"] != "permission" || event["decision"] != nil {
			continue
		}
		requestID, _ := event["requestId"].(string)
		if requestID == "p1" || requestID == "p2" {
			t.Fatalf("private provider ID leaked in permission card: %v", event)
		}
		if event["masked"] != true {
			t.Fatalf("unrecognized request must be masked: %v", event)
		}
		options, _ := event["options"].([]any)
		rejectOnce := 0
		for _, raw := range options {
			option, _ := raw.(map[string]any)
			id, _ := option["optionId"].(string)
			kind, _ := option["kind"].(string)
			if kind == "allow_once" || kind == "allow_always" {
				t.Fatalf("masked permission card must not expose allow options: %v", event)
			}
			if kind == "reject_once" {
				rejectOnce++
				denyOptions[requestID] = id
			}
		}
		if rejectOnce != 1 || denyOptions[requestID] == "" || denyOptions[requestID] == "reject" {
			t.Fatalf("masked permission card must expose exactly one opaque deny option: %v", event)
		}
		seen[requestID] = true
	}
	if len(seen) != 2 {
		t.Fatalf("permission requests missing: %v", seen)
	}
	for requestID, optionID := range denyOptions {
		f.call("answer", started.ThreadID, requestID, optionID)
	}
	final := waitForThreadStatus(t, f, started.ThreadID, "idle")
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
	for requestID, optionID := range denyOptions {
		if decided[requestID] != optionID {
			t.Fatalf("permission decisions: %v", decided)
		}
	}
	if len(decided) != 2 {
		t.Fatalf("permission decisions incomplete: %v", decided)
	}
	trace := f.readTrace()
	if !strings.Contains(trace, "permission p1 selected reject") || !strings.Contains(trace, "permission p2 selected reject") {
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
