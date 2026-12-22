package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestPermissionTitle(t *testing.T) {
	cases := []struct {
		name     string
		tool     map[string]any
		fallback string
		want     string
	}{
		{
			name: "edit_file shows Edit prefix",
			tool: map[string]any{
				"title": "File internal/domain/types.go",
				"rawInput": map[string]any{
					"Path":        "/repo/internal/domain/types.go",
					"Target":      "old",
					"Replacement": "new",
				},
			},
			want: "Edit: internal/domain/types.go",
		},
		{
			name: "write_file shows Create prefix",
			tool: map[string]any{
				"title": "File internal/provider/classify.go",
				"rawInput": map[string]any{
					"Path":      "/repo/internal/provider/classify.go",
					"Content":   "package provider\n",
					"Overwrite": true,
				},
			},
			want: "Create: internal/provider/classify.go",
		},
		{
			name: "write_file with Append shows Edit prefix",
			tool: map[string]any{
				"title": "File notes.md",
				"rawInput": map[string]any{
					"Path":    "/repo/notes.md",
					"Content": "more\n",
					"Append":  true,
				},
			},
			want: "Edit: notes.md",
		},
		{
			name: "read_file with line range shows Read prefix",
			tool: map[string]any{
				"title": "File ../../../../.cargo/registry/src/platform.rs",
				"rawInput": map[string]any{
					"Path":      "/Users/example/.cargo/registry/src/platform.rs",
					"StartLine": float64(1),
					"EndLine":   float64(50),
				},
			},
			want: "Read: ../../../../.cargo/registry/src/platform.rs",
		},
		{
			name: "read_file with Path only shows Read prefix",
			tool: map[string]any{
				"title":    "File README.md",
				"rawInput": map[string]any{"Path": "/repo/README.md"},
			},
			want: "Read: README.md",
		},
		{
			name: "kind edit without rawInput shows Edit prefix",
			tool: map[string]any{
				"title": "File foo.go",
				"kind":  "edit",
			},
			want: "Edit: foo.go",
		},
		{
			name: "kind read without rawInput shows Read prefix",
			tool: map[string]any{
				"title": "File foo.go",
				"kind":  "read",
			},
			want: "Read: foo.go",
		},
		{
			name: "command title is unchanged",
			tool: map[string]any{
				"title": "ls -la",
				"kind":  "execute",
			},
			want: "ls -la",
		},
		{
			name:     "fallback title is used when tool title is empty",
			tool:     map[string]any{},
			fallback: "fallback title",
			want:     "fallback title",
		},
		{
			name: "default title when both are empty",
			tool: map[string]any{},
			want: "Permission request",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := permissionTitle(tc.tool, tc.fallback); got != tc.want {
				t.Fatalf("permissionTitle() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAgyACPModeID(t *testing.T) {
	cases := []struct {
		mode string
		want string
	}{
		{"inherit", ""},
		{"agy_plan", "plan"},
		{"agy_accept_edits", "accept-edits"},
		{"agy_auto", "auto"},
		{"allow_all", ""},
		{"agy_turbo", ""},
		{"ask", ""},
		{"read_only", ""},
	}
	for _, tc := range cases {
		if got := agyACPModeID(tc.mode); got != tc.want {
			t.Fatalf("agyACPModeID(%q) = %q, want %q", tc.mode, got, tc.want)
		}
	}
}

func TestACPSessionMatchesPermissionAndSession(t *testing.T) {
	done := make(chan struct{})
	session := &acpSession{
		process:   &runner.ACPProcess{Done: done},
		thread:    domain.Thread{Cwd: "/repo", PermissionMode: "inherit"},
		sessionID: "acp-1",
	}
	sameSession := "acp-1"
	otherSession := "acp-2"

	for _, mode := range []string{"agy_accept_edits", "agy_auto", "ask"} {
		if !session.matches(domain.Thread{Cwd: "/repo", PermissionMode: mode, ProviderSessionID: &sameSession}) {
			t.Fatalf("inherit -> %s should reuse the live ACP process", mode)
		}
	}
	for _, mode := range []string{"agy_plan", "read_only"} {
		if session.matches(domain.Thread{Cwd: "/repo", PermissionMode: mode, ProviderSessionID: &sameSession}) {
			t.Fatalf("inherit -> %s must restart the ACP process because MCP create_draft availability changes", mode)
		}
	}
	planSession := &acpSession{
		process:   &runner.ACPProcess{Done: done},
		thread:    domain.Thread{Cwd: "/repo", PermissionMode: "agy_plan"},
		sessionID: "acp-1",
	}
	if !planSession.matches(domain.Thread{Cwd: "/repo", PermissionMode: "read_only", ProviderSessionID: &sameSession}) {
		t.Fatal("agy_plan -> read_only should reuse the live ACP process")
	}
	if planSession.matches(domain.Thread{Cwd: "/repo", PermissionMode: "agy_auto", ProviderSessionID: &sameSession}) {
		t.Fatal("agy_plan -> agy_auto must restart the ACP process because MCP create_draft availability changes")
	}
	if session.matches(domain.Thread{Cwd: "/repo", PermissionMode: "allow_all", ProviderSessionID: &sameSession}) {
		t.Fatal("inherit -> allow_all must restart the ACP process")
	}
	if session.matches(domain.Thread{Cwd: "/repo", PermissionMode: "agy_turbo", ProviderSessionID: &sameSession}) {
		t.Fatal("inherit -> agy_turbo must restart the ACP process")
	}
	sandboxSession := &acpSession{
		process:   &runner.ACPProcess{Done: done},
		thread:    domain.Thread{Cwd: "/repo", PermissionMode: "allow_all"},
		sessionID: "acp-1",
	}
	if sandboxSession.matches(domain.Thread{Cwd: "/repo", PermissionMode: "agy_turbo", ProviderSessionID: &sameSession}) {
		t.Fatal("allow_all -> agy_turbo must restart the ACP process")
	}
	if sandboxSession.matches(domain.Thread{Cwd: "/repo", PermissionMode: "inherit", ProviderSessionID: &sameSession}) {
		t.Fatal("allow_all -> inherit must restart the ACP process")
	}
	if !sandboxSession.matches(domain.Thread{Cwd: "/repo", PermissionMode: "allow_all", ProviderSessionID: &sameSession}) {
		t.Fatal("allow_all -> allow_all should reuse the live ACP process")
	}
	if session.matches(domain.Thread{Cwd: "/repo", PermissionMode: "inherit", ProviderSessionID: nil}) {
		t.Fatal("cleared session ID must not reuse the old ACP process")
	}
	if session.matches(domain.Thread{Cwd: "/repo", PermissionMode: "inherit", ProviderSessionID: &otherSession}) {
		t.Fatal("different session ID must not reuse the old ACP process")
	}
}

func TestACPToolCallMergeFlushReplayAndImmutability(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(filepath.Join(cwd, "Sources"), 0755); err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}

	var started state.Started
	if err := store.Update(func(tx *state.Tx) error {
		th, gen, err := tx.SaveUIDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "agy", Prompt: "edit file"},
			Cwd:   cwd,
		}, time.Now())
		if err != nil {
			return err
		}
		started, err = tx.StartUI(th.ID, gen, owner, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	job := &uiRun{started: started, done: make(chan struct{})}
	turn := &acpTurn{
		host:      &acpHost{store: store, warn: func(error) {}},
		job:       job,
		acp:       &acpSession{thread: started.Thread},
		buffer:    newEventBuffer(),
		loopGuard: newCommandLoopGuard(3),
		ctx:       context.Background(),
	}

	// 1. tool_call arrives with title and absolute Path inside cwd.
	turn.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "tc-1",
		"title":         "File Sources/Main.swift",
		"status":        "pending",
		"rawInput": map[string]any{
			"Path":        filepath.Join(cwd, "Sources/Main.swift"),
			"Target":      "old",
			"Replacement": "new",
		},
	}, "")

	// Capture an immutable snapshot of the first published event.
	job.mu.Lock()
	firstEvent := job.pending[0].Value
	firstInput := firstEvent["input"].(map[string]any)
	firstPath := firstInput["Path"]
	job.mu.Unlock()
	if firstPath != "Sources/Main.swift" {
		t.Fatalf("expected workspace-relative Path, got %#v", firstPath)
	}

	// Interleave a text event after tc-1 so we can verify first-seen ordering across flush.
	turn.update(map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Editing the file"},
	}, "")

	// 2. Partial tool_call_update with status only (title & rawInput omitted).
	turn.update(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "tc-1",
		"status":        "running",
	}, "")

	// Flush batch 1.
	if err := turn.flush(nil); err != nil {
		t.Fatalf("flush 1: %v", err)
	}

	// 3. After flush, content-only update arrives, then completion with status only.
	turn.update(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "tc-1",
		"content": []any{
			map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "applied ok"}},
		},
	}, "")
	turn.update(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "tc-1",
		"status":        "completed",
	}, "")

	// Verify earlier published snapshot was not mutated by later notifications.
	if firstEvent["status"] != "pending" || firstInput["Target"] != "old" {
		t.Fatalf("published snapshot was mutated: %#v", firstEvent)
	}

	// Read live view (WithPending) before final flush.
	var liveThread domain.Thread
	if err := store.Read(func(tx *state.Tx) error {
		base, err := tx.Get(started.Thread.ID, nil)
		if err != nil {
			return err
		}
		job.mu.Lock()
		pendingCopy := append([]state.Event(nil), job.pending...)
		job.mu.Unlock()
		liveThread, err = tx.WithPending(base, started.Run.TurnID, pendingCopy)
		return err
	}); err != nil {
		t.Fatalf("read live thread: %v", err)
	}

	// Flush final batch.
	end := state.End{TurnID: started.Run.TurnID, Status: "completed"}
	if err := turn.flush(&end); err != nil {
		t.Fatalf("flush end: %v", err)
	}

	var replayedThread domain.Thread
	if err := store.Read(func(tx *state.Tx) error {
		var err error
		replayedThread, err = tx.Get(started.Thread.ID, nil)
		return err
	}); err != nil {
		t.Fatalf("read replayed thread: %v", err)
	}

	liveEvents := liveThread.Turns[0].Events
	replayedEvents := replayedThread.Turns[0].Events
	if len(liveEvents) != 3 || len(replayedEvents) != 3 {
		t.Fatalf("event counts mismatch: live=%d replayed=%d", len(liveEvents), len(replayedEvents))
	}
	if !reflect.DeepEqual(liveEvents, replayedEvents) {
		t.Fatalf("live vs replayed mismatch:\nlive=%#v\nreplayed=%#v", liveEvents, replayedEvents)
	}
	// First-seen order preserved: initial status, then tool, then text.
	if replayedEvents[0]["type"] != "status" || replayedEvents[1]["type"] != "tool" || replayedEvents[2]["type"] != "text" {
		t.Fatalf("unexpected order: %#v", replayedEvents)
	}
	toolEvent := replayedEvents[1]
	if toolEvent["name"] != "File Sources/Main.swift" || toolEvent["status"] != "completed" || toolEvent["output"] != "applied ok" {
		t.Fatalf("merged tool event unexpected: %#v", toolEvent)
	}
	if str(toolEvent["startedAt"]) == "" {
		t.Fatalf("expected startedAt preserved: %#v", toolEvent)
	}
	toolInput := toolEvent["input"].(map[string]any)
	if toolInput["Path"] != "Sources/Main.swift" || toolInput["Target"] != "old" || toolInput["Replacement"] != "new" {
		t.Fatalf("merged tool input unexpected: %#v", toolInput)
	}

	// Measure stored history batch sizes across flush boundaries.
	historyDir := filepath.Join(root, "history")
	var totalBytes int64
	if err := filepath.Walk(historyDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".json") {
			return err
		}
		totalBytes += info.Size()
		return nil
	}); err != nil {
		t.Fatalf("walk history: %v", err)
	}
	if totalBytes == 0 || totalBytes > 64*1024 {
		t.Fatalf("unexpected history batch total bytes: %d", totalBytes)
	}
}

