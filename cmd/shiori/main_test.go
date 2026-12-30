package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"golang.org/x/sys/unix"
)

func TestMain(m *testing.M) {
	switch {
	case os.Getenv("SHIORI_TEST_MCP_GATE") == "1":
		os.Exit(subagentMCPGate())
	case os.Getenv("SHIORI_TEST_PROVIDER") == "1":
		os.Exit(fakeProvider())
	case os.Getenv("SHIORI_TEST_CLI") == "1":
		if encoded := os.Getenv("SHIORI_TEST_WEBHOOK_CERT"); encoded != "" {
			der, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				panic(err)
			}
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				panic(err)
			}
			roots := x509.NewCertPool()
			roots.AddCert(cert)
			transport := http.DefaultTransport.(*http.Transport).Clone()
			transport.TLSClientConfig = &tls.Config{RootCAs: roots}
			http.DefaultTransport = transport
		}
		if len(os.Args) > 1 && os.Args[1] == "_test-gate" {
			os.Exit(gateFixture())
		}
		main()
		os.Exit(0)
	default:
		os.Exit(m.Run())
	}
}

func fakeProvider() int {
	// A detached worker can outlive a failed test while waiting for approval.
	time.AfterFunc(time.Minute, func() { os.Exit(2) })
	if os.Getenv("SHIORI_WEBHOOK_SECRET") != "" {
		return 2
	}
	trace, err := os.OpenFile(os.Getenv("SHIORI_TEST_TRACE"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return 2
	}
	defer trace.Close()
	if len(os.Args) < 2 {
		return 2
	}
	fmt.Fprintln(trace, os.Args[1])
	for _, arg := range os.Args[2:] {
		var path string
		if value, ok := strings.CutPrefix(arg, "--image="); ok {
			path = value
		} else if value, ok := strings.CutPrefix(arg, "@"); ok {
			path = value
		}
		if path != "" {
			content, err := os.ReadFile(path)
			if err != nil || !bytes.HasPrefix(content, []byte{0xff, 0xd8}) {
				return 2
			}
			fmt.Fprintln(trace, "image", path)
		}
	}
	switch os.Args[1] {
	case "app-server":
		return fakeCodexAppServer(trace)
	case "exec":
		if os.Getenv("SHIORI_TEST_BLOCK_PROVIDER") == "1" {
			for {
				time.Sleep(time.Second)
			}
		}
		body, _ := io.ReadAll(os.Stdin)
		if memoFails(body) {
			fmt.Fprintln(os.Stderr, "memo failed")
			return 1
		}
		fmt.Fprintln(os.Stdout, `{"type":"thread.started","thread_id":"test-session"}`)
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"type": "item.completed", "item": map[string]any{"type": "agent_message", "id": "sample", "text": "reply " + string(body)},
		})
		return 0
	case "--mode":
		if os.Args[2] == "rpc" {
			fmt.Fprintln(os.Stdout, `SHIORI_MODELS [{"id":"openai-codex/example"}]`)
			return 0
		}
		if path := os.Getenv("SHIORI_TEST_SUBAGENT_RELEASE"); path != "" {
			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, err := os.Stat(path); err == nil {
					break
				}
				if time.Now().After(deadline) {
					return 2
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		body, _ := io.ReadAll(os.Stdin)
		if memoFails(body) {
			fmt.Fprintln(os.Stderr, "memo failed")
			return 1
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"type": "message_update", "assistantMessageEvent": map[string]string{"type": "text_delta", "delta": "pi reply " + string(body)},
		})
		return 0
	case "-p":
		body, _ := io.ReadAll(os.Stdin)
		if memoFails(body) {
			fmt.Fprintln(os.Stderr, "memo failed")
			return 1
		}
		if os.Getenv("SHIORI_TEST_CURSOR") == "1" {
			fmt.Fprintln(trace, "cursor", strings.Join(os.Args[2:], " "))
			if scenario := os.Getenv("SHIORI_TEST_CURSOR_REJECTION"); scenario != "" {
				fmt.Fprintln(os.Stdout, `{"type":"system","subtype":"init","session_id":"cursor-test-session"}`)
				fmt.Fprintln(os.Stdout, `{"type":"assistant","session_id":"cursor-test-session","message":{"id":"msg_0","role":"assistant","content":[{"type":"tool_use","id":"c1","name":"run_terminal_command","input":{"command":"pwd"}}]}}`)
				fmt.Fprintln(os.Stdout, `{"type":"user","session_id":"cursor-test-session","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"permission required: Bash pwd was not run, as a headless run cannot ask for approval","is_error":true}]}}`)
				if scenario == "answer" {
					fmt.Fprintln(os.Stdout, `{"type":"assistant","session_id":"cursor-test-session","message":{"id":"msg_1","role":"assistant","content":[{"type":"text","text":"Answered without the tool"}]}}`)
				}
				if scenario == "other-tool" {
					fmt.Fprintln(os.Stdout, `{"type":"assistant","session_id":"cursor-test-session","message":{"id":"msg_1","role":"assistant","content":[{"type":"tool_use","id":"c2","name":"read_file","input":{"target_file":"note.txt"}}]}}`)
					fmt.Fprintln(os.Stdout, `{"type":"user","session_id":"cursor-test-session","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c2","content":"ok","is_error":false}]}}`)
				}
				return 0
			}
			if strings.Contains(string(body), "Attached image files:") {
				fmt.Fprintln(trace, "cursor-image-prompt")
			}
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"type": "system", "subtype": "init", "session_id": "cursor-test-session",
			})
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"type": "stream_event", "session_id": "cursor-test-session", "event": map[string]any{
					"type": "content_block_delta", "delta": map[string]string{"type": "text_delta", "text": "cursor reply " + string(body)},
				},
			})
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"type": "assistant", "session_id": "cursor-test-session", "message": map[string]any{
					"id": "msg_0", "role": "assistant", "content": []map[string]string{{"type": "text", "text": "cursor reply " + string(body)}},
				},
			})
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"type": "result", "subtype": "success", "is_error": false, "result": "cursor reply " + string(body), "session_id": "cursor-test-session",
			})
			return 0
		}
		fmt.Fprintln(trace, "claude", strings.Join(os.Args[2:], " "))
		promptText := string(body)
		for _, arg := range os.Args[2:] {
			if arg == "--input-format" {
				var envelope struct {
					Type    string `json:"type"`
					Message struct {
						Role    string           `json:"role"`
						Content []map[string]any `json:"content"`
					} `json:"message"`
				}
				if err := json.Unmarshal(body, &envelope); err != nil || envelope.Type != "user" {
					return 2
				}
				for _, block := range envelope.Message.Content {
					if block["type"] == "image" {
						fmt.Fprintln(trace, "claude-image-input")
					}
					if block["type"] == "text" {
						if text, ok := block["text"].(string); ok {
							promptText = text
						}
					}
				}
				break
			}
		}
		if strings.Contains(promptText, "hold-for-queue") {
			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, err := os.Stat(os.Getenv("SHIORI_TEST_TRACE") + ".release"); err == nil {
					break
				}
				if time.Now().After(deadline) {
					return 2
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"type": "system", "subtype": "init", "session_id": "claude-test-session",
		})
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"type": "stream_event", "event": map[string]any{
				"type": "content_block_delta", "delta": map[string]string{"type": "text_delta", "text": "claude reply " + promptText},
			},
		})
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"type": "assistant", "session_id": "claude-test-session", "message": map[string]any{
				"role": "assistant", "content": []map[string]string{{"type": "text", "text": "claude reply " + promptText}},
			},
		})
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"type": "result", "subtype": "success", "is_error": false, "result": "claude reply " + promptText, "session_id": "claude-test-session",
		})
		return 0
	case "models":
		if os.Getenv("SHIORI_TEST_CURSOR") == "1" {
			fmt.Fprintln(os.Stdout, "You are logged in with cursor.com.\n\nDefault model: grok-4.7\n\nAvailable models:\n  - default\n  * grok-4.7 (default)\n  - cursor-test")
			return 0
		}
		if os.Getenv("SHIORI_TEST_SLOW_MODELS") == "1" {
			for i := 0; i < 200; i++ {
				if _, err := os.Stat(os.Getenv("SHIORI_TEST_TRACE") + ".release"); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		fmt.Fprintln(os.Stdout, "fake-model\tTest model")
		return 0
	case "--json":
		fmt.Fprintln(os.Stdout, `[{"tool":"codex","window":"weekly","remaining":95,"note":"fixture"}]`)
		return 0
	case "acp":
	default:
		return 2
	}
	if len(os.Args) < 3 || os.Args[2] != "--disable-telemetry" {
		return 2
	}
	fmt.Fprintln(trace, "acp-args", strings.Join(os.Args[1:], " "))
	// An inherited UI stream would keep the peer from observing EOF.
	ignoredFDs := map[int]bool{}
	for _, field := range strings.Split(os.Getenv("SHIORI_TEST_IGNORED_SOCKET_FDS"), ",") {
		if fd, err := strconv.Atoi(strings.TrimSpace(field)); err == nil {
			ignoredFDs[fd] = true
		}
	}
	for fd := 3; fd < 20; fd++ {
		if ignoredFDs[fd] {
			continue
		}
		if _, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE); err == nil {
			return 2
		}
	}
	enc := json.NewEncoder(os.Stdout)
	reply := func(id any, result any) { _ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}) }
	decoder := json.NewDecoder(os.Stdin)
	var promptID any
	answered := 0
	for {
		var msg struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				ModeID string `json:"modeId"`
				Prompt []struct{ Text string }
			}
			Result struct {
				Outcome struct{ Outcome, OptionID string }
			}
		}
		if err := decoder.Decode(&msg); err != nil {
			return 0
		}
		if msg.Method != "" {
			fmt.Fprintln(trace, msg.Method)
		}
		switch msg.Method {
		case "initialize", "session/set_model":
			reply(msg.ID, map[string]any{})
		case "session/set_mode":
			fmt.Fprintln(trace, "session/set_mode", msg.Params.ModeID)
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": "test-acp-session",
				"update":    map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": msg.Params.ModeID},
			}})
			reply(msg.ID, map[string]any{})
		case "session/new", "session/load":
			reply(msg.ID, map[string]any{
				"sessionId": "test-acp-session",
				"modes":     map[string]any{"currentModeId": "default"},
			})
		case "session/prompt":
			switch msg.Params.Prompt[0].Text {
			case "permissions":
				promptID, answered = msg.ID, 0
				for _, id := range []string{"p1", "p2"} {
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": "session/request_permission",
						"params": map[string]any{"requestId": id, "title": "Test permission", "options": []map[string]string{
							{"optionId": "allow", "kind": "allow_once"}, {"optionId": "reject", "kind": "reject_once"},
						}}})
				}
			case "stop on EOF":
				promptID = msg.ID
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": "p-stop", "method": "session/request_permission",
					"params": map[string]any{"requestId": "p-stop", "options": []map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "reject", "kind": "reject_once"}}}})
			case "remember read-only", "changed arguments":
				promptID = msg.ID
				command := "git worktree list"
				if msg.Params.Prompt[0].Text == "changed arguments" {
					command += " --porcelain"
				}
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": "p-remember", "method": "session/request_permission",
					"params": map[string]any{
						"toolCall": map[string]any{"kind": "execute", "title": "List worktrees", "rawInput": map[string]string{"CommandLine": command}},
						"options":  []map[string]string{{"optionId": "allow", "kind": "allow_once"}},
					}})
			case "read-only probe", "wrapped read-only probe":
				promptID = msg.ID
				command := "ls"
				if msg.Params.Prompt[0].Text == "wrapped read-only probe" {
					command = "/bin/zsh -lc 'ls | head -20'"
				}
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": "p-readonly", "method": "session/request_permission",
					"params": map[string]any{
						"sessionId": "test-acp-session",
						"toolCall":  map[string]any{"kind": "execute", "title": "List files", "rawInput": map[string]string{"CommandLine": command}},
						"options":   []map[string]string{{"optionId": "allow", "kind": "allow_once"}, {"optionId": "reject", "kind": "reject_once"}},
					}})
			default:
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"update": map[string]any{
					"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "ACP answer"},
				}}})
				reply(msg.ID, map[string]string{"stopReason": "end_turn"})
			}
		case "session/cancel":
			reply(promptID, map[string]string{"stopReason": "cancelled"})
		case "":
			fmt.Fprintln(trace, "permission", msg.ID, msg.Result.Outcome.Outcome, msg.Result.Outcome.OptionID)
			if (msg.ID == "p-remember" || msg.ID == "p-readonly") && msg.Result.Outcome.OptionID == "allow" {
				reply(promptID, map[string]string{"stopReason": "end_turn"})
			}
			if msg.ID == "p-readonly" && msg.Result.Outcome.OptionID == "reject" {
				// A denied command means the agent finishes the prompt without executing it.
				reply(promptID, map[string]string{"stopReason": "end_turn"})
			}
			if (msg.ID == "p1" || msg.ID == "p2") && msg.Result.Outcome.Outcome == "selected" {
				answered++
				if answered == 2 {
					reply(promptID, map[string]string{"stopReason": "end_turn"})
				}
			}
		}
	}
}

