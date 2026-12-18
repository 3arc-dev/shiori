package runner

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClaudeApprovalHookLaunch(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	hook := &ApprovalHook{StateRoot: dir + "/user's $(echo state)", ThreadID: "thread", RunID: "run"}
	command := Command{
		Provider: "claude", Cwd: dir, PermissionMode: "claude_plan",
		Env:          []string{"SHIORI_CLAUDE_BIN=" + bin},
		ApprovalHook: hook, DraftMCP: &DraftMCPServer{Command: "shiori"},
		AllowedMCPTools: []string{"mcp__example__read"},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var output strings.Builder
	stderr, err := Run(ctx, command, nil, func(Identity) error { return nil }, func(r io.Reader) error {
		_, err := io.Copy(&output, r)
		return err
	})
	if err != nil {
		t.Fatalf("launch: %v (%s)", err, stderr)
	}
	args := strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n")
	i := slices.Index(args, "--settings")
	if i < 0 || i+1 >= len(args) || !slices.Contains(args, "-p") || !slices.Contains(args, "--mcp-config") ||
		slices.Contains(args, "--allowedTools") || !strings.Contains(output.String(), "--permission-mode\nplan\n") {
		t.Fatalf("unexpected Claude arguments: %q", args)
	}
	var settings struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct{ Type, Command string }
		}
		Permissions json.RawMessage
	}
	if err := json.Unmarshal([]byte(args[i+1]), &settings); err != nil {
		t.Fatal(err)
	}
	groups := settings.Hooks["PermissionRequest"]
	if settings.Permissions != nil || len(groups) != 1 || groups[0].Matcher != "" || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].Type != "command" {
		t.Fatalf("unexpected settings: %s", args[i+1])
	}
	// Parse the hook command with a shell without invoking the real CLI.
	got, err := exec.Command("/bin/sh", "-c", `printf '%s\n' `+groups[0].Hooks[0].Command).Output()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{exe, "_approval-hook", hook.StateRoot, hook.ThreadID, hook.RunID}
	if !slices.Equal(strings.Split(strings.TrimSuffix(string(got), "\n"), "\n"), want) {
		t.Fatalf("hook arguments = %q, want %q", got, want)
	}
}

func TestClaudeApprovalHookWithoutDraftMCP(t *testing.T) {
	command := Command{Provider: "claude", AllowedMCPTools: []string{"mcp__example__read"}}
	args, err := draftMCPArgs(command, nil)
	if err != nil || !slices.Equal(args, []string{"--allowedTools", "mcp__example__read"}) {
		t.Fatalf("without hook: %q, %v", args, err)
	}
	command.ApprovalHook = &ApprovalHook{}
	args, err = draftMCPArgs(command, nil)
	if err != nil || len(args) != 0 {
		t.Fatalf("with hook: %q, %v", args, err)
	}
}

func TestPreToolHookPlugins(t *testing.T) {
	hook := &ApprovalHook{StateRoot: "/tmp/state with spaces", ThreadID: "thread", RunID: "run"}
	for _, name := range []string{"pi", "cursor"} {
		t.Run(name, func(t *testing.T) {
			piHook := *hook
			if name == "pi" {
				piHook.StateRoot = "/tmp/日本語/quote\" apostrophe' slash\\ newline\nbacktick`"
			}
			command := Command{Provider: name, ApprovalHook: &piHook, DraftMCP: &DraftMCPServer{Command: "shiori"}}
			cleanup, err := prepareDraftMCP(&command)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			args, err := draftMCPArgs(command, nil)
			if err != nil {
				t.Fatal(err)
			}
			if name == "cursor" {
				if !slices.Equal(args, []string{"--no-leader", "--plugin-dir", command.DraftMCPPath}) {
					t.Fatal(args)
				}
				data, err := os.ReadFile(filepath.Join(command.DraftMCPPath, "hooks", "hooks.json"))
				if err != nil || !json.Valid(data) || !strings.Contains(string(data), `"PreToolUse"`) || !strings.Contains(string(data), `"failClosed":true`) || !strings.Contains(string(data), "'_approval-hook' '/tmp/state with spaces' 'thread' 'run' 'grok'") {
					t.Fatalf("hook: %s %v", data, err)
				}
				return
			}
			dir := filepath.Dir(command.DraftMCPPath)
			path := filepath.Join(dir, "shiori-mcp.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				Servers  map[string]DraftMCPServer `json:"mcpServers"`
				Approval []string                  `json:"approval"`
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &config); err != nil || !slices.Equal(config.Approval, []string{exe, "_approval-hook", piHook.StateRoot, "thread", "run"}) {
				t.Fatalf("invalid hook arguments: %s (%v)", data, err)
			}
			if _, err := exec.LookPath("node"); err != nil {
				t.Skip("node unavailable")
			}
			bin := filepath.Join(t.TempDir(), "mock")
			if err := os.WriteFile(bin, []byte(`#!/bin/sh
[ "$#" = 4 ] && [ "$2" = "$EXPECTED_ROOT" ] || exit 9
read -r line
case "$line" in
 *tool_call*read_session*) echo '{"hookSpecificOutput":{"decision":{"behavior":"allow"}}}' ;;
 *) exit 2 ;;
esac
`), 0700); err != nil {
				t.Fatal(err)
			}
			config.Approval[0] = bin
			data, err = json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			// Use an ES module extension even on Node versions without TypeScript support.
			module := filepath.Join(dir, "extension.mjs")
			if err := os.Rename(command.DraftMCPPath, module); err != nil {
				t.Fatal(err)
			}
			const source = `import register from "./extension.mjs";
import {unlinkSync} from "node:fs";
let handler, server;
const pi = {
  on: (name, fn) => {if (name==="tool_call") handler=fn;},
  registerMcpServer: (name, config) => {if (name==="shiori") server=config;}
};
register(pi);
if (server?.command !== "shiori" || server.exposure !== "direct") process.exit(2);
const invoke = toolName => handler({toolName,input:{}},{cwd:"/project"});
if (await invoke("mcp__shiori__read_session") || !(await invoke("write"))?.block) process.exit(1);
unlinkSync("./shiori-mcp.json");
register(pi);
if (!(await invoke("mcp__shiori__read_session"))?.block) process.exit(3);
`
			cmd := exec.Command("node", "--input-type=module", "-e", source)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "EXPECTED_ROOT="+piHook.StateRoot)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s %v", out, err)
			}
		})
	}
}
