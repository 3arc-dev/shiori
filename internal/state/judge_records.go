package state

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
)

const (
	JudgeOpenCodeGoURL = "https://opencode.ai/inference/go/v1"
	JudgeOpenRouterURL = "https://openrouter.ai/api/v1"
)

// JudgeSettings contains only public configuration, never credential references.
type JudgeSettings struct {
	SuggestNext            bool   `json:"suggestNext,omitempty"`
	SuggestConsentProvider string `json:"suggestConsentProvider,omitempty"`
	// HTTP reviewers have their own endpoint and model, separate from the CLI assistant.
	AssistantProvider string                          `json:"assistantProvider,omitempty"`
	AssistantModel    string                          `json:"assistantModel,omitempty"`
	AssistantEffort   string                          `json:"assistantEffort,omitempty"`
	Enabled           bool                            `json:"enabled"`
	Preset            string                          `json:"preset"`
	BaseURL           string                          `json:"baseURL"`
	Model             string                          `json:"model"`
	Provider          string                          `json:"provider,omitempty"`
	Effort            string                          `json:"effort,omitempty"`
	Prompt            string                          `json:"prompt,omitempty"`
	ConsentProvider   string                          `json:"consentProvider,omitempty"`
	TimeoutSeconds    int                             `json:"timeoutSeconds"`
	DangerThreshold   int                             `json:"dangerThreshold"`
	Exclusions        []string                        `json:"exclusions,omitempty"`
	Projects          map[string]JudgeProjectOverride `json:"projects,omitempty"`
	Candidates        []JudgeCandidate                `json:"candidates,omitempty"`
	Evidence          []JudgeEvidence                 `json:"evidence,omitempty"`
}

// JudgeProjectOverride uses pointers to distinguish absent fields from zero values.
type JudgeProjectOverride struct {
	Patterns        []string  `json:"patterns,omitempty"`
	Enabled         *bool     `json:"enabled,omitempty"`
	Preset          *string   `json:"preset,omitempty"`
	BaseURL         *string   `json:"baseURL,omitempty"`
	Model           *string   `json:"model,omitempty"`
	Prompt          *string   `json:"prompt,omitempty"`
	TimeoutSeconds  *int      `json:"timeoutSeconds,omitempty"`
	DangerThreshold *int      `json:"dangerThreshold,omitempty"`
	Exclusions      *[]string `json:"exclusions,omitempty"`
}

type JudgeCandidate struct {
	Version            int      `json:"version"`
	ID                 string   `json:"id"`
	ProjectID          string   `json:"projectID"`
	Cwd                string   `json:"cwd"`
	Operation          string   `json:"operation"`
	Command            string   `json:"command"`
	EvidenceID         string   `json:"evidenceID"`
	VerifiedConditions []string `json:"verifiedConditions"`
}

type JudgeEvidence struct {
	Version           int    `json:"version"`
	ID                string `json:"id"`
	Enabled           bool   `json:"enabled"`
	Provider          string `json:"provider"`
	ProviderVersion   string `json:"providerVersion"`
	ExecutablePath    string `json:"executablePath"`
	ExecutableSHA256  string `json:"executableSHA256"`
	Sandbox           string `json:"sandbox"`
	RequestKind       string `json:"requestKind"`
	Operation         string `json:"operation"`
	ConfigFingerprint string `json:"configFingerprint"`
	TestResults       string `json:"testResults"`
}

