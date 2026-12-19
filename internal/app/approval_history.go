package app

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"mvdan.cc/sh/v3/syntax"
)

type ApprovalHistoryEntry struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Operations  []string `json:"operations"`
	Source      string   `json:"source"`
	Outcome     string   `json:"outcome"`
	RuleLines   []int    `json:"ruleLines"`
	Reason      string   `json:"reason"`
	Summary     string   `json:"summary,omitempty"`
	Model       string   `json:"model,omitempty"`
	LatencyMS   *int64   `json:"latencyMs,omitempty"`
	Execution   string   `json:"execution,omitempty"`
	Suggestions []string `json:"suggestions"`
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
			if model := str(event["model"]); model != "" {
				entry.Model = lifecyclePublicModel(model)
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
					pattern := approvalSuggestion(operation)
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
		values = parsed.scanValues(values)
		valid = valid && parsed.valid
		ops = append(ops, parsed.operations()...)
	}
	if !valid {
		ops = []string{}
	}
	e.Operations = ops
	return approvalSecret(values...)
}

func ApprovalMatches(thread domain.Thread, patterns []string) (matchedIDs, deniedIDs []string, err error) {
	rules, err := (ApprovalSettings{Patterns: patterns}).compile()
	if err != nil {
		return nil, nil, err
	}
	matchedIDs, deniedIDs = []string{}, []string{}
	for _, entry := range ApprovalHistory(thread) {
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

const quotedFilenameStem = `[\p{L}\p{N}_][\p{L}\p{M}\p{N}_ -]*`

var (
	approvalShellPath = regexp.MustCompile(`^[\p{L}\p{N}_./][\p{L}\p{M}\p{N}_./ -]*$`)
	approvalFilename  = regexp.MustCompile(`^(` + quotedFilenameStem + `)(\.[\p{L}\p{M}\p{N}_]+)*$`)
	approvalNumber    = regexp.MustCompile(`^[0-9]+$`)
	approvalUUID      = regexp.MustCompile(`(?i)^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	approvalSessionID = regexp.MustCompile(`(?i)^[a-f0-9]+$`)
	approvalJSONField = regexp.MustCompile(`"([a-zA-Z_]+)":("[^"\\]*"|[0-9]+\b)`)
)

// Preserve directories, suffixes, and argument boundaries. Never widen the
// command, server, tool, options, or arbitrary free-form JSON strings.
func approvalArgumentPattern(arg, key string, quoted bool) string {
	switch key {
	case "", "session", "id", "threadid", "thread_id", "requestid", "request_id":
		prefix := ""
		if key == "session" && strings.HasPrefix(arg, "#:") {
			prefix = "#:"
		} else if strings.HasPrefix(arg, "#") {
			prefix = "#"
		}
		value := strings.TrimPrefix(arg, prefix)
		switch {
		case approvalNumber.MatchString(value):
			return prefix + `[0-9]+`
		case approvalUUID.MatchString(arg):
			return `[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}`
		case key == "session" && approvalSessionID.MatchString(value):
			return prefix + `[a-fA-F0-9]+`
		case key != "":
			return regexp.QuoteMeta(arg)
		}
	case "file", "filename", "path", "filepath", "file_path":
	default:
		return regexp.QuoteMeta(arg)
	}
	if key == "" && !approvalShellPath.MatchString(arg) {
		return regexp.QuoteMeta(arg)
	}
	start := strings.LastIndexByte(arg, '/') + 1
	name := arg[start:]
	isFile := key != "" || strings.Contains(name, ".") || strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, "./")
	if match := approvalFilename.FindStringSubmatch(name); isFile && match != nil {
		// Only quoted arguments can contain spaces without matching extra words.
		stem := `[a-zA-Z0-9_][a-zA-Z0-9_-]*`
		if quoted {
			stem = quotedFilenameStem
		}
		return regexp.QuoteMeta(arg[:start]) + stem + regexp.QuoteMeta(name[len(match[1]):])
	}
	return regexp.QuoteMeta(arg)
}

func approvalSuggestion(operation string) string {
	var result strings.Builder
	last := 0
	replace := func(start, end int, key string) {
		quoted := end-start >= 2 && (operation[start] == '"' || operation[start] == '\'') && operation[end-1] == operation[start]
		if quoted {
			start++
			end--
		}
		result.WriteString(regexp.QuoteMeta(operation[last:start]))
		result.WriteString(approvalArgumentPattern(operation[start:end], key, quoted))
		last = end
	}
	if command, ok := strings.CutPrefix(operation, "shell "); ok {
		if file := parseApprovalCommand(command); file != nil && len(file.Stmts) == 1 {
			if call, ok := file.Stmts[0].Cmd.(*syntax.CallExpr); ok && len(call.Args) > 1 {
				for _, arg := range call.Args[1:] {
					replace(len("shell ")+int(arg.Pos().Offset()), len("shell ")+int(arg.End().Offset()), "")
				}
			}
		}
	} else if strings.HasPrefix(operation, "mcp ") || strings.HasPrefix(operation, "tool ") {
		for _, loc := range approvalJSONField.FindAllStringSubmatchIndex(operation, -1) {
			replace(loc[4], loc[5], strings.ToLower(operation[loc[2]:loc[3]]))
		}
	}
	result.WriteString(regexp.QuoteMeta(operation[last:]))
	return strings.NewReplacer("\n", `\n`, "\r", `\r`).Replace(result.String())
}
