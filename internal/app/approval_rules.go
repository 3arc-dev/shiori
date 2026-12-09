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
		return ApprovalSettings{}, fmt.Errorf("自動承認設定を読めません: %w", err)
	}
	var config struct {
		AutoApprove ApprovalSettings `json:"autoApprove"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return ApprovalSettings{}, fmt.Errorf("local/config.json の自動承認設定を解析できません: %w", err)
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
			return approvalRules{}, fmt.Errorf("MCP ルール %d 件目にサーバー名とツール名を入力してください", i+1)
		}
		rules.mcp[rule] = true
	}
	for i, pattern := range s.Commands {
		if strings.TrimSpace(pattern) == "" {
			return approvalRules{}, fmt.Errorf("シェルルール %d 件目に正規表現を入力してください", i+1)
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return approvalRules{}, fmt.Errorf("シェルルール %d 件目の正規表現が不正です", i+1)
		}
		rule, err := regexp.Compile(`\A(?:` + pattern + `)\z`)
		if err != nil {
			return approvalRules{}, fmt.Errorf("シェルルール %d 件目の正規表現が不正です", i+1)
		}
		rules.commands = append(rules.commands, rule)
	}
	for i, command := range s.ExactCommands {
		if strings.TrimSpace(command) == "" {
			return approvalRules{}, fmt.Errorf("完全一致ルール %d 件目にコマンドを入力してください", i+1)
		}
		rule, err := regexp.Compile(`\A` + regexp.QuoteMeta(command) + `\z`)
		if err != nil {
			return approvalRules{}, fmt.Errorf("完全一致ルール %d 件目のコマンドが不正です", i+1)
		}
		rules.commands = append(rules.commands, rule)
	}
	return rules, nil
}
