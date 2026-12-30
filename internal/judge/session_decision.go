package judge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/macos/Prompts"
)

func reviewTemplate(session bool, language string) string {
	preset := "http"
	if session {
		preset = "session"
	}
	if language != "japanese" {
		language = "english"
	}
	data, err := prompts.Templates.ReadFile("Templates/" + preset + "-" + language + ".txt")
	if err != nil {
		panic(err)
	} // Embedded at build time.
	return strings.TrimSpace(string(data))
}

// SessionOperation contains only the submitted request and bounded metadata.
// Never include absolute project roots, repository contents or provider justifications.
type SessionOperation struct {
	Command           string   `json:"command"`
	DirectoryScope    string   `json:"directoryScope"`
	Kind              string   `json:"kind"`
	ShellBody         string   `json:"shellBody,omitempty"`
	ProjectMarkers    []string `json:"projectMarkers,omitempty"`
	TemporaryWorktree bool     `json:"temporaryWorktree,omitempty"`
}

func EvaluateSession(ctx context.Context, s state.JudgeSettings, op SessionOperation, language string) (result Result) {
	start := time.Now()
	defer func() { result.LatencyMS = time.Since(start).Milliseconds() }()
	select {
	case running <- struct{}{}:
		defer func() { <-running }()
	case <-ctx.Done():
		return Result{Route: "unavailable", Reason: "The review was cancelled or timed out."}
	}
	input, _ := json.Marshal(op)
	prompt := strings.NewReplacer("{{notes}}", s.Prompt, "{{operation}}", string(input)).Replace(reviewTemplate(true, language))
	response, err := RunSession(ctx, s.Provider, s.Model, s.Effort, prompt)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Result{Route: "model", Reason: "The model review timed out."}
	}
	if ctx.Err() != nil {
		return Result{Route: "model", Reason: "The review was cancelled or the settings changed."}
	}
	if err != nil {
		return Result{Route: "model", Reason: "The review provider failed. Check sign-in, quota and model availability."}
	}
	return sessionDecision(response, s.DangerThreshold)
}

func sessionDecision(response string, threshold int) Result {
	invalid := Result{Route: "model", Reason: "The model returned an invalid decision."}
	if threshold < 0 || threshold > 100 || len(response) > 8192 {
		return invalid
	}
	data, ok := parseJSON([]byte(response))
	if !ok {
		return invalid
	}
	fields, ok := object(data, []string{"danger", "summary", "reason"}, nil)
	if !ok {
		return invalid
	}
	summary, _ := fields["summary"].(string)
	reason, _ := fields["reason"].(string)
	for _, v := range []string{summary, reason} {
		if strings.TrimSpace(v) == "" || len(v) > 1024 || strings.IndexFunc(v, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
			return invalid
		}
	}
	n, ok := fields["danger"].(json.Number)
	if !ok {
		return invalid
	}
	score, err := n.Int64()
	if err != nil || score < 0 || score > 100 {
		return invalid
	}
	danger := int(score)
	return Result{
		Route: "model", Danger: &danger, DangerThreshold: &threshold,
		Allow: danger < threshold, Summary: summary, Reason: reason,
	}
}