func TestACPToolCallNullContentAndRawOutputRules(t *testing.T) {
	turn := &acpTurn{
		buffer:    newEventBuffer(),
		loopGuard: newCommandLoopGuard(0),
	}

	turn.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "tc-out",
		"title":         "run",
		"rawInput":      map[string]any{"command": "echo hi"},
		"content":       []any{map[string]any{"type": "text", "text": "from-content"}},
	}, "")
	got := turn.buffer.pending[0].Value
	if got["output"] != "from-content" {
		t.Fatalf("expected content output, got %#v", got["output"])
	}

	// rawOutput takes precedence over content when non-nil.
	turn.update(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "tc-out",
		"rawOutput":     "from-raw",
	}, "")
	got = turn.buffer.pending[0].Value
	if got["output"] != "from-raw" {
		t.Fatalf("expected rawOutput precedence, got %#v", got["output"])
	}

	// Explicit rawOutput: null clears rawOutput and falls back to retained content.
	turn.update(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "tc-out",
		"rawOutput":     nil,
	}, "")
	got = turn.buffer.pending[0].Value
	if got["output"] != "from-content" {
		t.Fatalf("expected fallback to content after rawOutput:null, got %#v", got["output"])
	}

	// Explicit content: [] clears content.
	turn.update(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "tc-out",
		"content":       []any{},
		"title":         nil,
		"rawInput":      nil,
	}, "")
	got = turn.buffer.pending[0].Value
	if got["output"] != nil {
		t.Fatalf("expected nil output after content:[], got %#v", got["output"])
	}
	if got["name"] != "run" {
		t.Fatalf("title:null must keep previous title, got %#v", got["name"])
	}
	if got["input"].(map[string]any)["command"] != "echo hi" {
		t.Fatalf("rawInput:null must keep previous rawInput, got %#v", got["input"])
	}
}

