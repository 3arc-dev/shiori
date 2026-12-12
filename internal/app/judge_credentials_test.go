package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/state"
)

func judgeCredentialFixture(t *testing.T) (*judgeCredentialResolver, judgeCredentialInput) {
	t.Helper()
	r, err := newJudgeCredentialResolver()
	if err != nil {
		t.Fatal(err)
	}
	r.getenv = func(string) string { return "" }
	settings := state.DefaultJudgeSettings()
	settings.Enabled = true
	settings.Preset = "opencodeGo"
	settings.BaseURL = state.JudgeOpenCodeGoURL
	settings.Model = "synthetic"
	return r, judgeCredentialInput{Settings: settings, ProjectID: "11111111-1111-4111-8111-111111111111", BindingVerified: true, StateRoot: t.TempDir(), Home: t.TempDir()}
}
func TestJudgeCredentialPriorityAndBinding(t *testing.T) {
	r, in := judgeCredentialFixture(t)
	calls := 0
	r.managed = func(_ context.Context, root, ref string) (string, error) {
		calls++
		if root != filepath.Join(in.StateRoot, "local") || ref != "synthetic-ref" {
			t.Fatal("bad managed lookup")
		}
		return "managed-key", nil
	}
	r.getenv = func(string) string { return "env-key" }
	r.readAuth = func(context.Context, string) (string, error) { t.Fatal("auth read unexpectedly"); return "", nil }
	in.Binding = judgeCredentialBinding{Ref: "synthetic-ref", Preset: "opencodeGo", BaseURL: state.JudgeOpenCodeGoURL}
	in.OpenCodeKey = "config-key"
	got, err := r.resolve(context.Background(), in)
	if err != nil || got.Key != "managed-key" || got.Source != "managed" || !got.Refreshable {
		t.Fatalf("managed: %#v %v", got, err)
	}
	in.Binding.BaseURL += "/other"
	if _, err = r.resolve(context.Background(), in); err == nil || calls != 1 {
		t.Fatal("unbound key accessed")
	}
	in.Binding = judgeCredentialBinding{}
	got, err = r.resolve(context.Background(), in)
	if err != nil || got.Key != "config-key" || got.Source != "config" {
		t.Fatal("config priority")
	}
	in.OpenCodeKey = ""
	got, err = r.resolve(context.Background(), in)
	if err != nil || got.Key != "env-key" || got.Refreshable {
		t.Fatal("environment priority")
	}
}
func TestJudgeCredentialFailsClosedBeforeLookup(t *testing.T) {
	r, in := judgeCredentialFixture(t)
	r.managed = func(context.Context, string, string) (string, error) {
		t.Fatal("unexpected managed read")
		return "", nil
	}
	r.getenv = func(string) string { t.Fatal("unexpected environment read"); return "" }
	r.readAuth = func(context.Context, string) (string, error) { t.Fatal("unexpected file read"); return "", nil }
	cases := []judgeCredentialInput{in, in, in, in, in}
	cases[0].BindingVerified = false
	cases[1].Settings.Enabled = false
	cases[2].Settings.Model = ""
	cases[3].Binding = judgeCredentialBinding{Ref: "ref", Preset: "custom", BaseURL: "https://example.com"}
	url := "https://example.com/v1"
	cases[4].Settings.Projects = map[string]state.JudgeProjectOverride{in.ProjectID: {BaseURL: &url}}
	for _, tc := range cases {
		if _, err := r.resolve(context.Background(), tc); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.resolve(ctx, in); err == nil {
		t.Fatal("cancelled context accepted")
	}
}
func TestJudgeCredentialExternalRotationAndIdentity(t *testing.T) {
	r, in := judgeCredentialFixture(t)
	path := filepath.Join(in.Home, ".local", "share", "opencode", "auth.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(v string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"opencode-go":{"key":"first"}}`)
	a, err := r.resolve(context.Background(), in)
	if err != nil || a.Key != "first" || a.Source != "auth-file" {
		t.Fatalf("first: %v", err)
	}
	b, err := r.resolve(context.Background(), in)
	if err != nil || a.Identity != b.Identity {
		t.Fatal("unstable identity")
	}
	write(`{"opencode-go":{"key":"second"}}`)
	b, err = r.resolve(context.Background(), in)
	if err != nil || b.Key != "second" || a.Identity == b.Identity {
		t.Fatal("rotation not detected")
	}
	write(`{"opencode-go":{"key":"first","key":"second"}}`)
	if _, err = r.resolve(context.Background(), in); err == nil {
		t.Fatal("duplicate accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(in.Home, "target"), path); err != nil {
		t.Fatal(err)
	}
	if _, err = r.resolve(context.Background(), in); err == nil {
		t.Fatal("symlink accepted")
	}
}
func TestJudgeCredentialManagedRotationAndRedactedErrors(t *testing.T) {
	r, in := judgeCredentialFixture(t)
	in.Binding = judgeCredentialBinding{Ref: "ref", Preset: "opencodeGo", BaseURL: state.JudgeOpenCodeGoURL}
	key := "first"
	r.managed = func(context.Context, string, string) (string, error) { return key, nil }
	a, err := r.resolve(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	key = "second"
	b, err := r.resolve(context.Background(), in)
	if err != nil || a.Identity == b.Identity {
		t.Fatal("rotation not detected")
	}
	r.managed = func(context.Context, string, string) (string, error) { return "", errors.New("synthetic-secret") }
	_, err = r.resolve(context.Background(), in)
	if err == nil || strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatal("error exposed secret")
	}
}

func TestJudgeCredentialContextAndCustomDestination(t *testing.T) {
	r, in := judgeCredentialFixture(t)
	in.Binding = judgeCredentialBinding{Ref: "ref", Preset: "opencodeGo", BaseURL: state.JudgeOpenCodeGoURL}
	r.managed = func(ctx context.Context, _, _ string) (string, error) { <-ctx.Done(); return "", ctx.Err() }
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := r.resolve(ctx, in); err == nil {
		t.Fatal("cancelled lookup accepted")
	}
	in.Binding = judgeCredentialBinding{}
	in.Settings.Preset = "custom"
	in.Settings.BaseURL = "https://example.com/v1"
	in.OpenCodeKey = "synthetic"
	r.getenv = func(string) string { t.Fatal("custom destination inherited environment"); return "" }
	if _, err := r.resolve(context.Background(), in); err == nil {
		t.Fatal("custom destination inherited key")
	}
}
func TestJudgeCredentialProcessLocalIdentity(t *testing.T) {
	a, in := judgeCredentialFixture(t)
	b, err := newJudgeCredentialResolver()
	if err != nil {
		t.Fatal(err)
	}
	in.OpenCodeKey = "synthetic"
	first, err := a.resolve(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.resolve(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if first.Identity == second.Identity {
		t.Fatal("different resolvers shared identity")
	}
}

func TestJudgeCredentialProjectEnabledOverride(t *testing.T) {
	r, in := judgeCredentialFixture(t)
	in.Settings.Enabled = false
	enabled := true
	in.Settings.Projects = map[string]state.JudgeProjectOverride{in.ProjectID: {Enabled: &enabled}}
	in.Binding = judgeCredentialBinding{Ref: "fixture", Preset: "opencodeGo", BaseURL: state.JudgeOpenCodeGoURL}
	calls := 0
	r.managed = func(context.Context, string, string) (string, error) { calls++; return "synthetic", nil }
	got, err := r.resolve(context.Background(), in)
	if err != nil || got.Key != "synthetic" || calls != 1 {
		t.Fatal("enabled override did not resolve the bound credential")
	}
	changed := "https://example.com/v1"
	in.Settings.Projects[in.ProjectID] = state.JudgeProjectOverride{Enabled: &enabled, BaseURL: &changed}
	if _, err := r.resolve(context.Background(), in); err == nil || calls != 1 {
		t.Fatal("changed destination accessed credential")
	}
}

func TestJudgeCredentialProjectDisabledOverride(t *testing.T) {
	r, in := judgeCredentialFixture(t)
	disabled := false
	in.Settings.Projects = map[string]state.JudgeProjectOverride{in.ProjectID: {Enabled: &disabled}}
	r.getenv = func(string) string { t.Fatal("disabled project accessed environment"); return "" }
	r.readAuth = func(context.Context, string) (string, error) { t.Fatal("disabled project read auth"); return "", nil }
	if _, err := r.resolve(context.Background(), in); err == nil {
		t.Fatal("disabled project accepted")
	}
}
