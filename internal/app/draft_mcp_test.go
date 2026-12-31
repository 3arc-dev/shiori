package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestDraftMCPRegistersUnsentDraftForActiveRun(t *testing.T) {
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	model := "gpt-5.4"
	fast := true
	var parent domain.Thread
	var generation uint64
	if err := store.Update(func(tx *state.Tx) error {
		parent, generation, err = tx.SaveUIDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "codex", Prompt: "Parent-only history", Model: &model, Effort: json.RawMessage(`"high"`)},
			Fast:  &fast, Cwd: t.TempDir(), AdditionalDirs: []string{t.TempDir()},
			PermissionMode: "sandbox_workspace_write", RepoKey: "github.com/3arc-dev/shiori",
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	started, err := StartCLI(store, parent.ID, generation)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(parent.ID, started.Run.ID, nil, &sessionID, nil, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create_draft","arguments":{"prompt":"Investigate the reproduction steps.","model":"ignored"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"create_draft","arguments":{"prompt":"Investigate the reproduction steps.","suggest_next":false}}}`,
	}, "\n")
	args := []string{root, parent.ID, started.Run.ID}
	var responses bytes.Buffer
	if err := ServeDraftMCP(context.Background(), args, strings.NewReader(requests), &responses); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(responses.String()), "\n")
	if len(lines) != 4 || !strings.Contains(lines[0], `"protocolVersion":"2025-06-18"`) ||
		!strings.Contains(lines[1], `"name":"create_draft"`) || !strings.Contains(lines[1], `"name":"read_session"`) ||
		!strings.Contains(lines[2], `"code":-32602`) || !strings.Contains(lines[3], `"isError":false`) {
		t.Fatalf("unexpected MCP responses: %s", &responses)
	}
	if err := store.Read(func(tx *state.Tx) error {
		threads, err := tx.List(nil)
		if err != nil {
			return err
		}
		if len(threads) != 2 {
			t.Fatalf("expected parent and one draft, got %d threads", len(threads))
		}
		for _, child := range threads {
			if child.ID == parent.ID {
				continue
			}
			if next, err := tx.SuggestNext(child.ID); err != nil || next == nil || *next {
				t.Fatalf("expected suggestions disabled for draft, got %v, %v", next, err)
			}
			if child.Status != "draft" || child.Draft == nil || child.Draft.Prompt != "Investigate the reproduction steps." ||
				child.ProviderSessionID != nil || len(child.Turns) != 0 || !strings.Contains(lines[3], child.ID) ||
				child.Provider != parent.Provider || child.Model == nil || *child.Model != model ||
				string(child.Effort) != `"high"` || child.Fast == nil || !*child.Fast ||
				child.PermissionMode != parent.PermissionMode || child.Cwd != parent.Cwd ||
				len(child.AdditionalDirs) != 1 || child.AdditionalDirs[0] != parent.AdditionalDirs[0] ||
				tx.ThreadRepoKey(child.ID) != tx.ThreadRepoKey(parent.ID) {
				t.Fatalf("unexpected child: %+v", child)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var childID string
	launch := func(_ string, record state.SubagentRecord, _ uint64) (bool, error) {
		childID = record.ChildID
		return false, nil
	}
	result, rpcErr := handleSpawnSubagentMCP(map[string]json.RawMessage{
		"prompt": json.RawMessage(`"work"`), "request_id": json.RawMessage(`"one"`), "suggest_next": json.RawMessage("true"),
	}, store, parent.ID, started.Run.ID, launch)
	if rpcErr != nil || childID == "" {
		t.Fatalf("spawn failed: %v, %v", result, rpcErr)
	}
	if err := store.Read(func(tx *state.Tx) error {
		if next, err := tx.SuggestNext(childID); err != nil || next == nil || !*next {
			t.Fatalf("expected suggestions enabled for subsession, got %v, %v", next, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(parent.ID, started.Run.ID, nil, nil, &state.End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	responses.Reset()
	if err := ServeDraftMCP(context.Background(), args, strings.NewReader(requests), &responses); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(responses.String(), "is no longer active") {
		t.Fatalf("stale run should be rejected: %s", &responses)
	}
}

func TestSuggestNextMCPArgument(t *testing.T) {
	if next, err := parseSuggestNext(nil); next != nil || err != nil {
		t.Fatalf("omitted argument = %v, %v", next, err)
	}
	for _, raw := range []string{"null", `"false"`, "1"} {
		if _, err := parseSuggestNext(json.RawMessage(raw)); err == nil || err.Code != -32602 {
			t.Fatalf("invalid argument %s: %v", raw, err)
		}
	}
}

func TestReadSessionMCPInReadOnlyMode(t *testing.T) {
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()

	// Create a completed target session to read.
	var target domain.Thread
	var targetGen uint64
	if err := store.Update(func(tx *state.Tx) error {
		target, targetGen, err = tx.SaveUIDraft(state.DraftInput{
			Draft:          domain.Draft{Provider: "codex", Prompt: "Investigate the cause"},
			Cwd:            cwd,
			PermissionMode: "sandbox_workspace_write",
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	targetStarted, err := StartCLI(store, target.ID, targetGen)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		allowed := historyPermission("p1", "manual", "allowed", "shell cat example.txt")
		secret := historyPermission("p2", "secret", "allowed", "shell echo private-value")
		allowed["options"], allowed["decision"] = []any{}, "allow_once"
		secret["options"], secret["decision"] = []any{}, "allow_once"
		events := []state.Event{
			{ID: "text-1", Value: domain.Event{"type": "text", "text": "I checked the logs and identified the cause."}},
			{ID: "p1", Value: allowed}, {ID: "p2", Value: secret},
		}
		return tx.SaveOutput(target.ID, targetStarted.Run.ID, events, nil, &state.End{TurnID: targetStarted.Run.TurnID, Status: "completed"}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}

	// Create a read-only caller session.
	var caller domain.Thread
	var callerGen uint64
	if err := store.Update(func(tx *state.Tx) error {
		caller, callerGen, err = tx.SaveUIDraft(state.DraftInput{
			Draft:          domain.Draft{Provider: "claude", Prompt: "Read another session"},
			Cwd:            cwd,
			PermissionMode: "claude_plan",
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	callerStarted, err := StartCLI(store, caller.ID, callerGen)
	if err != nil {
		t.Fatal(err)
	}

	if err := store.UpdateLocalConfig(func(config map[string]json.RawMessage) error {
		config["remote"] = json.RawMessage(`{"enabled":true,"machinePrefix":"m2"}`)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var targetShort string
	if err := store.Read(func(tx *state.Tx) error {
		got, err := tx.Get(target.ID, nil)
		if err != nil {
			return err
		}
		targetShort = got.ShortID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(targetShort) < domain.MinShortIDLength {
		t.Fatalf("unexpected target short ID: %q", targetShort)
	}

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_session","arguments":{"session":"M2#:%s"}}}`, targetShort),
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create_draft","arguments":{"prompt":"should fail"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"read_session","arguments":{"session":"zzzz"}}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"read_session","arguments":{"session":"#:%s","approvals":true}}}`, targetShort),
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"read_session","arguments":{"session":"zzzz","approvals":"true"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"read_session","arguments":{"session":"zzzz","approvals":true,"patterns":[".*"]}}}`,
	}, "\n")
	var responses bytes.Buffer
	if err := ServeDraftMCP(context.Background(), []string{root, caller.ID, callerStarted.Run.ID}, strings.NewReader(requests), &responses); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(responses.String()), "\n")
	if len(lines) != 7 {
		t.Fatalf("expected 7 responses, got %d: %s", len(lines), &responses)
	}
	if strings.Contains(lines[0], `"name":"create_draft"`) || !strings.Contains(lines[0], `"name":"read_session"`) {
		t.Fatalf("read-only mode should expose only read_session: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"isError":false`) ||
		!strings.Contains(lines[1], target.ID) || !strings.Contains(lines[1], "m2#:"+targetShort) ||
		!strings.Contains(lines[1], "Investigate the cause") ||
		!strings.Contains(lines[1], "I checked the logs and identified the cause.") {
		t.Fatalf("unexpected read_session result: %s", lines[1])
	}
	if !strings.Contains(lines[2], `"isError":true`) || !strings.Contains(lines[2], "read-only") {
		t.Fatalf("create_draft should fail in read-only mode: %s", lines[2])
	}
	if !strings.Contains(lines[3], `"isError":true`) || !strings.Contains(lines[3], "Session not found") {
		t.Fatalf("missing session should return error: %s", lines[3])
	}
	if !strings.Contains(lines[0], `"approvals"`) || strings.Contains(lines[1], "example.txt") ||
		!strings.Contains(lines[4], "shell cat example.txt") || !strings.Contains(lines[4], "suggestions") ||
		strings.Contains(lines[4], "private-value") || strings.Contains(lines[4], "Investigate the cause") {
		t.Fatalf("unexpected approval history: %s", lines[4])
	}
	for _, line := range lines[5:] {
		if !strings.Contains(line, `"code":-32602`) {
			t.Fatalf("expected invalid arguments: %s", line)
		}
	}
}

func TestFormatSessionForMCPTruncationAndUTF8(t *testing.T) {
	t.Run("single oversized turn emits truncated once and keeps valid UTF-8", func(t *testing.T) {
		thread := domain.Thread{
			ID:       "a3f90000-1111-4111-8111-111111111111",
			ShortID:  "a3",
			Title:    "UTF-8 truncation",
			Provider: "codex",
			Status:   "idle",
			Turns: []domain.Turn{{
				ID:     "t1",
				Status: "completed",
				Prompt: "Question",
				Events: []domain.Event{{"type": "text", "text": strings.Repeat("\u3042\u3044\u3046\u3048\u304a", 500)}},
			}},
		}
		got := formatSessionForMCP(thread, 10, 600)
		if !utf8.ValidString(got) {
			t.Fatalf("truncated output is not valid UTF-8")
		}
		if count := strings.Count(got, "[truncated]"); count != 1 {
			t.Fatalf("expected [truncated] exactly once, got %d:\n%s", count, got)
		}
	})

	t.Run("multiple turns prefer most recent within budget", func(t *testing.T) {
		thread := domain.Thread{
			ID:       "b4000000-1111-4111-8111-111111111111",
			ShortID:  "b4",
			Title:    "Multiple turns",
			Provider: "claude",
			Status:   "idle",
			Turns: []domain.Turn{
				{ID: "t1", Status: "completed", Prompt: "Earlier question", Events: []domain.Event{{"type": "text", "text": strings.Repeat("old ", 120)}}},
				{ID: "t2", Status: "completed", Prompt: "Latest question", Events: []domain.Event{{"type": "text", "text": "Latest answer"}}},
			},
		}
		got := formatSessionForMCP(thread, 10, 600)
		if !strings.Contains(got, "Latest answer") || strings.Contains(got, "Earlier question") || !strings.Contains(got, "1 older turns omitted") {
			t.Fatalf("expected only most recent turn to remain, got:\n%s", got)
		}
	})

	t.Run("truncateUTF8 handles non-positive limit safely", func(t *testing.T) {
		if got := truncateUTF8("abc", 0); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
		if got := truncateUTF8("abc", -5); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
}

func TestReadSessionMCPCallerValidationAndACPReuse(t *testing.T) {
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()

	// Target session.
	var target domain.Thread
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		target, _, err = tx.SaveUIDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "codex", Prompt: "Target thread"},
			Cwd:   cwd,
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Caller session (agy) running turn 1 with instance = run1.ID.
	var caller domain.Thread
	var gen1 uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		caller, gen1, err = tx.SaveUIDraft(state.DraftInput{
			Draft:          domain.Draft{Provider: "agy", Prompt: "First turn"},
			Cwd:            cwd,
			PermissionMode: "agy_plan",
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	run1, err := StartCLI(store, caller.ID, gen1)
	if err != nil {
		t.Fatal(err)
	}
	acpInstance := run1.Run.ID
	if err := store.Update(func(tx *state.Tx) error {
		return tx.LinkACP(caller.ID, run1.Run.ID, acpInstance)
	}); err != nil {
		t.Fatal(err)
	}

	// Complete turn 1; stale MCP call must be rejected.
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(caller.ID, run1.Run.ID, nil, nil, &state.End{TurnID: run1.Run.TurnID, Status: "completed"}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	req := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_session","arguments":{"session":%q}}}`, target.ID)
	var resp bytes.Buffer
	if err := ServeDraftMCP(context.Background(), []string{root, caller.ID, acpInstance}, strings.NewReader(req+"\n"), &resp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.String(), "is no longer active") {
		t.Fatalf("completed run should reject read_session: %s", &resp)
	}

	// Start turn 2 reusing the same ACP instance via LinkACP; read_session must succeed.
	var gen2 uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		_, gen2, err = tx.SaveUIDraft(state.DraftInput{
			ID:    caller.ID,
			Draft: domain.Draft{Provider: "agy", Prompt: "Second turn"},
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	run2, err := StartCLI(store, caller.ID, gen2)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.LinkACP(caller.ID, run2.Run.ID, acpInstance)
	}); err != nil {
		t.Fatal(err)
	}
	resp.Reset()
	if err := ServeDraftMCP(context.Background(), []string{root, caller.ID, acpInstance}, strings.NewReader(req+"\n"), &resp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.String(), `"isError":false`) || !strings.Contains(resp.String(), "Target thread") {
		t.Fatalf("reused ACP instance on turn 2 should allow read_session: %s", &resp)
	}

	// Complete and delete caller; MCP call must report inactive caller, not "Session not found".
	if err := store.Update(func(tx *state.Tx) error {
		if err := tx.SaveOutput(caller.ID, run2.Run.ID, nil, nil, &state.End{TurnID: run2.Run.TurnID, Status: "completed"}, time.Now()); err != nil {
			return err
		}
		return tx.Delete(caller.ID, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	resp.Reset()
	if err := ServeDraftMCP(context.Background(), []string{root, caller.ID, acpInstance}, strings.NewReader(req+"\n"), &resp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.String(), "is no longer active") || strings.Contains(resp.String(), "Session not found") {
		t.Fatalf("deleted caller should report inactive caller, not missing target: %s", &resp)
	}
}

func TestDraftMCPToolsListDoesNotLoadHistory(t *testing.T) {
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var caller domain.Thread
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		caller, _, err = tx.SaveUIDraft(state.DraftInput{
			Draft:          domain.Draft{Provider: "codex", Prompt: "Check tools list"},
			Cwd:            t.TempDir(),
			PermissionMode: "sandbox_workspace_write",
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Make the history root unreadable by removing it; tools/list must still
	// succeed using only machine-local thread and subagent files.
	if err := os.RemoveAll(filepath.Join(root, "history")); err != nil {
		t.Fatal(err)
	}
	requests := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n"
	var responses bytes.Buffer
	launch := func(string, state.SubagentRecord, uint64) (bool, error) { return false, nil }
	if err := ServeDraftMCPWithSubagents(context.Background(), []string{root, caller.ID, caller.ID}, strings.NewReader(requests), &responses, launch); err != nil {
		t.Fatal(err)
	}
	out := responses.String()
	if strings.Count(out, `"suggest_next":`) != 2 || !strings.Contains(out, `"name":"create_draft"`) || !strings.Contains(out, `"name":"spawn_subsession"`) || !strings.Contains(out, `"name":"read_session"`) {
		t.Fatalf("unexpected tools/list response without history: %s", out)
	}
}