func TestACPToolCallLoopGuardCountsOnceAcrossPartialUpdatesAndFlush(t *testing.T) {
	turn := &acpTurn{
		buffer:    newEventBuffer(),
		loopGuard: newCommandLoopGuard(3),
	}

	// 2 distinct tool calls with the same command, each receiving empty initial input,
	// then command arrival, flush, then status completion. Must count as streak 2 (< limit 3).
	for _, id := range []string{"c1", "c2"} {
		turn.update(map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    id,
			"title":         "shell",
			"status":        "pending",
		}, "")
		turn.update(map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    id,
			"rawInput":      map[string]any{"command": "git status"},
			"status":        "running",
		}, "")
		turn.buffer.clear()
		turn.update(map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    id,
			"status":        "completed",
			"rawOutput":     "clean",
		}, "")
	}
	if turn.loopErr != nil {
		t.Fatalf("loopGuard tripped early on 2 tool calls with partial updates: %v", turn.loopErr)
	}
	if turn.loopGuard.streak != 2 {
		t.Fatalf("expected streak=2, got %d", turn.loopGuard.streak)
	}
}

func TestACPStructuredPathNormalization(t *testing.T) {
	parent := t.TempDir()
	cwd := filepath.Join(parent, "workspace")
	outside := filepath.Join(parent, "secret")
	if err := os.MkdirAll(filepath.Join(cwd, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "credentials.txt")
	if err := os.WriteFile(outsideFile, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(cwd, "sub", "link.txt")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatal(err)
	}

	turn := &acpTurn{
		acp:       &acpSession{thread: domain.Thread{Cwd: cwd}},
		buffer:    newEventBuffer(),
		loopGuard: newCommandLoopGuard(0),
	}

	// Inside workspace: normalized to relative path.
	turn.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "p1",
		"title":         "File sub/new.go",
		"rawInput":      map[string]any{"Path": filepath.Join(cwd, "sub/new.go"), "Content": "package sub\n"},
	}, "")
	p1 := turn.buffer.pending[0].Value["input"].(map[string]any)
	if p1["Path"] != "sub/new.go" {
		t.Fatalf("expected relative path, got %#v", p1)
	}

	// Outside workspace via absolute path: structured Path stripped, displayName set to basename.
	turn.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "p2",
		"title":         "File credentials.txt",
		"rawInput":      map[string]any{"Path": outsideFile, "Target": "a", "Replacement": "b"},
	}, "")
	p2 := turn.buffer.pending[1].Value["input"].(map[string]any)
	if _, hasPath := p2["Path"]; hasPath {
		t.Fatalf("outside absolute Path must be removed: %#v", p2)
	}
	if p2["displayName"] != "credentials.txt" {
		t.Fatalf("expected basename displayName, got %#v", p2)
	}
	rawJSON, _ := json.Marshal(p2)
	if strings.Contains(string(rawJSON), outside) {
		t.Fatalf("serialized input leaked outside absolute path: %s", rawJSON)
	}

	// Outside workspace via symlink inside cwd: also stripped.
	turn.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "p3",
		"title":         "File link.txt",
		"rawInput":      map[string]any{"Path": escapeLink},
	}, "")
	p3 := turn.buffer.pending[2].Value["input"].(map[string]any)
	if _, hasPath := p3["Path"]; hasPath {
		t.Fatalf("symlink escaping workspace must be removed from Path: %#v", p3)
	}
	if p3["displayName"] != "link.txt" {
		t.Fatalf("expected link basename displayName, got %#v", p3)
	}

	for _, target := range []string{filepath.Join(outside, "nested"), filepath.Join(cwd, "sub", "nested")} {
		if err := os.Mkdir(target, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(outside, "nested"), filepath.Join(cwd, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(cwd, "sub", "nested"), filepath.Join(cwd, "inside")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		path string
		cwd  string
		want map[string]any
	}{
		{"~/secrets/key.pem", cwd, map[string]any{"displayName": "key.pem"}},
		{"~/secrets/key.pem", "", map[string]any{"displayName": "key.pem"}},
		{"escape/../credentials.txt", cwd, map[string]any{"displayName": "credentials.txt"}},
		{cwd + "/escape/../new.txt", cwd, map[string]any{"displayName": "new.txt"}},
		{"inside/../new.go", cwd, map[string]any{"Path": "sub/new.go"}},
	} {
		if got := normalizeACPToolInput(map[string]any{"Path": tc.path}, tc.cwd); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("normalizeACPToolInput(%q, %q) = %#v, want %#v", tc.path, tc.cwd, got, tc.want)
		}
	}
}

