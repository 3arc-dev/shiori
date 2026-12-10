package app

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
)

const defaultRepeatedCommandLimit = 10

var pollingSleepPattern = regexp.MustCompile(`(?i)(?:^|[\s;&|(])sleep(?:\s|$)`)

type commandLoopError struct {
	Command string
	Count   int
}

func (e *commandLoopError) Error() string {
	return fmt.Sprintf("Stopped after the same command ran %d times in a row (possible infinite loop): %s", e.Count, truncateCommand(e.Command, 160))
}

// commandLoopGuard detects when an agent repeatedly invokes the exact same shell
// command without making progress through other tools.
type commandLoopGuard struct {
	limit       int
	seenToolIDs map[string]bool
	lastCommand string
	streak      int
	tripped     *commandLoopError
}

func newCommandLoopGuard(limit int) *commandLoopGuard {
	if limit <= 0 {
		limit = defaultRepeatedCommandLimit
	}
	return &commandLoopGuard{
		limit:       limit,
		seenToolIDs: map[string]bool{},
	}
}

func (g *commandLoopGuard) observe(eventID string, event domain.Event) error {
	if g == nil {
		return nil
	}
	if g.tripped != nil {
		return g.tripped
	}
	if event["type"] != "tool" {
		return nil
	}
	if eventID != "" && g.seenToolIDs[eventID] {
		return nil
	}
	input := event["input"]
	if !hasToolInput(input) {
		// Arguments are empty at toolcall_start and content_block_start.
		// Wait for a later update with the final arguments before checking.
		return nil
	}
	if eventID != "" {
		g.seenToolIDs[eventID] = true
	}
	cmd := extractToolCommand(input)
	if cmd == "" || isPollingWaitCommand(cmd) {
		g.lastCommand = ""
		g.streak = 0
		return nil
	}
	normalized := normalizeCommand(cmd)
	if normalized == g.lastCommand {
		g.streak++
	} else {
		g.lastCommand = normalized
		g.streak = 1
	}
	if g.streak >= g.limit {
		g.tripped = &commandLoopError{Command: cmd, Count: g.streak}
		return g.tripped
	}
	return nil
}

func hasToolInput(input any) bool {
	switch v := input.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(v) != ""
	case map[string]any:
		return len(v) > 0
	case []any:
		return len(v) > 0
	default:
		return true
	}
}

func extractToolCommand(input any) string {
	switch v := input.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		for _, key := range []string{"command", "cmd", "CommandLine"} {
			if raw, ok := v[key]; ok {
				if cmd := commandFromValue(raw); cmd != "" {
					return cmd
				}
			}
		}
		return ""
	case []any:
		return commandFromValue(v)
	default:
		return ""
	}
}

func commandFromValue(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			}
		}
		return strings.TrimSpace(strings.Join(parts, " "))
	case []string:
		return strings.TrimSpace(strings.Join(v, " "))
	default:
		return ""
	}
}

func normalizeCommand(command string) string {
	return strings.Join(strings.Fields(command), " ")
}

func isPollingWaitCommand(command string) bool {
	return pollingSleepPattern.MatchString(command)
}

func truncateCommand(command string, maxRunes int) string {
	normalized := normalizeCommand(command)
	runes := []rune(normalized)
	if len(runes) <= maxRunes {
		return normalized
	}
	return string(runes[:maxRunes]) + "…"
}
