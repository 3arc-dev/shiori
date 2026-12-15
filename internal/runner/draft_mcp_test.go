package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/provider"
)

func TestDraftMCPProviderArguments(t *testing.T) {
	server := &DraftMCPServer{
		Command: "/Applications/Shiori App.app/shiori",
		Args:    []string{"_draft-mcp", `/tmp/state "with quotes"`, "thread-id", "run-id"},
	}
	for _, name := range []string{"claude", "pi", "cursor"} {
		t.Run(name, func(t *testing.T) {
			command := Command{Provider: name, DraftMCP: server}
			cleanup, err := prepareDraftMCP(&command)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			args, err := draftMCPArgs(command, []string{"original"})
			if err != nil {
				t.Fatal(err)
			}

			var config []byte
			switch name {
			case "claude":
				if len(args) != 5 || args[0] != "original" || args[1] != "--mcp-config" ||
					args[3] != "--allowedTools" || args[4] != "mcp__shiori__create_draft,mcp__shiori__read_session,mcp__shiori__spawn_subsession,mcp__shiori__wait_subsessions" {
					t.Fatalf("unexpected Claude args: %v", args)
				}
				config = []byte(args[2])
			case "pi":
				if !reflect.DeepEqual(args, []string{"original", "--extension", command.DraftMCPPath}) {
					t.Fatalf("unexpected Pi args: %v", args)
				}
				data, err := os.ReadFile(command.DraftMCPPath)
				if err != nil {
					t.Fatal(err)
				}
				_, after, ok := strings.Cut(string(data), `pi.registerMcpServer("shiori", `)
				if !ok {
					t.Fatalf("missing Pi registration: %s", data)
				}
				raw, _, ok := strings.Cut(after, ");")
				if !ok || !strings.Contains(raw, `"exposure":"direct"`) {
					t.Fatalf("unexpected Pi server config: %s", after)
				}
				config = []byte(`{"mcpServers":{"shiori":` + raw + `}}`)
			case "cursor":
				if !reflect.DeepEqual(args, []string{"original", "--plugin-dir", command.DraftMCPPath}) {
					t.Fatalf("unexpected Cursor args: %v", args)
				}
				if _, err := os.Stat(filepath.Join(command.DraftMCPPath, ".cursor-plugin", "plugin.json")); err != nil {
					t.Fatal(err)
				}
				dotConfig, err := os.ReadFile(filepath.Join(command.DraftMCPPath, ".mcp.json"))
				if err != nil {
					t.Fatal(err)
				}
				config, err = os.ReadFile(filepath.Join(command.DraftMCPPath, "mcp.json"))
				if err != nil {
					t.Fatal(err)
				}
				if string(dotConfig) != string(config) {
					t.Fatalf(".mcp.json = %s, want %s", dotConfig, config)
				}
			}
			var decoded struct {
				Servers map[string]DraftMCPServer `json:"mcpServers"`
			}
			if err := json.Unmarshal(config, &decoded); err != nil || !reflect.DeepEqual(decoded.Servers[draftMCPName], *server) {
				t.Fatalf("unexpected MCP config: %s (%v)", config, err)
			}
			if command.DraftMCPPath != "" {
				cleanup()
				if _, err := os.Stat(command.DraftMCPPath); !os.IsNotExist(err) {
					t.Fatalf("temporary MCP config remains: %v", err)
				}
			}
		})
	}
}

func TestDraftMCPReadOnlyProvidersExposeDelegationTools(t *testing.T) {
	server := &DraftMCPServer{Command: "shiori", Args: []string{"_draft-mcp", "/tmp/s", "t", "r"}}
	for _, command := range []Command{
		{Provider: "claude", PermissionMode: "claude_plan"},
		{Provider: "claude", PermissionMode: "read_only"},
		{Provider: "pi", PermissionMode: "tools_read_only"},
		{Provider: "cursor", PermissionMode: "cursor_ask"},
		{Provider: "cursor", PermissionMode: "cursor_plan"},
	} {
		t.Run(command.PermissionMode, func(t *testing.T) {
			command.DraftMCP = server
			cleanup, err := prepareDraftMCP(&command)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			session := "11111111-1111-4111-8111-111111111111"
			_, original, err := provider.Command(command.Provider, "/tmp", nil, nil, nil, &session, false, command.PermissionMode, nil)
			if err != nil {
				t.Fatal(err)
			}
			args, err := draftMCPArgs(command, original)
			if err != nil {
				t.Fatal(err)
			}
			switch command.Provider {
			case "claude":
				if args[len(args)-2] != "--allowedTools" || args[len(args)-1] != "mcp__shiori__read_session,mcp__shiori__spawn_subsession,mcp__shiori__wait_subsessions" {
					t.Fatalf("read-only Claude tools: %v", args)
				}
			case "pi":
				if !strings.Contains(strings.Join(args, " "), "--tools read,grep,find,ls,mcp__shiori__read_session,mcp__shiori__spawn_subsession,mcp__shiori__wait_subsessions ") ||
					!reflect.DeepEqual(args[len(args)-2:], []string{"--extension", command.DraftMCPPath}) {
					t.Fatalf("read-only Pi tools: %v", args)
				}
			case "cursor":
				if !reflect.DeepEqual(args[len(args)-2:], []string{"--plugin-dir", command.DraftMCPPath}) {
					t.Fatalf("read-only Cursor should still mount shiori MCP, got %v", args)
				}
			}
		})
	}
}

func TestDraftMCPClaudeIncludesConfiguredMCPApprovalTools(t *testing.T) {
	server := &DraftMCPServer{Command: "shiori", Args: []string{"_draft-mcp", "/tmp/s", "t", "r"}}
	command := Command{
		Provider:        "claude",
		PermissionMode:  "claude_plan",
		DraftMCP:        server,
		AllowedMCPTools: []string{"mcp__shiori__create_draft", "mcp__github__list_issues", "mcp__shiori__read_session", "mcp__evil__x,Bash(*)", "mcp__wild__*"},
	}
	args, err := draftMCPArgs(command, []string{"claude"})
	if err != nil {
		t.Fatal(err)
	}
	want := "mcp__shiori__read_session,mcp__shiori__spawn_subsession,mcp__shiori__wait_subsessions,mcp__github__list_issues"
	if args[len(args)-2] != "--allowedTools" || args[len(args)-1] != want {
		t.Fatalf("claude allowedTools = %v, want %q", args, want)
	}
}
