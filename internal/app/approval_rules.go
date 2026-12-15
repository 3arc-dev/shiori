package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type MCPApprovalRule struct {
	Server string `json:"server"`
	Tool   string `json:"tool"`
}

type ApprovalSettings struct {
	MCP           []MCPApprovalRule `json:"mcp"`
	Commands      []string          `json:"commands"`
	ExactCommands []string          `json:"exactCommands"`
}

type approvalRules struct {
	mcp      map[MCPApprovalRule]bool
	commands []*regexp.Regexp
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
	settings.MCP = append(settings.MCP, config.AutoApprove.MCP...)
	settings.Commands = append(settings.Commands, config.AutoApprove.Commands...)
	settings.ExactCommands = append(settings.ExactCommands, config.AutoApprove.ExactCommands...)
	return settings, nil
}

func (s ApprovalSettings) Validate() error {
	_, err := s.compile()
	return err
}

func (s ApprovalSettings) compile() (approvalRules, error) {
	rules := approvalRules{mcp: make(map[MCPApprovalRule]bool)}
	for i, rule := range s.MCP {
		if strings.TrimSpace(rule.Server) == "" || strings.TrimSpace(rule.Tool) == "" {
			return approvalRules{}, fmt.Errorf("MCP rule %d requires a server name and a tool name", i+1)
		}
		rules.mcp[rule] = true
	}
	for i, pattern := range s.Commands {
		if strings.TrimSpace(pattern) == "" {
			return approvalRules{}, fmt.Errorf("Shell rule %d requires a regular expression", i+1)
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return approvalRules{}, fmt.Errorf("Shell rule %d has an invalid regular expression", i+1)
		}
		rule, err := regexp.Compile(`\A(?:` + pattern + `)\z`)
		if err != nil {
			return approvalRules{}, fmt.Errorf("Shell rule %d has an invalid regular expression", i+1)
		}
		rules.commands = append(rules.commands, rule)
	}
	for i, command := range s.ExactCommands {
		if strings.TrimSpace(command) == "" {
			return approvalRules{}, fmt.Errorf("Exact-match rule %d requires a command", i+1)
		}
		rule, err := regexp.Compile(`\A` + regexp.QuoteMeta(command) + `\z`)
		if err != nil {
			return approvalRules{}, fmt.Errorf("Exact-match rule %d has an invalid command", i+1)
		}
		rules.commands = append(rules.commands, rule)
	}
	return rules, nil
}

// Match both the submitted script and each pipeline/conditional component.
// An anchored exclusion must still win inside a compound command.
func excludedCommand(patterns []string, command, cwd string, dirs []string) bool {
	if len(patterns) == 0 {
		return false
	}
	values := append([]string{command, unwrapApprovalShell(command), cwd}, dirs...)
	values = append(values, approvalCommandCandidates(command)...)
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return true
		}
		for _, value := range values {
			if value != "" && re.MatchString(value) {
				return true
			}
		}
	}
	return false
}

func (o *approvalOwner) matchesStatic(command string, rules approvalRules) bool {
	if !matchesApprovalCommand(command, rules.commands) {
		return false
	}
	if o == nil {
		return true
	}
	r, _, err := o.engine.current(o.request(command, true))
	if err != nil {
		return false
	}
	settings := r.Settings
	if r.ProjectID != "" {
		settings, err = settings.Effective(r.ProjectID)
	} else {
		err = settings.Validate()
	}
	if err != nil {
		return false
	}
	if _, stop := sessionChecks(r, settings); stop.Reason != "" {
		return false
	}
	fresh, err := r.Static.compile()
	return err == nil && matchesApprovalCommand(command, fresh.commands)
}
