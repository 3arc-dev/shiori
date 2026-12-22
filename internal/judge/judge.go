// Package judge provides a bounded, fail-closed model advisory protocol.
package judge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/state"
)

type Input struct {
	Command, Cwd, Tool string
	Paths              []string
	Language           string
}
type Result struct {
	Confidence *float64 `json:"-"`
	Risk       string   `json:"-"`
	Allow      bool     `json:"allow"`
	Summary    string   `json:"summary"`
	Reason     string   `json:"reason"`
	LatencyMS  int64    `json:"durationMs"`
}

var admitted = make(chan struct{}, 6)
var running = make(chan struct{}, 2)
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Evaluate assumes the caller has already proved eligibility and confidentiality,
// bound the credential to this exact destination, and will revalidate before
// responding. start serializes the short logical start transition with changes.
// The HTTP request and response are always processed outside that transition.
func Evaluate(parent context.Context, settings state.JudgeSettings, input Input, credential func(context.Context) (string, error), start func(func() error) error) (result Result) {
	began := time.Now()
	result.Reason = "manual"
	defer func() { result.LatencyMS = time.Since(began).Milliseconds() }()
	if parent == nil || settings.Validate() != nil || !settings.Enabled || credential == nil || start == nil {
		return
	}
	ctx, cancel := context.WithDeadline(parent, began.Add(time.Duration(settings.TimeoutSeconds)*time.Second))
	defer cancel()
	defer func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result = Result{Reason: "The model review timed out."}
		}
	}()
	select {
	case admitted <- struct{}{}:
	default:
		return
	}
	release := true
	defer func() {
		if release {
			<-admitted
		}
	}()
	select {
	case running <- struct{}{}:
	case <-ctx.Done():
		return
	}
	if ctx.Err() != nil {
		<-running
		return
	}
	defer func() {
		if release {
			<-running
		}
	}()
	for _, pattern := range settings.Exclusions {
		r, err := regexp.Compile(pattern)
		if err != nil || r.MatchString(input.Command) || r.MatchString(input.Cwd) || r.MatchString(input.Tool) {
			return
		}
		for _, path := range input.Paths {
			if r.MatchString(path) {
				return
			}
		}
	}
	if !utf8.ValidString(input.Command) || !utf8.ValidString(input.Cwd) || !utf8.ValidString(input.Tool) {
		return
	}
	for _, path := range input.Paths {
		if !utf8.ValidString(path) {
			return
		}
	}
	data, err := json.Marshal(struct {
		Command string   `json:"command"`
		Cwd     string   `json:"cwd"`
		Tool    string   `json:"tool"`
		Paths   []string `json:"paths"`
	}{input.Command, input.Cwd, input.Tool, input.Paths})
	if err != nil || len(data) > 16*1024 || !utf8.Valid(data) || input.Command == "" || input.Cwd == "" || input.Tool == "" {
		return
	}
	body, err := json.Marshal(map[string]any{"model": settings.Model, "stream": false, "messages": []any{map[string]string{"role": "system", "content": reviewTemplate(false, input.Language)}, map[string]string{"role": "user", "content": string(data)}}})
	if err != nil || len(body) > 16*1024 {
		return
	}
	type authResult struct {
		key string
		err error
	}
	auth := make(chan authResult, 1)
	go func() { key, err := credential(ctx); auth <- authResult{key, err} }()
	var key string
	select {
	case a := <-auth:
		if a.err != nil || a.key == "" || strings.ContainsAny(a.key, "\r\n") {
			return
		}
		key = a.key
	case <-ctx.Done():
		// Keep the pool slot until an uncooperative credential callback exits.
		// Otherwise repeated timeouts could create unbounded goroutines.
		release = false
		go func() { <-auth; <-running; <-admitted }()
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(settings.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	type response struct {
		resp *http.Response
		err  error
	}
	done := make(chan response)
	called := false
	err = start(func() error {
		if called || ctx.Err() != nil {
			return errors.New("invalid transition")
		}
		called = true
		go func() {
			if ctx.Err() != nil {
				return
			}
			resp, err := client.Do(req)
			select {
			case done <- response{resp, err}:
			case <-ctx.Done():
				if resp != nil {
					resp.Body.Close()
				}
			}
		}()
		return nil
	})
	if err != nil || !called {
		return
	}
	var resp *http.Response
	select {
	case r := <-done:
		if r.err != nil {
			return
		}
		resp = r.resp
	case <-ctx.Done():
		return
	}
	if resp == nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024+1))
	if err != nil || ctx.Err() != nil {
		return
	}
	parsed := parseResponse(payload, settings.MinConfidence)
	if ctx.Err() != nil {
		return
	}
	return parsed
}

