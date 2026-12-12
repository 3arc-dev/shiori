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

// Static command rules from local config no longer auto-approve shell
// requests on their own: isolation must be verified by owner-side evidence.
// Unrecognized pipelines fall back to a masked manual card whose only exposed
// option is the safe deny choice with an opaque public ID.
func TestFakeCodexShellApprovalFromLocalConfig(t *testing.T) {
	f := newFixture(t)
	t.Setenv("SHIORI_TEST_CODEX_COMMAND_APPROVAL", "/bin/zsh -lc 'cat xxxx | grep xxx'")
	writeApprovalConfig(t, f, `{"autoApprove":{"commands":["cat xxxx","grep xxx"]}}`)
	var started struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "codex", "exercise"), &started); err != nil {
		t.Fatal(err)
	}
	waiting := waitForThreadStatus(t, f, started.ThreadID, "waiting_permission")
	event := pendingPermissionEvent(t, waiting)
	if event["masked"] != true {
		t.Fatalf("unrecognized pipeline must stay masked: %v", event)
	}
	deny := singleDenyOption(t, event, "decline")
	f.call("answer", started.ThreadID, event["requestId"].(string), deny)
	waitForThreadStatus(t, f, started.ThreadID, "needs_permission")
	trace := f.readTrace()
	if strings.Contains(trace, `"decision":"accept"`) {
		t.Fatalf("static config must not auto-approve without verified isolation: %s", trace)
	}
	if !strings.Contains(trace, `{"decision":"decline"}`) {
		t.Fatalf("deny answer did not reach the provider: %s", trace)
	}
}

func TestFakeAgyShellApprovalFromLocalConfig(t *testing.T) {
	f := newFixture(t)
	writeApprovalConfig(t, f, `{"autoApprove":{"commands":["ls","head -20"]}}`)
	var started struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "agy", "--cwd", f.root, "wrapped read-only probe"), &started); err != nil {
		t.Fatal(err)
	}
	waiting := waitForThreadStatus(t, f, started.ThreadID, "waiting_permission")
	event := pendingPermissionEvent(t, waiting)
	if event["masked"] != true {
		t.Fatalf("unrecognized pipeline must stay masked: %v", event)
	}
	deny := singleDenyOption(t, event, "reject")
	f.call("answer", started.ThreadID, event["requestId"].(string), deny)
	waitForThreadStatus(t, f, started.ThreadID, "idle")
	trace := f.readTrace()
	if !strings.Contains(trace, "permission p-readonly selected reject") {
		t.Fatalf("deny answer did not reach the ACP process: %s", trace)
	}
	if strings.Count(trace, "acp\n") != 1 {
		t.Fatalf("unexpected ACP launch count: %s", trace)
	}
}

// pendingPermissionEvent returns the still-unanswered permission event of the
// latest turn. Public request and option IDs must never be the provider's.
func pendingPermissionEvent(t *testing.T, thread domain.Thread) domain.Event {
	t.Helper()
	if len(thread.Turns) == 0 {
		t.Fatalf("no turns: %+v", thread)
	}
	for _, event := range thread.Turns[len(thread.Turns)-1].Events {
		if event["type"] == "permission" && event["decision"] == nil {
			if id, _ := event["requestId"].(string); id == "" || id == "p1" || id == "p-readonly" || id == "p-stop" {
				t.Fatalf("private provider request ID leaked: %v", event)
			}
			return event
		}
	}
	t.Fatalf("pending permission missing: %+v", thread.Turns[len(thread.Turns)-1].Events)
	return nil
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

// singleDenyOption asserts the card exposes exactly one opaque deny option and
// returns its public option ID.
func singleDenyOption(t *testing.T, event domain.Event, private string) string {
	t.Helper()
	options, _ := event["options"].([]any)
	var deny string
	for _, raw := range options {
		option, _ := raw.(map[string]any)
		kind, _ := option["kind"].(string)
		id, _ := option["optionId"].(string)
		if kind == "allow_once" || kind == "allow_always" {
			t.Fatalf("manual card must not expose allow options: %v", event)
		}
		if kind == "reject_once" || kind == "reject_always" {
			if deny != "" {
				t.Fatalf("multiple deny options: %v", event)
			}
			if id == "" || id == private {
				t.Fatalf("opaque deny option ID missing: %v", event)
			}
			deny = id
		}
	}
	if deny == "" {
		t.Fatalf("deny option missing: %v", event)
	}
	return deny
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
	// accept: a recognized read-only command produces an unmasked card whose
	// options include an opaque public allow choice; the decision reaches the
	// provider as its private decision name. decline: an unrecognized MCP tool
	// approval produces a masked deny-only card; only the deny choice is
	// answerable and the provider receives the provider-native decline.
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
				// Shell approval negotiation requires configured command rules;
				// the recognized command still needs a manual answer because
				// owner-side isolation evidence is not available in fixtures.
				writeApprovalConfig(t, f, `{"autoApprove":{"commands":["pwd"]}}`)
				t.Setenv("SHIORI_TEST_CODEX_COMMAND_APPROVAL", "pwd")
			}
			var started struct {
				ThreadID string `json:"threadId"`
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
			if tc.env == "1" && (card["masked"] != true || card["title"] != "MCP tool approval (details hidden)") {
				t.Fatalf("unrecognized tool approval must stay masked: %v", card)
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