func fakeCodexAppServer(trace *os.File) int {
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	var shellApprovals bool
	for {
		var request struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := decoder.Decode(&request); err != nil {
			return 0
		}
		switch request.Method {
		case "initialize":
			_ = encoder.Encode(map[string]any{"id": request.ID, "result": map[string]any{}})
		case "initialized":
		case "model/list":
			_ = encoder.Encode(map[string]any{"id": request.ID, "result": map[string]any{"data": []map[string]any{{"id": "fake-codex-model", "displayName": "Fake Codex"}}}})
		case "thread/start", "thread/resume":
			policy, _ := request.Params["approvalPolicy"].(map[string]any)
			granular, _ := policy["granular"].(map[string]any)
			shellApprovals, _ = granular["sandbox_approval"].(bool)
			fmt.Fprintln(trace, "codex", request.Method, request.Params["sandbox"], request.Params["threadId"])
			_ = encoder.Encode(map[string]any{"id": request.ID, "result": map[string]any{"thread": map[string]any{"id": "test-session"}}})
		case "turn/start":
			if os.Getenv("SHIORI_TEST_BLOCK_PROVIDER") == "1" {
				for {
					time.Sleep(time.Second)
				}
			}
			var prompt string
			inputs, _ := request.Params["input"].([]any)
			for _, raw := range inputs {
				input, _ := raw.(map[string]any)
				switch input["type"] {
				case "text":
					prompt, _ = input["text"].(string)
				case "localImage":
					path, _ := input["path"].(string)
					content, err := os.ReadFile(path)
					if err != nil || !bytes.HasPrefix(content, []byte{0xff, 0xd8}) {
						return 2
					}
					fmt.Fprintln(trace, "image", path)
				}
			}
			if memoFails([]byte(prompt)) || (prompt != "" && prompt == os.Getenv("SHIORI_TEST_CODEX_FAIL_PROMPT")) {
				fmt.Fprintln(os.Stderr, "memo failed")
				return 1
			}
			_ = encoder.Encode(map[string]any{"id": request.ID, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})
			if command := os.Getenv("SHIORI_TEST_CODEX_COMMAND_APPROVAL"); command != "" || os.Getenv("SHIORI_TEST_CODEX_PERMISSION") == "1" {
				method := "mcpServer/elicitation/request"
				params := map[string]any{
					"threadId": "test-session", "turnId": "turn-1", "serverName": "node_repl", "mode": "form", "message": "Allow app?",
					"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}},
					"_meta":           map[string]any{"codex_approval_kind": "mcp_tool_call"},
				}
				if command != "" {
					if !shellApprovals {
						return 2
					}
					method = "item/commandExecution/requestApproval"
					params = map[string]any{"threadId": "test-session", "turnId": "turn-1", "itemId": "exec-1", "command": command, "kind": "command"}
				}
				_ = encoder.Encode(map[string]any{"id": 99, "method": method, "params": params})
				var answer struct {
					ID     int            `json:"id"`
					Result map[string]any `json:"result"`
				}
				if err := decoder.Decode(&answer); err != nil || answer.ID != 99 {
					return 2
				}
				if err := json.NewEncoder(trace).Encode(answer.Result); err != nil {
					return 2
				}
				if command != "" && answer.Result["decision"] == "accept" {
					_ = encoder.Encode(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "test-session", "item": map[string]any{"type": "commandExecution", "id": "exec-1", "status": "completed"}}})
				}
			}
			_ = encoder.Encode(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "test-session", "item": map[string]any{"type": "agentMessage", "id": "sample", "text": "reply " + prompt}}})
			_ = encoder.Encode(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "test-session", "turn": map[string]any{"status": "completed"}}})
		}
	}
}

// memoFails makes the fake provider fail only the handoff memo turn.
func memoFails(body []byte) bool {
	return os.Getenv("SHIORI_TEST_MEMO_FAIL") == "1" &&
		strings.Contains(string(body), "Prepare a handoff memo")
}

type fixture struct {
	t           *testing.T
	root, trace string
	bin         string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "shiori-go3-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{t, root, filepath.Join(root, "trace"), bin}
	fake := filepath.Join(root, "fake-agent")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nSHIORI_TEST_PROVIDER=1 exec \"$SHIORI_TEST_BIN\" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	fakeCursor := filepath.Join(root, "fake-cursor")
	if err := os.WriteFile(fakeCursor, []byte("#!/bin/sh\nSHIORI_TEST_CURSOR=1 SHIORI_TEST_PROVIDER=1 exec \"$SHIORI_TEST_BIN\" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	// A killed core cannot run its deferred MCP and attachment cleanup.
	t.Setenv("TMPDIR", root)
	t.Setenv("SHIORI_STATE_DIR", filepath.Join(root, "state"))
	// Keep agy enabled for tests that use a fake provider binary.
	// Clear inherited overrides so the test environment is deterministic.
	t.Setenv("SHIORI_DISABLED_PROVIDERS", "")
	t.Setenv("SHIORI_TEST_TRACE", f.trace)
	t.Setenv("SHIORI_TEST_BIN", bin)
	t.Setenv("SHIORI_WEBHOOK_SECRET", "synthetic-fixture-token")
	t.Setenv("SHIORI_HEARTBEAT_MS", "0")
	for _, key := range []string{"CODEX", "PI", "AGY", "CLAUDE", "QUOTA"} {
		t.Setenv("SHIORI_"+key+"_BIN", fake)
	}
	t.Setenv("SHIORI_GROK_BIN", fakeCursor)
	var inheritedSockets []string
	for fd := 3; fd < 20; fd++ {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC != 0 {
			continue
		}
		if _, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE); err == nil {
			inheritedSockets = append(inheritedSockets, strconv.Itoa(fd))
		}
	}
	if len(inheritedSockets) > 0 {
		t.Setenv("SHIORI_TEST_IGNORED_SOCKET_FDS", strings.Join(inheritedSockets, ","))
	}
	return f
}

func (f fixture) command(args ...string) *exec.Cmd {
	cmd := exec.Command(f.bin, args...)
	cmd.Env = append(os.Environ(), "SHIORI_TEST_CLI=1")
	cmd.Dir = f.root
	return cmd
}

func (f fixture) call(args ...string) []byte {
	f.t.Helper()
	cmd := f.command(args...)
	var log bytes.Buffer
	cmd.Stderr = &log
	result, err := cmd.Output()
	if err != nil {
		f.t.Fatalf("CLI %s: %v %s", args[0], err, log.String())
	}
	return result
}

func (f fixture) readTrace() string {
	b, _ := os.ReadFile(f.trace)
	return string(b)
}

func TestCLICursorPermissionModeAndRejectedTools(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct{ scenario, status string }{
		{"denied", "error"}, {"", "completed"}, {"answer", "completed"}, {"other-tool", "completed"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			cmd := f.command("run", "--provider", "grok", "--permission-mode", "cursor_plan", "--json", "test")
			cmd.Env = append(cmd.Env, "SHIORI_TEST_CURSOR_REJECTION="+tc.scenario)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if (err != nil) != (tc.status == "error") {
				t.Fatalf("run error = %v, stderr = %s", err, stderr.String())
			}
			var thread domain.Thread
			if err := json.Unmarshal(out, &thread); err != nil {
				t.Fatal(err)
			}
			turn := thread.Turns[len(thread.Turns)-1]
			if thread.Provider != "cursor" || thread.PermissionMode != "cursor_plan" || turn.Status != tc.status {
				t.Fatalf("thread = %+v, turn = %+v", thread, turn)
			}
			if tc.status == "error" && (turn.ErrorKind != domain.ErrorKindSandbox || !strings.Contains(stderr.String(), "permission denied")) {
				t.Fatalf("turn = %+v, stderr = %s", turn, stderr.String())
			}
		})
	}
	if !strings.Contains(f.readTrace(), "--permission-mode plan") {
		t.Fatal("Cursor did not receive --permission-mode plan")
	}
	id := strings.TrimSpace(strings.TrimPrefix(string(f.call("draft", "--provider", "cursor", "--permission-mode", "cursor_ask", "first")), "shiori://thread/"))
	data := f.call("run", "--session", id, "--permission-mode", "cursor_force", "--json", "second")
	var resumed domain.Thread
	if err := json.Unmarshal(data, &resumed); err != nil || resumed.PermissionMode != "cursor_force" {
		t.Fatalf("resumed mode: %+v, error: %v", resumed, err)
	}
	if !strings.Contains(f.readTrace(), "--always-approve") {
		t.Fatal("Cursor did not receive --always-approve on resumed thread")
	}
	if err := f.command("draft", "--provider", "cursor", "--permission-mode", "claude_plan", "invalid").Run(); err == nil {
		t.Fatal("provider-incompatible mode was accepted")
	}
}

