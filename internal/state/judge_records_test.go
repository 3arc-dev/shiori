package state

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestJudgeSettingsDefaultsAndPresets(t *testing.T) {
	var s JudgeSettings
	if err := json.Unmarshal([]byte(`{}`), &s); err != nil {
		t.Fatal(err)
	}
	if s.Enabled || s.TimeoutSeconds != 30 || s.DangerThreshold != 50 || s.Preset != "custom" {
		t.Fatalf("defaults: %+v", s)
	}
	for _, tc := range []struct{ preset, url string }{{"opencodeGo", JudgeOpenCodeGoURL}, {"openRouter", JudgeOpenRouterURL}} {
		v := DefaultJudgeSettings()
		v.Preset = tc.preset
		if err := v.Validate(); err != nil || v.BaseURL != tc.url {
			t.Fatalf("preset: %+v %v", v, err)
		}
		v.BaseURL = tc.url + "/other"
		if v.Validate() == nil {
			t.Fatal("mismatched preset accepted")
		}
	}
	for _, raw := range []string{`{"timeoutSeconds":null}`, `{"projects":{"p":null}}`, `{"projects":{"p":{"enabled":null}}}`, `{"projects":{"p":{"Enabled":true}}}`, `{"unknown":true}`, `{"enabled":true,"enabled":false}`, `{"candidates":[{"id":null}]}`} {
		if json.Unmarshal([]byte(raw), &s) == nil {
			t.Fatalf("invalid JSON accepted: %s", raw)
		}
	}
}

func TestJudgeSettingsValidationAndOverrides(t *testing.T) {
	base := DefaultJudgeSettings()
	base.Preset = "openRouter"
	base.Model = "example"
	base.Enabled = true
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	url := "https://example.invalid/api/v1"
	no := false
	base.Projects = map[string]JudgeProjectOverride{"project-1": {BaseURL: &url, Enabled: &no}}
	effective, err := base.Effective("project-1")
	if err != nil || effective.Preset != "custom" || effective.BaseURL != url || effective.Enabled {
		t.Fatalf("override: %+v %v", effective, err)
	}
	if base.Preset != "openRouter" || base.BaseURL != JudgeOpenRouterURL {
		t.Fatal("global settings changed")
	}
	bad := []string{"http://example.invalid/v1", "https://user@example.invalid/v1", "https://example.invalid:443/v1", "https://example.invalid:/v1", "https://example.invalid/v1?q=1", "https://example.invalid/v1#fragment", "https://example.invalid/v1#", "https://example.invalid/%76%31", "https://example.invalid/v1%2fextra", "https://example.invalid/v1/../x"}
	for _, u := range bad {
		s := DefaultJudgeSettings()
		s.BaseURL = u
		if s.Validate() == nil {
			t.Fatalf("accepted URL %s", u)
		}
	}
	s := DefaultJudgeSettings()
	s.Exclusions = []string{"["}
	if s.Validate() == nil {
		t.Fatal("invalid regex accepted")
	}
	zero := 0
	s = DefaultJudgeSettings()
	s.Projects = map[string]JudgeProjectOverride{"project-1": {TimeoutSeconds: &zero}}
	if s.Validate() == nil {
		t.Fatal("invalid override accepted")
	}
}

func TestJudgeProjectPresetAndDestination(t *testing.T) {
	for _, tc := range []struct{ global, preset, endpoint, wantPreset string }{
		{"openRouter", "opencodeGo", JudgeOpenCodeGoURL, "opencodeGo"},
		{"opencodeGo", "openRouter", JudgeOpenRouterURL, "openRouter"},
		{"openRouter", "openRouter", JudgeOpenCodeGoURL, "custom"},
		{"openRouter", "", JudgeOpenCodeGoURL, "custom"},
	} {
		s := DefaultJudgeSettings()
		s.Preset = tc.global
		o := JudgeProjectOverride{BaseURL: &tc.endpoint}
		if tc.preset != "" {
			o.Preset = &tc.preset
		}
		s.Projects = map[string]JudgeProjectOverride{"project-1": o}
		got, err := s.Effective("project-1")
		if err != nil || got.Preset != tc.wantPreset || got.BaseURL != tc.endpoint {
			t.Fatalf("global=%s preset=%s: %+v, %v", tc.global, tc.preset, got, err)
		}
	}
}

