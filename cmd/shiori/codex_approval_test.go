package main

import (
	"context"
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

func TestFakeCodexShellApprovalFromLocalConfig(t *testing.T) {
	f := newFixture(t)
	t.Setenv("SHIORI_TEST_CODEX_COMMAND_APPROVAL", "/bin/zsh -lc 'cat xxxx | grep xxx'")
	runWithApprovalConfig(t, f, `{"autoApprove":{"commands":["cat xxxx","grep xxx"]}}`, "codex", "exercise")
	if trace := f.readTrace(); !strings.Contains(trace, `"decision":"accept"`) {
		t.Fatalf("missing automatic approval: %s", trace)
	}
}

func TestFakeAgyShellApprovalFromLocalConfig(t *testing.T) {
	f := newFixture(t)
	runWithApprovalConfig(t, f, `{"autoApprove":{"commands":["ls","head -20"]}}`, "agy", "wrapped read-only probe")
	if trace := f.readTrace(); !strings.Contains(trace, "permission p-readonly selected allow") {
		t.Fatalf("missing automatic approval: %s", trace)
	}
}

func runWithApprovalConfig(t *testing.T, f fixture, config, provider, prompt string) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.bin, "run", "--provider", provider, prompt)
	cmd.Dir = f.root
	cmd.Env = append(os.Environ(), "SHIORI_TEST_CLI=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
}

func TestFakeCodexPermissionRoundTrip(t *testing.T) {
	for _, choice := range []string{"accept", "decline"} {
		t.Run(choice, func(t *testing.T) {
			f := newFixture(t)
			t.Setenv("SHIORI_TEST_CODEX_PERMISSION", "1")
			var started struct {
				ThreadID string `json:"threadId"`
			}
			if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "codex", "exercise"), &started); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(10 * time.Second)
			var thread domain.Thread
			var request string
			for time.Now().Before(deadline) {
				if err := json.Unmarshal(f.call("show", started.ThreadID, "--json"), &thread); err != nil {
					t.Fatal(err)
				}
				if thread.Status == "waiting_permission" && len(thread.Turns) > 0 {
					for _, event := range thread.Turns[len(thread.Turns)-1].Events {
						if event["type"] == "permission" && event["decision"] == nil {
							request, _ = event["requestId"].(string)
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
			if out := f.call("show", started.ThreadID); !strings.Contains(string(out), "dev.example.test") {
				t.Fatalf("show did not expose bundle id: %s", out)
			}
			f.call("answer", started.ThreadID, request, choice)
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
			if choice == "decline" {
				want = "needs_permission"
			}
			if thread.Status != want {
				t.Fatalf("status=%s want %s", thread.Status, want)
			}
			trace := f.readTrace()
			if !strings.Contains(trace, `"action":"`+choice+`"`) {
				t.Fatalf("provider response missing %s: %s", choice, trace)
			}
			if choice == "accept" && !strings.Contains(trace, `"content":{}`) {
				t.Fatalf("accept content: %s", trace)
			}
			if choice == "decline" && !strings.Contains(trace, `"content":null`) {
				t.Fatalf("decline content: %s", trace)
			}
		})
	}
}
