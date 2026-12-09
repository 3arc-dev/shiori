package app

import "testing"

func TestACPApprovalCommandRequiresStructuredExecuteInputAndOneAllowOnceOption(t *testing.T) {
	tool := map[string]any{
		"kind":       "execute",
		"title":      "shell",
		"toolCallId": "cmd-1",
		"rawInput":   map[string]any{"CommandLine": "cat xxxx | grep xxx", "Cwd": "/tmp"},
	}
	allow := []any{map[string]any{"optionId": "allow", "kind": "allow_once"}, map[string]any{"optionId": "deny", "kind": "reject_once"}}
	if id, command, ok := acpApprovalCommand(tool, allow); !ok || id != "allow" || command != "cat xxxx | grep xxx" {
		t.Fatalf("structured execute request was not accepted: id=%q command=%q ok=%t", id, command, ok)
	}
	for _, tc := range []struct {
		name    string
		tool    map[string]any
		options []any
	}{
		{"missing raw input", map[string]any{"kind": "execute"}, allow},
		{"conflicting command fields", map[string]any{"kind": "execute", "rawInput": map[string]any{"CommandLine": "cat xxxx", "command": "grep xxx"}}, allow},
		{"unsupported argument", map[string]any{"kind": "execute", "rawInput": map[string]any{"CommandLine": "cat xxxx", "otherCommand": "ls"}}, allow},
		{"wrong kind", map[string]any{"kind": "read", "rawInput": map[string]any{"CommandLine": "cat xxxx"}}, allow},
		{"multiple allow-once options", tool, append(allow, map[string]any{"optionId": "other-allow", "kind": "allow_once"})},
		{"wrong option kind", tool, []any{map[string]any{"optionId": "allow", "kind": "allow_always"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, ok := acpApprovalCommand(tc.tool, tc.options); ok {
				t.Fatal("unsupported approval request was accepted")
			}
		})
	}
}
