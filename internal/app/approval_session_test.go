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
	for _, decision := range []string{"allow", "ask", "disable", "secret"} {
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
			s.Model = "gpt-6-luna"
			s.Prompt = "global instructions"
			s.Projects = map[string]state.JudgeProjectOverride{project: {Prompt: &notes}}
			data, _ := json.Marshal(map[string]any{"autoApprove": map[string]any{"judge": s}})
			writeApprovalRules(t, f.store.Root(), string(data))
			if !owner.enabled() {
				t.Fatal("shell approvals not negotiated")
			}
			if err := os.WriteFile(filepath.Join(f.store.Root(), "local", "approval-language"), []byte("japanese"), 0600); err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(t.TempDir(), "codex")
			answer := decision
			reason := "Checks the local project."
			switch decision {
			case "allow", "disable":
				answer, reason = "allow", "test"
			case "secret":
				answer, reason = "allow", "ghp_"+strings.Repeat("Ab71fEz4V3gL", 3)
			}
			if err := os.WriteFile(bin, []byte(`#!/bin/sh
case "$(cat)" in
 *"global instructions"*"project instructions"*"reason for ask in Japanese"*"mise exec -- go test ./..."*) ;;
 *) exit 4 ;;
esac
echo '{"decision":"`+answer+`","summary":"Runs project tests.","reason":"`+reason+`","confidence":0.99}'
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
				if result.Result.Allow != (decision == "allow" || decision == "disable") {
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
			history := ApprovalHistory(domain.Thread{Turns: []domain.Turn{{Events: events}}})
			entry := history[len(history)-1]
			if entry.Model != "gpt-6-luna" || entry.LatencyMS == nil || *entry.LatencyMS < 0 || entry.Reason == "" {
				t.Fatalf("missing review metadata: %+v", entry)
			}
			if decision == "allow" {
				assertCommandDecision(t, f, 9, "accept")
				if entry.Execution != "response_sent" || entry.Summary != "shell mise exec -- go test …" || len(entry.Operations) != 0 || !strings.Contains(entry.Reason, "routine test") {
					t.Fatalf("invalid audit projection: %+v", entry)
				}
				if event["autoApprovedReason"] != "model" || event["outcome"] != "response_sent" || event["command"] != nil {
					t.Fatalf("audit %+v", event)
				}
			} else {
				if len(f.turn.pending) != 1 || event["approvalReason"] == nil {
					t.Fatalf("manual request missing: %+v", event)
				}
				if decision == "secret" {
					raw, _ := json.Marshal(events)
					if entry.Reason != secretReason || strings.Contains(string(raw), reason) {
						t.Fatal("sensitive model output reached the approval log")
					}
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

func initApprovalBranch(t *testing.T, cwd string) func(...string) {
	t.Helper()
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
	return git
}

func TestApprovalPRBranch(t *testing.T) {
	cwd := t.TempDir()
	git := initApprovalBranch(t, cwd)
	r := GuardRequest{Cwd: cwd, ThreadCreated: domain.Timestamp(time.Now().Add(-time.Minute)), ProjectID: "test", Projects: []domain.Project{{ID: "test", RepoKey: "example/test"}}}
	const valid = existingPushCommand
	for _, command := range []string{valid, "git push origin main", "git push origin HEAD:main", strings.Replace(valid, "-u", "--force", 1), valid + " && pwd", strings.ReplaceAll(valid, "feature/topic", "other"), "git push origin refs/heads/main:refs/heads/main"} {
		r.Command = command
		push, result := sessionChecks(r, state.DefaultJudgeSettings())
		if (push != nil) != (command == valid) || (result.Reason == "") != (command == valid) || push != nil && push.needsPR {
			t.Errorf("%s: %v %+v", command, push, result)
		}
	}
	r.Command = valid
	git("update-ref", "refs/remotes/origin/feature/topic", "HEAD")
	if push, _ := sessionChecks(r, state.DefaultJudgeSettings()); push == nil || !push.needsPR {
		t.Fatal("a recently checked out remote branch still requires PR verification")
	}
	git("remote", "set-url", "--push", "origin", "https://github.com/example/other.git")
	if push, _ := sessionChecks(r, state.DefaultJudgeSettings()); push != nil {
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

func TestApprovalArgumentRoles(t *testing.T) {
	rules := ApprovalSettings{Patterns: []string{"shell .*"}}
	owner := approvalOwnerFixture(t)
	writeApprovalRules(t, owner.engine.store.Root(), `{"autoApprove":{"patterns":["shell .*"]}}`)
	for _, tc := range []struct {
		cmd   string
		allow bool
	}{
		{"git diff -- sudo push", true}, {"cat push", true}, {"git log -S sudo", true},
		{"git log --grep push", true}, {"echo \"sudo\"", true}, {"gh pr create --title \"push\"", true},
		{"gh -R example/demo pr create --body sudo", true}, {"git log --grep push | echo bash", true},
		{"gh -R example/demo pr merge", false}, {"gh --repo=example/demo pr merge 2", false},
		{"/usr/bin/gh pr merge 5", false}, {"gh pr -R example/demo merge", false},
		{"mise exec -- gh -R example/demo pr merge", false},
		{"git -C /tmp push origin main", false}, {"echo push && git push origin main", false},
		{"git log --grep push && sudo ls", false}, {"echo sudo | xargs sudo", false},
		{"/usr/bin/sudo echo ok", false}, {"bash -c 'gh pr merge 1'", false},
		{"echo $(whoami)", false}, {"echo .env", false}, {"gh pr create --title push >out", false},
	} {
		r := GuardRequest{Command: tc.cmd, Static: rules, Settings: state.DefaultJudgeSettings()}
		result, err := PreviewApproval(t.Context(), nil, r)
		_, live := owner.staticLines(parseApprovalShell(tc.cmd), approvalRules{})
		if err != nil || result.Allow != tc.allow || live != tc.allow {
			t.Errorf("%q: live=%v preview=%+v, %v", tc.cmd, live, result, err)
		}
	}
}

func TestSessionAuditPrivacy(t *testing.T) {
	for _, tc := range []struct{ raw, command, summary string }{
		{`git  "status"`, "git status", ""},
		{`gh pr create --title private-title`, "", "shell gh pr create …"},
		{`git log --grep private-filter && ./private-script data`, "", "shell git log …\nshell …"},
	} {
		cmd, summary := sessionAuditCommand(tc.raw)
		if cmd != tc.command || summary != tc.summary {
			t.Errorf("%s: %q %q", tc.raw, cmd, summary)
		}
	}
	if strings.Contains(sessionAuditReason("private text", false), "private text") || !strings.Contains(sessionAuditReason("test", false), "routine test") {
		t.Fatal("unexpected approval reason")
	}
}

func TestManualWithoutMatchingRule(t *testing.T) {
	o := approvalOwnerFixture(t)
	writeApprovalRules(t, o.engine.store.Root(), `{"autoApprove":{"patterns":["shell pwd"]}}`)
	event := domain.Event{"command": "git log"}
	manualOperations(event, []string{"shell git log"})
	o.explainManual(event)
	if event["approvalReason"] != "No applicable allow rule. Model review is disabled." {
		t.Fatal(event)
	}
}

func TestSessionToolReview(t *testing.T) {
	f, owner, _ := approvalIntegrationFixture(t)
	owner.lifecycle.audit = owner.lifecycle.saveAudit
	s := state.DefaultJudgeSettings()
	s.Enabled, s.Preset, s.Provider, s.ConsentProvider, s.Model = true, "session", "codex", "codex", "gpt-6-luna"
	s.Exclusions = []string{"^tool .*private"}
	data, _ := json.Marshal(map[string]any{"autoApprove": map[string]any{"judge": s}})
	writeApprovalRules(t, f.store.Root(), string(data))
	bin := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(bin, []byte(`#!/bin/sh
case "$(cat)" in
 *"mcp shiori read_session "*"152"*) echo '{"decision":"allow","summary":"Reads the session.","reason":"inspection","confidence":1}' ;;
 *"tool Read "*"main.go"*) echo '{"decision":"ask","summary":"Reads a file.","reason":"Check access.","confidence":1}' ;;
 *) exit 3 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CODEX_BIN", bin)
	var req acpMessage
	if err := json.Unmarshal([]byte(`{"id":9,"method":"mcpServer/elicitation/request","params":{"threadId":"session","turnId":"turn","serverName":"shiori","mode":"form","requestedSchema":{"type":"object","properties":{}},"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"read_session","tool_params":{"session":"#152"},"callId":"call1"}}}`), &req); err != nil {
		t.Fatal(err)
	}
	if err := f.turn.handle(req); err != nil || len(f.turn.judging) != 1 {
		t.Fatalf("review not started: %v", err)
	}
	select {
	case result := <-owner.results:
		if !result.Result.Allow {
			t.Fatalf("decision %+v", result)
		}
		if err := f.turn.finishJudging(result); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing decision")
	}
	f.response(t, 9, "accept")
	if err := f.turn.handle(acpMessage{Method: "item/completed", Params: map[string]any{"item": map[string]any{"type": "mcpToolCall", "id": "call1", "status": "completed"}}}); err != nil {
		t.Fatal(err)
	}
	events := approvalIntegrationEvents(t, f)
	last := events[len(events)-1]
	if last["approvalSummary"] != "mcp …" || last["outcome"] != "completed" || last["approvalOperations"] != nil || last["command"] != nil {
		t.Fatalf("unsafe audit: %+v", last)
	}
	r, _, _ := owner.engine.current(owner.request("", true))
	r.Settings = s
	r.Command = `tool Read {"file_path":"main.go"}`
	result, err := PreviewApproval(t.Context(), f.store, r)
	if err != nil || result.Allow || result.Reason != "Check access." {
		t.Fatalf("preview %+v %v", result, err)
	}
	for _, op := range []string{`tool Read null`, `tool Read {"path":"private"}`, `tool Read {"path":".env"}`, `mcp x exec {"command":"git push"}`, `tool Edit {"new_string":"contents"}`, `tool Read {"path":"a","path":"b"}`} {
		r.Command = op
		r.Kind, _, _ = strings.Cut(op, " ")
		if AssessApprovalGuard(r) != GuardManual {
			t.Errorf("unsafe review: %s", op)
		}
	}
}

