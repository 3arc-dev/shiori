package app

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
)

type ApprovalHistoryEntry struct {
	ApprovalDanger          *int     `json:"approvalDanger,omitempty"`
	ApprovalDangerThreshold *int     `json:"approvalDangerThreshold,omitempty"`
	ID                      string   `json:"id"`
	Title                   string   `json:"title"`
	Operations              []string `json:"operations"`
	Source                  string   `json:"source"`
	Outcome                 string   `json:"outcome"`
	RuleLines               []int    `json:"ruleLines"`
	Reason                  string   `json:"reason"`
	Summary                 string   `json:"summary,omitempty"`
	Model                   string   `json:"model,omitempty"`
	LatencyMS               *int64   `json:"latencyMs,omitempty"`
	Execution               string   `json:"execution,omitempty"`
	Suggestions             []string `json:"suggestions"`
}

// ApprovalScores validates the pair for both live and replayed permission events.
func ApprovalScores(event domain.Event) (*int, *int) {
	if event["type"] != "permission" || event["approvalSource"] == "secret" || (event["masked"] == true && event["approvalSource"] != "model") || event["approvalDanger"] == nil || event["approvalDangerThreshold"] == nil {
		return nil, nil
	}
	parse := func(v any) (int, error) {
		switch v.(type) {
		case int, float64, json.Number:
			return strconv.Atoi(fmt.Sprint(v))
		}
		return 0, fmt.Errorf("invalid score")
	}
	score, err := parse(event["approvalDanger"])
	limit, err2 := parse(event["approvalDangerThreshold"])
	if err != nil || err2 != nil || score < 0 || score > 100 || limit < 0 || limit > 100 {
		return nil, nil
	}
	return &score, &limit
}

// History replay decodes slices as []any, with json.Number for rule lines.
func approvalHistoryList[T string | int](value any) []T {
	if list, ok := value.([]T); ok && list != nil {
		return list
	}
	var list []T
	if data, err := json.Marshal(value); err == nil && json.Unmarshal(data, &list) == nil && list != nil {
		return list
	}
	return []T{}
}

func ApprovalHistory(thread domain.Thread) []ApprovalHistoryEntry {
	return approvalHistory(thread, approvalRules{})
}

func ReadApprovalHistory(root string, thread domain.Thread) ([]ApprovalHistoryEntry, error) {
	rules, err := loadApprovalRules(root)
	if err != nil {
		return nil, err
	}
	return approvalHistory(thread, rules), nil
}

func approvalHistory(thread domain.Thread, rules approvalRules) []ApprovalHistoryEntry {
	entries := []ApprovalHistoryEntry{}
	for _, turn := range thread.Turns {
		for _, event := range turn.Events {
			if event["type"] != "permission" || str(event["approvalSource"]) == "" {
				continue
			}
			entry := ApprovalHistoryEntry{
				ID: str(event["requestId"]), Title: str(event["title"]),
				Source: str(event["approvalSource"]), Outcome: str(event["approvalOutcome"]),
				Summary: str(event["approvalSummary"]), Reason: str(event["approvalReason"]), RuleLines: approvalHistoryList[int](event["approvalRuleLines"]),
				Operations: approvalHistoryList[string](event["approvalOperations"]), Suggestions: []string{},
			}
			if entry.Source == "secret" || entry.normalizeAndCheckSecret() {
				entry.Source, entry.Title, entry.Reason = "secret", "Sensitive operation", secretReason
				entry.Operations, entry.RuleLines, entry.Summary = []string{}, []int{}, ""
				entries = append(entries, entry)
				continue
			}
			entry.ApprovalDanger, entry.ApprovalDangerThreshold = ApprovalScores(event)
			if model := str(event["model"]); model != "" {
				entry.Model = domain.PublicApprovalModel(model)
			}
			if ms, err := strconv.ParseInt(fmt.Sprint(event["latencyMs"]), 10, 64); err == nil && ms >= 0 && ms <= 86_400_000 {
				entry.LatencyMS = &ms
			}
			if entry.Source == "model" {
				switch outcome := str(event["outcome"]); outcome {
				case "decision_recorded", "response_sent", "completed", "outcome_unknown", "manual":
					entry.Execution = outcome
				}
			}
			if entry.Source == "manual" && entry.Outcome == "allowed" {
				for _, operation := range entry.Operations {
					if _, covered := rules.match([]string{operation}); covered {
						continue
					}
					pattern := approvalSuggestion(operation)
					if pattern == "" {
						continue
					}
					if !slices.Contains(entry.Suggestions, pattern) {
						entry.Suggestions = append(entry.Suggestions, pattern)
					}
				}
			}
			entries = append(entries, entry)
		}
	}
	return entries
}

