package cli

import (
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"golang.org/x/term"
)

// Use the editor's unified rules and public fields. Neither machine-specific
// evidence nor a previous user's consent belongs in a backup.
func approvalBackup(config preferences) (preferences, bool, error) {
	section, _, j, credential, err := judgeSections(config)
	if err != nil {
		return nil, false, err
	}
	var rules app.ApprovalSettings
	if len(section) > 0 && json.Unmarshal(config["autoApprove"], &rules) != nil {
		return nil, false, invalidBackup
	}
	if err := rules.Validate(); err != nil {
		return nil, false, domain.Invalid(err.Error())
	}
	patterns := rules.UnifiedPatterns()
	if j.Exclusions == nil {
		j.Exclusions = []string{}
	}
	if j.Projects == nil {
		j.Projects = map[string]state.JudgeProjectOverride{}
	}
	judge := map[string]any{
		"enabled": j.Enabled, "preset": j.Preset, "baseURL": j.BaseURL,
		"provider": j.Provider, "model": j.Model, "effort": j.Effort,
		"timeoutSeconds": j.TimeoutSeconds, "dangerThreshold": j.DangerThreshold,
		"exclusions": j.Exclusions, "prompt": j.Prompt, "projects": j.Projects,
	}
	if app.ApprovalContainsSecret(patterns, judge) {
		return nil, false, domain.Invalid("Potential secret in approval settings. Check rules and review settings before exporting.")
	}
	p, _ := json.Marshal(patterns)
	data, _ := json.Marshal(judge)
	return preferences{"patterns": p, "judge": data}, judgeResult(j, credential).KeyConfigured, nil
}

func (u *judgeUpdate) importApprovals(config, fields preferences) error {
	if len(fields) == 0 {
		return invalidBackup
	}
	for k := range fields {
		if k != "patterns" && k != "judge" {
			return invalidBackup
		}
	}
	if raw, ok := fields["patterns"]; ok {
		var patterns []string
		if json.Unmarshal(raw, &patterns) != nil || patterns == nil {
			return invalidBackup
		}
		if err := (app.ApprovalSettings{Patterns: patterns}).Validate(); err != nil {
			return domain.Invalid(err.Error())
		}
		section, err := judgeObject(config["autoApprove"])
		if err != nil {
			return err
		}
		// As in the editor, replacing the unified list replaces legacy rules too.
		section["patterns"] = raw
		for _, legacy := range []string{"commands", "exactCommands", "mcp"} {
			delete(section, legacy)
		}
		config["autoApprove"], err = json.Marshal(section)
		if err != nil {
			return err
		}
	}
	if raw, ok := fields["judge"]; ok {
		patch, err := judgeObject(raw)
		if err != nil || len(patch) == 0 {
			return invalidBackup
		}
		for _, key := range []string{"suggestConsentProvider", "suggestNext", "assistantProvider", "assistantModel", "assistantEffort", "consentProvider", "candidates", "evidence"} {
			if patch[key] != nil {
				return invalidBackup
			}
		}
		return u.merge(config, raw, nil, nil)
	}
	return nil
}

func confirmReview(j *state.JudgeSettings, allowed []string) error {
	// Validate the candidate with provisional session consent. It can only
	// be committed if every active destination was named on the command line.
	j.ConsentProvider = ""
	if j.Preset == "session" {
		j.ConsentProvider = j.Provider
	}
	if err := j.Validate(); err != nil {
		return domain.Invalid(err.Error())
	}
	session := false
	check := func(s state.JudgeSettings) error {
		if !s.Enabled {
			return nil
		}
		dest := s.BaseURL
		if s.Preset == "session" {
			dest = s.Provider
			session = true
		}
		if !slices.Contains(allowed, dest) {
			return domain.Invalid("Eligible commands, tool names, arguments and policy notes may be sent for review. Model approval can lift sandbox restrictions. For trusted projects only, repeat --allow-review PROVIDER_OR_HTTPS_URL for each enabled destination.")
		}
		return nil
	}
	if err := check(*j); err != nil {
		return err
	}
	for id := range j.Projects {
		s, err := j.Effective(id)
		if err != nil {
			return domain.Invalid(err.Error())
		}
		if err := check(s); err != nil {
			return err
		}
	}
	if !session {
		j.ConsentProvider = ""
	}
	return nil
}

func (c *commandLine) judgeKey(args []string) error {
	set := len(args) == 3 && args[0] == "set"
	if !set && !(len(args) == 2 && args[0] == "clear" && args[1] == "--confirm") {
		return domain.Invalid("Usage: shiori config judge-key set PRESET HTTPS_URL < key | shiori config judge-key clear --confirm")
	}
	if err := c.openStore(); err != nil {
		return err
	}
	if !set {
		_, err := clearJudgeKey(c.store)
		return err
	}
	if f, ok := c.in.(*os.File); ok && term.IsTerminal(int(f.Fd())) || c.in == nil {
		return domain.Invalid("Pipe a judge key to standard input or redirect a private file")
	}
	data, err := io.ReadAll(io.LimitReader(c.in, 4099))
	key := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if err != nil || strings.ContainsAny(key, "\r\n\x00") {
		return domain.Invalid("Invalid judge key input")
	}
	_, err = setJudgeKey(c.store, key, args[2], args[1])
	return err
}

func (c *commandLine) testApproval(args []string) error {
	opts, err := parse(args, "project allow-review", "")
	if err != nil || len(opts.args) != 0 || opts.help || c.in == nil {
		return domain.Invalid("Usage: shiori config test-approval [--project ID] [--allow-review PROVIDER] < command")
	}
	if err := c.openStore(); err != nil {
		return err
	}
	rules, err := app.ReadApprovalSettings(c.store.Root())
	if err != nil {
		return err
	}
	saved, err := readJudgeSettings(c.store)
	if err != nil {
		return err
	}
	id := opts.get("project")
	s := saved.Settings
	if id != "" {
		s, err = s.Effective(id)
		if err != nil {
			return err
		}
	}
	if s.Enabled && s.Preset == "session" && opts.get("allow-review") != s.Provider {
		return domain.Invalid("To send the test command and policy notes to the saved provider, specify --allow-review PROVIDER")
	}
	data, err := io.ReadAll(io.LimitReader(c.in, 65537))
	if err != nil || len(data) > 65536 || strings.TrimSpace(string(data)) == "" {
		return domain.Invalid("Expected a test command on stdin (maximum 64 KiB)")
	}
	command, crlf := strings.CutSuffix(string(data), "\r\n")
	if !crlf {
		command = strings.TrimSuffix(command, "\n")
	}
	result, err := app.PreviewApproval(c.ctx, c.store, app.GuardRequest{
		Static: rules, Settings: saved.Settings, ProjectID: id, Command: command,
	})
	if err != nil {
		return err
	}
	return c.json(result)
}
