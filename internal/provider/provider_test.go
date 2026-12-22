package provider

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestParseCodexKeepsReplyAndReasoning(t *testing.T) {
	tests := []struct {
		name    string
		lines   []string
		events  []domain.Event
		session string
	}{
		{
			name:   "completed agent_message text is a reply",
			lines:  []string{`{"type":"item.completed","item":{"type":"agent_message","id":"m1","text":"pong"}}`},
			events: []domain.Event{{"type": "text", "text": "pong"}},
		},
		{
			name:   "agent_message text in content is still a reply",
			lines:  []string{`{"type":"item.completed","item":{"type":"AgentMessage","id":"m1","content":[{"type":"Text","text":"pong"}]}}`},
			events: []domain.Event{{"type": "text", "text": "pong"}},
		},
		{
			name:   "updated-only agent_message is not dropped",
			lines:  []string{`{"type":"item.updated","item":{"type":"agent_message","id":"m1","text":"pong"}}`},
			events: []domain.Event{{"type": "text", "text": "pong"}},
		},
		{
			name: "streaming agent_message is appended, not duplicated",
			lines: []string{
				`{"type":"item.updated","item":{"type":"agent_message","id":"m1","text":"po"}}`,
				`{"type":"item.completed","item":{"type":"agent_message","id":"m1","text":"pong"}}`,
			},
			events: []domain.Event{
				{"type": "text", "text": "po"},
				{"type": "text", "text": "ng"},
			},
		},
		{
			name:   "reasoning text becomes thought",
			lines:  []string{`{"type":"item.completed","item":{"type":"reasoning","id":"r1","text":"Check first"}}`},
			events: []domain.Event{{"type": "thought", "text": "Check first"}},
		},
		{
			name:   "reasoning summary becomes thought",
			lines:  []string{`{"type":"item.completed","item":{"type":"Reasoning","id":"r1","summary":[{"type":"summary_text","text":"Decide on an approach"}]}}`},
			events: []domain.Event{{"type": "thought", "text": "Decide on an approach"}},
		},
		{
			name:   "reasoning summary_text becomes thought",
			lines:  []string{`{"type":"item.completed","item":{"type":"reasoning","id":"r1","summary_text":["Investigate"]}}`},
			events: []domain.Event{{"type": "thought", "text": "Investigate"}},
		},
		{
			name:  "empty reasoning is skipped",
			lines: []string{`{"type":"item.completed","item":{"type":"reasoning","id":"r1","summary_text":[],"raw_content":[]}}`},
		},
		{
			name:   "turn.completed usage is kept",
			lines:  []string{`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":4,"reasoning_output_tokens":2}}`},
			events: []domain.Event{{"type": "usage", "used": 14}},
		},
		{
			name:  "turn.started has no display event",
			lines: []string{`{"type":"turn.started"}`},
		},
		{
			name:   "unknown top-level event becomes raw",
			lines:  []string{`{"type":"token_count","info":{"total_token_usage":3}}`},
			events: []domain.Event{{"type": "raw", "line": `{"type":"token_count","info":{"total_token_usage":3}}`}},
		},
		{
			name:   "unknown item type becomes raw, not a tool and not dropped",
			lines:  []string{`{"type":"item.completed","item":{"type":"context_compaction","id":"c1","text":"trimmed"}}`},
			events: []domain.Event{{"type": "raw", "line": `{"type":"item.completed","item":{"type":"context_compaction","id":"c1","text":"trimmed"}}`}},
		},
		{
			name:   "command_execution remains a tool",
			lines:  []string{`{"type":"item.completed","item":{"type":"command_execution","id":"t1","command":"ls","aggregated_output":"ok","status":"completed"}}`},
			events: []domain.Event{{"type": "tool", "name": "command_execution", "input": "ls", "output": "ok", "status": "completed"}},
		},
		{
			name:  "user_message is not shown as a tool",
			lines: []string{`{"type":"item.completed","item":{"type":"user_message","id":"u1","content":[{"type":"text","text":"ping"}]}}`},
		},
		{
			name:    "thread.started records the session",
			lines:   []string{`{"type":"thread.started","thread_id":"01abc"}`},
			session: "01abc",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parser := NewParser("codex")
			var events []domain.Event
			var session *string
			for _, line := range test.lines {
				result := parser.Parse(line)
				if result.SessionID != nil {
					session = result.SessionID
				}
				for _, event := range result.Events {
					events = append(events, event.Value)
				}
			}
			if test.session != "" {
				if session == nil || *session != test.session {
					t.Fatalf("session=%v want %q", session, test.session)
				}
			}
			if test.events == nil {
				test.events = []domain.Event{}
			}
			if events == nil {
				events = []domain.Event{}
			}
			if !reflect.DeepEqual(events, test.events) {
				got, _ := json.Marshal(events)
				want, _ := json.Marshal(test.events)
				t.Fatalf("events=%s want %s", got, want)
			}
		})
	}
}