func TestJudgeRecordsBindings(t *testing.T) {
	s := DefaultJudgeSettings()
	s.Evidence = []JudgeEvidence{{Version: 1, ID: "evidence-1", Enabled: true, Provider: "codex", ProviderVersion: "1.0", ExecutablePath: "/bin/example", ExecutableSHA256: strings.Repeat("a", 64), Sandbox: "restricted", RequestKind: "shell", Operation: "test", ConfigFingerprint: strings.Repeat("b", 64), TestResults: "fixture-1"}}
	s.Candidates = []JudgeCandidate{{Version: 1, ID: "candidate-1", ProjectID: "project-1", Cwd: "/workspace/project", Operation: "test", Command: "go test ./...", EvidenceID: "evidence-1", VerifiedConditions: []string{"isolated"}}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	s.Candidates[0].Operation = "commit"
	if s.Validate() == nil {
		t.Fatal("mismatched evidence accepted")
	}
	s.Candidates[0].Operation = "test"
	s.Evidence[0].ExecutableSHA256 = "bad"
	if s.Validate() == nil {
		t.Fatal("bad digest accepted")
	}
}

func TestJudgeSessionSettings(t *testing.T) {
	var s JudgeSettings
	if err := json.Unmarshal([]byte(`{
		"preset":"session","provider":"codex","consentProvider":"codex","model":"example",
		"effort":"low","prompt":"Global","exclusions":["global"],
		"projects":{"p":{"enabled":true,"prompt":"Local","exclusions":[]}}
	}`), &s); err != nil {
		t.Fatal(err)
	}
	got, err := s.Effective("p")
	if err != nil || !got.Enabled || got.Provider != "codex" || got.ConsentProvider != "codex" ||
		got.Model != "example" || got.Effort != "low" || got.Prompt != "Global\n\nLocal" ||
		len(got.Exclusions) != 0 || got.TimeoutSeconds != 30 {
		t.Fatalf("session override: %+v, %v", got, err)
	}
	if s.Enabled || s.Prompt != "Global" || len(s.Exclusions) != 1 {
		t.Fatal("project override changed global settings")
	}
	for _, change := range []func(*JudgeSettings){
		func(v *JudgeSettings) { v.Provider, v.ConsentProvider = "", "" },
		func(v *JudgeSettings) { v.Provider, v.ConsentProvider = "unknown", "unknown" },
		func(v *JudgeSettings) { v.Provider, v.ConsentProvider = "agy", "agy" },
		func(v *JudgeSettings) { v.Provider, v.ConsentProvider = "cursor", "cursor" },
		func(v *JudgeSettings) { v.ConsentProvider = "claude" },
		func(v *JudgeSettings) { v.ConsentProvider = "" },
		func(v *JudgeSettings) { v.Model = "" },
		func(v *JudgeSettings) { v.Model = "--option" },
		func(v *JudgeSettings) { v.Effort = "invalid" },
		func(v *JudgeSettings) { v.BaseURL = JudgeOpenRouterURL },
	} {
		v := s
		change(&v)
		if v.Validate() == nil {
			t.Fatalf("accepted invalid project-enabled session: %+v", v)
		}
	}
}

func TestJudgeSessionRejectsUnsupportedProvidersWhenEnabled(t *testing.T) {
	for _, provider := range []string{"agy", "cursor"} {
		s := DefaultJudgeSettings()
		s.Preset = "session"
		s.Enabled = true
		s.Provider = provider
		s.ConsentProvider = provider
		s.Model = "example"
		if s.Validate() == nil {
			t.Fatalf("accepted unsupported session judge provider %q while enabled", provider)
		}
	}
	if JudgeSessionProviderSupported("agy") || JudgeSessionProviderSupported("cursor") {
		t.Fatal("agy/cursor must not be reported as supported session judge providers")
	}
	for _, provider := range []string{"codex", "claude", "pi"} {
		if !JudgeSessionProviderSupported(provider) {
			t.Fatalf("%q must be reported as a supported session judge provider", provider)
		}
	}
}

func TestDangerThresholdInheritance(t *testing.T) {
	var s JudgeSettings
	if err := json.Unmarshal([]byte(`{"minConfidence":0.98,"projects":{"p":{"dangerThreshold":0},"q":{"minConfidence":0.99}}}`), &s); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"p": 0, "q": 50} {
		effective, err := s.Effective(id)
		if err != nil || effective.DangerThreshold != want {
			t.Fatalf("%s: %+v %v", id, effective, err)
		}
	}
	for _, bad := range []string{"-1", "101", "1.2", "null"} {
		if json.Unmarshal([]byte(`{"dangerThreshold":`+bad+`}`), &s) == nil && s.Validate() == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
