package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestFakeCodexShellApprovalFromLocalConfig(t *testing.T) {
	f := newFixture(t)
	t.Setenv("SHIORI_TEST_CODEX_COMMAND_APPROVAL", "/bin/zsh -lc 'cat xxxx | grep xxx'")
	writeApprovalConfig(t, f, `{"autoApprove":{"commands":["cat xxxx","grep xxx"]}}`)
	var started struct {
		ThreadID string `json:"sessionId"`
	}
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "codex", "exercise"), &started); err != nil {
		t.Fatal(err)
	}
	waitForThreadStatus(t, f, started.ThreadID, "idle")
	trace := f.readTrace()
	if !strings.Contains(trace, `{"decision":"accept"}`) {
		t.Fatalf("static config did not auto-approve: %s", trace)
	}
}

func TestFakeAgyShellApprovalFromLocalConfig(t *testing.T) {
	f := newFixture(t)
	writeApprovalConfig(t, f, `{"autoApprove":{"commands":["ls","head -20"]}}`)
	var started struct {
		ThreadID string `json:"sessionId"`
	}
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "agy", "--cwd", f.root, "wrapped read-only probe"), &started); err != nil {
		t.Fatal(err)
	}
	waitForThreadStatus(t, f, started.ThreadID, "idle")
	trace := f.readTrace()
	if !strings.Contains(trace, "permission p-readonly selected allow") {
		t.Fatalf("static config did not auto-approve ACP request: %s", trace)
	}
	if strings.Count(trace, "acp\n") != 1 {
		t.Fatalf("unexpected ACP launch count: %s", trace)
	}
}

// publicOptionFor maps the requested choice to the card's opaque public
// option ID and the private provider decision it resolves to.
func publicOptionFor(t *testing.T, card domain.Event, choice string) (string, string) {
	t.Helper()
	want := "reject_once"
	private := "decline"
	if choice == "accept" {
		want, private = "allow_once", "accept"
	}
	options, _ := card["options"].([]any)
	for _, raw := range options {
		option, _ := raw.(map[string]any)
		id, _ := option["optionId"].(string)
		kind, _ := option["kind"].(string)
		if kind == want {
			return id, private
		}
	}
	t.Fatalf("%s option missing: %v", want, card)
	return "", ""
}

func writeApprovalConfig(t *testing.T, f fixture, config string) {
	t.Helper()
	if _, err := state.Open(filepath.Join(f.root, "state")); err != nil {
		t.Fatal(err)
	}
	configDir := filepath.Join(f.root, "state", "local")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestFakeCodexPermissionRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, choice, env, prompt, wantTrace string
	}{
		{"accept", "accept", "", "exercise", `{"decision":"accept"}`},
		{"decline", "decline", "1", "exercise", `"action":"decline","content":null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.env != "" {
				t.Setenv("SHIORI_TEST_CODEX_PERMISSION", tc.env)
			} else {
				// Shell approval negotiation is enabled by a non-matching rule so
				// the command requires a manual answer with opaque public IDs.
				writeApprovalConfig(t, f, `{"autoApprove":{"commands":["echo only"]}}`)
				t.Setenv("SHIORI_TEST_CODEX_COMMAND_APPROVAL", "pwd")
			}
			var started struct {
				ThreadID string `json:"sessionId"`
			}
			if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "codex", "exercise"), &started); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(10 * time.Second)
			var thread domain.Thread
			var request string
			var card domain.Event
			for time.Now().Before(deadline) {
				if err := json.Unmarshal(f.call("show", started.ThreadID, "--json"), &thread); err != nil {
					t.Fatal(err)
				}
				if thread.Status == "waiting_permission" && len(thread.Turns) > 0 {
					for _, event := range thread.Turns[len(thread.Turns)-1].Events {
						if event["type"] == "permission" && event["decision"] == nil {
							request, _ = event["requestId"].(string)
							card = event
						}
					}
					if request != "" {
						break
					}
				}
				time.Sleep(30 * time.Millisecond)
			}
			if request == "" {
				t.Fatalf("missing pending permission: %+v", thread)
			}
			// Cards expose only opaque public option IDs, never provider IDs.
			optionID, kind := publicOptionFor(t, card, tc.choice)
			if optionID == "accept" || optionID == "decline" || optionID == "allow" {
				t.Fatalf("private provider option ID leaked: %v", card)
			}
			f.call("answer", started.ThreadID, request, optionID)
			for time.Now().Before(deadline) {
				if err := json.Unmarshal(f.call("show", started.ThreadID, "--json"), &thread); err != nil {
					t.Fatal(err)
				}
				if !thread.Running() {
					break
				}
				time.Sleep(30 * time.Millisecond)
			}
			want := "idle"
			if tc.choice == "decline" {
				want = "needs_permission"
			}
			if thread.Status != want {
				t.Fatalf("status=%s want %s", thread.Status, want)
			}
			trace := f.readTrace()
			if !strings.Contains(trace, tc.wantTrace) {
				t.Fatalf("provider response missing %s: %s", kind, trace)
			}
		})
	}
}

func TestCLIConfigEnablesModelApproval(t *testing.T) {
	f := newFixture(t)
	f.call("projects", "add", "--name", "Synthetic", "--cwd", f.root)
	reviewer := filepath.Join(f.root, "reviewer")
	if err := os.WriteFile(reviewer, []byte(`#!/bin/sh
grep -q '"command":"pwd"' || exit 1
echo '{"danger":14,"summary":"Print directory","reason":"Read only"}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CLAUDE_BIN", reviewer)
	t.Setenv("SHIORI_TEST_CODEX_COMMAND_APPROVAL", "pwd")
	cmd := f.command("config", "import", "--confirm", "--confirm-approvals", "--allow-review", "claude")
	cmd.Stdin = strings.NewReader(`{"autoApprove":{"judge":{"enabled":true,"provider":"claude","model":"fixture","dangerThreshold":15}}}`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	var started struct {
		ThreadID string `json:"sessionId"`
	}
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "codex", "--project", "Synthetic", "exercise"), &started); err != nil {
		t.Fatal(err)
	}
	waitForThreadStatus(t, f, started.ThreadID, "idle")
	if !strings.Contains(f.readTrace(), `{"decision":"accept"}`) {
		t.Fatal("missing one-time approval")
	}
	var thread domain.Thread
	if err := json.Unmarshal(f.call("show", started.ThreadID, "--json", "--with-tool-logs"), &thread); err != nil {
		t.Fatal(err)
	}
	for _, event := range thread.Turns[0].Events {
		if event["autoApprovedReason"] == "model" && event["approvalDanger"] == float64(14) && event["approvalDangerThreshold"] == float64(15) {
			return
		}
	}
	t.Fatal("missing model approval audit")
}