func judgeRecordDecode(data []byte, target any, allowed map[string]bool) error {
	var fields map[string]json.RawMessage
	if judgeJSONUnique(data) != nil || json.Unmarshal(data, &fields) != nil || fields == nil {
		return errors.New("invalid judge record")
	}
	for key, value := range fields {
		if !allowed[key] || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return errors.New("invalid judge record field")
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(target)
}

func (c *JudgeCandidate) UnmarshalJSON(data []byte) error {
	type plain JudgeCandidate
	var p plain
	err := judgeRecordDecode(data, &p, map[string]bool{"version": true, "id": true, "projectID": true, "cwd": true, "operation": true, "command": true, "evidenceID": true, "verifiedConditions": true})
	if err == nil {
		*c = JudgeCandidate(p)
	}
	return err
}

func (e *JudgeEvidence) UnmarshalJSON(data []byte) error {
	type plain JudgeEvidence
	var p plain
	err := judgeRecordDecode(data, &p, map[string]bool{"version": true, "id": true, "enabled": true, "provider": true, "providerVersion": true, "executablePath": true, "executableSHA256": true, "sandbox": true, "requestKind": true, "operation": true, "configFingerprint": true, "testResults": true})
	if err == nil {
		*e = JudgeEvidence(p)
	}
	return err
}

func DefaultJudgeSettings() JudgeSettings {
	return JudgeSettings{Preset: "custom", TimeoutSeconds: 30, DangerThreshold: 50}
}

func judgeJSONUnique(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	var value func() error
	value = func() error {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok || seen[name] {
					return errors.New("duplicate judge field")
				}
				seen[name] = true
				if err := value(); err != nil {
					return err
				}
			}
		case '[':
			for dec.More() {
				if err := value(); err != nil {
					return err
				}
			}
		default:
			return errors.New("invalid judge JSON")
		}
		_, err = dec.Token()
		return err
	}
	return value()
}

// UnmarshalJSON applies defaults to omitted fields, while rejecting malformed
// explicit values and fields outside the public settings schema.
func (s *JudgeSettings) UnmarshalJSON(data []byte) error {
	type plain JudgeSettings
	var fields map[string]json.RawMessage
	if judgeJSONUnique(data) != nil || json.Unmarshal(data, &fields) != nil || fields == nil {
		return errors.New("invalid judge settings")
	}
	allowed := map[string]bool{"suggestNext": true, "suggestConsentProvider": true, "assistantProvider": true, "assistantModel": true, "assistantEffort": true, "enabled": true, "preset": true, "baseURL": true, "model": true, "prompt": true, "timeoutSeconds": true, "dangerThreshold": true, "minConfidence": true, "exclusions": true, "provider": true, "effort": true, "consentProvider": true, "projects": true, "candidates": true, "evidence": true}
	for key, value := range fields {
		if !allowed[key] || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return errors.New("invalid judge settings field")
		}
	}
	p := plain(DefaultJudgeSettings())
	// The allowlist above accepts obsolete minConfidence without applying it.
	if err := json.Unmarshal(data, &p); err != nil {
		return errors.New("invalid judge settings")
	}
	*s = JudgeSettings(p)
	return nil
}

// UnmarshalJSON rejects null and unknown override fields rather than treating
// malformed explicit overrides as inherited values.
func (o *JudgeProjectOverride) UnmarshalJSON(data []byte) error {
	type plain JudgeProjectOverride
	var fields map[string]json.RawMessage
	if err := judgeJSONUnique(data); err != nil {
		return errors.New("invalid judge project override")
	}
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return errors.New("invalid judge project override")
	}
	allowed := map[string]bool{"enabled": true, "preset": true, "baseURL": true, "model": true, "prompt": true, "timeoutSeconds": true, "dangerThreshold": true, "minConfidence": true, "exclusions": true, "patterns": true}
	for k, v := range fields {
		if !allowed[k] {
			return errors.New("invalid judge project override")
		}
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return errors.New("null judge project override")
		}
	}
	var p plain
	// The allowlist above accepts obsolete minConfidence without applying it.
	if err := json.Unmarshal(data, &p); err != nil {
		return errors.New("invalid judge project override")
	}
	*o = JudgeProjectOverride(p)
	return nil
}