type testConn struct {
	t    *testing.T
	conn *socketapi.Client
}

type testReply struct {
	Result json.RawMessage
	Error  *socketapi.Error
}

func (s *testConn) request(method string, params any) testReply {
	ctx, cancel := context.WithTimeout(s.t.Context(), 10*time.Second)
	defer cancel()
	var result testReply
	err := s.conn.Call(ctx, method, params, &result.Result)
	if err != nil && !errors.As(err, &result.Error) {
		result.Error = &socketapi.Error{Code: connect.CodeOf(err).String(), Message: err.Error()}
	}
	return result
}

func (s *testConn) send(method string, params any) <-chan testReply {
	done := make(chan testReply, 1)
	go func() { done <- s.request(method, params) }()
	return done
}

func (s *testConn) call(method string, params any, wantError string, dst any) {
	s.t.Helper()
	reply := s.request(method, params)
	if wantError != "" {
		if reply.Error == nil || reply.Error.Code != wantError {
			s.t.Fatalf("%s: expected %s, got %+v", method, wantError, reply.Error)
		}
		return
	}
	if reply.Error != nil {
		s.t.Fatalf("%s: %+v", method, reply.Error)
	}
	if dst != nil {
		if err := json.Unmarshal(reply.Result, dst); err != nil {
			s.t.Fatal(err)
		}
	}
}

// safeBuffer is a mutex-guarded bytes.Buffer that captures the output of a
// running child process. os/exec copies into it from a background goroutine,
// so tests may read it concurrently with the writes.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (f fixture) ui() (*testConn, *exec.Cmd, *safeBuffer) {
	f.t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, fd := range fds {
		unix.CloseOnExec(fd)
	}
	left, right := os.NewFile(uintptr(fds[0]), "ui"), os.NewFile(uintptr(fds[1]), "core")
	defer left.Close()
	defer right.Close()
	conn, err := net.FileConn(left)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = conn.Close() })
	cmd := f.command("_serve-ui")
	cmd.Stdin = right
	var stderr safeBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = conn.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return &testConn{t: f.t, conn: socketapi.NewClient(conn)}, cmd, &stderr
}

func waitForExit(t *testing.T, cmd *exec.Cmd) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatal("process did not exit")
		return nil
	}
}

type testMutation struct {
	ID              string `json:"id"`
	DraftGeneration uint64 `json:"draftGeneration"`
	TurnID          string `json:"turnId,omitempty"`
}

func (s *testConn) draft(id, provider, prompt string) testMutation {
	s.t.Helper()
	method := "threads.createDraft"
	if id != "" {
		method = "threads.saveDraft"
	}
	var out testMutation
	params := map[string]any{"draft": map[string]string{"provider": provider, "prompt": prompt}}
	if id != "" {
		params["id"] = id
	}
	s.call(method, params, "", &out)
	if out.ID == "" || out.DraftGeneration == 0 {
		s.t.Fatalf("draft missing ID or generation: %+v", out)
	}
	return out
}