// Re-project historical spellings without modifying stored events. Never
// suggest or match a partial script, but scan every argument for secrets.
func (e *ApprovalHistoryEntry) normalizeAndCheckSecret() bool {
	values := []any{e.Title, e.Operations, e.Reason, e.Summary}
	ops := []string{}
	valid := true
	for _, op := range e.Operations {
		command, shell := strings.CutPrefix(op, "shell ")
		if !shell {
			ops = append(ops, op)
			continue
		}
		parsed := parseApprovalShell(command)
		if parsed.incomplete {
			return true
		}
		values = parsed.scanValues(values)
		valid = valid && parsed.valid && !parsed.sessionOnly
		ops = append(ops, parsed.operations()...)
	}
	if !valid {
		ops = []string{}
	}
	e.Operations = ops
	return approvalSecret(values...)
}

func ApprovalMatches(thread domain.Thread, patterns []string) (matchedIDs, deniedIDs []string, err error) {
	return MatchApprovalEntries(ApprovalHistory(thread), patterns)
}

func MatchApprovalEntries(entries []ApprovalHistoryEntry, patterns []string) (matchedIDs, deniedIDs []string, err error) {
	rules, err := (ApprovalSettings{Patterns: patterns}).compile()
	if err != nil {
		return nil, nil, err
	}
	matchedIDs, deniedIDs = []string{}, []string{}
	for _, entry := range entries {
		if _, ok := rules.match(entry.Operations); !ok {
			continue
		}
		matchedIDs = append(matchedIDs, entry.ID)
		if entry.Outcome == "denied" {
			deniedIDs = append(deniedIDs, entry.ID)
		}
	}
	return matchedIDs, deniedIDs, nil
}

// Only recommend complete, known read forms. The input is normalized by
// normalizeAndCheckSecret. Never fall back to quoting an unknown command.
const (
	approvalSearchTerm = `(?:[a-zA-Z0-9@_+.,:/%][a-zA-Z0-9@_+.,:/%=-]*|'(?:[^'-]|'\\'')(?:[^']|'\\'')*')`
	approvalStem       = `[a-zA-Z0-9_][a-zA-Z0-9_-]*`
	approvalDirectory  = `(?:` + approvalStem + `/)*`
	approvalSourceFile = approvalDirectory + approvalStem + `\.(?:go|swift|md|txt|ts|js|rb|py|rs|java|c|h|cpp|css|html)`
	approvalRange      = `[0-9]+(?:,[0-9]+)?p`
)

var (
	approvalRead      = regexp.MustCompile(`^(?:(?:rtk )?git (?:status(?: -sb| --short| --porcelain)?|diff(?: --stat| --check)?|log(?: --oneline)?(?: -[0-9]+)?(?: --oneline)?)|pwd|(?:head|tail)(?: -[0-9]+| -c [0-9]+)?)$`)
	approvalFileRead  = regexp.MustCompile(`^(cat|(?:head|tail)(?: -[0-9]+)?|sed -n (?:` + approvalRange + `|'` + approvalRange + `(?:;` + approvalRange + `)+')) (` + approvalSourceFile + `)$`)
	approvalSearch    = regexp.MustCompile(`^(rg(?: -n)?) ` + approvalSearchTerm + `((?: (?:` + approvalDirectory + approvalStem + `|` + approvalSourceFile + `))+)$`)
	approvalReadCount = regexp.MustCompile(` -([0-9]+)| -c ([0-9]+)`)
	approvalStableID  = regexp.MustCompile(`(?i)[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}`)
)

func approvalReadPrefix(cmd string) string {
	return approvalReadCount.ReplaceAllStringFunc(cmd, func(count string) string {
		if strings.HasPrefix(count, " -c ") {
			return " -c [0-9]+"
		}
		return " -[0-9]+"
	})
}

func approvalReadPath(path string) string {
	stem, ext, file := strings.Cut(path, ".")
	if !file {
		return regexp.QuoteMeta(path)
	}
	return regexp.QuoteMeta(stem[:strings.LastIndexByte(stem, '/')+1]) + approvalStem + `\.` + ext
}

func approvalSuggestion(operation string) string {
	cmd, ok := strings.CutPrefix(operation, "shell ")
	if !ok || approvalStableID.MatchString(cmd) || sensitiveApproval.MatchString(cmd) {
		return ""
	}
	if approvalRead.MatchString(cmd) {
		return "shell " + approvalReadPrefix(cmd)
	}
	if m := approvalFileRead.FindStringSubmatch(cmd); m != nil {
		prefix := approvalReadPrefix(m[1])
		if strings.HasPrefix(prefix, "sed -n ") {
			prefix = "sed -n " + approvalRange
			if strings.Contains(m[1], ";") {
				prefix = "sed -n '" + approvalRange + "(;" + approvalRange + ")+'"
			}
		}
		return "shell " + prefix + " " + approvalReadPath(m[2])
	}
	if m := approvalSearch.FindStringSubmatch(cmd); m != nil {
		pattern := "shell " + m[1] + " " + approvalSearchTerm
		for _, path := range strings.Fields(m[2]) {
			pattern += " " + approvalReadPath(path)
		}
		return pattern
	}
	return ""
}
