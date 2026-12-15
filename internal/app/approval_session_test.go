package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestSessionApproval(t *testing.T) {
	for _, decision := range []string{"allow", "ask", "disable"} {
		t.Run(decision, func(t *testing.T) {
			f, owner, _ := approvalIntegrationFixture(t)
			owner.lifecycle.audit = owner.lifecycle.saveAudit
			owner.engine.observe = func(GuardRequest) GuardObservation { return GuardObservation{} }
			project := owner.request("", true).ProjectID
			notes := "project instructions"
			s := state.DefaultJudgeSettings()
			s.Enabled = true
			s.Preset = "session"
			s.Provider = "codex"
			s.ConsentProvider = "codex"
			s.Model = "fixture"
			s.Prompt = "global instructions"
			s.Projects = map[string]state.JudgeProjectOverride{project: {Prompt: &notes}}
			data, _ := json.Marshal(map[string]any{"autoApprove": map[string]any{"judge": s}})
			writeApprovalRules(t, f.store.Root(), string(data))
			if !owner.enabled() {
				t.Fatal("shell approvals not negotiated")
			}
			bin := filepath.Join(t.TempDir(), "codex")
			answer := decision
			if answer == "disable" {
				answer = "allow"
			}
			if err := os.WriteFile(bin, []byte(`#!/bin/sh
case "$(cat)" in
 *"global instructions"*"project instructions"*"mise exec -- go test ./..."*) ;;
 *) exit 4 ;;
esac
echo '{"decision":"`+answer+`","summary":"Runs project tests.","reason":"Checks the local project.","confidence":0.99}'
`), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SHIORI_CODEX_BIN", bin)
			req := approvalIntegrationRequest("/bin/zsh -lc 'mise exec -- go test ./...'")
			req.Params["reason"] = "Run tests"
			if err := f.turn.handle(req); err != nil {
				t.Fatal(err)
			}
			if len(f.turn.judging) != 1 {
				t.Fatal("no review started")
			}
			select {
			case result := <-owner.results:
				if result.Result.Allow != (decision != "ask") {
					t.Fatalf("review: %+v", result)
				}
				if decision == "disable" {
					writeApprovalRules(t, f.store.Root(), "{}")
				}
				if err := f.turn.finishJudging(result); err != nil {
					t.Fatal(err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("no result")
			}
			events := approvalIntegrationEvents(t, f)
			event := events[len(events)-1]
			if decision == "allow" {
				assertCommandDecision(t, f, 9, "accept")
				if event["autoApprovedReason"] != "model" || event["outcome"] != "response_sent" || event["command"] != nil {
					t.Fatalf("audit %+v", event)
				}
			} else {
				if len(f.turn.pending) != 1 || event["approvalReason"] == nil {
					t.Fatalf("manual request missing: %+v", event)
				}
				if decision == "ask" && (event["approvalSummary"] != "Runs project tests." || event["approvalReason"] != "Checks the local project.") {
					t.Fatalf("explanation: %+v", event)
				}
				f.answer(t, "cancel")
				assertCommandDecision(t, f, 9, "cancel")
			}
		})
	}
}

func TestApprovalPRBranch(t *testing.T) {
	cwd := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = cwd
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	git("init", "-b", "main")
	git("-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgSign=false", "commit", "--allow-empty", "-m", "initial")
	git("remote", "add", "origin", "https://github.com/example/test.git")
	git("switch", "-c", "feature/topic")
	r := GuardRequest{Cwd: cwd, ThreadCreated: domain.Timestamp(time.Now().Add(-time.Minute)), ProjectID: "test", Projects: []domain.Project{{ID: "test", RepoKey: "example/test"}}}
	const valid = "git push -u origin refs/heads/feature/topic:refs/heads/feature/topic"
	for _, command := range []string{valid, "git push origin main", "git push origin HEAD:main", strings.Replace(valid, "-u", "--force", 1), valid + " && pwd", strings.ReplaceAll(valid, "feature/topic", "other"), "git push origin refs/heads/main:refs/heads/main"} {
		r.Command = command
		push, result := sessionChecks(r, state.DefaultJudgeSettings())
		if push != (command == valid) || (result.Reason == "") != push {
			t.Errorf("%s: %v %+v", command, push, result)
		}
	}
	r.Command = valid
	git("remote", "set-url", "--push", "origin", "https://github.com/example/other.git")
	if push, _ := sessionChecks(r, state.DefaultJudgeSettings()); push {
		t.Fatal("push URL changed")
	}
}

func TestExplainManualAlwaysReportsReasonWhenAutoApprovalEnabled(t *testing.T) {
	t.Run("disabled provider", func(t *testing.T) {
		owner := approvalOwnerFixture(t)
		s := state.DefaultJudgeSettings()
		s.Enabled = true
		s.Preset = "session"
		s.Provider = "codex"
		s.ConsentProvider = "codex"
		s.Model = "fixture"
		data, _ := json.Marshal(map[string]any{"autoApprove": map[string]any{"judge": s}})
		writeApprovalRules(t, owner.engine.store.Root(), string(data))
		previous := domain.DisabledProviders
		domain.DisabledProviders = []string{"codex"}
		t.Cleanup(func() { domain.DisabledProviders = previous })
		event := domain.Event{"command": "git status"}
		owner.explainManual(event)
		if event["approvalReason"] != "The configured review provider is disabled." {
			t.Fatalf("unexpected reason: %+v", event)
		}
	})
	t.Run("unsupported provider in config", func(t *testing.T) {
		owner := approvalOwnerFixture(t)
		s := state.DefaultJudgeSettings()
		s.Enabled = true
		s.Preset = "session"
		s.Provider = "agy"
		s.ConsentProvider = "agy"
		s.Model = "fixture"
		data, _ := json.Marshal(map[string]any{"autoApprove": map[string]any{"judge": s}})
		writeApprovalRules(t, owner.engine.store.Root(), string(data))
		event := domain.Event{"command": "git status"}
		owner.explainManual(event)
		if str(event["approvalReason"]) == "" {
			t.Fatalf("missing reason for unsupported provider: %+v", event)
		}
	})
	t.Run("legacy HTTP preset enabled without evidence", func(t *testing.T) {
		owner := approvalOwnerFixture(t)
		s := state.DefaultJudgeSettings()
		s.Enabled = true
		s.Preset = "openRouter"
		s.BaseURL = state.JudgeOpenRouterURL
		s.Model = "fixture"
		data, _ := json.Marshal(map[string]any{"autoApprove": map[string]any{"judge": s}})
		writeApprovalRules(t, owner.engine.store.Root(), string(data))
		event := domain.Event{"command": "git status"}
		owner.explainManual(event)
		if str(event["approvalReason"]) == "" {
			t.Fatalf("missing reason for legacy HTTP preset: %+v", event)
		}
	})
}