func parseResponse(data []byte, minimum float64) Result {
	invalid := Result{Reason: "The model returned an invalid decision."}
	if len(data) > 64*1024 {
		return invalid
	}
	value, ok := parseJSON(data)
	if !ok {
		return invalid
	}
	root, ok := object(value, []string{"choices"}, []string{"id", "object", "created", "model", "usage", "system_fingerprint"})
	if !ok {
		return invalid
	}
	for _, k := range []string{"id", "object", "model", "system_fingerprint"} {
		if v, exists := root[k]; exists && v != nil {
			if _, ok := v.(string); !ok {
				return invalid
			}
		}
	}
	if v, exists := root["created"]; exists {
		if _, ok := v.(json.Number); !ok {
			return invalid
		}
	}
	if v, exists := root["usage"]; exists && v != nil {
		u, ok := object(v, nil, []string{"prompt_tokens", "completion_tokens", "total_tokens"})
		if !ok {
			return invalid
		}
		for _, n := range u {
			if _, ok := n.(json.Number); !ok {
				return invalid
			}
		}
	}
	choices, ok := root["choices"].([]any)
	if !ok || len(choices) != 1 {
		return invalid
	}
	choice, ok := object(choices[0], []string{"message", "finish_reason"}, []string{"index", "logprobs"})
	if !ok || choice["finish_reason"] != "stop" {
		return invalid
	}
	if v, exists := choice["index"]; exists {
		if n, ok := v.(json.Number); !ok || n.String() != "0" {
			return invalid
		}
	}
	if v, exists := choice["logprobs"]; exists && v != nil {
		return invalid
	}
	msg, ok := object(choice["message"], []string{"content"}, []string{"role", "refusal", "tool_calls", "function_call"})
	if !ok {
		return invalid
	}
	if v, exists := msg["role"]; exists && v != "assistant" {
		return invalid
	}
	for _, k := range []string{"refusal", "tool_calls", "function_call"} {
		if v, exists := msg[k]; exists && v != nil {
			return invalid
		}
	}
	content, ok := msg["content"].(string)
	if !ok || content == "" {
		return invalid
	}
	inner, ok := parseJSON([]byte(content))
	if !ok {
		return invalid
	}
	fields, ok := object(inner, []string{"decision", "reason", "confidence"}, []string{"risk"})
	if !ok {
		return invalid
	}
	decision, ok := fields["decision"].(string)
	if !ok || (decision != "allow" && decision != "ask") {
		return invalid
	}
	reason, ok := fields["reason"].(string)
	if !ok || !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > 256 {
		return invalid
	}
	number, ok := fields["confidence"].(json.Number)
	if !ok {
		return invalid
	}
	confidence, err := number.Float64()
	if err != nil || math.IsNaN(confidence) || math.IsInf(confidence, 0) || confidence < 0 || confidence > 1 {
		return invalid
	}
	risk, ok := reviewRisk(fields)
	if !ok {
		return invalid
	}
	result := Result{Confidence: &confidence, Risk: risk}
	switch {
	case decision == "ask":
		result.Reason = "The reviewer requested manual approval."
	case confidence < minimum:
		result.Reason = "Model confidence was below the configured threshold."
	default:
		result.Allow = true
		result.Reason = "allowed"
	}
	return result
}

func object(v any, required, optional []string) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	allowed := map[string]bool{}
	for _, k := range required {
		allowed[k] = true
		if val, exists := m[k]; !exists || val == nil {
			return nil, false
		}
	}
	for _, k := range optional {
		allowed[k] = true
	}
	for k := range m {
		if !allowed[k] {
			return nil, false
		}
	}
	return m, true
}

func parseJSON(data []byte) (any, bool) {
	if !utf8.Valid(data) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var read func(int) (any, error)
	read = func(depth int) (any, error) {
		if depth > 32 {
			return nil, errors.New("depth")
		}
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		delim, ok := t.(json.Delim)
		if !ok {
			return t, nil
		}
		switch delim {
		case '{':
			m := map[string]any{}
			for d.More() {
				t, err := d.Token()
				if err != nil {
					return nil, err
				}
				k, ok := t.(string)
				if !ok {
					return nil, errors.New("key")
				}
				if _, exists := m[k]; exists {
					return nil, errors.New("duplicate")
				}
				v, err := read(depth + 1)
				if err != nil {
					return nil, err
				}
				m[k] = v
			}
			_, err = d.Token()
			return m, err
		case '[':
			a := []any{}
			for d.More() {
				v, err := read(depth + 1)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
			_, err = d.Token()
			return a, err
		}
		return nil, errors.New("delimiter")
	}
	v, err := read(0)
	if err != nil {
		return nil, false
	}
	_, err = d.Token()
	return v, err == io.EOF
}