func TestPreviewReviewLanguage(t *testing.T) {
	owner := approvalOwnerFixture(t)
	store := owner.engine.store
	s := state.DefaultJudgeSettings()
	s.Enabled, s.Preset, s.Provider, s.ConsentProvider, s.Model = true, "session", "codex", "codex", "gpt-6-luna"
	s.Prompt = "日本語の追加指示"
	bin := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(bin, []byte(`#!/bin/sh
case "$(cat)" in
 *UNTRUSTED_VALUE*) exit 2 ;;
 *"reason for ask in English"*) lang=English ;;
 *"reason for ask in Japanese"*) lang=Japanese ;;
 *"Use the language of the policy notes"*) lang=notes ;;
 *) exit 3 ;;
esac
echo '{"decision":"ask","summary":"Review.","reason":"'$lang'","confidence":1}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CODEX_BIN", bin)
	for _, tc := range []struct{ pref, want string }{{"", "notes"}, {"english", "English"}, {"japanese", "Japanese"}, {"UNTRUSTED_VALUE", "notes"}} {
		if tc.pref != "" {
			if err := os.WriteFile(filepath.Join(store.Root(), "local", "approval-language"), []byte(tc.pref), 0600); err != nil {
				t.Fatal(err)
			}
		}
		result, err := PreviewApproval(t.Context(), store, GuardRequest{Settings: s, Command: "git status"})
		if err != nil || result.Allow || result.Reason != tc.want {
			t.Fatalf("language %q: %+v %v", tc.pref, result, err)
		}
	}
}

const existingPushCommand = "git push -u origin refs/heads/feature/topic:refs/heads/feature/topic"
const ownPRResponse = `{"data":{"repository":{"nameWithOwner":"example/test","defaultBranchRef":{"name":"main"},"pullRequests":{"nodes":[{"state":"OPEN","headRefName":"feature/topic","headRepository":{"nameWithOwner":"example/test"},"viewerDidAuthor":true}]}}}}`

func existingPushFixture(t *testing.T, owner *approvalOwner) GuardRequest {
	t.Helper()
	cwd := owner.started.Run.Cwd
	t.Setenv("GIT_COMMITTER_DATE", time.Now().Add(-time.Hour).Format(time.RFC3339))
	initApprovalBranch(t, cwd)
	project := owner.request("", true).ProjectID
	if _, err := owner.engine.store.SaveProject(project, domain.Project{RepoKey: "example/test"}); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := `#!/bin/sh
echo "$*" >> "$GH_TEST_LOG"
test "$GH_TEST_REPLY" != unavailable || exit 1
if [ -f "$GH_TEST_LOG.closed" ]; then echo '[{"data":{"repository":null}}]'; exit 0; fi
printf '[%s]\n' "$GH_TEST_REPLY"
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TEST_LOG", filepath.Join(bin, "requests"))
	t.Setenv("GH_TEST_REPLY", ownPRResponse)
	r := owner.request(existingPushCommand, true)
	r.Settings = state.DefaultJudgeSettings()
	r.Static = ApprovalSettings{Patterns: []string{"shell .*"}}
	return r
}

func TestExistingPRPushStaticAndPreview(t *testing.T) {
	owner := approvalOwnerFixture(t)
	r := existingPushFixture(t, owner)
	store := owner.engine.store
	writeApprovalRules(t, store.Root(), `{"autoApprove":{"patterns":["shell .*"]}}`)
	for _, tc := range []struct {
		name, reply string
		allow       bool
	}{
		{"own PR", ownPRResponse, true},
		{"later page", strings.Replace(ownPRResponse, "feature/topic", "other", 1) + "," + ownPRResponse, true},
		{"other author", strings.Replace(ownPRResponse, "true", "false", 1), false},
		{"fork", strings.Replace(ownPRResponse, `"headRepository":{"nameWithOwner":"example/test"`, `"headRepository":{"nameWithOwner":"fork/test"`, 1), false},
		{"other repo", strings.Replace(ownPRResponse, "example/test", "example/other", 1), false},
		{"other branch", strings.Replace(ownPRResponse, "feature/topic", "feature/Topic", 1), false},
		{"closed", strings.Replace(ownPRResponse, "OPEN", "CLOSED", 1), false},
		{"default branch", strings.Replace(ownPRResponse, "main", "feature/topic", 1), false},
		{"no default branch", strings.Replace(ownPRResponse, "main", "", 1), false},
		{"partial result", strings.Replace(ownPRResponse, `{"data":`, `{"errors":[{}],"data":`, 1), false},
		{"invalid", "not JSON", false},
		{"failed", "unavailable", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GH_TEST_REPLY", tc.reply)
			_, allowed := owner.staticLines(parseApprovalShell(r.Command), approvalRules{})
			result, err := PreviewApproval(t.Context(), store, r)
			if err != nil || allowed != tc.allow || result.Allow != tc.allow || result.Reason == "" {
				t.Errorf("static=%v, preview=%+v err=%v", allowed, result, err)
			}
		})
	}
	t.Setenv("GH_TEST_REPLY", "unavailable")
	event := hookEvent(owner, hookInput{Name: "Bash", Input: map[string]any{"command": r.Command}, Cwd: r.Cwd})
	if event["autoApproved"] == true || event["approvalReason"] != pushVerificationReason {
		t.Fatalf("missing static fallback reason: %+v", event)
	}
	log, err := os.ReadFile(os.Getenv("GH_TEST_LOG"))
	if err != nil || !strings.Contains(string(log), "github.com") || !strings.Contains(string(log), "owner=example") ||
		strings.Contains(string(log), "feature/topic") || strings.Contains(string(log), "git push") {
		t.Fatalf("unexpected lookup: %q %v", log, err)
	}
}

func TestExistingPRPushSessionReview(t *testing.T) {
	for _, tc := range []struct {
		name, reply                          string
		closeDuringReview, reviewed, allowed bool
	}{
		{"own PR", ownPRResponse, false, true, true},
		{"no PR", `{"data":{"repository":{"nameWithOwner":"example/test","defaultBranchRef":{"name":"main"},"pullRequests":{"nodes":[]}}}}`, false, false, false},
		{"closed during review", ownPRResponse, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, owner, _ := approvalIntegrationFixture(t)
			r := existingPushFixture(t, owner)
			t.Setenv("GH_TEST_REPLY", tc.reply)
			settings := state.DefaultJudgeSettings()
			settings.Enabled, settings.Preset, settings.Provider, settings.ConsentProvider, settings.Model = true, "session", "codex", "codex", "gpt-6-luna"
			data, _ := json.Marshal(map[string]any{"autoApprove": map[string]any{"judge": settings}})
			writeApprovalRules(t, f.store.Root(), string(data))
			bin := filepath.Join(t.TempDir(), "codex")
			model := `#!/bin/sh
cat > "$0.input"
if [ "$GH_TEST_CLOSE_PR" = yes ]; then touch "$GH_TEST_LOG.closed"; fi
echo '{"decision":"allow","summary":"Push to this PR.","reason":"verified_push","confidence":1}'
`
			if err := os.WriteFile(bin, []byte(model), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SHIORI_CODEX_BIN", bin)
			if tc.closeDuringReview {
				t.Setenv("GH_TEST_CLOSE_PR", "yes")
			}
			if err := f.turn.handle(approvalIntegrationRequest(r.Command)); err != nil {
				t.Fatal(err)
			}
			select {
			case result := <-owner.results:
				if result.Result.Allow != tc.allowed || !tc.allowed && result.Result.Reason != pushVerificationReason || (result.Model != "") != tc.reviewed {
					t.Fatalf("review %+v", result)
				}
				if err := f.turn.finishJudging(result); err != nil {
					t.Fatal(err)
				}
			case <-time.After(8 * time.Second):
				t.Fatal("missing decision")
			}
			in, err := os.ReadFile(bin + ".input")
			if tc.reviewed && (err != nil || !strings.Contains(string(in), `"verifiedPRPush":true`)) || !tc.reviewed && !os.IsNotExist(err) {
				t.Fatalf("unexpected reviewer input %q, %v", in, err)
			}
			if tc.allowed {
				assertCommandDecision(t, f, 9, "accept")
			} else {
				events := approvalIntegrationEvents(t, f)
				if len(f.turn.pending) != 1 || events[len(events)-1]["approvalReason"] != pushVerificationReason {
					t.Fatalf("missing manual explanation: %+v", events)
				}
				f.answer(t, "cancel")
				assertCommandDecision(t, f, 9, "cancel")
			}
		})
	}
}

func TestPushLocalRejectionsSkipGitHub(t *testing.T) {
	owner := approvalOwnerFixture(t)
	r := existingPushFixture(t, owner)
	store := owner.engine.store
	writeApprovalRules(t, store.Root(), `{"autoApprove":{"patterns":["shell .*"],"judge":{"exclusions":["feature/topic"]}}}`)
	if _, ok := owner.staticLines(parseApprovalShell(r.Command), approvalRules{}); ok {
		t.Fatal("ignored exclusion")
	}
	writeApprovalRules(t, store.Root(), `{"autoApprove":{"patterns":["shell .*"]}}`)
	for _, cmd := range []string{
		"git push origin main", "git push origin refs/heads/master:refs/heads/master",
		"git push origin refs/heads/feature/topic:refs/heads/other",
		strings.Replace(r.Command, "-u", "--force-with-lease", 1),
		strings.Replace(r.Command, "origin", "other", 1), r.Command + " && pwd",
		"git push origin :refs/heads/feature/topic", r.Command + " --tags",
	} {
		if _, ok := owner.staticLines(parseApprovalShell(cmd), approvalRules{}); ok {
			t.Fatalf("allowed %s", cmd)
		}
	}
	if err := exec.Command("git", "-C", r.Cwd, "remote", "set-url", "--push", "origin", "https://github.com/example/unrelated.git").Run(); err != nil {
		t.Fatal(err)
	}
	if _, ok := owner.staticLines(parseApprovalShell(r.Command), approvalRules{}); ok {
		t.Fatal("ignored changed push URL")
	}
	if _, err := os.Stat(os.Getenv("GH_TEST_LOG")); !os.IsNotExist(err) {
		t.Fatal("queried GitHub for a locally rejected push")
	}
}

// Local app-server request captured with Codex 0.177.1 and synthetic IDs.
func codexLocalRequest(t *testing.T, cwd string) acpMessage {
	t.Helper()
	var m acpMessage
	if err := json.Unmarshal([]byte(`{"method":"item/commandExecution/requestApproval","id":9,"params":{
		"kind":"command","threadId":"session","turnId":"turn","itemId":"c1","startedAtMs":1797736479211,
		"environmentId":"local","command":"/bin/zsh -lc 'git status --short'","reason":"Allow test?",
		"commandActions":[{"type":"unknown","command":"git status --short"}],
		"proposedExecpolicyAmendment":["git","status","--short"],
		"availableDecisions":["accept",{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["git","status","--short"]}},"cancel"]
	}}`), &m); err != nil {
		t.Fatal(err)
	}
	m.Params["cwd"] = cwd
	return m
}

func TestCodexLocalApproval(t *testing.T) {
	for _, mode := range []string{"rule", "model", "worktree", "linkedModel", "moved", "registered", "mislinked", "foreign", "unknown", "remote", "timestamp", "excluded"} {
		t.Run(mode, func(t *testing.T) {
			f, owner, _ := approvalIntegrationFixture(t)
			owner.lifecycle.audit = owner.lifecycle.saveAudit
			cwd := owner.started.Run.Cwd
			s := state.DefaultJudgeSettings()
			s.Enabled, s.Preset, s.Provider, s.ConsentProvider, s.Model = true, "session", "codex", "codex", "gpt-6-luna"
			cfg := map[string]any{"judge": s}
			if mode != "model" && mode != "linkedModel" && mode != "moved" {
				cfg["patterns"] = []string{"shell git status --short"}
			}
			bin := filepath.Join(t.TempDir(), "codex")
			if err := os.WriteFile(bin, []byte(`#!/bin/sh
cat >/dev/null
echo '{"decision":"allow","summary":"Check status.","reason":"inspection","confidence":1}'
`), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SHIORI_CODEX_BIN", bin)
			m := codexLocalRequest(t, cwd)
			want := mode
			reason := ""
			switch mode {
			case "worktree", "linkedModel", "moved", "registered", "mislinked", "foreign", "excluded":
				git := initApprovalBranch(t, cwd)
				dir := filepath.Join(t.TempDir(), "linked")
				if mode == "foreign" {
					git("clone", "--quiet", cwd, dir)
					git("-C", dir, "remote", "set-url", "origin", "https://github.com/example/test.git")
					reason = "The command directory is outside the session's approved worktrees."
				} else {
					git("worktree", "add", "--detach", dir, "HEAD")
					want = "rule"
					if mode == "linkedModel" {
						want = "model"
					}
					if mode == "registered" {
						if _, err := f.store.SaveProject("", domain.Project{Cwd: dir}); err != nil {
							t.Fatal(err)
						}
						reason = codexDirectoryReason
					}
					if mode == "mislinked" {
						if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+filepath.Join(cwd, ".git")+"\n"), 0600); err != nil {
							t.Fatal(err)
						}
						reason = codexDirectoryReason
					}
					if mode == "excluded" {
						s.Exclusions = []string{"linked$"}
						cfg["judge"] = s
						reason = "An exclusion requires manual approval."
					}
				}
				m.Params["cwd"] = dir
			case "unknown":
				m.Params["unrecognized"] = true
				reason = "The Codex approval request contains unsupported metadata."
			case "remote":
				m.Params["environmentId"] = "remote"
				reason = "The command targets an unverified Codex environment."
			case "timestamp":
				m.Params["startedAtMs"] = "invalid"
				reason = "The Codex approval request contains unsupported metadata."
			}
			data, _ := json.Marshal(map[string]any{"autoApprove": cfg})
			writeApprovalRules(t, f.store.Root(), string(data))
			if err := f.turn.handle(m); err != nil {
				t.Fatal(err)
			}
			if len(f.turn.judging) > 0 {
				select {
				case result := <-owner.results:
					if mode == "moved" {
						path := filepath.Join(str(m.Params["cwd"]), ".git")
						if err := os.Rename(path, path+".moved"); err != nil {
							t.Fatal(err)
						}
						reason = "The operation changed or the approval expired before it could be sent."
					}
					if err := f.turn.finishJudging(result); err != nil {
						t.Fatal(err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("review timeout")
				}
			}
			events := approvalIntegrationEvents(t, f)
			if len(events) == 0 {
				t.Fatal("no approval event")
			}
			last := events[len(events)-1]
			if reason != "" {
				if last["approvalSource"] != "manual" || last["approvalReason"] != reason {
					t.Fatalf("unexpected manual fallback %v", last)
				}
				f.answer(t, "cancel")
				assertCommandDecision(t, f, 9, "cancel")
			} else {
				if last["approvalSource"] != want {
					t.Fatalf("want %s, got %v", want, last["approvalSource"])
				}
				assertCommandDecision(t, f, 9, "accept")
			}
		})
	}
}

func TestApprovalContextForManualCommand(t *testing.T) {
	f, o, _ := approvalIntegrationFixture(t)
	m := codexLocalRequest(t, o.started.Run.Cwd)
	m.Params["command"] = `/bin/zsh -lc 'xcrun xctest macos/.build/debug/ShioriTests.xctest >../xctest.log 2>&1; ret=$?;tail -9 ../xctest.log; exit $ret'`
	m.Params["reason"] = "Check the macOS test results outside the sandbox."
	if err := f.turn.handle(m); err != nil {
		t.Fatal(err)
	}
	events := approvalIntegrationEvents(t, f)
	e := events[len(events)-1]
	wire, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var decoded domain.Event
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatal(err)
	}
	info := object(decoded["approvalContext"])
	steps, _ := json.Marshal(info["steps"])
	if e["approvalSource"] != "manual" || info["justification"] != m.Params["reason"] || string(steps) != `["xctest","redirect","tail:9","exitStatus"]` {
		t.Fatalf("missing context on manual request: %v", e)
	}
	f.answer(t, "cancel")
}

func TestApprovalScriptContext(t *testing.T) {
	cwd := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(cwd, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := write("check.sh", "#!/bin/sh\n# Verify the release\ngo test ./...\ntouch never-run\n")
	token := "ghp_" + strings.Repeat("Ab71fEz4V3gL", 3)
	e := domain.Event{}
	addApprovalContext(e, parseApprovalShell("bash "+path), cwd, token)
	got := e["approvalContext"].(approvalContext)
	if got.Justification != "" || got.Script != path || got.ScriptNote != "Verify the release" || strings.Join(got.ScriptSteps, ",") != "test,write" {
		t.Fatalf("script context: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(cwd, "never-run")); !os.IsNotExist(err) {
		t.Fatal("script executed")
	}
	if err := os.Symlink(path, filepath.Join(cwd, "link.sh")); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.sh")
	if err := os.WriteFile(outside, []byte("# outside\nrm foo"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{outside, "link.sh", write("secret.sh", "# note\necho "+token), write("large.sh", "# large\n"+strings.Repeat("a", maxApprovalCommandBytes)), write(".env.sh", "# private\nrm foo")} {
		if note, steps := describeScript(cwd, name); note != "" || len(steps) > 0 {
			t.Fatalf("read restricted script %s", name)
		}
	}
	write("report.py", "# Check results\ntext = Path('input.txt').read_text()\nPath('report.txt').write_text(text)")
	if note, steps := describeScript(cwd, "report.py"); note != "Check results" || strings.Join(steps, ",") != "read,write,partial" {
		t.Fatalf("report: %s %v", note, steps)
	}
}

func TestTemporaryApprovalScriptOnlyExportsActions(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	path := filepath.Join(dir, "verify.sh")
	if err := os.WriteFile(path, []byte("# not shared\nprivate-helper\ngo test ./..."), 0600); err != nil {
		t.Fatal(err)
	}
	note, steps := describeScript(t.TempDir(), path)
	if note != "" || strings.Join(steps, ",") != "partial,test" {
		t.Fatalf("unexpected temporary script hints: %q %v", note, steps)
	}
}