func TestACPTurnIgnoresReplayUpdatesOutsidePrompt(t *testing.T) {
	turn := &acpTurn{
		job:       &uiRun{},
		acp:       &acpSession{thread: domain.Thread{Cwd: "/repo"}},
		buffer:    newEventBuffer(),
		loopGuard: newCommandLoopGuard(2),
		ctx:       context.Background(),
	}

	// During session/load (prompting=false), replay updates from prior turns must not
	// leak into the new turn's events, toolCalls, or loopGuard.
	replays := []map[string]any{
		{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "old user prompt"}},
		{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "old thought"}},
		{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "old answer"}},
		{"sessionUpdate": "tool_call", "toolCallId": "old-1", "title": "run", "rawInput": map[string]any{"CommandLine": "go test ./..."}},
		{"sessionUpdate": "tool_call", "toolCallId": "old-2", "title": "run", "rawInput": map[string]any{"CommandLine": "go test ./..."}},
		{"sessionUpdate": "tool_call_update", "toolCallId": "old-2", "status": "completed"},
		{"sessionUpdate": "usage_update", "used": float64(100), "size": float64(1000)},
		{"sessionUpdate": "plan", "entries": []any{map[string]any{"content": "old step"}}},
	}
	for _, u := range replays {
		err := turn.handle(acpMessage{
			Method: "session/update",
			Params: map[string]any{"update": u},
		}, `{"raw":"replay"}`, false)
		if err != nil {
			t.Fatalf("unexpected error during replay update %v: %v", u["sessionUpdate"], err)
		}
	}
	if len(turn.buffer.pending) != 0 {
		t.Fatalf("replay updates outside prompt must be dropped, got %#v", turn.buffer.pending)
	}
	if len(turn.toolCalls) != 0 {
		t.Fatalf("replay tool_call must not populate toolCalls, got %#v", turn.toolCalls)
	}
	if turn.loopGuard.streak != 0 || turn.loopErr != nil {
		t.Fatalf("replay tool_call must not advance loopGuard: streak=%d err=%v", turn.loopGuard.streak, turn.loopErr)
	}

	// Session metadata updates during session/load or session/new are still accepted.
	for _, u := range []map[string]any{
		{"sessionUpdate": "session_info_update", "title": "  Restored title  "},
		{"sessionUpdate": "available_commands_update", "availableCommands": []any{
			map[string]any{"name": "plan", "description": "Plan mode"},
		}},
	} {
		if err := turn.handle(acpMessage{
			Method: "session/update",
			Params: map[string]any{"update": u},
		}, "", false); err != nil {
			t.Fatalf("metadata update %v failed: %v", u["sessionUpdate"], err)
		}
	}
	if turn.title == nil || *turn.title != "Restored title" {
		t.Fatalf("expected title from session_info_update, got %#v", turn.title)
	}
	if turn.commands == nil || len(*turn.commands) != 1 || (*turn.commands)[0].Name != "plan" {
		t.Fatalf("expected commands from available_commands_update, got %#v", turn.commands)
	}

	// Once session/prompt begins (prompting=true), new turn updates are recorded normally.
	if err := turn.handle(acpMessage{
		Method: "session/update",
		Params: map[string]any{"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "new answer"},
		}},
	}, "", true); err != nil {
		t.Fatalf("prompt update failed: %v", err)
	}
	if len(turn.buffer.pending) != 1 || turn.buffer.pending[0].Value["text"] != "new answer" {
		t.Fatalf("expected only new answer after prompt starts, got %#v", turn.buffer.pending)
	}
}

