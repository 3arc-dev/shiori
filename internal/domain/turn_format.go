package domain

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// TurnText concatenates all text events of a turn.
func TurnText(turn Turn) string {
	var result strings.Builder
	for _, event := range turn.Events {
		if text, ok := event["text"].(string); ok && event["type"] == "text" {
			result.WriteString(text)
		}
	}
	return result.String()
}

// ResolveTurnError extracts the error kind, message, and reset timestamp of a turn.
func ResolveTurnError(turn Turn) (ErrorKind, string, string) {
	kind := turn.ErrorKind
	message := strings.TrimSpace(turn.Error)
	resetAt := strings.TrimSpace(turn.ErrorResetAt)
	if message == "" {
		messages := []string{}
		for _, event := range turn.Events {
			if event["type"] == "error" {
				if m, ok := event["message"].(string); ok && strings.TrimSpace(m) != "" {
					messages = append(messages, strings.TrimSpace(m))
				}
				if kind == "" {
					if k, ok := event["kind"].(string); ok && ValidErrorKind(ErrorKind(k)) {
						kind = ErrorKind(k)
					}
				}
				if resetAt == "" {
					if r, ok := event["resetAt"].(string); ok && strings.TrimSpace(r) != "" {
						resetAt = strings.TrimSpace(r)
					}
				}
			}
		}
		message = strings.Join(messages, "\n")
	}
	if turn.Status == "error" && kind == "" {
		kind = ErrorKindUnknown
	}
	if turn.Status == "stopped" && kind == "" {
		kind = ErrorKindCanceled
	}
	return kind, message, resetAt
}

// FormatTurnBody builds the human-readable response body of a turn, including
// pending permission prompts and terminal error/stopped summaries.
func FormatTurnBody(turn Turn) string {
	text := TurnText(turn)
	var pending strings.Builder
	for _, event := range turn.Events {
		if event["type"] != "permission" || event["decision"] != nil {
			continue
		}
		id, _ := event["requestId"].(string)
		title, _ := event["title"].(string)
		fmt.Fprintf(&pending, "[Awaiting approval: %s] %s\n", id, title)
		options, _ := event["options"].([]any)
		for _, raw := range options {
			option, _ := raw.(map[string]any)
			fmt.Fprintf(&pending, "  %v: %v\n", option["optionId"], option["name"])
		}
	}
	if pending.Len() > 0 {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += pending.String()
	}
	if turn.Status == "needs_permission" {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += "[Approval required] Permission was not granted and the run did not complete\n"
	}
	if turn.Status != "error" && turn.Status != "stopped" {
		return text
	}
	kind, message, resetAt := ResolveTurnError(turn)
	var b strings.Builder
	if text != "" {
		b.WriteString(text)
		if !strings.HasSuffix(text, "\n") {
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	if turn.Status == "error" {
		b.WriteString("[error: ")
		b.WriteString(string(kind))
		b.WriteString("]")
		if message != "" {
			b.WriteByte(' ')
			b.WriteString(message)
		}
		if resetAt != "" {
			b.WriteString("\nresetAt: ")
			b.WriteString(resetAt)
		}
	} else if text == "" {
		b.WriteString("[stopped: ")
		b.WriteString(string(kind))
		b.WriteString("]")
		if message != "" {
			b.WriteByte(' ')
			b.WriteString(message)
		}
	}
	return b.String()
}

var replyURL = regexp.MustCompile(`https?://[^\s<>()\[\]"'\x60、。]+`)
var pullRequestURL = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9-]+/[A-Za-z0-9_.-]+/pull/[0-9]+\b`)

// ReplySummary extracts PR links before limiting the reply to 4096 UTF-8 bytes.
func ReplySummary(text string) (finalText string, truncated bool, urls []string) {
	urls = []string{}
	seen := make(map[string]bool)
	for _, candidate := range replyURL.FindAllString(text, -1) {
		link := pullRequestURL.FindString(candidate)
		if link != "" && !seen[link] {
			urls = append(urls, link)
			seen[link] = true
		}
	}
	const maxBytes = 4096
	if len(text) > maxBytes {
		n := maxBytes
		for n > 0 && !utf8.RuneStart(text[n]) {
			n--
		}
		text = text[:n]
		truncated = true
	}
	return text, truncated, urls
}