func judgeDestination(preset, base string) (string, string, error) {
	var expected string
	switch preset {
	case "session":
		if base != "" {
			return "", "", errors.New("session judge cannot use an endpoint")
		}
		return preset, base, nil
	case "custom":
	case "opencodeGo":
		expected = JudgeOpenCodeGoURL
	case "openRouter":
		expected = JudgeOpenRouterURL
	default:
		return "", "", errors.New("invalid judge preset")
	}
	if expected != "" && base == "" {
		base = expected
	}
	if expected != "" && base != expected {
		return "", "", errors.New("judge preset endpoint mismatch")
	}
	if base == "" && preset == "custom" {
		return preset, base, nil
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || u.Opaque != "" || u.Port() != "" || strings.HasSuffix(u.Host, ":") || u.RawPath != "" || strings.ContainsAny(base, "#%\\ \t\r\n") || strings.ToLower(u.Host) != u.Host || (u.Path != "" && u.Path != "/" && (u.Path != filepath.ToSlash(filepath.Clean(u.Path)) || strings.HasSuffix(u.Path, "/"))) {
		return "", "", errors.New("invalid judge endpoint")
	}
	return preset, base, nil
}

func validJudgeString(s string, max int) bool {
	return strings.TrimSpace(s) == s && s != "" && len(s) <= max && !strings.ContainsAny(s, "\x00\r\n")
}
func judgePath(s string) bool {
	return filepath.IsAbs(s) && filepath.Clean(s) == s && !strings.ContainsRune(s, 0)
}
func judgeDigest(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
func judgeOperation(s string) bool {
	return s == "read" || s == "test" || s == "build" || s == "commit"
}

// JudgeSessionProviderSupported reports whether a provider supports tool-free
// session execution for automatic approval review.
func JudgeSessionProviderSupported(provider string) bool {
	return provider == "codex" || provider == "claude" || provider == "pi"
}

// Validate normalizes preset endpoints and rejects invalid configuration.
func (s JudgeSettings) Assistant() (provider, model, effort string) {
	if s.Preset == "session" {
		return s.Provider, s.Model, s.Effort
	}
	return s.AssistantProvider, s.AssistantModel, s.AssistantEffort
}

func (s *JudgeSettings) Validate() error {
	if s == nil {
		return errors.New("missing judge settings")
	}
	var err error
	s.Preset, s.BaseURL, err = judgeDestination(s.Preset, s.BaseURL)
	if err != nil {
		return err
	}
	if s.AssistantProvider != "" && !JudgeSessionProviderSupported(s.AssistantProvider) ||
		s.AssistantModel != "" && !domain.ValidModel(&s.AssistantModel) ||
		s.AssistantEffort != "" && !domain.ValidEffort(s.AssistantEffort) ||
		s.SuggestConsentProvider != "" && !JudgeSessionProviderSupported(s.SuggestConsentProvider) {
		return errors.New("invalid assistant model settings")
	}
	if s.Preset == "session" {
		if s.Provider != "" && !domain.ValidProvider(s.Provider) || s.ConsentProvider != "" && !domain.ValidProvider(s.ConsentProvider) {
			return errors.New("invalid judge provider")
		}
		if s.Model != "" && !domain.ValidModel(&s.Model) || s.Effort != "" && !domain.ValidEffort(s.Effort) {
			return errors.New("invalid judge model or effort")
		}
		if s.Enabled && !JudgeSessionProviderSupported(s.Provider) {
			return errors.New("provider does not support tool-free approval review")
		}
		if s.Enabled && (s.Model == "" || s.ConsentProvider != s.Provider) {
			return errors.New("enabled session judge requires provider, model and provider consent")
		}
	} else if s.Enabled && (s.BaseURL == "" || s.Model == "") {
		return errors.New("enabled judge requires endpoint and model")
	}
	if s.Model != "" && !validJudgeString(s.Model, 256) {
		return errors.New("invalid judge model")
	}
	if s.TimeoutSeconds < 1 || s.TimeoutSeconds > 30 || s.DangerThreshold < 0 || s.DangerThreshold > 100 {
		return errors.New("invalid judge limits")
	}
	for _, rule := range s.Exclusions {
		if rule == "" || len(rule) > 4096 {
			return errors.New("invalid judge exclusion")
		}
		if _, err := regexp.Compile(rule); err != nil {
			return errors.New("invalid judge exclusion")
		}
	}
	evidence := make(map[string]JudgeEvidence)
	for _, e := range s.Evidence {
		if e.Version != 1 || !domain.ValidID(e.ID) || !domain.ValidProvider(e.Provider) || !validJudgeString(e.ProviderVersion, 256) || !judgePath(e.ExecutablePath) || !judgeDigest(e.ExecutableSHA256) || !validJudgeString(e.Sandbox, 256) || !validJudgeString(e.RequestKind, 128) || !judgeOperation(e.Operation) || !judgeDigest(e.ConfigFingerprint) || !validJudgeString(e.TestResults, 4096) {
			return errors.New("invalid judge evidence")
		}
		if _, ok := evidence[e.ID]; ok {
			return errors.New("duplicate judge evidence")
		}
		evidence[e.ID] = e
	}
	ids := map[string]bool{}
	for _, c := range s.Candidates {
		e, ok := evidence[c.EvidenceID]
		if c.Version != 1 || !domain.ValidID(c.ID) || ids[c.ID] || !domain.ValidID(c.ProjectID) || !judgePath(c.Cwd) || !judgeOperation(c.Operation) || !validJudgeString(c.Command, 16384) || !ok || e.Operation != c.Operation || len(c.VerifiedConditions) == 0 {
			return errors.New("invalid judge candidate")
		}
		for _, condition := range c.VerifiedConditions {
			if !validJudgeString(condition, 1024) {
				return errors.New("invalid judge condition")
			}
		}
		ids[c.ID] = true
	}
	for id, override := range s.Projects {
		for i, pattern := range override.Patterns {
			if _, err := regexp.Compile(pattern); err != nil || strings.TrimSpace(pattern) == "" {
				return fmt.Errorf("invalid project approval rule on line %d", i+1)
			}
		}
		if !domain.ValidID(id) {
			return errors.New("invalid judge project ID")
		}
		if _, err := s.effective(id); err != nil {
			return fmt.Errorf("invalid judge project override: %w", err)
		}
	}
	return nil
}

func (s JudgeSettings) effective(projectID string) (JudgeSettings, error) {
	o, ok := s.Projects[projectID]
	if !ok {
		return s, nil
	}
	if o.Preset != nil && *o.Preset != "custom" && *o.Preset != "opencodeGo" && *o.Preset != "openRouter" {
		return JudgeSettings{}, errors.New("invalid judge preset")
	}
	originalURL, originalPreset := s.BaseURL, s.Preset
	if o.Enabled != nil {
		s.Enabled = *o.Enabled
	}
	if o.Preset != nil {
		s.Preset = *o.Preset
	}
	if o.BaseURL != nil {
		s.BaseURL = *o.BaseURL
	}
	if o.Prompt != nil && *o.Prompt != "" {
		if s.Prompt != "" {
			s.Prompt += "\n\n"
		}
		s.Prompt += *o.Prompt
	}
	if o.Model != nil {
		s.Model = *o.Model
	}
	if o.TimeoutSeconds != nil {
		s.TimeoutSeconds = *o.TimeoutSeconds
	}
	if o.DangerThreshold != nil {
		s.DangerThreshold = *o.DangerThreshold
	}
	if o.Exclusions != nil {
		s.Exclusions = append([]string(nil), (*o.Exclusions)...)
	}
	if o.BaseURL != nil && s.BaseURL != originalURL {
		matchesPreset := o.Preset != nil && ((*o.Preset == "opencodeGo" && s.BaseURL == JudgeOpenCodeGoURL) || (*o.Preset == "openRouter" && s.BaseURL == JudgeOpenRouterURL))
		if !matchesPreset {
			s.Preset = "custom"
		}
	} else if o.Preset != nil && s.Preset != originalPreset && o.BaseURL == nil {
		s.BaseURL = ""
	}
	s.Projects = nil
	if err := s.Validate(); err != nil {
		return JudgeSettings{}, err
	}
	return s, nil
}

// Effective resolves a project override after validating the complete input.
// Credential selection must additionally compare the effective preset and URL
// with the globally bound destination; this type never contains credentials.
func (s JudgeSettings) Effective(projectID string) (JudgeSettings, error) {
	if !domain.ValidID(projectID) {
		return JudgeSettings{}, errors.New("invalid judge project ID")
	}
	if err := s.Validate(); err != nil {
		return JudgeSettings{}, err
	}
	return s.effective(projectID)
}
