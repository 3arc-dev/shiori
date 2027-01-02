package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func TestEnqueueAcknowledgesMessageWhenAutoStartFails(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	var thread domain.Thread
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, _, err = tx.SaveUIDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "codex", Prompt: "first"}, Cwd: cwd,
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ui, err := app.NewUI(context.Background(), store, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	// A missing working directory prevents starting the turn after queue persistence.
	if err := os.Remove(cwd); err != nil {
		t.Fatal(err)
	}
	methods := (&commandLine{store: store}).uiMethods(ui, func(error) {})
	params, _ := json.Marshal(map[string]string{"id": thread.ID, "prompt": "next"})
	result, rpcErr := methods["threads.enqueue"](context.Background(), params)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	data, err := json.Marshal(result)
	var reply struct{ MessageID, StartError, TurnID string }
	if err != nil || json.Unmarshal(data, &reply) != nil || reply.MessageID == "" || reply.StartError == "" || reply.TurnID != "" {
		t.Fatalf("unexpected enqueue response %s (%v)", data, err)
	}
}

func TestExecutionForQueuedSteer(t *testing.T) {
	thread := domain.Thread{ID: "thread", Status: "running", Provider: "claude", Turns: []domain.Turn{{ID: "turn"}}}
	for _, daemon := range []bool{false, true} {
		for _, tc := range []struct {
			name   string
			thread domain.Thread
			active map[string]string
			want   bool
		}{
			{"ui non-codex", thread, map[string]string{"thread": "turn"}, true},
			{"external non-codex", thread, nil, false},
			{"external codex", domain.Thread{ID: "thread", Status: "waiting_permission", Provider: "codex", Turns: thread.Turns}, nil, true},
			{"read-only", domain.Thread{ID: "thread", Status: "running", Provider: "codex", Turns: thread.Turns, ReadOnly: true}, nil, false},
			{"idle", domain.Thread{ID: "thread", Status: "idle", Provider: "codex", Turns: thread.Turns}, nil, false},
		} {
			t.Run(fmt.Sprintf("daemon=%v/%s", daemon, tc.name), func(t *testing.T) {
				got := executionFor(tc.thread, tc.active, true, daemon)
				if got.CanSteerQueued == nil || *got.CanSteerQueued != tc.want {
					t.Fatalf("CanSteerQueued = %v, want %v", got.CanSteerQueued, tc.want)
				}
				if !daemon && (got.ExecutionOwner != "" || got.CanStop != nil || got.CanAnswerPermission != nil) {
					t.Fatalf("non-daemon UI leaked daemon fields: %+v", got)
				}
			})
		}
	}
	if got := executionFor(thread, nil, false, false); got.CanSteerQueued != nil {
		t.Fatalf("read-only server advertised capability: %v", *got.CanSteerQueued)
	}
}

