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