func TestACPRequestDropsSessionLoadReplayAndKeepsPromptOutput(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	lines := make(chan string, 16)
	turn := &acpTurn{
		job: &uiRun{permissions: make(chan permissionAnswer)},
		acp: &acpSession{
			process: &runner.ACPProcess{In: w},
			thread:  domain.Thread{Cwd: "/repo"},
			lines:   lines,
		},
		buffer:    newEventBuffer(),
		loopGuard: newCommandLoopGuard(3),
		ctx:       context.Background(),
	}

	// Simulate ACP server replaying prior turn chunks + metadata before responding to session/load (id=1),
	// then sending only the new turn chunk before responding to session/prompt (id=2).
	lines <- `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-1","update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"turn 1 user"}}}}`
	lines <- `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn 1 answer"}}}}`
	lines <- `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-1","update":{"sessionUpdate":"session_info_update","title":"Session Title"}}}`
	lines <- `{"jsonrpc":"2.0","id":1,"result":{"sessionId":"s-1"}}`
	lines <- `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn 2 answer"}}}}`
	lines <- `{"jsonrpc":"2.0","id":2,"result":{"stopReason":"end_turn"}}`

	if _, err := turn.request("session/load", map[string]any{"sessionId": "s-1"}); err != nil {
		t.Fatalf("session/load failed: %v", err)
	}
	if len(turn.buffer.pending) != 0 {
		t.Fatalf("session/load replay leaked into turn buffer: %#v", turn.buffer.pending)
	}
	if turn.title == nil || *turn.title != "Session Title" {
		t.Fatalf("expected session_info_update title during session/load, got %#v", turn.title)
	}

	if _, err := turn.request("session/prompt", map[string]any{"sessionId": "s-1"}); err != nil {
		t.Fatalf("session/prompt failed: %v", err)
	}
	if len(turn.buffer.pending) != 1 || turn.buffer.pending[0].Value["text"] != "turn 2 answer" {
		t.Fatalf("expected only turn 2 answer, got %#v", turn.buffer.pending)
	}
}

func TestStartACPRejectsEditorBeforeAttach(t *testing.T) {
	t.Setenv("SHIORI_AGY_BIN", fakeAgyEditor(t, t.TempDir()))
	command := runner.Command{Provider: "agy", PermissionMode: "inherit"}
	process, err := runner.StartACP(t.Context(), command, func(runner.Identity) error {
		t.Error("attached a child for the editor")
		return provider.ErrAgyEditor
	})
	if process != nil || err != provider.ErrAgyEditor {
		t.Fatalf("StartACP returned %v, %v", process, err)
	}
}