func (s *testConn) thread(id, status string) domain.Thread {
	s.t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for {
		var thread domain.Thread
		s.call("threads.get", map[string]string{"id": id}, "", &thread)
		if thread.Status == status {
			return thread
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("thread status = %s, want %s", thread.Status, status)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestNamedServeIsReadOnlyAndSharesLock(t *testing.T) {
	f := newFixture(t)
	link := strings.TrimSpace(string(f.call("draft", "--provider", "agy", "stay draft")))
	id := strings.TrimPrefix(link, "shiori://thread/")
	cmd := f.command("serve", "--exit-on-stdin-close")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = in.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	ready := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(out).ReadString('\n'); ready <- line }()
	var path string
	select {
	case line := <-ready:
		path = strings.TrimSpace(strings.TrimPrefix(line, "socket: "))
	case <-time.After(5 * time.Second):
		t.Fatal("named serve never became ready")
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	socket := &testConn{t: t, conn: socketapi.NewClient(conn)}
	socket.call("threads.list", nil, "", nil)
	socket.call("projects.list", nil, "", nil)
	socket.thread(id, "draft")
	for _, method := range []string{"threads.send", "threads.stop", "threads.answerPermission", "threads.handoff", "threads.createDraft", "threads.saveDraft", "threads.delete", "threads.archive", "threads.unarchive", "projects.add", "projects.update", "projects.remove", "models.list", "quota.get"} {
		socket.call(method, nil, "unimplemented", nil)
	}
	_, lockedUI, stderr := f.ui()
	if err := waitForExit(t, lockedUI); err == nil || !strings.Contains(stderr.String(), "serve.lock") {
		t.Fatalf("UI did not respect serve lock: %v %s", err, stderr.String())
	}
	for _, args := range [][]string{{"_provider-child", "agy"}, {"_agy-child"}, {"_serve-ui"}, {"_run-worker", id}, {"serve", "--port=8080"}} {
		if err := f.command(args...).Run(); err == nil {
			t.Fatalf("entry %s was accepted", args[0])
		}
	}
	socket.call("threads.get", map[string]string{"id": strings.Repeat("x", socketapi.RequestLimit)}, "request_too_large", nil)
	socket.call("threads.list", nil, "", nil)
	if trace := f.readTrace(); trace != "" {
		t.Fatalf("read-only or CLI draft operation launched a fake provider: %q", trace)
	}
	_ = in.Close()
	if err := waitForExit(t, cmd); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("serve left the socket behind: %v", err)
	}
}

func TestUIProviderSwitchPassesRecentTurnsToNewPiSession(t *testing.T) {
	f := newFixture(t)
	failedPrompt := "Review the design and leave the files untouched."
	t.Setenv("SHIORI_TEST_CODEX_FAIL_PROMPT", failedPrompt)
	socket, cmd, stderr := f.ui()
	defer func() {
		_ = socket.conn.Close()
		if err := waitForExit(t, cmd); err != nil {
			t.Fatalf("UI exit: %v %s", err, stderr.String())
		}
	}()

	send := func(id, provider, prompt, status string) domain.Thread {
		t.Helper()
		draft := socket.draft(id, provider, prompt)
		socket.call("threads.send", draft, "", nil)
		return socket.thread(draft.ID, status)
	}
	first := send("", "codex", "old prompt outside the window", "idle")
	send(first.ID, "codex", "review only", "idle")
	send(first.ID, "codex", "focus on keyboard navigation", "idle")
	send(first.ID, "codex", failedPrompt, "error")

	switched := send(first.ID, "pi", "Continue", "idle")
	turn := switched.Turns[len(switched.Turns)-1]
	if turn.Prompt != "Continue" {
		t.Fatalf("stored prompt = %q", turn.Prompt)
	}
	answer := domain.TurnText(turn)
	for _, want := range []string{"reply review only", "reply focus on keyboard navigation", failedPrompt, "## Current instructions\n\nContinue"} {
		if !strings.Contains(answer, want) {
			t.Fatalf("new session is missing %q in %q", want, answer)
		}
	}
	if strings.Contains(answer, "old prompt outside the window") {
		t.Fatalf("new session received more than three turns: %q", answer)
	}

	resumed := send(first.ID, "pi", "Thank you", "idle")
	if answer := domain.TurnText(resumed.Turns[len(resumed.Turns)-1]); answer != "pi reply Thank you" {
		t.Fatalf("resumed Pi session received extra context: %q", answer)
	}
}

func TestUIAgyPermissionModesAndNoLocalAutoApprove(t *testing.T) {
	f := newFixture(t)
	socket, cmd, stderr := f.ui()
	defer func() {
		_ = socket.conn.Close()
		if err := waitForExit(t, cmd); err != nil {
			t.Fatalf("UI exit: %v %s", err, stderr.String())
		}
	}()

	permission := func(turn domain.Turn) domain.Event {
		for _, event := range turn.Events {
			if event["type"] == "permission" {
				return event
			}
		}
		t.Fatalf("permission event missing: %+v", turn.Events)
		return nil
	}

	// 1. The default inherit mode and legacy read_only mode use the provider's approval behavior.
	draft := socket.draft("", "agy", "read-only probe")
	socket.call("threads.setPermissionMode", map[string]any{"id": draft.ID, "permissionMode": "read_only"}, "", nil)
	var turn1 testMutation
	socket.call("threads.send", draft, "", &turn1)
	waiting := socket.thread(draft.ID, "waiting_permission")
	for _, asJSON := range []bool{false, true} {
		args := []string{"wait", draft.ID, "--return-on-permission", "--timeout", "3"}
		if asJSON {
			args = append(args, "--json")
		}
		wait := f.command(args...)
		out, err := wait.Output()
		if err == nil || wait.ProcessState.ExitCode() != 2 {
			t.Fatalf("wait %v: %v %s", args, err, out)
		}
		if asJSON {
			var got domain.Thread
			if json.Unmarshal(out, &got) != nil || got.ID != draft.ID || got.Status != "waiting_permission" {
				t.Fatalf("wait JSON: %s", out)
			}
		} else if len(out) != 0 {
			t.Fatalf("unexpected wait stdout: %s", out)
		}
	}
	event := permission(waiting.Turns[0])
	if options, _ := json.Marshal(event["options"]); bytes.Contains(options, []byte("shiori:remember-read-only")) {
		t.Fatalf("unexpected remember option in event: %+v", event)
	}
	socket.call("threads.answerPermission", map[string]any{"id": draft.ID, "turnId": turn1.TurnID, "requestId": event["requestId"], "optionId": optionIDForKind(t, event, "allow_once")}, "", nil)
	socket.thread(draft.ID, "idle")

	// 2. agy_plan reuses the read_only ACP process because neither mode exposes create_draft.
	//    A switch to a writable mode (agy_accept_edits, agy_auto, or inherit) refreshes the MCP tool list
	//    by restarting ACP and resuming with session/load. Writable modes share the new ACP process.
	for _, tc := range []struct {
		mode   string
		prompt string
	}{
		{"agy_plan", "turn plan"},
		{"agy_accept_edits", "turn accept-edits"},
		{"agy_auto", "turn auto"},
		{"inherit", "turn back to inherit"},
	} {
		socket.call("threads.setPermissionMode", map[string]any{"id": draft.ID, "permissionMode": tc.mode}, "", nil)
		next := socket.draft(draft.ID, "agy", tc.prompt)
		socket.call("threads.send", next, "", nil)
		done := socket.thread(draft.ID, "idle")
		last := done.Turns[len(done.Turns)-1]
		for _, ev := range last.Events {
			if ev["type"] == "raw" && strings.Contains(fmt.Sprint(ev["line"]), "current_mode_update") {
				t.Fatalf("current_mode_update leaked as raw event: %+v", ev)
			}
		}
	}
	trace := f.readTrace()
	if strings.Count(trace, "acp\n") != 2 {
		t.Fatalf("read-only -> write-enabled transition should restart ACP once and reuse within each group:\n%s", trace)
	}
	for _, want := range []string{
		"acp-args acp --disable-telemetry\n",
		"session/set_mode plan\n",
		"session/set_mode accept-edits\n",
		"session/set_mode auto\n",
		"session/set_mode default\n",
	} {
		if !strings.Contains(trace, want) {
			t.Fatalf("trace missing %q:\n%s", want, trace)
		}
	}

	// 3. allow_all restarts ACP with --sandbox --dangerously-skip-permissions.
	socket.call("threads.setPermissionMode", map[string]any{"id": draft.ID, "permissionMode": "allow_all"}, "", nil)
	next := socket.draft(draft.ID, "agy", "turn allow_all")
	socket.call("threads.send", next, "", nil)
	socket.thread(draft.ID, "idle")

	// 4. agy_turbo restarts ACP with --dangerously-skip-permissions and no sandbox.
	socket.call("threads.setPermissionMode", map[string]any{"id": draft.ID, "permissionMode": "agy_turbo"}, "", nil)
	next = socket.draft(draft.ID, "agy", "turn turbo")
	socket.call("threads.send", next, "", nil)
	socket.thread(draft.ID, "idle")

	trace = f.readTrace()
	if strings.Count(trace, "acp\n") != 4 {
		t.Fatalf("expected 4 ACP launches (standard read-only, standard write, allow_all, agy_turbo):\n%s", trace)
	}
	if !strings.Contains(trace, "acp-args acp --disable-telemetry --sandbox --dangerously-skip-permissions\n") {
		t.Fatalf("allow_all flags missing:\n%s", trace)
	}
	if !strings.Contains(trace, "acp-args acp --disable-telemetry --dangerously-skip-permissions\n") {
		t.Fatalf("agy_turbo flags missing:\n%s", trace)
	}
}

func TestUIExhaustedQuotaKeepsDraftAndQueue(t *testing.T) {
	f := newFixture(t)
	t.Setenv("SHIORI_QUOTA_BIN", writeFakeScript(t, f.root, "fake-quota", `cat "$SHIORI_TEST_TRACE.quota"`))
	setRemaining := func(remaining string) {
		t.Helper()
		rows := `[{"tool":"codex","window":"weekly","remaining":` + remaining + `,"note":"live"}]`
		if err := os.WriteFile(f.trace+".quota", []byte(rows), 0600); err != nil {
			t.Fatal(err)
		}
	}
	setRemaining("0")
	socket, _, _ := f.ui()
	socket.call("quota.get", nil, "", nil)
	draft := socket.draft("", "codex", "kept draft")
	socket.call("threads.send", draft, "quota_exhausted", nil)
	socket.call("threads.enqueue", map[string]string{"id": draft.ID, "prompt": "kept queue entry"}, "", nil)
	socket.call("threads.sendQueued", map[string]string{"id": draft.ID}, "quota_exhausted", nil)
	if thread := socket.thread(draft.ID, "draft"); len(thread.QueuedMessages) != 1 ||
		thread.Draft == nil || thread.Draft.Prompt != "kept draft" || len(thread.Turns) != 0 {
		t.Fatalf("blocked quota changed the draft or queue: %+v", thread)
	}

	setRemaining("0.01")
	socket.call("quota.get", nil, "", nil)
	socket.call("threads.sendQueued", map[string]string{"id": draft.ID}, "", nil)
	if thread := socket.thread(draft.ID, "idle"); len(thread.QueuedMessages) != 0 || len(thread.Turns) != 1 ||
		thread.Turns[0].Prompt != "kept queue entry" {
		t.Fatalf("queue did not resume with a positive quota: %+v", thread)
	}
}

func TestUIDedicatedSendPermissionAndDisconnect(t *testing.T) {
	f := newFixture(t)
	t.Setenv("SHIORI_TEST_SLOW_MODELS", "1")
	socket, cmd, stderr := f.ui()
	empty := socket.draft("", "agy", "")
	socket.call("threads.send", empty, "invalid_params", nil)
	d := socket.draft(empty.ID, "agy", "permissions")
	socket.call("threads.setPermissionMode", map[string]any{"id": d.ID, "permissionMode": "ask"}, "", nil)
	socket.thread(d.ID, "draft")
	socket.call("threads.send", empty, "conflict", nil)
	if strings.Contains(f.readTrace(), "acp") {
		t.Fatal("a draft operation started ACP")
	}
	models := socket.send("models.list", nil)
	send := socket.send("threads.send", d)
	var initial testMutation
	if r := <-send; r.Error != nil || json.Unmarshal(r.Result, &initial) != nil || initial.TurnID == "" {
		t.Fatalf("explicit send was blocked behind model lookup: %+v", r)
	}
	if err := os.WriteFile(f.trace+".release", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if r := <-models; r.Error != nil || !bytes.Contains(r.Result, []byte("fake-model")) {
		t.Fatalf("bad models response: %+v", r)
	}
	socket.call("quota.get", nil, "", nil)
	socket.call("threads.send", d, "conflict", nil)
	waiting := waitForBothPermissions(t, func() domain.Thread { return socket.thread(d.ID, "waiting_permission") })
	var pending []domain.Event
	for _, event := range waiting.Turns[len(waiting.Turns)-1].Events {
		if event["type"] == "permission" && event["decision"] == nil {
			pending = append(pending, event)
		}
	}
	if len(pending) != 2 {
		t.Fatalf("expected two pending permissions: %+v", waiting.Turns[len(waiting.Turns)-1].Events)
	}
	socket.call("threads.answerPermission", map[string]any{"id": d.ID, "turnId": initial.TurnID, "requestId": pending[0]["requestId"], "optionId": "bad"}, "conflict", nil)
	for i, event := range pending {
		kind := "allow_once"
		if i == 0 {
			kind = "reject_once"
		}
		socket.call("threads.answerPermission", map[string]any{"id": d.ID, "turnId": initial.TurnID, "requestId": event["requestId"], "optionId": optionIDForKind(t, event, kind)}, "", nil)
	}
	socket.thread(d.ID, "idle")
	next := socket.draft(d.ID, "agy", "next turn")
	socket.call("threads.send", next, "", nil)
	if thread := socket.thread(d.ID, "idle"); len(thread.Turns) != 2 {
		t.Fatalf("expected two turns: %+v", thread)
	}
	trace := f.readTrace()
	if strings.Count(trace, "acp\n") != 1 || strings.Count(trace, "session/new\n") != 1 || strings.Count(trace, "session/prompt\n") != 2 {
		t.Fatalf("ACP was not reused for an explicit follow-up: %s", trace)
	}
	stop := socket.draft(d.ID, "agy", "permissions")
	var final testMutation
	socket.call("threads.send", stop, "", &final)
	staleWaiting := socket.thread(d.ID, "waiting_permission")
	var staleRequest string
	var staleCard domain.Event
	for _, event := range staleWaiting.Turns[len(staleWaiting.Turns)-1].Events {
		if event["type"] == "permission" && event["decision"] == nil {
			staleCard = event
			staleRequest, _ = event["requestId"].(string)
		}
	}
	if staleRequest == "" || staleRequest == "p1" {
		t.Fatalf("permission card request ID: %q", staleRequest)
	}
	// Answering against the previous turn's ID must conflict even with the
	// live public request ID and a valid public option from the same card.
	staleOption := optionIDForKind(t, staleCard, "reject_once")
	socket.call("threads.answerPermission", map[string]any{"id": d.ID, "turnId": initial.TurnID, "requestId": staleRequest, "optionId": staleOption}, "conflict", nil)
	if final.TurnID == initial.TurnID {
		t.Fatal("permission turns unexpectedly share an ID")
	}
	_ = socket.conn.Close()
	if err := waitForExit(t, cmd); err != nil {
		t.Fatalf("UI EOF did not shut down the core: %v %s", err, stderr.String())
	}
	var thread domain.Thread
	if err := json.Unmarshal(f.call("show", d.ID, "--json"), &thread); err != nil || thread.Status != "stopped" {
		t.Fatalf("EOF did not persist a stopped turn: %s %v", thread.Status, err)
	}
	trace = f.readTrace()
	if !strings.Contains(trace, "permission p1 cancelled") || !strings.Contains(trace, "session/cancel\n") {
		t.Fatalf("EOF did not cancel the permission and prompt: %s", trace)
	}
	restart, restartCmd, restartStderr := f.ui()
	restart.thread(d.ID, "stopped")
	_ = restart.conn.Close()
	if err := waitForExit(t, restartCmd); err != nil {
		t.Fatalf("UI restart failed: %s", restartStderr.String())
	}
	if trace != f.readTrace() {
		t.Fatal("restart or polling started an ACP session")
	}
}

func TestUIAttachmentsReachCLIProviders(t *testing.T) {
	for _, provider := range []string{"codex", "pi"} {
		t.Run(provider, func(t *testing.T) {
			f := newFixture(t)
			socket, cmd, stderr := f.ui()
			var photo bytes.Buffer
			if err := jpeg.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 3, 3)), nil); err != nil {
				t.Fatal(err)
			}
			prompt := "@user text"
			pasted := strings.Repeat("Pasted log message\n", 14000)
			attachments := []domain.Attachment{{Text: pasted}, {Image: photo.Bytes()}}
			draft := domain.Draft{Provider: provider, Prompt: prompt, Attachments: attachments}
			var saved testMutation
			socket.call("threads.createDraft", map[string]any{"draft": draft}, "", &saved)
			socket.call("threads.send", saved, "", nil)
			thread := socket.thread(saved.ID, "idle")
			turn := thread.Turns[0]
			want := "reply " + prompt + "\n\n" + pasted
			if provider == "pi" {
				want = "pi " + want
			}
			if len(turn.Attachments) != 2 || !bytes.Equal(turn.Attachments[1].Image, photo.Bytes()) || turn.Attachments[0].Text != pasted {
				t.Fatal("attachments were not preserved in the turn")
			}
			found := false
			for _, event := range turn.Events {
				if event["type"] == "text" && event["text"] == want {
					found = true
				}
			}
			if !found {
				t.Fatal("the provider did not receive the full text")
			}
			_, path, ok := strings.Cut(f.readTrace(), "image ")
			if !ok {
				t.Fatal("the provider did not receive the image")
			}
			if _, err := os.Stat(strings.TrimSpace(path)); !os.IsNotExist(err) {
				t.Fatalf("temporary image was not removed: %v", err)
			}
			_ = socket.conn.Close()
			if err := waitForExit(t, cmd); err != nil {
				t.Fatalf("UI shutdown failed: %v %s", err, stderr.String())
			}
		})
	}
}