func TestParseCodexDoesNotTreatNonJSONAsEmpty(t *testing.T) {
	events := NewParser("codex").Parse("not-json").Events
	if len(events) != 1 || events[0].Value["type"] != "raw" || events[0].Value["line"] != "not-json" {
		t.Fatalf("unexpected %#v", events)
	}
}

func containsSeq(argv []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(argv); i++ {
		match := true
		for j, want := range seq {
			if argv[i+j] != want {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func TestCommandPermissionFlags(t *testing.T) {
	codexSession := "01session"
	piSession := "11111111-1111-4111-8111-111111111111"
	model := "gpt-test"
	cases := []struct {
		name     string
		provider string
		mode     string
		session  *string
		dirs     []string
		wantSeqs [][]string
		wantNone [][]string
		wantErr  bool
	}{
		{
			name: "codex new draft with sandbox_read_only",
			mode: "sandbox_read_only",
			wantSeqs: [][]string{
				{"--sandbox", "read-only", "-c", `approval_policy="never"`},
			},
		},
		{
			name:     "codex resume keeps sandbox flags",
			mode:     "sandbox_read_only",
			session:  &codexSession,
			wantSeqs: [][]string{{"--sandbox", "read-only"}, {"resume"}},
			wantNone: [][]string{{"-C", "/w"}},
		},
		{
			name:     "codex sandbox_workspace_write",
			mode:     "sandbox_workspace_write",
			wantSeqs: [][]string{{"--sandbox", "workspace-write", "-c", `approval_policy="never"`}},
		},
		{
			name:     "codex sandbox_danger_full_access",
			mode:     "sandbox_danger_full_access",
			wantSeqs: [][]string{{"--sandbox", "danger-full-access", "-c", `approval_policy="never"`}},
		},
		{
			name:     "codex workspace-write with additional dirs keeps both",
			mode:     "sandbox_workspace_write",
			dirs:     []string{"/extra"},
			wantSeqs: [][]string{{"--add-dir", "/extra"}, {"--sandbox", "workspace-write"}},
		},
		{
			name:     "codex inherit adds nothing",
			mode:     "inherit",
			wantNone: [][]string{{"--sandbox"}, {"approval_policy"}},
		},
		{
			name:     "codex legacy read_only stays flagless",
			mode:     "read_only",
			wantNone: [][]string{{"--sandbox"}, {"approval_policy"}},
		},
		{
			name:     "codex legacy ask stays flagless",
			mode:     "ask",
			wantNone: [][]string{{"--sandbox"}, {"approval_policy"}},
		},
		{
			name:     "codex legacy allow_all maps to inherit",
			mode:     "allow_all",
			wantNone: [][]string{{"--sandbox"}, {"approval_policy"}},
		},
		{
			name:     "empty mode behaves as inherit",
			mode:     "",
			wantNone: [][]string{{"--sandbox"}, {"approval_policy"}, {"--tools"}},
		},
		{
			name:     "pi tools_read_only",
			provider: "pi",
			mode:     "tools_read_only",
			session:  &piSession,
			wantSeqs: [][]string{{"--tools", "read,grep,find,ls"}},
		},
		{
			name:     "pi inherit adds no tools restriction",
			provider: "pi",
			mode:     "inherit",
			session:  &piSession,
			wantNone: [][]string{{"--tools"}},
		},
		{
			name:     "claude inherit",
			provider: "claude",
			mode:     "inherit",
			wantSeqs: [][]string{{"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages"}},
			wantNone: [][]string{{"--permission-mode"}, {"--input-format"}},
		},
		{
			name:     "claude plan with resume and add-dir",
			provider: "claude",
			mode:     "claude_plan",
			session:  &codexSession,
			dirs:     []string{"/extra"},
			wantSeqs: [][]string{{"--permission-mode", "plan"}, {"--add-dir", "/extra"}, {"--resume", codexSession}},
		},
		{
			name:     "claude bypass uses permission-mode not dangerously flag",
			provider: "claude",
			mode:     "claude_bypass",
			wantSeqs: [][]string{{"--permission-mode", "bypassPermissions"}},
		},
		{
			name:     "claude rejects cursor mode",
			provider: "claude",
			mode:     "cursor_ask",
			wantErr:  true,
		},
		{
			name:     "cursor inherit",
			provider: "cursor",
			mode:     "inherit",
			wantSeqs: [][]string{{"-p", "--output-format", "streaming-messages-json", "--include-partial-messages", "--no-auto-update", "--trust", "--cwd", "/w"}},
			wantNone: [][]string{{"--mode"}, {"--permission-mode"}, {"--always-approve"}, {"--force"}, {"--sandbox"}},
		},
		{
			name:     "cursor ask new session with add-dir",
			provider: "cursor",
			mode:     "cursor_ask",
			dirs:     []string{"/extra"},
			wantSeqs: [][]string{{"--mode", "ask"}, {"--add-dir", "/extra"}},
			wantNone: [][]string{{"--resume"}},
		},
		{
			name:     "cursor ask with resume omits add-dir",
			provider: "cursor",
			mode:     "cursor_ask",
			session:  &codexSession,
			dirs:     []string{"/extra"},
			wantSeqs: [][]string{{"--mode", "ask"}, {"--resume", codexSession}},
			wantNone: [][]string{{"--add-dir"}},
		},
		{
			name:     "cursor plan",
			provider: "cursor",
			mode:     "cursor_plan",
			wantSeqs: [][]string{{"--permission-mode", "plan"}},
			wantNone: [][]string{{"--mode"}},
		},
		{
			name:     "cursor sandbox",
			provider: "cursor",
			mode:     "cursor_sandbox",
			wantSeqs: [][]string{{"--always-approve", "--sandbox", "enabled"}},
		},
		{
			name:     "cursor force",
			provider: "cursor",
			mode:     "cursor_force",
			wantSeqs: [][]string{{"--always-approve"}},
			wantNone: [][]string{{"--sandbox"}},
		},
		{
			name:     "cursor rejects claude mode",
			provider: "cursor",
			mode:     "claude_plan",
			wantErr:  true,
		},
		{
			name:    "unknown mode fails closed",
			mode:    "nope",
			wantErr: true,
		},
		{
			name:    "codex rejects a pi-only mode",
			mode:    "tools_read_only",
			wantErr: true,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			name := test.provider
			if name == "" {
				name = "codex"
			}
			_, argv, err := Command(name, "/w", test.dirs, &model, nil, test.session, false, test.mode, nil)
			if test.wantErr {
				if err == nil {
					t.Fatalf("Command(%q) unexpectedly succeeded: %v", test.mode, argv)
				}
				return
			}
			if err != nil {
				t.Fatalf("Command(%q): %v", test.mode, err)
			}
			for _, banned := range []string{"--dangerously-bypass-approvals-and-sandbox", "--dangerously-skip-permissions"} {
				if containsSeq(argv, banned) {
					t.Fatalf("argv must never contain %q: %v", banned, argv)
				}
			}
			for _, seq := range test.wantSeqs {
				if !containsSeq(argv, seq...) {
					t.Fatalf("argv missing %v: %v", seq, argv)
				}
			}
			for _, seq := range test.wantNone {
				if containsSeq(argv, seq...) {
					t.Fatalf("argv must not contain %v: %v", seq, argv)
				}
			}
		})
	}
}

func TestCodexToolPreservesFilePaths(t *testing.T) {
	for _, tc := range []struct {
		item map[string]any
		want any
	}{
		{map[string]any{"type": "image_view", "path": "a.png"}, map[string]any{"path": "a.png"}},
		{map[string]any{"type": "file_change", "changes": []any{map[string]any{"path": "a.txt"}}}, map[string]any{"changes": []any{map[string]any{"path": "a.txt"}}}},
		{map[string]any{"type": "image_view", "arguments": map[string]any{"path": "b.png"}, "image_path": "a.png"}, map[string]any{"input": map[string]any{"path": "b.png"}, "image_path": "a.png"}},
		{map[string]any{"type": "file_change"}, nil},
	} {
		got := (&Parser{}).toolEvent(tc.item, true)[0].Value["input"]
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("input = %#v, want %#v", got, tc.want)
		}
	}
}

func TestCommandClaudeAndCursorOptionsAndImages(t *testing.T) {
	model := "opus"
	effort := "max"
	_, claudeArgv, err := Command("claude", "/w", nil, &model, &effort, nil, false, "inherit", []string{"/tmp/img/image-1.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	for _, seq := range [][]string{
		{"--input-format", "stream-json"},
		{"--model", "opus"},
		{"--effort", "max"},
	} {
		if !containsSeq(claudeArgv, seq...) {
			t.Fatalf("claude argv missing %v: %v", seq, claudeArgv)
		}
	}

	cursorModel := "grok-4.7"
	grokEffort := "xhigh"
	_, cursorArgv, err := Command("cursor", "/w", nil, &cursorModel, &grokEffort, nil, true, "cursor_plan", []string{"/tmp/img/image-1.jpg", "/tmp/img/image-2.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	for _, seq := range [][]string{
		{"--model", "grok-4.7"},
		{"--reasoning-effort", "xhigh"},
		{"--permission-mode", "plan"},
		{"--add-dir", "/tmp/img"},
	} {
		if !containsSeq(cursorArgv, seq...) {
			t.Fatalf("cursor argv missing %v: %v", seq, cursorArgv)
		}
	}
	addDirCount := 0
	for _, arg := range cursorArgv {
		if arg == "--add-dir" {
			addDirCount++
		}
	}
	if addDirCount != 1 {
		t.Fatalf("duplicate --add-dir for same image dir: %v", cursorArgv)
	}

	resumeID := "test-session"
	grokEffort = "off"
	_, resumedCursorArgv, err := Command("cursor", "/w", []string{"/extra"}, &cursorModel, &grokEffort, &resumeID, false, "inherit", []string{"/tmp/img/image-1.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsSeq(resumedCursorArgv, "--reasoning-effort", "none") {
		t.Fatalf("Grok should receive none for off: %v", resumedCursorArgv)
	}
	if !containsSeq(resumedCursorArgv, "--resume", resumeID) || containsSeq(resumedCursorArgv, "--add-dir") {
		t.Fatalf("resumed cursor argv should include --resume and omit --add-dir: %v", resumedCursorArgv)
	}
}

func TestParseClaudeEvents(t *testing.T) {
	lines := []string{
		`{"type":"system","subtype":"init","session_id":"claude-sess-1"}`,
		`{"type":"stream_event","event":{"type":"message_start"}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"Think it through"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Hel"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"lo."}}}`,
		`{"type":"assistant","session_id":"claude-sess-1","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Think it through"},{"type":"text","text":"Hello."},{"type":"tool_use","id":"tu1","name":"Read","input":{"file_path":"README.md"}}]}}`,
		`{"type":"user","session_id":"claude-sess-1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":[{"type":"text","text":"readme body"}]}]}}`,
		`{"type":"assistant","session_id":"claude-sess-1","message":{"role":"assistant","content":[{"type":"text","text":"Done."}]}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"Hello. Done.","session_id":"claude-sess-1","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":3}}`,
	}
	parser := NewParser("claude")
	var events []domain.Event
	var session string
	for _, line := range lines {
		res := parser.Parse(line)
		if res.SessionID != nil {
			session = *res.SessionID
		}
		for _, ev := range res.Events {
			events = append(events, ev.Value)
		}
	}
	if session != "claude-sess-1" {
		t.Fatalf("session=%q", session)
	}
	want := []domain.Event{
		{"type": "thought", "text": "Think it through"},
		{"type": "text", "text": "Hel"},
		{"type": "text", "text": "lo."},
		{"type": "tool", "name": "Read", "input": map[string]any{"file_path": "README.md"}, "output": nil, "status": "running"},
		{"type": "tool", "name": "Read", "input": map[string]any{"file_path": "README.md"}, "output": "readme body", "status": "completed"},
		{"type": "text", "text": "Done."},
		{"type": "usage", "used": 18},
	}
	if !reflect.DeepEqual(events, want) {
		got, _ := json.Marshal(events)
		wantJSON, _ := json.Marshal(want)
		t.Fatalf("events=%s\nwant=%s", got, wantJSON)
	}

	errParser := NewParser("claude")
	errRes := errParser.Parse(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"boom"}`)
	if len(errRes.Events) != 1 || errRes.Events[0].Value["type"] != "error" || errRes.Events[0].Value["message"] != "boom" {
		t.Fatalf("unexpected error result: %#v", errRes.Events)
	}
}

func TestParseCursorEvents(t *testing.T) {
	t.Run("streaming-messages-json", func(t *testing.T) {
		lines := []string{
			`{"type":"system","subtype":"init","session_id":"6eb58a88-ec84-498e-bd1a-6f273bf89279","apiKeySource":"oauth","model":"grok-4.7"}`,
			`{"type":"stream_event","event":{"type":"message_start"},"session_id":"6eb58a88-ec84-498e-bd1a-6f273bf89279"}`,
			`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"Check note.txt"}},"session_id":"6eb58a88-ec84-498e-bd1a-6f273bf89279"}`,
			`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Hel"}},"session_id":"6eb58a88-ec84-498e-bd1a-6f273bf89279"}`,
			`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"lo."}},"session_id":"6eb58a88-ec84-498e-bd1a-6f273bf89279"}`,
			`{"type":"assistant","session_id":"6eb58a88-ec84-498e-bd1a-6f273bf89279","message":{"id":"msg_0","role":"assistant","content":[{"type":"thinking","thinking":"Check note.txt"},{"type":"text","text":"Hello."},{"type":"tool_use","id":"tu1","name":"read_file","input":{"target_file":"note.txt"}}]}}`,
			`{"type":"user","session_id":"6eb58a88-ec84-498e-bd1a-6f273bf89279","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"hello-msg","is_error":false}]}}`,
			`{"type":"assistant","session_id":"6eb58a88-ec84-498e-bd1a-6f273bf89279","message":{"id":"msg_1","role":"assistant","content":[{"type":"text","text":"Done."}]}}`,
			`{"type":"result","subtype":"success","is_error":false,"result":"Done.","session_id":"6eb58a88-ec84-498e-bd1a-6f273bf89279","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":3,"cache_creation_input_tokens":2}}`,
		}
		parser := NewParser("cursor")
		var events []domain.Event
		var session string
		for _, line := range lines {
			res := parser.Parse(line)
			if res.SessionID != nil {
				session = *res.SessionID
			}
			for _, ev := range res.Events {
				events = append(events, ev.Value)
			}
		}
		if session != "6eb58a88-ec84-498e-bd1a-6f273bf89279" {
			t.Fatalf("session=%q", session)
		}
		want := []domain.Event{
			{"type": "thought", "text": "Check note.txt"},
			{"type": "text", "text": "Hel"},
			{"type": "text", "text": "lo."},
			{"type": "tool", "name": "read_file", "input": map[string]any{"target_file": "note.txt"}, "output": nil, "status": "running"},
			{"type": "tool", "name": "read_file", "input": map[string]any{"target_file": "note.txt"}, "output": "hello-msg", "status": "completed"},
			{"type": "text", "text": "Done."},
			{"type": "usage", "used": 20},
		}
		if !reflect.DeepEqual(events, want) {
			got, _ := json.Marshal(events)
			wantJSON, _ := json.Marshal(want)
			t.Fatalf("events=%s\nwant=%s", got, wantJSON)
		}

		rejectedParser := NewParser("cursor")
		_ = rejectedParser.Parse(`{"type":"assistant","message":{"id":"msg_0","role":"assistant","content":[{"type":"tool_use","id":"tu2","name":"run_terminal_command","input":{"command":"rm -rf x"}}]}}`)
		rej := rejectedParser.Parse(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu2","content":"permission required: Edit x was not run, as a headless run cannot ask for approval","is_error":true}]}}`)
		if !rej.CursorRejected || rej.CursorOtherToolResult || len(rej.Events) != 1 || rej.Events[0].Value["status"] != "failed" {
			t.Fatalf("unexpected permission rejection result: %+v", rej)
		}

		errRes := NewParser("cursor").Parse(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["hook blocked"]}`)
		if len(errRes.Events) != 1 || errRes.Events[0].Value["type"] != "error" || errRes.Events[0].Value["message"] != "hook blocked" {
			t.Fatalf("unexpected error result: %#v", errRes.Events)
		}
	})

	t.Run("stream-json-compat", func(t *testing.T) {
		lines := []string{
			`{"type":"system","subtype":"init","session_id":"cursor-sess-1"}`,
			`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"ping"}]}}`,
			`{"type":"retry","subtype":"starting","attempt":1,"session_id":"cursor-sess-1"}`,
			`{"type":"thinking","subtype":"delta","text":"Investigate","timestamp_ms":99}`,
			`{"type":"thinking","subtype":"completed","timestamp_ms":100}`,
			`{"type":"assistant","timestamp_ms":100,"message":{"role":"assistant","content":[{"type":"text","text":"Hel"}]}}`,
			`{"type":"assistant","timestamp_ms":101,"message":{"role":"assistant","content":[{"type":"text","text":"lo"}]}}`,
			`{"type":"assistant","timestamp_ms":102,"message":{"role":"assistant","content":[{"type":"text","text":"Hello"}]}}`,
			`{"type":"tool_call","subtype":"started","call_id":"c1","tool_call":{"function":{"name":"glob","arguments":"{\"target_directory\":\"go.mod\"}"},"startedAtMs":"103"}}`,
			`{"type":"tool_call","subtype":"completed","call_id":"c1","tool_call":{"function":{"name":"glob","arguments":"{\"target_directory\":\"go.mod\"}","result":{"success":{"content":"go.mod"}}},"startedAtMs":"103","completedAtMs":"104"}}`,
			`{"type":"tool_call","subtype":"started","call_id":"c2","tool_call":{"shellToolCall":{"args":{"command":"false"}}}}`,
			`{"type":"tool_call","subtype":"completed","call_id":"c2","tool_call":{"shellToolCall":{"args":{"command":"false"},"result":{"failure":{"command":"false","exitCode":1}}}}}`,
			`{"type":"result","subtype":"success","is_error":false,"result":"Hello","session_id":"cursor-sess-1","usage":{"inputTokens":10,"outputTokens":4,"cacheReadTokens":6,"cacheWriteTokens":0,"reasoningTokens":2}}`,
		}
		parser := NewParser("cursor")
		var events []domain.Event
		var session string
		for _, line := range lines {
			res := parser.Parse(line)
			if res.SessionID != nil {
				session = *res.SessionID
			}
			for _, ev := range res.Events {
				events = append(events, ev.Value)
			}
		}
		if session != "cursor-sess-1" {
			t.Fatalf("session=%q", session)
		}
		want := []domain.Event{
			{"type": "thought", "text": "Investigate"},
			{"type": "text", "text": "Hel"},
			{"type": "text", "text": "lo"},
			{"type": "tool", "name": "glob", "input": map[string]any{"target_directory": "go.mod"}, "output": nil, "status": "running"},
			{"type": "tool", "name": "glob", "input": map[string]any{"target_directory": "go.mod"}, "output": map[string]any{"success": map[string]any{"content": "go.mod"}}, "status": "completed"},
			{"type": "tool", "name": "shellToolCall", "input": map[string]any{"command": "false"}, "output": nil, "status": "running"},
			{"type": "tool", "name": "shellToolCall", "input": map[string]any{"command": "false"}, "output": map[string]any{"failure": map[string]any{"command": "false", "exitCode": float64(1)}}, "status": "failed"},
			{"type": "usage", "used": 20},
		}
		if !reflect.DeepEqual(events, want) {
			got, _ := json.Marshal(events)
			wantJSON, _ := json.Marshal(want)
			t.Fatalf("events=%s\nwant=%s", got, wantJSON)
		}

		fallback := NewParser("cursor").Parse(`{"type":"result","subtype":"success","is_error":false,"result":"only result"}`)
		if len(fallback.Events) != 1 || fallback.Events[0].Value["type"] != "text" || fallback.Events[0].Value["text"] != "only result" {
			t.Fatalf("fallback result failed: %#v", fallback.Events)
		}
	})
}

func TestParsePiToolExecutionLifecycle(t *testing.T) {
	lines := []string{
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","id":"call_1","toolName":"bash"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","toolCall":{"id":"call_1","name":"bash","arguments":{"command":"crit 2>&1 | tail -30"}}}}`,
		`{"type":"tool_execution_start","toolCallId":"call_1","toolName":"bash","args":{"command":"crit 2>&1 | tail -30"}}`,
		`{"type":"tool_execution_update","toolCallId":"call_1","toolName":"bash","args":{"command":"crit 2>&1 | tail -30"},"partialResult":{"content":[]}}`,
		`{"type":"tool_execution_update","toolCallId":"call_1","toolName":"bash","args":{"command":"crit 2>&1 | tail -30"},"partialResult":{"content":[{"type":"text","text":"Review at http://127.0.0.1:63519/\n"}]}}`,
		`{"type":"tool_execution_end","toolCallId":"call_1","toolName":"bash","result":{"content":[{"type":"text","text":"Review finished"}]},"isError":false}`,
		`{"type":"message_end","message":{"role":"toolResult","toolCallId":"call_1","content":[{"type":"text","text":"Review finished"}],"isError":false}}`,
	}
	parser := NewParser("pi")
	var got []ParsedEvent
	for _, line := range lines {
		got = append(got, parser.Parse(line).Events...)
	}
	cmdArgs := map[string]any{"command": "crit 2>&1 | tail -30"}
	want := []ParsedEvent{
		{Key: "pi:call_1", Value: domain.Event{"type": "tool", "name": "bash", "input": nil, "output": nil, "status": "running"}},
		{Key: "pi:call_1", Value: domain.Event{"type": "tool", "name": "bash", "input": cmdArgs, "output": nil, "status": "running"}},
		{Key: "pi:call_1", Value: domain.Event{"type": "tool", "name": "bash", "input": cmdArgs, "output": nil, "status": "running"}},
		{Key: "pi:call_1", Value: domain.Event{"type": "tool", "name": "bash", "input": cmdArgs, "output": nil, "status": "running"}},
		{Key: "pi:call_1", Value: domain.Event{"type": "tool", "name": "bash", "input": cmdArgs, "output": "Review at http://127.0.0.1:63519/\n", "status": "running"}},
		{Key: "pi:call_1", Value: domain.Event{"type": "tool", "name": "bash", "input": cmdArgs, "output": "Review finished", "status": "completed"}},
		{Key: "pi:call_1", Value: domain.Event{"type": "tool", "name": "bash", "input": cmdArgs, "output": "Review finished", "status": "completed"}},
	}
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		t.Fatalf("events=%s\nwant=%s", gotJSON, wantJSON)
	}
}

