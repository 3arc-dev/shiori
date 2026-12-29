package app

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/zricethezav/gitleaks/v8/detect"
)

const secretReason = "A potential secret was detected. Manual approval is required."

var approvalDetector = sync.OnceValue(func() *detect.Detector {
	d, err := detect.NewDetectorDefaultConfig()
	if err != nil {
		return nil
	}
	d.IgnoreGitleaksAllow = true
	return d
})
var detectorMu sync.Mutex

// ApprovalContainsSecret applies the approval scanner to public settings before export.
func ApprovalContainsSecret(values ...any) bool {
	return approvalSecret(values...)
}

// Never honor an inline allow comment or project-specific scanner configuration.
func approvalSecret(values ...any) bool {
	var input strings.Builder
	for _, value := range values {
		if value == nil {
			continue
		}
		if text, ok := value.(string); ok {
			input.WriteString(text)
		} else {
			data, err := json.Marshal(value)
			if err != nil {
				return true
			}
			input.Write(data)
		}
		input.WriteByte('\n')
	}
	if input.Len() == 0 {
		return false
	}
	d := approvalDetector()
	if d == nil {
		return true
	}
	detectorMu.Lock()
	defer detectorMu.Unlock()
	return len(d.DetectString(input.String())) != 0
}

var toolNameRE = regexp.MustCompile("^[a-zA-Z0-9_.:-]+$")

func validToolName(name string) bool { return toolNameRE.MatchString(name) }

func toolOperation(kind, server, name string, args any) string {
	if !validToolName(name) {
		return ""
	}
	prefix := "tool "
	if kind == "mcp" {
		if !validToolName(server) {
			return ""
		}
		prefix = "mcp " + server + " "
	}
	data, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return prefix + name + " " + string(data)
}

// Scan the source and decoded values. Quoting can split a credential
// across adjacent literal parts even in a single shell argument.
func (s approvalShell) scanValues(values []any) []any {
	if s.display != s.raw {
		values = append(values, s.display)
	}
	for _, literal := range s.scanOnly {
		values = append(values, literal)
	}
	for _, call := range s.calls {
		values = append(values, call.raw, call.normalized, strings.Join(call.argv, " "))
	}
	return values
}

func (s approvalShell) secret(extra ...any) bool {
	return s.incomplete || approvalSecret(s.scanValues(extra)...)
}

func toolInputSecret(event domain.Event) bool {
	cmd := extractToolCommand(event["input"])
	if cmd == "" {
		cmd = str(event["command"])
	}
	if cmd == "" {
		return approvalSecret(event["name"], event["input"], event["command"])
	}
	return parseApprovalShell(cmd).secret(event["name"], event["input"], event["command"])
}

// NormalizeApprovalCommand accepts a single literal command for an exact
// rule. Never turn a script into a rule for just one of its components.
func NormalizeApprovalCommand(command string) (string, bool) {
	s := parseApprovalShell(command)
	if !s.valid || s.sessionOnly || len(s.calls) != 1 || s.calls[0].raw != strings.TrimSpace(command) || s.secret() {
		return "", false
	}
	return s.calls[0].normalized, true
}

func markSecret(event domain.Event) {
	for _, key := range []string{"command", "commandCandidates", "approvalOperations", "approvalSummary", "approvalConfidence", "approvalRisk", "approvalDanger", "approvalDangerThreshold", "approvalContext", "approvalRuleLines", "serverName", "input", "output", "content", "rawInput", "rawOutput", "text", "name"} {
		delete(event, key)
	}
	event["title"] = "Sensitive operation"
	event["approvalSource"] = "secret"
	event["approvalReason"] = secretReason
	event["masked"] = true
}

func manualOperations(event domain.Event, ops []string) {
	event["approvalSource"] = "manual"
	event["approvalOutcome"] = "pending"
	if len(ops) > 0 {
		event["approvalOperations"] = ops
	}
}

func ruleOperations(event domain.Event, ops []string, lines []int) {
	event["approvalSource"] = "rule"
	event["approvalReason"] = "Matched an allow rule."
	event["approvalOutcome"] = "allowed"
	event["approvalOperations"] = ops
	event["approvalRuleLines"] = lines
}

func manualDecision(event domain.Event, decision string) {
	event["approvalOutcome"] = "denied"
	options, _ := event["options"].([]any)
	for _, raw := range options {
		option := object(raw)
		if option["optionId"] == decision && (option["kind"] == "allow_once" || option["kind"] == "allow_always") {
			event["approvalOutcome"] = "allowed"
		}
	}
}

func (s ApprovalSettings) withProject(settings state.JudgeSettings, id string) ApprovalSettings {
	if project, ok := settings.Projects[id]; ok && len(project.Patterns) > 0 {
		s.Patterns = append(s.UnifiedPatterns(), project.Patterns...)
		s.Commands = nil
		s.MCP = nil
		s.ExactCommands = nil
	}
	return s
}

func (o *approvalOwner) currentRules(fallback approvalRules) (approvalRules, bool) {
	if o == nil {
		return fallback, true
	}
	r, _, err := o.engine.current(o.request("", true))
	if err != nil {
		return approvalRules{}, false
	}
	s := r.Settings
	if r.ProjectID != "" {
		s, err = s.Effective(r.ProjectID)
		if err != nil {
			return approvalRules{}, false
		}
	}
	rules, err := r.Static.withProject(r.Settings, r.ProjectID).compile()
	if excludedOperations(s.Exclusions, append([]string{r.Cwd}, r.AdditionalDirs...)) {
		return approvalRules{exclusions: s.Exclusions}, err == nil
	}
	rules.exclusions = s.Exclusions
	return rules, err == nil
}

func excludedOperations(patterns, ops []string) bool {
	for _, pattern := range patterns {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return true
		}
		for _, op := range ops {
			if op != "" && re.MatchString(op) {
				return true
			}
		}
	}
	return false
}

func (r approvalRules) toolMatch(op string) ([]int, bool) {
	if op == "" || approvalSecret(op) || excludedOperations(r.exclusions, []string{op}) {
		return nil, false
	}
	return r.match([]string{op})
}
