package runner

import (
	"encoding/json"
	"os"
	"strings"
)

// ApprovalHook identifies the run that owns provider permission requests.
type ApprovalHook struct {
	StateRoot string
	ThreadID  string
	RunID     string
}

func (h *ApprovalHook) claudeSettings() (string, error) {
	return h.settings("PermissionRequest")
}

func (h *ApprovalHook) settings(event string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	// Claude runs command hooks through a shell, even for paths with spaces.
	args := []string{exe, "_approval-hook", h.StateRoot, h.ThreadID, h.RunID}
	if event == "PreToolUse" {
		args = append(args, "grok")
	}
	for i, arg := range args {
		args[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	hook := map[string]any{
		"type":    "command",
		"command": strings.Join(args, " "),
		"timeout": 600, // Allow time for a manual decision.
	}
	if event == "PreToolUse" {
		hook["failClosed"] = true
	}
	settings, err := json.Marshal(map[string]any{
		"hooks": map[string]any{
			event: []any{map[string]any{"hooks": []any{hook}}},
		},
	})
	return string(settings), err
}
