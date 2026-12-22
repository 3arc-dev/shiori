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

func reviewRisk(fields map[string]any) (string, bool) {
	value, present := fields["risk"]
	if !present {
		return "", true
	}
	risk, _ := value.(string)
	return risk, risk == "low" || risk == "medium" || risk == "high"
}

func EvaluateSession(ctx context.Context, s state.JudgeSettings, kind, command, language, directoryScope string) (result Result) {
	start := time.Now()
	defer func() { result.LatencyMS = time.Since(start).Milliseconds() }()
	select {
	case running <- struct{}{}:
		defer func() { <-running }()
	case <-ctx.Done():
		return Result{Reason: "The review was cancelled or timed out."}
	}
	input, _ := json.Marshal(map[string]any{"kind": kind, "command": command, "directoryScope": directoryScope})
	prompt := strings.NewReplacer("{{notes}}", s.Prompt, "{{operation}}", string(input)).Replace(reviewTemplate(true, language))
	response, err := RunSession(ctx, s.Provider, s.Model, s.Effort, prompt)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Result{Reason: "The model review timed out."}
	}
	if ctx.Err() != nil {
		return Result{Reason: "The review was cancelled or the settings changed."}
	}
	if err != nil {
		return Result{Reason: "The review provider failed. Check sign-in, quota and model availability."}
	}
	return sessionDecision(response, s.MinConfidence)
}

func sessionDecision(response string, minimum float64) Result {
	invalid := Result{Reason: "The model returned an invalid decision."}
	if len(response) > 8192 {
		return invalid
	}
	data, ok := parseJSON([]byte(response))
	if !ok {
		return invalid
	}
	fields, ok := object(data, []string{"decision", "summary", "reason", "confidence"}, []string{"risk"})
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
	n, ok := fields["confidence"].(json.Number)
	if !ok {
		return invalid
	}
	confidence, err := n.Float64()
	if err != nil || confidence < 0 || confidence > 1 {
		return invalid
	}
	risk, ok := reviewRisk(fields)
	if !ok {
		return invalid
	}
	result := Result{Summary: summary, Reason: reason, Confidence: &confidence, Risk: risk}
	switch fields["decision"] {
	case "ask":
		return result
	case "allow":
		if confidence < minimum {
			result.Reason = "Model confidence was below the configured threshold."
			return result
		}
		result.Allow = true
		return result
	}
	return invalid
}