func TestThreadActivityUsesToolStartAndCompletionTimes(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	var started state.Started
	var id string
	err = store.Update(func(tx *state.Tx) error {
		draft, generation, err := tx.SaveDraft(state.DraftInput{
			Cwd: t.TempDir(), Draft: domain.Draft{Provider: "pi", Prompt: "search"},
		}, now)
		if err == nil {
			id = draft.ID
			started, err = tx.StartCLI(id, generation, owner, now)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	save := func(at time.Time, event state.Event) {
		t.Helper()
		err := store.Update(func(tx *state.Tx) error {
			return tx.SaveOutput(id, started.Run.ID, []state.Event{event}, nil, nil, at)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	methods := (&commandLine{store: store}).readMethods(nil, func(err error) { t.Error(err) })
	read := func(method string, params json.RawMessage, dst any) {
		t.Helper()
		result, rpcErr := methods[method](context.Background(), params)
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, dst); err != nil {
			t.Fatal(err)
		}
	}

	toolStart := now.Add(time.Second)
	save(toolStart, state.Event{ID: "search", Value: domain.Event{
		"type": "tool", "name": "bash", "status": "running", "startedAt": domain.Timestamp(toolStart),
		"input": map[string]any{"command": "find ~ -name report"}, "output": "still searching",
	}})
	var active []struct {
		RunningTools      []domain.Event `json:"runningTools"`
		FinishedTurnCount *int           `json:"finishedTurnCount"`
	}
	read("threads.list", nil, &active)
	if len(active) != 1 || len(active[0].RunningTools) != 1 {
		t.Fatalf("unexpected running summary: %#v", active)
	}
	if count := active[0].FinishedTurnCount; count == nil || *count != 0 {
		t.Fatalf("running turn counted as finished: %v", count)
	}
	tool := active[0].RunningTools[0]
	if tool["startedAt"] != domain.Timestamp(toolStart) || tool["output"] != nil ||
		tool["input"].(map[string]any)["command"] != "find ~ -name report" {
		t.Fatalf("unexpected tool: %#v", tool)
	}

	finished := toolStart.Add(75 * time.Minute)
	save(finished, state.Event{ID: "search", Value: domain.Event{"type": "tool", "name": "bash", "status": "completed"}})
	save(finished.Add(time.Second), state.Event{ID: "thought", Value: domain.Event{"type": "thought", "text": "checking results"}})

	var list []struct {
		ThinkingSince string         `json:"thinkingSince"`
		RunningTools  []domain.Event `json:"runningTools"`
	}
	read("threads.list", nil, &list)
	var detail threadDetails
	read("threads.get", json.RawMessage(`{"id":"`+id+`"}`), &detail)
	if len(list) != 1 || len(list[0].RunningTools) != 0 ||
		list[0].ThinkingSince != domain.Timestamp(finished) || detail.ThinkingSince != domain.Timestamp(finished) {
		t.Fatalf("thinking should start at tool completion: list=%+v detail=%s", list, detail.ThinkingSince)
	}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(id, started.Run.ID, nil, nil, &state.End{
			TurnID: started.Run.TurnID, Status: "completed",
		}, finished.Add(2*time.Second))
	}); err != nil {
		t.Fatal(err)
	}
	active = nil
	read("threads.list", nil, &active)
	if len(active) != 1 || active[0].FinishedTurnCount == nil || *active[0].FinishedTurnCount != 1 {
		t.Fatalf("completed turn missing from summary: %+v", active)
	}
}

func TestThreadGetRecentTurns(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-recent-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	var id, last string
	for i := 0; i < 3; i++ {
		now := time.Now().Add(time.Duration(i) * time.Minute)
		err = store.Update(func(tx *state.Tx) error {
			draft, generation, err := tx.SaveDraft(state.DraftInput{ID: id, Cwd: cwd, Draft: domain.Draft{Provider: "pi", Prompt: "next"}}, now)
			if err != nil {
				return err
			}
			id = draft.ID
			started, err := tx.StartCLI(id, generation, owner, now)
			if err != nil {
				return err
			}
			last = started.Run.TurnID
			if i == 2 {
				return nil
			}
			return tx.SaveOutput(id, started.Run.ID, nil, nil, &state.End{TurnID: last, Status: "completed"}, now.Add(time.Second))
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// Exercise both optional fields through the same Connect route as the desktop app.
	listener, cleanup, err := socketapi.ListenUI(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	methods := (&commandLine{store: store}).readMethods(nil, func(err error) { t.Error(err) })
	go func() { done <- socketapi.ServeNamed(ctx, listener, methods, wire.UI) }()
	defer func() { cancel(); <-done }()
	client, err := socketapi.DialUI(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var recent, full threadDetails
	if err := client.Call(ctx, "threads.get", map[string]any{"id": id, "turnLimit": 1}, &recent); err != nil {
		t.Fatal(err)
	}
	if len(recent.Turns) != 1 || recent.Turns[0].ID != last || recent.FinishedTurnCount == nil || *recent.FinishedTurnCount != 2 {
		t.Fatalf("expected only the running turn and a total of two finished turns, got %+v", recent)
	}
	if err := client.Call(ctx, "threads.get", map[string]string{"id": id}, &full); err != nil {
		t.Fatal(err)
	}
	if len(full.Turns) != 3 || full.FinishedTurnCount != nil {
		t.Fatalf("expected full history without a separate count, got %+v", full)
	}
}

func TestFreshRootWarningIsPrintedOnceAndSuppressedAfterMigrate(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	t.Setenv("SHIORI_STATE_DIR", stateDir)
	run := func(args ...string) (string, string, error) {
		var out, diag bytes.Buffer
		err := Run(context.Background(), args, strings.NewReader(""), &out, &diag)
		return out.String(), diag.String(), err
	}
	out, diag, err := run("list", "--json")
	if err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("fresh list should still return []: %q %v %s", out, err, diag)
	}
	if !strings.Contains(diag, "Created a new state directory: "+stateDir) {
		t.Fatalf("first open should warn about the fresh root: %s", diag)
	}
	_, diag, err = run("list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(diag, "Created a new state directory") {
		t.Fatalf("second open must not warn again: %s", diag)
	}

	// migrate --to creates a complete root, so opening it later never warns.
	from := t.TempDir()
	cwd := t.TempDir()
	legacy := domain.Thread{ID: "legacy-thread-1", Title: "Source thread", Provider: "codex",
		Cwd: cwd, CreatedAt: "2026-01-01T00:00:00.000Z", UpdatedAt: "2026-01-01T00:05:00.000Z",
		Status: "idle", PermissionMode: "read_only", Turns: []domain.Turn{}}
	data, marshalErr := json.Marshal(legacy)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if err := os.MkdirAll(filepath.Join(from, "threads"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "threads", legacy.ID+".json"), append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(base, "migrated")
	_, diag, err = run("migrate", "--from", from, "--to", to)
	if err != nil {
		t.Fatalf("migrate failed: %v %s", err, diag)
	}
	if strings.Contains(diag, "Created a new state directory") {
		t.Fatalf("migrate must not emit the fresh-root warning: %s", diag)
	}
	t.Setenv("SHIORI_STATE_DIR", to)
	out, diag, err = run("list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, legacy.ID) {
		t.Fatalf("migrated thread is missing from list: %s", out)
	}
	if strings.Contains(diag, "Created a new state directory") {
		t.Fatalf("opening a migrated root must not warn: %s", diag)
	}
}

func TestOpenReturnsReconciliationError(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	if _, err := state.Open(root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "local", "runs"), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if err := Run(context.Background(), []string{"list"}, strings.NewReader(""), &out, &diag); err == nil {
		t.Fatal("expected reconciliation error")
	}
}

func TestDraftSuggestNext(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	var out bytes.Buffer
	draft := func(args ...string) string {
		t.Helper()
		out.Reset()
		if err := Run(context.Background(), append([]string{"draft", "prompt"}, args...), nil, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		return strings.TrimPrefix(strings.TrimSpace(out.String()), "shiori://thread/")
	}
	id := draft("--provider", "codex", "--cwd", t.TempDir())
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		if err := store.Read(func(tx *state.Tx) error {
			next, err := tx.SuggestNext(id)
			if err != nil {
				return err
			}
			got, _ := json.Marshal(next)
			if string(got) != want {
				t.Fatalf("suggestNext = %s, want %s", got, want)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check("null")
	draft("--session", id, "--no-suggest-next")
	check("false")
	draft("--session", id)
	check("false")
	draft("--session", id, "--suggest-next")
	check("true")
}

func TestAgyIsDisabledForEveryCLIEntry(t *testing.T) {
	// Disable agy explicitly for this test.
	previous := domain.DisabledProviders
	domain.DisabledProviders = []string{"agy"}
	t.Cleanup(func() { domain.DisabledProviders = previous })
	root := t.TempDir()
	marker := filepath.Join(root, "started")
	bin := filepath.Join(root, "fake-agy")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf started > \"$SHIORI_TEST_MARKER\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("SHIORI_AGY_BIN", bin)
	t.Setenv("SHIORI_TEST_MARKER", marker)
	var out, diag bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		diag.Reset()
		return Run(context.Background(), args, strings.NewReader(""), &out, &diag)
	}
	for _, args := range [][]string{
		{"draft", "--provider=agy", "--cwd", root, "draft"},
		{"run", "--provider=agy", "--cwd", root, "run"},
		{"run", "-b", "--json", "--provider=agy", "--cwd", root, "worker"},
	} {
		err := run(args...)
		if err == nil || !strings.Contains(err.Error(), "agy is currently disabled") {
			t.Fatalf("expected disabled rejection for %v, got %v", args, err)
		}
	}
	if err := run("_provider-child", "agy"); err == nil {
		t.Fatal("internal child accepted agy")
	}
	if err := run("_agy-child"); err == nil || !strings.Contains(err.Error(), "agy is currently disabled") {
		t.Fatalf("expected disabled rejection for the ACP child, got %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("agy marker exists or could not be checked: %v", err)
	}
}

func TestSpawnWorkerAckTimeoutReportsThreadIDAndStopsWorker(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "terminated")
	script := filepath.Join(root, "slow-worker")
	body := "#!/bin/sh\npid=\ntrap 'printf term > \"$SHIORI_TEST_TERM\"; [ -n \"$pid\" ] && kill \"$pid\" 2>/dev/null; exit 0' TERM\n/bin/sleep 5 &\npid=$!\nwait $pid\n"
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_TEST_TERM", marker)
	id := "11111111-1111-4111-8111-111111111111"
	err := spawnWorkerCommand(workerJob{ID: id, Generation: 1}, script, nil, 250*time.Millisecond)
	if err == nil {
		t.Fatal("expected ack timeout error")
	}
	if !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), "shiori show "+id) {
		t.Fatalf("ack timeout error should include thread ID and check guidance: %v", err)
	}
	data, readErr := os.ReadFile(marker)
	if readErr != nil || string(data) != "term" {
		t.Fatalf("worker was not stopped and reaped on ack timeout: %q %v (err=%v)", data, readErr, err)
	}
}

func TestSpawnSubagentWorkerClassifiesFailure(t *testing.T) {
	root := t.TempDir()
	reservation := state.SubagentRecord{ChildID: "child"}
	job := workerJob{ID: reservation.ChildID, Generation: 1, Root: root, Reservation: &reservation}
	confirmed, err := launchWorkerCommand(job, filepath.Join(root, "missing-worker"), nil, time.Second)
	if !confirmed || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("process start: confirmed = %v, error = %v", confirmed, err)
	}
	for _, test := range []struct {
		name      string
		response  string
		confirmed bool
	}{
		{"explicit failure", `{"ok":false,"error":"worker failed"}`, true},
		{"invalid response", `{}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("SHIORI_TEST_WORKER_REPLY", test.response)
			const script = `IFS= read -r job <&3; printf '%s\n' "$SHIORI_TEST_WORKER_REPLY" >&4`
			confirmed, err := launchWorkerCommand(job, "/bin/sh", []string{"-c", script}, time.Second)
			if confirmed != test.confirmed || err == nil {
				t.Fatalf("confirmed = %v, error = %v", confirmed, err)
			}
		})
	}
	confirmed, err = launchWorkerCommand(job, "/bin/sh", []string{"-c", `IFS= read -r job <&3; exit 1`}, time.Second)
	if !confirmed || !errors.Is(err, io.EOF) {
		t.Fatalf("worker exit without acknowledgment: confirmed = %v, error = %v", confirmed, err)
	}
}

func TestSpawnSubagentWorkerKeepsWorkerWithoutAck(t *testing.T) {
	for _, test := range []struct {
		name       string
		closeReply string
		ackTimeout time.Duration
		wantErr    error
	}{
		{"timeout", "no", 100 * time.Millisecond, os.ErrDeadlineExceeded},
		{"live worker closed reply pipe", "yes", time.Second, io.EOF},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(root, "result")
			t.Setenv("SHIORI_TEST_WORKER_RESULT", marker)
			t.Setenv("SHIORI_TEST_CLOSE_REPLY", test.closeReply)
			reservation := state.SubagentRecord{ChildID: "child"}
			job := workerJob{ID: reservation.ChildID, Generation: 1, Root: root, Reservation: &reservation}
			const script = `
trap 'printf stopped > "$SHIORI_TEST_WORKER_RESULT"; exit 0' TERM
IFS= read -r job <&3
if [ "$SHIORI_TEST_CLOSE_REPLY" = yes ]; then exec 4>&-; fi
/bin/sleep 0.35
printf completed > "$SHIORI_TEST_WORKER_RESULT"
`
			confirmed, err := launchWorkerCommand(job, "/bin/sh", []string{"-c", script}, test.ackTimeout)
			if confirmed || !errors.Is(err, test.wantErr) || !strings.Contains(err.Error(), reservation.ChildID) {
				t.Fatalf("ambiguous acknowledgment: confirmed = %v, error = %v", confirmed, err)
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				data, err := os.ReadFile(marker)
				if err == nil && string(data) == "completed" {
					return
				}
				if (err == nil && string(data) == "stopped") || time.Now().After(deadline) {
					t.Fatalf("worker did not complete after missing acknowledgment: %q (%v)", data, err)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestRPCErrorClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"invalid", domain.Invalid("Invalid input"), "invalid_params"},
		{"conflict", domain.ErrConflict, "conflict"},
		{"read_only", domain.ErrReadOnly, "read_only"},
		{"not_found", domain.NotFound("Project not found"), "not_found"},
		{"capacity", app.ErrCapacity, "capacity"},
		{"unavailable", app.ErrUnavailable, "unavailable"},
		{"storage", domain.ErrStorage, "internal"},
		{"io_error", os.ErrPermission, "internal"},
		{"worker_conflict", &socketapi.Error{Code: "conflict", Message: "permission already answered"}, "conflict"},
		{"damaged_history", errors.New("stopped writing local history: sequence number gap"), "internal"},
		{"canceled", context.Canceled, "internal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := rpcError(tc.err)
			if got == nil || got.Code != tc.want {
				t.Fatalf("rpcError(%v) = %+v, want code %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestTurnDisplayBodyShowsPendingPermission(t *testing.T) {
	turn := domain.Turn{Status: "running", Events: []domain.Event{
		{"type": "text", "text": "Working"},
		{"type": "permission", "requestId": "request-1", "title": "Test App (dev.example.test)", "options": []any{
			map[string]any{"optionId": "accept", "name": "Allow"}, map[string]any{"optionId": "decline", "name": "Decline"},
		}},
	}}
	got := turnDisplayBody(turn)
	for _, text := range []string{"Working", "request-1", "Test App", "dev.example.test", "accept: Allow", "decline: Decline"} {
		if !strings.Contains(got, text) {
			t.Errorf("missing %q in %q", text, got)
		}
	}
}

func TestAnswerPermissionThroughLiveSocket(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("SHIORI_STATE_DIR", root)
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
	started, err := app.StartCLI(store, thread.ID, generation)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(thread.ID, started.Run.ID, []state.Event{
			{ID: "answered", Value: domain.Event{"type": "permission", "requestId": "earlier", "decision": "accept", "title": "Earlier", "options": []any{map[string]any{"optionId": "accept", "name": "Allow"}}}},
			{ID: "permission-1", Value: domain.Event{
				"type": "permission", "requestId": "request-1", "title": "Test App (dev.example.test)", "options": []any{map[string]any{"optionId": "accept", "name": "Allow"}},
			}}}, nil, nil, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"list", "--waiting", "--json"}, {"show", thread.ID, "--waiting", "--json"}} {
		var buf bytes.Buffer
		if err := Run(context.Background(), args, strings.NewReader(""), &buf, io.Discard); err != nil {
			t.Fatal(err)
		}
		var rows []domain.Event
		if err := json.Unmarshal(buf.Bytes(), &rows); err != nil || len(rows) != 1 {
			t.Fatalf("%v: %s", args, buf.String())
		}
		if args[0] == "list" {
			if rows[0]["id"] != thread.ID {
				t.Fatal(rows)
			}
		} else if rows[0]["requestId"] != "request-1" || rows[0]["options"] == nil || rows[0]["turns"] != nil {
			t.Fatal(rows)
		}
	}
	var received atomic.Bool
	cleanup, err := app.StartPermissionSocket(context.Background(), root, thread.ID, started.Run.TurnID, func(_ context.Context, request, option, _ string) error {
		received.Store(request == "request-1" && option == "accept")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var out, diag bytes.Buffer
	if err := Run(context.Background(), []string{"show", thread.ID}, strings.NewReader(""), &out, &diag); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "request-1") || !strings.Contains(out.String(), "dev.example.test") {
		t.Fatalf("show: %s", out.String())
	}
	out.Reset()
	if err := Run(context.Background(), []string{"answer", thread.ID, "request-1", "accept"}, strings.NewReader(""), &out, &diag); err != nil {
		t.Fatalf("answer: %v %s", err, diag.String())
	}
	if !received.Load() {
		t.Fatal("answer was not delivered")
	}
}

func TestNeedsPermissionShowsTerminalReason(t *testing.T) {
	turn := domain.Turn{Status: "needs_permission"}
	if got := turnDisplayBody(turn); !strings.Contains(got, "Approval required") {
		t.Fatalf("show: %q", got)
	}
	if got := formatTurnError(turn); got == nil || !strings.Contains(got.Error(), "Approval required") {
		t.Fatalf("run: %v", got)
	}
}

func TestViewFilters(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	var id string
	err = store.Update(func(tx *state.Tx) error {
		for _, at := range []time.Time{now.Add(-2 * time.Hour), now} {
			draft, generation, err := tx.SaveDraft(state.DraftInput{ID: id, Cwd: root, Draft: domain.Draft{Provider: "pi", Prompt: "test"}}, at)
			if err != nil {
				return fmt.Errorf("draft: %w", err)
			}
			id = draft.ID
			started, err := tx.StartCLI(id, generation, runner.Identity{PID: 2, PGID: 2, StartedAt: "fixture"}, at)
			if err != nil {
				return fmt.Errorf("start: %w", err)
			}
			events := []state.Event{
				{ID: "tool", Value: domain.Event{"type": "tool", "name": "read", "status": "completed", "output": "bulk"}},
				{ID: "raw", Value: domain.Event{"type": "raw", "line": "bulk"}},
				{ID: "thought", Value: domain.Event{"type": "thought", "text": "bulk"}},
				{ID: "usage", Value: domain.Event{"type": "usage", "used": 42}},
				{ID: "text", Value: domain.Event{"type": "text", "text": "reply"}},
				{ID: "error", Value: domain.Event{"type": "error", "message": "problem"}},
				{ID: "permission", Value: domain.Event{"type": "permission", "requestId": "req", "decision": "yes", "title": "Allow?", "options": []any{map[string]any{"optionId": "yes", "name": "Allow"}}}},
			}
			if err := tx.SaveOutput(id, started.Run.ID, events, nil, &state.End{TurnID: started.Run.TurnID, Status: "completed"}, at); err != nil {
				return fmt.Errorf("save: %w", err)
			}
		}
		_, _, err := tx.SaveDraft(state.DraftInput{Cwd: root, Draft: domain.Draft{Provider: "pi", Prompt: "older"}}, now.Add(-time.Hour))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := Run(context.Background(), args, strings.NewReader(""), &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for _, args := range [][]string{{"list", "--waiting", "--json"}, {"show", id, "--waiting", "--json"}} {
		if got := strings.TrimSpace(call(args...)); got != "[]" {
			t.Fatalf("%v: %s", args, got)
		}
	}
	cutoff := now.In(time.FixedZone("JST", 9*3600)).Format(time.RFC3339)
	for _, args := range [][]string{{"--since", cutoff}, {"--since", "30m"}, {"--limit", "1"}} {
		var items []listItem
		if err := json.Unmarshal([]byte(call(append([]string{"list", "--json"}, args...)...)), &items); err != nil || len(items) != 1 || items[0].ID != id {
			t.Fatalf("%v: %v %v", args, items, err)
		}
	}
	var result domain.Thread
	lean := call("show", id, "--json", "--since", cutoff)
	if err := json.Unmarshal([]byte(lean), &result); err != nil || len(result.Turns) != 1 || strings.Contains(lean, "bulk") {
		t.Fatalf("lean: %s", lean)
	}
	events := result.Turns[0].Events
	if len(events) != 5 || events[0]["type"] != "status" || events[1]["type"] != "usage" ||
		events[2]["text"] != "reply" || events[3]["message"] != "problem" ||
		events[4]["requestId"] != "req" || events[4]["options"] == nil {
		t.Fatalf("events: %v", events)
	}
	if full := call("show", id, "--json", "--with-tool-logs"); strings.Count(full, "bulk") != 6 {
		t.Fatalf("full: %s", full)
	}
	if got := call("show", id, "--all", "--since", "30m"); strings.Count(got, "reply") != 1 {
		t.Fatalf("filtered turns: %s", got)
	}
	if got := call("show", id, "--since", now.Add(time.Hour).Format(time.RFC3339)); got != "" {
		t.Fatalf("future: %s", got)
	}
	for _, args := range [][]string{{"list", "--limit", "0"}, {"list", "--limit", "x"}, {"list", "--since", "-2h"}, {"show", id, "--since", "bad"}, {"show", id, "--waiting"}, {"show", id, "--waiting", "--json", "--since", "1h"}, {"show", id, "--waiting", "--json", "--with-tool-logs"}, {"show", id, "--with-tool-logs"}, {"show", id, "--json", "--no-tools"}} {
		if err := Run(context.Background(), args, strings.NewReader(""), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "--") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestArchiveGroup(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.SaveProject("", domain.Project{Name: "demo", Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(cwd, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	draft := func(dir string, running bool) string {
		t.Helper()
		var id string
		if err := store.Update(func(tx *state.Tx) error {
			now := time.Now()
			thread, gen, err := tx.SaveDraft(state.DraftInput{
				Cwd: dir, Draft: domain.Draft{Provider: "codex", Prompt: "test"},
			}, now)
			id = thread.ID
			if err == nil && running {
				_, err = tx.StartCLI(id, gen, runner.Identity{PID: 2, PGID: 2, StartedAt: "fixture"}, now)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	archive := func(args ...string) error {
		return Run(t.Context(), append([]string{"archive"}, args...), nil, io.Discard, io.Discard)
	}
	check := func(id string, archived, running bool) {
		t.Helper()
		if err := store.Read(func(tx *state.Tx) error {
			thread, err := tx.Get(id, nil)
			if err == nil && ((domain.StringValue(thread.ArchivedAt) != nil) != archived || thread.Running() != running) {
				t.Errorf("%s: status=%s archivedAt=%s", id, thread.Status, thread.ArchivedAt)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	first, second, nested := draft(cwd, false), draft(cwd, false), draft(child, false)
	if archive("--project", project.Name, "--cwd", cwd) == nil || archive("--cwd=") == nil || archive() == nil {
		t.Fatal("expected exactly one nonempty selector")
	}
	if err := archive("--cwd", cwd); err != nil {
		t.Fatal(err)
	}
	check(first, true, false)
	check(second, true, false)
	check(nested, false, false)
	third := draft(cwd, false)
	if err := archive("--project", project.Name); err != nil {
		t.Fatal(err)
	}
	check(third, true, false)
	if projects, err := store.Projects(); err != nil || len(projects) != 0 {
		t.Fatalf("projects after archive: %v, %v", projects, err)
	}

	project, err = store.SaveProject("", domain.Project{Name: "child", Cwd: child})
	if err != nil {
		t.Fatal(err)
	}
	active, idle := draft(child, true), draft(child, false)
	if err := archive("--project", project.ID); err == nil || !strings.Contains(err.Error(), active) {
		t.Fatalf("expected running session error, got %v", err)
	}
	check(idle, false, false)
	check(active, false, true)
	if projects, err := store.Projects(); err != nil || len(projects) != 1 {
		t.Fatalf("projects after failed archive: %v, %v", projects, err)
	}
}