func TestShowTurnIDGuidesToOwningThread(t *testing.T) {
	f := newFixture(t)
	var started struct{ SessionID string }
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "codex", "turn guide"), &started); err != nil {
		t.Fatal(err)
	}
	var thread domain.Thread
	if err := json.Unmarshal(f.call("wait", started.SessionID, "--timeout", "5", "--json"), &thread); err != nil || len(thread.Turns) == 0 {
		t.Fatalf("bad wait result: %+v %v", thread, err)
	}
	turnID := thread.Turns[0].ID
	if turnID == "" || turnID == thread.ID {
		t.Fatalf("unexpected turn ID: %q", turnID)
	}
	cmd := f.command("show", turnID)
	var out, diag bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &diag
	if err := cmd.Run(); err == nil {
		t.Fatalf("show with a turn ID should fail: %s %s", out.String(), diag.String())
	}
	message := diag.String()
	if !strings.Contains(message, "identifies a turn in session") || !strings.Contains(message, thread.ID) ||
		!strings.Contains(message, "shiori show "+thread.ID) {
		t.Fatalf("guidance should name the owning thread: %s", message)
	}
	// Wait accepts thread IDs only and reports the same guidance.
	cmd = f.command("wait", turnID, "--timeout", "1")
	cmd.Stdout = &out
	cmd.Stderr = &diag
	if err := cmd.Run(); err == nil || !strings.Contains(diag.String(), "identifies a turn in session") {
		t.Fatalf("wait with a turn ID should guide too: %v %s", err, diag.String())
	}
}

func TestUIExposesAppStatusOverSocket(t *testing.T) {
	f := newFixture(t)
	socket, cmd, _ := f.ui()
	var report struct {
		StateRoot     string `json:"stateRoot"`
		MachineID     string `json:"machineId"`
		ServeLockHeld bool   `json:"serveLockHeld"`
	}
	socket.call("app.status", nil, "", &report)
	if report.StateRoot != filepath.Join(f.root, "state") {
		t.Fatalf("app.status stateRoot = %q", report.StateRoot)
	}
	if !domain.ValidMachineID(report.MachineID) || report.MachineID == "" {
		t.Fatalf("app.status machineId is not valid: %q", report.MachineID)
	}
	if !report.ServeLockHeld {
		t.Fatal("the running UI core should hold serve.lock")
	}
	_ = socket.conn.Close()
	if err := waitForExit(t, cmd); err != nil {
		t.Fatalf("closing UI: %v", err)
	}
}

func TestUIRunVisibleFromSameRootAndFreshRootWarns(t *testing.T) {
	f := newFixture(t)
	socket, cmd, stderr := f.ui()
	// When the core creates a state root, it writes a warning to stderr for the GUI banner.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(stderr.String(), "Created a new state directory: "+filepath.Join(f.root, "state")) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(stderr.String(), "Created a new state directory") {
		t.Fatalf("fresh-root mint warning missing from core stderr: %s", stderr.String())
	}

	d := socket.draft("", "codex", "same root visibility")
	socket.call("threads.send", d, "", nil)
	socket.thread(d.ID, "idle")

	// A separate CLI process with the same state root can see the thread.
	if !strings.Contains(string(f.call("list", "--json")), d.ID) {
		t.Fatal("thread is invisible from the same state root")
	}
	var report struct {
		StateRoot  string `json:"stateRoot"`
		OwnThreads int    `json:"ownSessions"`
	}
	if err := json.Unmarshal(f.call("status", "--json"), &report); err != nil ||
		report.StateRoot != filepath.Join(f.root, "state") || report.OwnThreads < 1 {
		t.Fatalf("status should confirm the same root and thread: %+v %v", report, err)
	}

	// A separate state root shows an empty list and the new-root warning.
	fresh := filepath.Join(f.root, "fresh-state")
	freshCmd := f.command("list", "--json")
	freshCmd.Env = append(freshCmd.Env, "SHIORI_STATE_DIR="+fresh)
	var out, diag bytes.Buffer
	freshCmd.Stdout = &out
	freshCmd.Stderr = &diag
	if err := freshCmd.Run(); err != nil {
		t.Fatalf("fresh-root list failed: %v %s", err, diag.String())
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("fresh root should list nothing: %s", out.String())
	}
	if !strings.Contains(diag.String(), "Created a new state directory: "+fresh) {
		t.Fatalf("fresh root should warn on stderr: %s", diag.String())
	}

	_ = socket.conn.Close()
	if err := waitForExit(t, cmd); err != nil {
		t.Fatalf("closing UI: %v %s", err, stderr.String())
	}
}

func TestVersionFlagPrintsBuildVersion(t *testing.T) {
	f := newFixture(t)
	out := strings.TrimSpace(string(f.call("--version")))
	if out == "" {
		t.Fatalf("--version should print the build version: %q", out)
	}
	if version := strings.TrimSpace(string(f.call("-V"))); version != out {
		t.Fatalf("-V should match --version: %q vs %q", version, out)
	}
	var encoded struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(f.call("--version", "--json"), &encoded); err != nil || encoded.Version != out {
		t.Fatal(encoded, err)
	}
	if f.command("-V", "--json", "extra").Run() == nil {
		t.Fatal("accepted unexpected version argument")
	}
	encoded.Version = ""
	if err := json.Unmarshal(f.call("status", "--json"), &encoded); err != nil || encoded.Version != out {
		t.Fatalf("status --json should carry the same version: %+v %v (want %q)", encoded, err, out)
	}
}

