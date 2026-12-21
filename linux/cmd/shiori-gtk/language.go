package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/socketclient"
)

// GTK creates one application window. Resolve the language before building
// its widgets and keep it fixed while callbacks and background jobs run.
var japanese bool

func useJapanese(preference string, languages []string) bool {
	if preference == "ja" || preference == "en" {
		return preference == "ja"
	}
	for _, name := range languages {
		if i := strings.IndexAny(name, "_-.@"); i >= 0 {
			name = name[:i]
		}
		switch strings.ToLower(name) {
		case "ja":
			return true
		case "en":
			return false
		}
	}
	return false
}

func tr(english string) string {
	if japanese {
		if translated, ok := japaneseUI[english]; ok {
			return translated
		}
	}
	return english
}

func localTimestamp(raw string) string {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return raw
	}
	return t.Local().Format(tr("2006-01-02 15:04:05"))
}

// Treat provider prose separately from labels. A command or review can have
// the same text as a menu item.
func approvalTitle(title string) string {
	if title == "Sensitive operation" || title == "Model decision" {
		return approvalMessage(title)
	}
	return title
}

func approvalMessage(raw string) string {
	if japanese {
		if translated, ok := japaneseApprovals[raw]; ok {
			return translated
		}
		if detail, ok := strings.CutPrefix(raw, "Automatic approval settings are invalid: "); ok {
			return fmt.Sprintf(tr("Automatic approval settings are invalid: %s"), detail)
		}
	}
	return raw
}

func approvalLabel(code string) string {
	if english, ok := approvalLabels[code]; ok {
		return tr(english)
	}
	return code
}

func statusText(code string) string {
	if japanese {
		if value, ok := japaneseStates[code]; ok {
			return value
		}
	}
	return code
}

func problemText(raw string) string {
	if !japanese || raw == "" {
		return raw
	}
	// A single pull can report problems from several owners.
	lines := strings.Split(raw, "\n")
	for i, line := range lines {
		lines[i] = problemLine(line)
	}
	return strings.Join(lines, "\n")
}

func problemLine(raw string) string {
	if rest, ok := strings.CutPrefix(raw, "Check handoff "); ok {
		if id, detail, found := strings.Cut(rest, " before taking any further action. "); found {
			return fmt.Sprintf(tr("Check handoff %s before taking any further action. %s"), id, problemDetail(detail))
		}
	}
	if n, ok := strings.CutPrefix(raw, "invalid project approval rule on line "); ok {
		return fmt.Sprintf(tr("Invalid project approval rule on line %s"), n)
	}
	if first, detail, ok := strings.Cut(raw, ": "); ok {
		if owner, ok := strings.CutPrefix(first, "History writes stopped for "); ok {
			return fmt.Sprintf(tr("History writes stopped for %s: %s"), owner, historyProblem(detail))
		}
		if strings.HasPrefix(first, "History ") {
			return historyProblem(raw)
		}
		if title, found := japaneseProblems[first]; found {
			return title + " " + problemDetail(detail)
		}
	}
	return problemDetail(raw)
}

func problemDetail(raw string) string {
	if value, ok := japaneseProblems[raw]; ok {
		return value
	}
	for _, prefix := range []string{
		"Send failed or the reply was lost. Inspect this session on the target before trying again.",
		"Draft creation failed or the reply was lost. Check the target's sessions before trying again.",
	} {
		if detail, ok := strings.CutPrefix(raw, prefix+" "); ok {
			if value, ok := japaneseProblems[detail]; ok {
				detail = value
			}
			return japaneseProblems[prefix] + " " + detail
		}
	}
	return approvalMessage(raw)
}

func historyProblem(raw string) string {
	if rest, ok := strings.CutPrefix(raw, "History "); ok {
		if owner, reason, ok := strings.Cut(rest, ": "); ok && strings.Contains(owner, " #") {
			return fmt.Sprintf(tr("History %s: %s"), owner, historyReason(reason))
		}
	}
	return problemDetail(raw)
}

func historyReason(raw string) string {
	switch raw {
	case "gap":
		return tr("History: gap")
	case "conflict":
		return tr("History: conflict")
	case "invalid":
		return tr("History: invalid")
	}
	var size, limit uint64
	const pattern = "batch size %d exceeds %d bytes"
	if n, _ := fmt.Sscanf(strings.ToLower(raw), pattern, &size, &limit); n == 2 && strings.EqualFold(raw, fmt.Sprintf(pattern, size, limit)) {
		return fmt.Sprintf(tr("Batch size %d exceeds %d bytes"), size, limit)
	}
	return problemDetail(raw)
}

func errorText(err error) string {
	raw := err.Error()
	if !japanese {
		return raw
	}
	if translated := problemText(raw); translated != raw {
		return translated
	}
	var rpc *socketclient.RPCError
	if !errors.As(err, &rpc) {
		return raw
	}
	var title string
	switch rpc.Code {
	case "invalid_params", "invalid_request", "invalid":
		title = tr("Invalid request")
	case "not_found":
		title = tr("Not found")
	case "conflict":
		title = tr("State changed")
	case "capacity":
		title = tr("Busy")
	case "quota_exhausted":
		title = tr("Usage limit reached")
	case "request_too_large":
		title = tr("Request too large")
	case "response_too_large":
		title = tr("Response too large. Check the result before retrying.")
	case "unavailable", "remote_disabled":
		title = tr("Service unavailable")
	case "denied", "forbidden", "permission_denied", "read_only":
		title = tr("Access denied")
	case "unauthorized":
		title = tr("Pair again")
	case "method_not_found":
		title = tr("Operation not supported")
	default:
		title = tr("Operation failed")
	}
	// Keep the full diagnostic, including recovery IDs and commands.
	return title + "  ·  " + raw
}