func TestGrokBinResolution(t *testing.T) {
	home := t.TempDir()
	pathDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", pathDir)
	t.Setenv("SHIORI_GROK_BIN", "")

	// Legacy cursor-agent on PATH is not used implicitly as a fallback.
	if err := os.WriteFile(filepath.Join(pathDir, "cursor-agent"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := GrokBin(); got != "grok" {
		t.Fatalf("without grok installed, GrokBin() = %q, want %q", got, "grok")
	}

	localGrok := filepath.Join(home, ".local", "bin", "grok")
	if err := os.MkdirAll(filepath.Dir(localGrok), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localGrok, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := GrokBin(); got != localGrok {
		t.Fatalf("with ~/.local/bin/grok, GrokBin() = %q, want %q", got, localGrok)
	}

	grokHomeBin := filepath.Join(home, ".grok", "bin", "grok")
	if err := os.MkdirAll(filepath.Dir(grokHomeBin), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(grokHomeBin, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := GrokBin(); got != grokHomeBin {
		t.Fatalf("with ~/.grok/bin/grok, GrokBin() = %q, want %q", got, grokHomeBin)
	}

	if err := os.WriteFile(filepath.Join(pathDir, "grok"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := GrokBin(); got != "grok" {
		t.Fatalf("with grok on PATH, GrokBin() = %q, want %q", got, "grok")
	}

	t.Setenv("SHIORI_GROK_BIN", "/custom/grok-override")
	if got := GrokBin(); got != "/custom/grok-override" {
		t.Fatalf("SHIORI_GROK_BIN override: got %q", got)
	}
}

func TestCommandRejectsAGYOnJSONLPath(t *testing.T) {
	_, _, err := Command("agy", "/tmp", nil, nil, nil, nil, false, "inherit", nil)
	if !errors.Is(err, domain.ErrJSONLRunnerNotAGY) {
		t.Fatalf("agy error = %v", err)
	}
	if strings.Contains(err.Error(), "cannot be launched from the CLI") {
		t.Fatalf("stale agy message: %v", err)
	}
	_, _, err = Command("nope", "/tmp", nil, nil, nil, nil, false, "inherit", nil)
	if err == nil || errors.Is(err, domain.ErrJSONLRunnerNotAGY) || strings.Contains(err.Error(), "agy") {
		t.Fatalf("unknown provider error = %v", err)
	}
}

func TestAgyEditorSymlink(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	for _, key := range []string{"SHIORI_CODEX_BIN", "SHIORI_GROK_BIN", "SHIORI_PI_BIN", "SHIORI_CLAUDE_BIN"} {
		t.Setenv(key, "")
	}
	t.Setenv("SHIORI_STATE_DIR", root)
	editor := filepath.Join(root, "Antigravity.app/Contents/Resources/app/bin/Antigravity")
	if err := os.MkdirAll(filepath.Dir(editor), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(editor, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(editor, filepath.Join(root, "agy")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	t.Setenv("SHIORI_AGY_BIN", "agy")
	if got := Bin("agy"); got != "" {
		t.Fatalf("selected editor as CLI: %q", got)
	}
	link := filepath.Join(root, "agy")
	dir := t.TempDir()
	cliPath := filepath.Join(dir, "agy")
	if err := os.Symlink(editor, cliPath); err != nil {
		t.Fatal(err)
	}
	if got := AgyCandidate(root + ":" + dir); got != link {
		t.Fatalf("first rejected path: %q", got)
	}
	if err := os.Remove(cliPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cliPath, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := AgyCandidate(root + ":" + dir); got != cliPath {
		t.Fatalf("later CLI: %q", got)
	}
	if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_AGY_BIN", "custom-agy")
	if err := os.WriteFile(filepath.Join(root, "local/provider-paths.json"), []byte(`{"agy":"`+link+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := Bin("agy"); got != "" {
		t.Fatalf("selected configured editor as CLI: %q", got)
	}
	resolved, err := filepath.EvalSymlinks(editor)
	entry := Diagnostics(t.Context()).Providers[3]
	if err != nil || entry.Path != link || entry.ResolvedPath != resolved || entry.Error != ErrAgyEditor.Error() || entry.Available {
		t.Fatalf("editor diagnostic: %+v, %v", entry, err)
	}
	cli := filepath.Join(root, "custom-agy")
	if got := resolveBin("agy", map[string]string{"agy": cli}); got != cli {
		t.Fatalf("configured CLI lost precedence: %q", got)
	}
}