func TestWorktreeProjectGrouping(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.root, "repo")
	worktree := filepath.Join(f.root, "worktree")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	git("init", repo)
	git("-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "Initial")
	git("-C", repo, "remote", "add", "origin", "https://github.com/example/project.git")
	git("-C", repo, "worktree", "add", "-b", "test-worktree", worktree)
	old := strings.TrimPrefix(strings.TrimSpace(string(f.call("draft", "--provider", "codex", "--cwd", worktree, "existing"))), "shiori://thread/")
	f.call("projects", "add", "--name", "Project", "--cwd", repo)
	newID := strings.TrimPrefix(strings.TrimSpace(string(f.call("draft", "--provider", "codex", "--cwd", worktree, "new"))), "shiori://thread/")
	var items []struct {
		ID      string             `json:"id"`
		Project *domain.ProjectRef `json:"project"`
	}
	if err := json.Unmarshal(f.call("list", "--project", "Project", "--json"), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("expected both worktree drafts, got %+v", items)
	}
	for _, item := range items {
		if (item.ID != old && item.ID != newID) || item.Project == nil || item.Project.Name != "Project" {
			t.Fatalf("unexpected project assignment: %+v", item)
		}
	}
	store, err := state.Open(filepath.Join(f.root, "state"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Read(func(tx *state.Tx) error {
		if tx.ThreadRepoKey(old) != "" || tx.ThreadRepoKey(newID) != "example/project" {
			t.Fatalf("unexpected repo keys: old=%q new=%q", tx.ThreadRepoKey(old), tx.ThreadRepoKey(newID))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	socket, _, _ := f.ui()
	items = nil
	socket.call("threads.list", nil, "", &items)
	if len(items) != 2 {
		t.Fatalf("serve returned %d threads", len(items))
	}
	for _, item := range items {
		if item.Project == nil || item.Project.Name != "Project" {
			t.Fatalf("serve did not resolve project: %+v", item)
		}
	}
}

func TestListFiltersCwdProjectAndArchived(t *testing.T) {
	f := newFixture(t)
	cwdA := filepath.Join(f.root, "proj-a")
	cwdB := filepath.Join(f.root, "proj-b")
	for _, dir := range []string{cwdA, cwdB} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	linkA := strings.TrimSpace(string(f.call("draft", "--provider", "codex", "--cwd", cwdA, "in A")))
	idA := strings.TrimPrefix(linkA, "shiori://thread/")
	linkB := strings.TrimSpace(string(f.call("draft", "--provider", "codex", "--cwd", cwdB, "in B")))
	idB := strings.TrimPrefix(linkB, "shiori://thread/")
	f.call("projects", "add", "--name", "Alpha", "--cwd", cwdA)

	store, err := state.Open(filepath.Join(f.root, "state"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error { return tx.SetArchive(idA, true, time.Now()) }); err != nil {
		t.Fatal(err)
	}

	ids := func(args ...string) map[string]bool {
		t.Helper()
		var items []listFixture
		if err := json.Unmarshal(f.call(args...), &items); err != nil {
			t.Fatal(err)
		}
		result := map[string]bool{}
		for _, item := range items {
			result[item.ID] = true
		}
		return result
	}
	if got := ids("list", "--json"); got[idA] || !got[idB] {
		t.Fatalf("default list should hide archived threads: %v", got)
	}
	if got := ids("list", "--json", "--archived"); !got[idA] || got[idB] {
		t.Fatalf("--archived should show only archived threads: %v", got)
	}
	if got := ids("list", "--json", "--cwd", cwdB); !got[idB] || got[idA] {
		t.Fatalf("--cwd should filter by directory: %v", got)
	}
	if got := ids("list", "--json", "--project", "Alpha"); len(got) != 0 {
		t.Fatalf("--project should respect the archived default: %v", got)
	}
	if got := ids("list", "--json", "--project", "Alpha", "--archived"); !got[idA] || got[idB] {
		t.Fatalf("--project with --archived should show the archived project thread: %v", got)
	}
}

type listFixture struct {
	ID string `json:"id"`
}

func TestStatusReportsRootCountsAndServeLock(t *testing.T) {
	f := newFixture(t)
	link := strings.TrimSpace(string(f.call("draft", "--provider", "agy", "status fixture")))
	if strings.TrimPrefix(link, "shiori://thread/") == link {
		t.Fatalf("bad draft link: %q", link)
	}
	var report struct {
		StateRoot         string `json:"stateRoot"`
		MachineID         string `json:"machineId"`
		Version           string `json:"version"`
		Threads           int    `json:"sessions"`
		OwnThreads        int    `json:"ownSessions"`
		OtherThreads      int    `json:"otherSessions"`
		ArchivedThreads   int    `json:"archivedSessions"`
		RunningRecords    int    `json:"runningRecords"`
		CompletionLogRows int    `json:"completionLogRows"`
		WebhookConfigured bool   `json:"webhookConfigured"`
		ServeLockHeld     bool   `json:"serveLockHeld"`
	}
	if err := json.Unmarshal(f.call("status", "--json"), &report); err != nil {
		t.Fatal(err)
	}
	if report.StateRoot != filepath.Join(f.root, "state") {
		t.Fatalf("stateRoot = %q, want %q", report.StateRoot, filepath.Join(f.root, "state"))
	}
	if !domain.ValidMachineID(report.MachineID) || report.MachineID == "" {
		t.Fatalf("machineId is not valid: %q", report.MachineID)
	}
	if report.Threads != 1 || report.OwnThreads != 1 || report.OtherThreads != 0 || report.ArchivedThreads != 0 {
		t.Fatalf("unexpected counts: %+v", report)
	}
	if report.RunningRecords != 0 || report.CompletionLogRows != 0 {
		t.Fatalf("unexpected activity for a fresh draft: %+v", report)
	}
	if report.WebhookConfigured {
		t.Fatal("webhook should be unconfigured")
	}
	if report.ServeLockHeld {
		t.Fatal("serve lock should be free while no core runs")
	}
	if report.Version == "" {
		t.Fatal("version should not be empty")
	}
	if text := string(f.call("status")); !strings.Contains(text, report.StateRoot) ||
		!strings.Contains(text, report.MachineID) || !strings.Contains(text, "webhook: not configured") {
		t.Fatalf("plain status output misses root or machine: %s", text)
	}
	socket, uiCmd, _ := f.ui()
	socket.call("threads.list", nil, "", nil) // Wait until the UI core has acquired its lock.
	var held struct {
		ServeLockHeld bool `json:"serveLockHeld"`
	}
	if err := json.Unmarshal(f.call("status", "--json"), &held); err != nil || !held.ServeLockHeld {
		t.Fatalf("running UI core should hold serve.lock: %+v %v", held, err)
	}
	_ = socket.conn.Close()
	if err := waitForExit(t, uiCmd); err != nil {
		t.Fatalf("closing UI: %v", err)
	}
	if err := json.Unmarshal(f.call("status", "--json"), &held); err != nil || held.ServeLockHeld {
		t.Fatalf("serve.lock should be released after the UI exits: %+v %v", held, err)
	}
}

func TestBackgroundStartWaitAndHook(t *testing.T) {
	f := newFixture(t)
	hook := `test -z "$SHIORI_WEBHOOK_SECRET" && printf '%s\n' "$SHIORI_SESSION_ID" "$SHIORI_TURN_ID" "$SHIORI_STATUS" "$SHIORI_SESSION_STATUS" "$SHIORI_EXIT_CODE" "$SHIORI_PROVIDER" "$SHIORI_EVENT_FILE" > hook.txt`
	var started struct{ SessionID, Status, Provider string }
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "codex", "--on-done", hook, "work"), &started); err != nil ||
		started.Status != "running" || started.Provider != "codex" || !domain.ValidID(started.SessionID) {
		t.Fatalf("bad background response: %+v %v", started, err)
	}
	if body := f.call("wait", started.SessionID, "--timeout", "5"); string(body) != "reply work\n" {
		t.Fatalf("bad wait output: %q", body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(filepath.Join(f.root, "hook.txt"))
		fields := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(fields) != 7 {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if fields[0] != started.SessionID || !domain.ValidID(fields[1]) || fields[2] != "completed" || fields[3] != "idle" ||
			fields[4] != strconv.Itoa(0) || fields[5] != "codex" || !strings.HasSuffix(fields[6], "/events/completions.jsonl") {
			t.Fatalf("wrong hook environment: %v", fields)
		}
		log, err := os.ReadFile(fields[6])
		if err != nil || bytes.Count(log, []byte("\n")) != 1 {
			t.Fatalf("wrong completion count: %v", err)
		}
		return
	}
	t.Fatal("background completion hook did not run")
}

func gateFixture() int {
	store, err := state.Open(os.Getenv("SHIORI_STATE_DIR"))
	if err != nil {
		return 2
	}
	var thread domain.Thread
	var generation uint64
	cwd, _ := os.Getwd()
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, generation, err = tx.SaveDraft(state.DraftInput{Cwd: cwd, Draft: domain.Draft{Provider: "codex", Prompt: "test gate"}}, time.Now())
		return err
	}); err != nil {
		return 2
	}
	started, err := app.StartCLI(store, thread.ID, generation)
	if err != nil {
		return 2
	}
	// Match the production launch's filtered environment.
	env := []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "SHIORI_WEBHOOK_SECRET=") {
			env = append(env, entry)
		}
	}
	_, err = runner.Run(context.Background(), runner.Command{Provider: "codex", Cwd: cwd, Prompt: started.Prompt, Env: env}, nil,
		func(id runner.Identity) error {
			if err := store.Update(func(tx *state.Tx) error { return tx.Attach(thread.ID, started.Run.ID, id) }); err != nil {
				return err
			}
			if err := os.WriteFile(os.Getenv("SHIORI_TEST_TRACE")+".gate", []byte(fmt.Sprintf("%d\n%s\n", id.PID, thread.ID)), 0600); err != nil {
				return err
			}
			switch os.Args[2] {
			case "before":
				for {
					time.Sleep(time.Second)
				}
			case "save-failed":
				return domain.ErrStorage
			default:
				return nil
			}
		}, func(reader io.Reader) error { _, err := io.Copy(io.Discard, reader); return err })
	if err != nil {
		return 1
	}
	return 0
}

func TestProviderLaunchGateAndRecovery(t *testing.T) {
	for _, mode := range []string{"before", "after", "save-failed"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			t.Setenv("SHIORI_TEST_BLOCK_PROVIDER", "1")
			cmd := f.command("_test-gate", mode)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var pid int
			var identity runner.Identity
			t.Cleanup(func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
				if identity.PID > 1 {
					if id, err := runner.Identify(pid); err == nil && id == identity && id.PID == id.PGID && id.UID == os.Getuid() {
						_ = unix.Kill(-id.PGID, unix.SIGKILL)
					}
				}
			})
			var id string
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				b, _ := os.ReadFile(f.trace + ".gate")
				if _, err := fmt.Sscan(string(b), &pid, &id); err == nil &&
					(mode != "after" || strings.Contains(f.readTrace(), "exec\n")) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !domain.ValidID(id) || pid <= 1 || mode == "after" && f.readTrace() == "" {
				t.Fatalf("fixture did not reach the %s gate", mode)
			}
			identity, _ = runner.Identify(pid)
			if mode != "save-failed" {
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
			}
			if err := waitForExit(t, cmd); err == nil {
				t.Fatal("fixture should fail or be killed")
			}
			if mode == "after" {
				var thread domain.Thread
				log := f.call("show", id, "--json")
				if err := json.Unmarshal(log, &thread); err != nil || thread.Status != "stopped" {
					t.Fatalf("orphan recovery did not persist stopped: %s %v", thread.Status, err)
				}
				if f.readTrace() != "exec\n" {
					t.Fatal("recovery restarted the provider")
				}
				return
			}
			deadline = time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := runner.Identify(pid); os.IsNotExist(err) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if f.readTrace() != "" {
				t.Fatal("provider started without a committed launch gate")
			}
		})
	}
}

func TestACPConcurrentCapacityAndIdleEviction(t *testing.T) {
	f := newFixture(t)
	socket, cmd, diag := f.ui()
	var drafts []testMutation
	for i := 0; i < 4; i++ {
		d := socket.draft("", "agy", "stop on EOF")
		drafts = append(drafts, d)
		socket.call("threads.send", d, "", nil)
		socket.thread(d.ID, "waiting_permission")
	}
	next := socket.draft("", "agy", "fifth")
	socket.call("threads.send", next, "capacity", nil)
	first := drafts[0]
	socket.call("threads.stop", map[string]string{"id": first.ID}, "", nil)
	if r := socket.request("threads.stop", map[string]string{"id": first.ID}); r.Error != nil && r.Error.Code != "conflict" {
		t.Fatalf("unexpected second stop reply: %+v", r)
	}
	socket.thread(first.ID, "stopped")
	deadline := time.Now().Add(2 * time.Second)
	for {
		r := socket.request("threads.send", next)
		if r.Error == nil {
			break
		}
		if r.Error.Code != "capacity" || time.Now().After(deadline) {
			t.Fatalf("idle capacity was not reclaimed: %+v", r.Error)
		}
		time.Sleep(10 * time.Millisecond)
	}
	socket.thread(next.ID, "idle")
	if trace := f.readTrace(); strings.Count(trace, "session/cancel\n") != 1 || strings.Count(trace, "acp\n") != 5 {
		t.Fatalf("wrong launch/cancel counts: %s", trace)
	}
	_ = socket.conn.Close()
	if err := waitForExit(t, cmd); err != nil {
		t.Fatalf("closing UI: %v %s", err, diag.String())
	}
}

func TestCLIChangesNotifyUI(t *testing.T) {
	f := newFixture(t)
	// A CLI write succeeds without a UI, even if its socket was left behind.
	f.call("draft", "--provider", "agy", "without UI")
	path := filepath.Join(os.Getenv("SHIORI_STATE_DIR"), "local", "run", "shiori.sock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()
	f.call("draft", "--provider", "agy", "stale socket")
	socket, cmd, stderr := f.ui()
	socket.call("threads.list", nil, "", nil)
	named, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	namedSocket := &testConn{t: t, conn: socketapi.NewClient(named)}
	namedSocket.call("threads.createDraft", nil, "unimplemented", nil)
	namedSocket.call("threads.send", nil, "unimplemented", nil)
	_ = named.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	changes := make(chan uint64, 1)
	done := make(chan error, 1)
	go func() {
		done <- socket.conn.Watch(ctx, func(_ string, gen uint64) {
			select {
			case changes <- gen:
			case <-ctx.Done():
			}
		})
	}()
	next := func() uint64 {
		t.Helper()
		select {
		case gen := <-changes:
			return gen
		case err := <-done:
			t.Fatalf("watch stopped: %v", err)
		case <-time.After(3 * time.Second):
			t.Fatal("missing change notification")
		}
		return 0
	}
	generation := next()
	for _, args := range [][]string{{"draft", "--provider", "agy", "new draft"}, {"run", "--provider", "codex", "new run"}} {
		f.call(args...)
		if update := next(); update <= generation {
			t.Fatalf("generation did not advance: %d -> %d", generation, update)
		} else {
			generation = update
		}
		var items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}
		socket.call("threads.list", nil, "", &items)
		found := false
		for _, item := range items {
			if strings.Contains(item.Title, args[len(args)-1]) {
				found = true
				if args[0] == "run" {
					var thread domain.Thread
					socket.call("threads.get", map[string]any{"id": item.ID}, "", &thread)
					if len(thread.Turns) != 1 {
						t.Fatalf("run has no turn: %+v", thread)
					}
				}
			}
		}
		if !found {
			t.Fatalf("missing %q in %+v", args[len(args)-1], items)
		}
	}
	_ = socket.conn.Close()
	if err := waitForExit(t, cmd); err != nil {
		t.Fatalf("UI exit: %v %s", err, stderr.String())
	}
}

