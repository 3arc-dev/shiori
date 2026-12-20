package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/state"
)

type MCPApprovalRule struct {
	Server string `json:"server"`
	Tool   string `json:"tool"`
}

type ApprovalSettings struct {
	Patterns         []string `json:"patterns"`
	PreviousPatterns []string `json:"previousPatterns,omitempty"`

	MCP           []MCPApprovalRule `json:"mcp"`
	Commands      []string          `json:"commands"`
	ExactCommands []string          `json:"exactCommands"`
}

type approvalRules struct {
	patterns   []*regexp.Regexp
	kinds      []string
	exclusions []string
	mcp        map[MCPApprovalRule]bool
	hasShell   bool
}

func loadApprovalRules(root string) (approvalRules, error) {
	settings, err := ReadApprovalSettings(root)
	if err != nil {
		return approvalRules{}, err
	}
	return settings.compile()
}

func ReadApprovalSettings(root string) (ApprovalSettings, error) {
	settings := ApprovalSettings{MCP: []MCPApprovalRule{}, Commands: []string{}, ExactCommands: []string{}}
	data, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return ApprovalSettings{}, fmt.Errorf("Could not read auto-approval settings: %w", err)
	}
	var config struct {
		AutoApprove ApprovalSettings `json:"autoApprove"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return ApprovalSettings{}, fmt.Errorf("Could not parse auto-approval settings in local/config.json: %w", err)
	}
	settings.Patterns = config.AutoApprove.Patterns
	settings.MCP = append(settings.MCP, config.AutoApprove.MCP...)
	settings.Commands = append(settings.Commands, config.AutoApprove.Commands...)
	settings.ExactCommands = append(settings.ExactCommands, config.AutoApprove.ExactCommands...)
	return settings, nil
}

func (s ApprovalSettings) Validate() error {
	_, err := s.compile()
	return err
}

// UnifiedPatterns never lets a legacy shell expression match another tool kind.
func (s ApprovalSettings) UnifiedPatterns() []string {
	out := append([]string{}, s.Patterns...)
	for _, pattern := range s.Commands {
		// Keep alternation inside the shell namespace.
		out = append(out, "shell "+pattern)
	}
	for _, cmd := range s.ExactCommands {
		if normalized, ok := NormalizeApprovalCommand(cmd); ok {
			cmd = normalized
		}
		out = append(out, "shell "+regexp.QuoteMeta(cmd))
	}
	for _, m := range s.MCP {
		out = append(out, "mcp "+regexp.QuoteMeta(m.Server)+" "+regexp.QuoteMeta(m.Tool)+" .*")
	}
	// The editor uses one line per rule. Preserve literal newlines, even
	// inside a quoted expression, without splitting an existing permission.
	for i, pattern := range out {
		if strings.ContainsAny(pattern, "\r\n") {
			kind, expr, _ := strings.Cut(pattern, " ")
			if parsed, err := syntax.Parse(expr, syntax.Perl); err == nil {
				out[i] = kind + " " + parsed.String()
			}
		}
	}
	return out
}

func (s ApprovalSettings) compile() (approvalRules, error) {
	rules := approvalRules{mcp: make(map[MCPApprovalRule]bool)}
	for i, m := range s.MCP {
		if !validToolName(m.Server) || !validToolName(m.Tool) {
			return approvalRules{}, fmt.Errorf("MCP rule %d requires a server name and a tool name", i+1)
		}
	}
	for i, p := range s.Commands {
		if strings.TrimSpace(p) == "" {
			return approvalRules{}, fmt.Errorf("Shell rule %d requires a regular expression", i+1)
		}
	}
	for i, p := range s.ExactCommands {
		if strings.TrimSpace(p) == "" {
			return approvalRules{}, fmt.Errorf("Exact-match rule %d requires a command", i+1)
		}
	}
	for i, p := range s.UnifiedPatterns() {
		kind, expr, ok := strings.Cut(p, " ")
		if !ok || (kind != "shell" && kind != "mcp" && kind != "tool") || strings.TrimSpace(expr) == "" {
			return approvalRules{}, fmt.Errorf("Approval rule %d must begin with shell, mcp or tool followed by a pattern", i+1)
		}
		body, err := regexp.Compile(expr)
		if err != nil {
			return approvalRules{}, fmt.Errorf("Invalid approval expression on line %d", i+1)
		}
		re, err := regexp.Compile("\\A(?:" + expr + ")\\z")
		if err != nil {
			return approvalRules{}, fmt.Errorf("Invalid approval expression on line %d", i+1)
		}
		if kind == "shell" {
			rules.hasShell = true
		} else if kind == "mcp" {
			// ACP may join names with underscores. Retain literal boundaries
			// from the pattern only as parsing hints, never as an allowlist.
			prefix, _ := body.LiteralPrefix()
			server, rest, _ := strings.Cut(prefix, " ")
			tool, _, ok := strings.Cut(rest, " ")
			if ok && validToolName(server) && validToolName(tool) {
				rules.mcp[MCPApprovalRule{Server: server, Tool: tool}] = true
			}
		}
		rules.patterns = append(rules.patterns, re)
		rules.kinds = append(rules.kinds, kind)
	}
	return rules, nil
}

func (r approvalRules) match(operations []string) ([]int, bool) {
	var lines []int
	for _, op := range operations {
		kind, body, ok := strings.Cut(op, " ")
		if !ok {
			return nil, false
		}
		line := 0
		for i, re := range r.patterns {
			if r.kinds[i] == kind && re.MatchString(body) {
				line = i + 1
				break
			}
		}
		if line == 0 {
			return nil, false
		}
		if !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	return lines, len(operations) > 0
}

// Exclusions apply to both spellings, with or without the operation prefix.
func (s approvalShell) excluded(patterns []string, cwd string, dirs []string) bool {
	if len(patterns) == 0 {
		return false
	}
	values := append([]string{s.raw, s.display, cwd}, dirs...)
	for _, call := range s.calls {
		values = append(values, call.raw, call.normalized, "shell "+call.raw, "shell "+call.normalized)
	}
	return excludedOperations(patterns, values)
}

func (o *approvalOwner) staticLines(shell approvalShell, rules approvalRules) ([]int, bool) {
	return o.staticLinesAt(shell, rules, "")
}

func (o *approvalOwner) staticLinesAt(shell approvalShell, rules approvalRules, worktree string) ([]int, bool) {
	if o == nil {
		if _, stop := shell.checks(GuardRequest{Command: shell.raw}, state.JudgeSettings{Exclusions: rules.exclusions}); stop.Reason != "" {
			return nil, false
		}
		return rules.match(shell.operations())
	}
	lines, push, ok := o.staticCandidate(shell, worktree)
	if !ok || push == nil || !push.needsPR {
		return lines, ok
	}
	if !push.confirmed(context.Background()) {
		return nil, false
	}
	// Rules, project or HEAD may have changed during the GitHub read.
	lines, current, ok := o.staticCandidate(shell, worktree)
	return lines, ok && current != nil && *current == *push
}

func (o *approvalOwner) staticCandidate(shell approvalShell, worktree string) ([]int, *approvalPush, bool) {
	r, _, err := o.engine.current(o.request(shell.raw, true))
	if err != nil {
		return nil, nil, false
	}
	settings := r.Settings
	if r.ProjectID != "" {
		settings, err = settings.Effective(r.ProjectID)
	} else {
		err = settings.Validate()
	}
	if err != nil {
		return nil, nil, false
	}
	r.worktree = worktree
	push, stop := shell.checks(r, settings)
	if stop.Reason != "" {
		return nil, nil, false
	}
	fresh, err := r.Static.withProject(r.Settings, r.ProjectID).compile()
	if err != nil {
		return nil, nil, false
	}
	lines, ok := fresh.match(shell.operations())
	return lines, push, ok
}
