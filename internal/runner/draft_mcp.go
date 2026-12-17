package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
)

const draftMCPName = "shiori"
const readOnlyDraftMCPTools = "mcp__shiori__read_session,mcp__shiori__spawn_subsession,mcp__shiori__wait_subsessions"

type DraftMCPServer struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

func prepareDraftMCP(command *Command) (func(), error) {
	if command.DraftMCP == nil {
		return func() {}, nil
	}
	if command.Provider != "pi" && command.Provider != "cursor" {
		return func() {}, nil
	}

	dir, err := os.MkdirTemp("", "shiori-mcp-*")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if command.Provider == "pi" {
		command.DraftMCPPath = filepath.Join(dir, "shiori-mcp.ts")
		err = writePiDraftExtension(command.DraftMCPPath, command.DraftMCP)
	} else {
		command.DraftMCPPath = dir
		err = writeCursorDraftPlugin(dir, command.DraftMCP)
	}
	if err != nil {
		cleanup()
		return nil, err
	}
	return cleanup, nil
}

func writePiDraftExtension(path string, server *DraftMCPServer) error {
	config, err := json.Marshal(struct {
		*DraftMCPServer
		Exposure string `json:"exposure"`
	}{server, "direct"})
	if err != nil {
		return err
	}
	// Older Pi versions lack the MCP registration API. Leave their other tools available.
	source := `export default function (pi) {
  if (typeof pi.registerMcpServer === "function") {
    pi.registerMcpServer("` + draftMCPName + `", ` + string(config) + `);
  }
}
`
	return os.WriteFile(path, []byte(source), 0600)
}

func writeCursorDraftPlugin(dir string, server *DraftMCPServer) error {
	pluginDir := filepath.Join(dir, ".cursor-plugin")
	if err := os.Mkdir(pluginDir, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(`{"name":"`+draftMCPName+`"}`), 0600); err != nil {
		return err
	}
	config, err := draftMCPConfig(server)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), config, 0600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "mcp.json"), config, 0600)
}

func draftMCPConfig(server *DraftMCPServer) ([]byte, error) {
	return json.Marshal(map[string]any{"mcpServers": map[string]*DraftMCPServer{draftMCPName: server}})
}

func draftMCPArgs(command Command, argv []string) ([]string, error) {
	if command.DraftMCP == nil {
		if command.Provider == "claude" && command.ApprovalHook == nil && len(command.AllowedMCPTools) > 0 {
			if allowed := claudeAllowedMCPTools(command, nil); allowed != "" {
				return append(argv, "--allowedTools", allowed), nil
			}
		}
		return argv, nil
	}
	switch command.Provider {
	case "claude":
		config, err := draftMCPConfig(command.DraftMCP)
		if err != nil {
			return nil, err
		}
		argv = append(argv, "--mcp-config", string(config))
		// Pre-allowed tools skip PermissionRequest, including Shiori's own tools.
		if command.ApprovalHook != nil {
			return argv, nil
		}
		// Without a hook, headless Claude denies MCP tools unless explicitly allowed.
		// Delegation inherits the parent's mode. Creating a separate editable draft has its own gate.
		base := strings.Split(readOnlyDraftMCPTools, ",")
		if domain.CanCreateRunDraft(command.PermissionMode) {
			base = append([]string{"mcp__" + draftMCPName + "__create_draft"}, base...)
		}
		allowed := claudeAllowedMCPTools(command, base)
		return append(argv, "--allowedTools", allowed), nil
	case "pi":
		// Pi only declares MCP tools named in an explicit --tools list.
		if i := slices.Index(argv, "--tools"); i >= 0 && i+1 < len(argv) {
			argv[i+1] += "," + readOnlyDraftMCPTools
		}
		return append(argv, "--extension", command.DraftMCPPath), nil
	case "cursor":
		return append(argv, "--plugin-dir", command.DraftMCPPath), nil
	default:
		return argv, nil
	}
}

func claudeAllowedMCPTools(command Command, base []string) string {
	seen := make(map[string]bool, len(base)+len(command.AllowedMCPTools))
	out := make([]string, 0, len(base)+len(command.AllowedMCPTools))
	for _, tool := range base {
		if tool != "" && !seen[tool] {
			seen[tool] = true
			out = append(out, tool)
		}
	}
	draftCreateTool := "mcp__" + draftMCPName + "__create_draft"
	for _, tool := range command.AllowedMCPTools {
		if !validClaudeMCPToolName(tool) || seen[tool] {
			continue
		}
		if tool == draftCreateTool && !domain.CanCreateRunDraft(command.PermissionMode) {
			continue
		}
		seen[tool] = true
		out = append(out, tool)
	}
	return strings.Join(out, ",")
}

func validClaudeMCPToolName(name string) bool {
	if !strings.HasPrefix(name, "mcp__") {
		return false
	}
	rest := strings.TrimPrefix(name, "mcp__")
	server, tool, ok := strings.Cut(rest, "__")
	if !ok || server == "" || tool == "" {
		return false
	}
	for _, part := range []string{server, tool} {
		for _, r := range part {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.') {
				return false
			}
		}
	}
	return true
}