func TestClaudeAndCursorRunResumeImagesAndHandoff(t *testing.T) {
	f := newFixture(t)

	// 1. claude: run + resume + handoff to cursor (without --effort).
	var claudeThread domain.Thread
	if err := json.Unmarshal(f.call("run", "--json", "--provider", "claude", "--model", "opus", "--effort", "high", "hello claude"), &claudeThread); err != nil {
		t.Fatal(err)
	}
	if claudeThread.Provider != "claude" || claudeThread.Status != "idle" || claudeThread.ProviderSessionID == nil || *claudeThread.ProviderSessionID != "claude-test-session" {
		t.Fatalf("unexpected claude thread: %+v", claudeThread)
	}
	second := string(f.call("run", "--session", claudeThread.ID, "follow up"))
	if strings.TrimSpace(second) != "claude reply follow up" {
		t.Fatalf("unexpected claude follow-up: %q", second)
	}
	var cursorChild domain.Thread
	if err := json.Unmarshal(f.call("handoff", claudeThread.ID, "--provider", "cursor", "--model", "auto", "--json", "continue in cursor"), &cursorChild); err != nil {
		t.Fatal(err)
	}
	if cursorChild.Provider != "cursor" || cursorChild.HandoffFrom != claudeThread.ID || cursorChild.Status != "idle" {
		t.Fatalf("unexpected cursor child: %+v", cursorChild)
	}
	if cursorChild.ProviderSessionID == nil || *cursorChild.ProviderSessionID != "cursor-test-session" {
		t.Fatalf("cursor session missing: %+v", cursorChild.ProviderSessionID)
	}

	// 2. UI send with images and permission modes for both claude and cursor.
	var imgBuf bytes.Buffer
	if err := jpeg.Encode(&imgBuf, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	socket, cmd, stderr := f.ui()
	for _, tc := range []struct {
		provider string
		mode     string
		wantFlag string
		wantImg  string
	}{
		{"claude", "claude_plan", "--permission-mode plan", "claude-image-input"},
		{"cursor", "cursor_sandbox", "--always-approve --sandbox enabled", "cursor-image-prompt"},
	} {
		var created struct {
			ID string `json:"id"`
		}
		socket.call("threads.createDraft", map[string]any{
			"cwd": f.root,
			"draft": map[string]any{
				"provider":    tc.provider,
				"prompt":      "check image",
				"attachments": []domain.Attachment{{Image: imgBuf.Bytes()}},
			},
		}, "", &created)
		socket.call("threads.setPermissionMode", map[string]any{"id": created.ID, "permissionMode": tc.mode}, "", nil)
		var detail struct {
			DraftGeneration uint64 `json:"draftGeneration"`
		}
		socket.call("threads.get", map[string]any{"id": created.ID}, "", &detail)
		socket.call("threads.send", map[string]any{"id": created.ID, "draftGeneration": detail.DraftGeneration}, "", nil)
		var final domain.Thread
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			socket.call("threads.get", map[string]any{"id": created.ID}, "", &final)
			if final.Status == "idle" || final.Status == "error" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if final.Status != "idle" {
			t.Fatalf("%s UI send failed: %+v", tc.provider, final)
		}
		trace := f.readTrace()
		if !strings.Contains(trace, tc.wantFlag) || !strings.Contains(trace, tc.wantImg) {
			t.Fatalf("%s trace missing %q or %q:\n%s", tc.provider, tc.wantFlag, tc.wantImg, trace)
		}
	}
	trace := f.readTrace()
	if !strings.Contains(trace, "--resume claude-test-session") {
		t.Fatalf("claude resume missing in trace:\n%s", trace)
	}
	_ = socket.conn.Close()
	if err := waitForExit(t, cmd); err != nil {
		t.Fatalf("UI exit: %v %s", err, stderr.String())
	}
}

// TestDisabledAgyIsRejected checks that disabling agy through SHIORI_DISABLED_PROVIDERS
// rejects every agy entry point before it starts a provider process.
func TestDisabledAgyIsRejected(t *testing.T) {
	f := newFixture(t)
	const disabledMessage = "agy is currently disabled"
	// Disable agy explicitly through the environment.
	callDisabled := func(args ...string) (string, string, error) {
		cmd := f.command(args...)
		kept := make([]string, 0, len(cmd.Env))
		for _, entry := range cmd.Env {
			if strings.HasPrefix(entry, "SHIORI_DISABLED_PROVIDERS=") {
				continue
			}
			kept = append(kept, entry)
		}
		cmd.Env = append(kept, "SHIORI_DISABLED_PROVIDERS=agy")
		var out, log bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &log
		err := cmd.Run()
		return out.String(), log.String(), err
	}
	for _, args := range [][]string{
		{"draft", "--provider", "agy", "--cwd", f.root, "draft"},
		{"run", "--provider", "agy", "--cwd", f.root, "run"},
		{"run", "-b", "--json", "--provider", "agy", "--cwd", f.root, "worker"},
		{"_agy-child"},
	} {
		_, diag, err := callDisabled(args...)
		if err == nil || !strings.Contains(diag, disabledMessage) {
			t.Fatalf("expected disabled rejection for %v: %v %s", args, err, diag)
		}
	}
	// Selecting agy as the child provider for a handoff is also rejected.
	parent := runCompletedThread(t, f, "handoff parent")
	_, diag, err := callDisabled("handoff", parent, "--provider", "agy", "--model", "agy-model", "Next instruction")
	if err == nil || !strings.Contains(diag, disabledMessage) {
		t.Fatalf("expected disabled handoff rejection: %v %s", err, diag)
	}
	if strings.Contains(f.readTrace(), "acp") {
		t.Fatalf("an agy ACP process was started: %s", f.readTrace())
	}
}

func TestUISwitchProviderAndPermissionMidThread(t *testing.T) {
	f := newFixture(t)
	socket, cmd, stderr := f.ui()
	defer func() {
		_ = socket.conn.Close()
		if err := waitForExit(t, cmd); err != nil {
			t.Fatalf("UI exit: %v %s", err, stderr.String())
		}
	}()

	// 1. Start thread with codex in sandbox_read_only.
	d1 := socket.draft("", "codex", "turn 1 codex")
	socket.call("threads.setPermissionMode", map[string]any{"id": d1.ID, "permissionMode": "sandbox_read_only"}, "", nil)
	socket.call("threads.send", d1, "", nil)
	t1 := socket.thread(d1.ID, "idle")
	if t1.Provider != "codex" || t1.ProviderSessionID == nil || *t1.ProviderSessionID != "test-session" {
		t.Fatalf("turn 1 thread = %+v", t1)
	}

	// 2. Change codex permission mid-thread: session must be resumed with updated sandbox.
	socket.call("threads.setPermissionMode", map[string]any{"id": d1.ID, "permissionMode": "sandbox_workspace_write"}, "", nil)
	d2 := socket.draft(d1.ID, "codex", "turn 2 codex")
	socket.call("threads.send", d2, "", nil)
	t2 := socket.thread(d1.ID, "idle")
	if t2.PermissionMode != "sandbox_workspace_write" || t2.ProviderSessionID == nil || *t2.ProviderSessionID != "test-session" {
		t.Fatalf("turn 2 thread = %+v", t2)
	}
	trace := f.readTrace()
	if !strings.Contains(trace, "codex thread/start read-only <nil>\n") ||
		!strings.Contains(trace, "codex thread/resume workspace-write test-session\n") {
		t.Fatalf("codex sandbox transition missing in trace:\n%s", trace)
	}

	// 3. Switch provider mid-thread to agy: session resets and permission translates to inherit.
	d3 := socket.draft(d1.ID, "agy", "turn 3 agy")
	var beforeSend domain.Thread
	socket.call("threads.get", map[string]any{"id": d1.ID}, "", &beforeSend)
	if beforeSend.Provider != "agy" || beforeSend.ProviderSessionID != nil || beforeSend.PermissionMode != "inherit" {
		t.Fatalf("switched draft thread = %+v", beforeSend)
	}
	socket.call("threads.send", d3, "", nil)
	t3 := socket.thread(d1.ID, "idle")
	if t3.Provider != "agy" || len(t3.Turns) != 3 || t3.ProviderSessionID == nil || *t3.ProviderSessionID != "test-acp-session" {
		t.Fatalf("turn 3 agy thread = %+v", t3)
	}

	// 4. Switch agy permission inherit -> agy_plan mid-thread: ACP restarts to refresh MCP tools, reloads the same session, and sets plan mode.
	socket.call("threads.setPermissionMode", map[string]any{"id": d1.ID, "permissionMode": "agy_plan"}, "", nil)
	d4 := socket.draft(d1.ID, "agy", "read-only probe")
	var turn4 testMutation
	socket.call("threads.send", d4, "", &turn4)
	waiting := socket.thread(d1.ID, "waiting_permission")
	var reqID string
	for _, ev := range waiting.Turns[len(waiting.Turns)-1].Events {
		if ev["type"] == "permission" && ev["decision"] == nil {
			reqID, _ = ev["requestId"].(string)
		}
	}
	if reqID == "" {
		t.Fatalf("expected permission prompt after switching to agy_plan: %+v", waiting.Turns[len(waiting.Turns)-1].Events)
	}
	var allowID string
	for _, ev := range waiting.Turns[len(waiting.Turns)-1].Events {
		if ev["type"] == "permission" && ev["decision"] == nil {
			allowID = optionIDForKind(t, ev, "allow_once")
		}
	}
	socket.call("threads.answerPermission", map[string]any{"id": d1.ID, "turnId": turn4.TurnID, "requestId": reqID, "optionId": allowID}, "", nil)
	socket.thread(d1.ID, "idle")
	trace = f.readTrace()
	if strings.Count(trace, "acp\n") != 2 || strings.Count(trace, "session/new\n") != 1 || strings.Count(trace, "session/load\n") != 1 || strings.Count(trace, "session/prompt\n") != 2 ||
		!strings.Contains(trace, "session/set_mode plan\n") {
		t.Fatalf("agy inherit->agy_plan should restart ACP, reload the same session, and set plan mode:\n%s", trace)
	}

	// 5. Switch provider back to codex: starts a fresh codex thread (no thread/resume of old session).
	d5 := socket.draft(d1.ID, "codex", "turn 5 codex")
	socket.call("threads.send", d5, "", nil)
	t5 := socket.thread(d1.ID, "idle")
	if t5.Provider != "codex" || len(t5.Turns) != 5 {
		t.Fatalf("turn 5 thread = %+v", t5)
	}
	trace = f.readTrace()
	if strings.Count(trace, "codex thread/start ") != 2 {
		t.Fatalf("switching back to codex should start a fresh session:\n%s", trace)
	}
}

func TestLegacyProjectDefaultsIgnoredOnLoadAndDraft(t *testing.T) {
	f := newFixture(t)
	projectCwd := filepath.Join(f.root, "legacy-proj")
	extraDir := filepath.Join(f.root, "legacy-extra")
	for _, dir := range []string{projectCwd, extraDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.call("projects", "--json")
	projectsPath := filepath.Join(f.root, "state", "local", "projects.json")
	legacy := map[string]any{
		"projects": []any{map[string]any{
			"id":                    "proj-legacy-1",
			"name":                  "legacy",
			"cwd":                   projectCwd,
			"additionalDirs":        []string{extraDir},
			"defaultProvider":       "agy",
			"defaultModel":          "gemini-4-neon-low",
			"defaultEffort":         "low",
			"defaultFast":           true,
			"defaultPermissionMode": "agy_plan",
			"createdAt":             "2026-01-01T00:00:00.000Z",
		}},
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projectsPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	out := f.call("projects", "--json")
	var listed []map[string]any
	if err := json.Unmarshal(out, &listed); err != nil {
		t.Fatalf("projects --json: %v\n%s", err, out)
	}
	if len(listed) != 1 || listed[0]["id"] != "proj-legacy-1" || listed[0]["name"] != "legacy" {
		t.Fatalf("unexpected projects list: %+v", listed)
	}
	for _, key := range []string{"defaultProvider", "defaultModel", "defaultEffort", "defaultFast", "defaultPermissionMode"} {
		if _, exists := listed[0][key]; exists {
			t.Fatalf("legacy field %s should not be exposed: %+v", key, listed[0])
		}
	}

	// --project alone cannot resolve a provider, so the command fails.
	if _, err := f.command("draft", "--project", "legacy", "hello").CombinedOutput(); err == nil {
		t.Fatalf("draft --project without --provider should fail")
	}

	// With --provider set, the run inherits only cwd and additionalDirs from the project.
	out = f.call("draft", "--project", "legacy", "--provider", "codex", "hello")
	threadID := strings.TrimPrefix(strings.TrimSpace(string(out)), "shiori://thread/")
	showOut := f.call("show", threadID, "--json")
	var shown struct {
		Provider       string   `json:"provider"`
		Cwd            string   `json:"cwd"`
		AdditionalDirs []string `json:"additionalDirs"`
		Model          *string  `json:"model"`
	}
	if err := json.Unmarshal(showOut, &shown); err != nil {
		t.Fatal(err)
	}
	if shown.Provider != "codex" || shown.Cwd != projectCwd || len(shown.AdditionalDirs) != 1 || shown.AdditionalDirs[0] != extraDir || shown.Model != nil {
		t.Fatalf("unexpected draft from legacy project: %+v", shown)
	}

	// Updating the project removes the legacy fields from projects.json.
	f.call("projects", "update", "legacy", "--name", "renamed", "--json")
	saved, err := os.ReadFile(projectsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"defaultProvider", "defaultModel", "defaultEffort", "defaultFast", "defaultPermissionMode"} {
		if strings.Contains(string(saved), key) {
			t.Fatalf("saved projects.json still contains %s: %s", key, saved)
		}
	}
}

func TestStopStalePermission(t *testing.T) {
	for _, kind := range []string{"alive", "gone", "unknown", "missing-run-live-owner", "stale-child"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			store, err := state.Open(filepath.Join(f.root, "state"))
			if err != nil {
				t.Fatal(err)
			}
			owner, err := runner.Identify(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}
			if kind == "gone" || kind == "stale-child" {
				owner.StartedAt += "-old"
			}
			var id, turnID string
			if err := store.Update(func(tx *state.Tx) error {
				thread, gen, err := tx.SaveDraft(state.DraftInput{Cwd: f.root, Draft: domain.Draft{Provider: "codex", Prompt: "test"}}, time.Now())
				if err != nil {
					return err
				}
				id = thread.ID
				started, err := tx.StartCLI(id, gen, owner, time.Now())
				if err != nil {
					return err
				}
				turnID = started.Run.TurnID
				if kind == "missing-run-live-owner" || kind == "stale-child" {
					child := owner
					child.PGID = child.PID
					child.StartedAt += "-child"
					if err := tx.Attach(id, started.Run.ID, child); err != nil {
						return err
					}
				}
				permission := state.Event{ID: "perm", Value: domain.Event{
					"type": "permission", "requestId": "req", "title": "Approval",
					"options": []any{map[string]any{"optionId": "accept", "name": "Allow"}},
				}}
				return tx.SaveOutput(id, started.Run.ID, []state.Event{permission}, nil, nil, time.Now())
			}); err != nil {
				t.Fatal(err)
			}
			if kind == "unknown" || kind == "missing-run-live-owner" {
				if err := os.Remove(filepath.Join(store.Root(), "local", "runs", id+".json")); err != nil {
					t.Fatal(err)
				}
			}
			want := kind
			if kind == "missing-run-live-owner" {
				want = "alive"
			}
			if kind == "stale-child" {
				want = "unknown"
			}
			var report struct {
				PermissionWaits []struct{ SessionID, TurnID, Worker, Socket string }
			}
			if err := json.Unmarshal(f.call("status", "--json"), &report); err != nil || len(report.PermissionWaits) != 1 {
				t.Fatalf("status: %+v %v", report, err)
			}
			wait := report.PermissionWaits[0]
			if wait.SessionID != id || wait.TurnID != turnID || wait.Worker != want || wait.Socket != "unreachable" {
				t.Fatal(wait)
			}
			if out := string(f.call("status")); !strings.Contains(out, "worker="+want+" socket=unreachable") {
				t.Fatal(out)
			}
			if kind == "unknown" {
				stop, err := app.StartPermissionSocket(t.Context(), store.Root(), id, turnID, func(context.Context, string, string, string) error {
					t.Error("probe submitted an answer")
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				func() {
					defer stop()
					if out := string(f.call("status")); !strings.Contains(out, "worker=unknown socket=reachable") || strings.Contains(out, "stop-stale") {
						t.Fatal(out)
					}
					if out, err := f.command("stop-stale", id, turnID, "--confirm-worker-gone").CombinedOutput(); err == nil || !bytes.Contains(out, []byte("socket is still reachable")) {
						t.Fatalf("reachable socket: %s (%v)", out, err)
					}
				}()
			}
			if err := f.command("stop-stale", id, "old-turn", "--confirm-worker-gone").Run(); err == nil {
				t.Fatal("accepted stale turn")
			}
			args := []string{"stop-stale", id, turnID}
			if want != "gone" {
				if err := f.command(args...).Run(); err == nil {
					t.Fatal("stopped without proof")
				}
				args = append(args, "--confirm-worker-gone")
			}
			if want == "alive" {
				if err := f.command(args...).Run(); err == nil {
					t.Fatal("stopped live worker")
				}
				return
			}
			f.call(args...)
			if err := store.Update(func(tx *state.Tx) error {
				thread, err := tx.Get(id, nil)
				if err != nil {
					return err
				}
				if thread.Status != "stopped" || thread.Turns[0].Events[1]["decision"] != "cancelled" {
					t.Fatalf("unexpected result: %+v", thread)
				}
				if kind != "unknown" {
					return tx.SetArchive(id, true, time.Now())
				}
				if thread.CrashRecovery == nil || thread.CrashRecovery.Reason != state.CrashRecoveryApprovalOutcomeUnknown {
					t.Fatal("lost unknown outcome")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBackgroundSessionQueue(t *testing.T) {
	for _, mode := range []string{"daemon", "worker", "worker-to-daemon"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			if mode == "daemon" {
				startTestDaemon(t, f)
			}
			var result struct{ SessionID, Status, MessageID string }
			if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "claude", "hold-for-queue"), &result); err != nil {
				t.Fatal(err)
			}
			id := result.SessionID
			for _, opts := range [][]string{{}, {"-b", "--notify"}, {"-b", "--model", "other"}, {"-b", "--fast"}} {
				if err := f.command(append([]string{"run", "--session", id, "unsupported"}, opts...)...).Run(); err == nil {
					t.Fatalf("unexpectedly accepted %v", opts)
				}
			}
			if err := json.Unmarshal(f.call("run", "--background", "--session", id, "--json", "follow up"), &result); err != nil || result.SessionID != id || result.Status != "queued" || result.MessageID == "" {
				t.Fatalf("queue: %+v %v", result, err)
			}
			if mode == "worker-to-daemon" {
				startTestDaemon(t, f)
			}
			if out := string(f.call("run", "-b", "--session", id, "next")); !strings.Contains(out, "queued: ") {
				t.Fatal(out)
			}
			if err := os.WriteFile(f.trace+".release", nil, 0600); err != nil {
				t.Fatal(err)
			}
			waitForQueuedTurns(t, f, id, "follow up", "next")
			if err := json.Unmarshal(f.call("run", "-b", "--session", id, "--json", "idle again"), &result); err != nil || result.Status != "running" {
				t.Fatalf("idle: %+v %v", result, err)
			}
			f.call("wait", id, "--timeout", "5")
		})
	}
}

func TestBackgroundSessionResumesIdleQueue(t *testing.T) {
	f := newFixture(t)
	var started struct{ SessionID string }
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "claude", "first"), &started); err != nil {
		t.Fatal(err)
	}
	id := started.SessionID
	f.call("wait", id, "--timeout", "5")
	store, err := state.Open(os.Getenv("SHIORI_STATE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		_, err := tx.Enqueue(id, "pending", nil, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.call("run", "-b", "--session", id, "last")
	waitForQueuedTurns(t, f, id, "pending", "last")
}

func waitForQueuedTurns(t *testing.T, f fixture, id, first, second string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var thread domain.Thread
		if err := json.Unmarshal(f.call("show", id, "--json"), &thread); err != nil {
			t.Fatal(err)
		}
		if len(thread.Turns) == 3 && thread.Status == "idle" && thread.Turns[1].Prompt == first && thread.Turns[2].Prompt == second && len(thread.QueuedMessages) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queue did not drain: %+v", thread)
		}
		time.Sleep(30 * time.Millisecond)
	}
}
