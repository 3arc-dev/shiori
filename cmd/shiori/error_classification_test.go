package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func writeFakeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func fakeCodexFailure(message, kind string) string {
	value, _ := json.Marshal(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "codex-limit-sess", "turn": map[string]any{"status": "failed", "error": map[string]any{"message": message, "codexErrorInfo": kind}}}})
	quoted := strings.ReplaceAll(string(value), "'", "'\\''")
	return `IFS= read -r line
printf '%s\n' '{"id":1,"result":{}}'
IFS= read -r line
IFS= read -r line
printf '%s\n' '{"id":2,"result":{"thread":{"id":"codex-limit-sess"}}}'
IFS= read -r line
printf '%s\n' '{"id":3,"result":{"turn":{"id":"turn-1"}}}'
printf '%s\n' '` + quoted + `'`
}

// checkSanitizedError enforces the error projection: sanitized granular
// providers must show exactly the fixed text without any raw provider detail;
// other providers keep the classified original message.
func checkSanitizedError(t *testing.T, sanitized bool, rawSubstring, got, where string) {
	t.Helper()
	if sanitized {
		if got != "Provider error" || strings.Contains(got, rawSubstring) {
			t.Fatalf("%s error = %q, want fixed projection without raw text", where, got)
		}
		return
	}
	if !strings.Contains(got, rawSubstring) {
		t.Fatalf("%s error = %q, want substring %q", where, got, rawSubstring)
	}
}

func TestFakeProvidersErrorClassificationShowListWaitAndWebhook(t *testing.T) {
	cases := []struct {
		name        string
		provider    string
		envKey      string
		script      string
		wantKind    domain.ErrorKind
		wantMsgSub  string
		wantResetAt string
		// Granular app-server/ACP providers replace raw provider error text
		// with the fixed "Provider error" projection; kind and resetAt survive.
		sanitized bool
	}{
		{
			name:        "codex usage_limit with resetAt",
			provider:    "codex",
			envKey:      "SHIORI_CODEX_BIN",
			script:      fakeCodexFailure("You've hit your usage limit. Upgrade to Pro or try again at 2026-11-29T03:00:00Z.", "usageLimitExceeded"),
			wantKind:    domain.ErrorKindUsageLimit,
			wantMsgSub:  "usage limit",
			wantResetAt: "2026-11-29T03:00:00Z",
			sanitized:   true,
		},
		{
			name:     "claude auth error",
			provider: "claude",
			envKey:   "SHIORI_CLAUDE_BIN",
			script: `cat >/dev/null
printf '%s\n' '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"Authentication failed: Not logged in. Please run claude login."}'
exit 1`,
			wantKind:   domain.ErrorKindAuth,
			wantMsgSub: "Not logged in",
		},
		{
			name:     "pi provider_error even on exit 0",
			provider: "pi",
			envKey:   "SHIORI_PI_BIN",
			script: `cat >/dev/null
printf '%s\n' '{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"model_not_found: unknown model bogus-99"}}'
exit 0`,
			wantKind:   domain.ErrorKindProviderError,
			wantMsgSub: "model_not_found",
		},
		{
			name:     "cursor network error via stderr",
			provider: "cursor",
			envKey:   "SHIORI_CURSOR_BIN",
			script: `cat >/dev/null
printf '%s\n' 'Error: fetch failed: ECONNREFUSED 127.0.0.1:443' >&2
exit 1`,
			wantKind:   domain.ErrorKindNetwork,
			wantMsgSub: "ECONNREFUSED",
		},
		{
			name:       "codex sandbox error",
			provider:   "codex",
			envKey:     "SHIORI_CODEX_BIN",
			script:     fakeCodexFailure("Command blocked by sandbox: permission denied on /etc/hosts", "sandboxError"),
			wantKind:   domain.ErrorKindSandbox,
			wantMsgSub: "blocked by sandbox",
			sanitized:  true,
		},
		{
			name:       "codex unknown error keeps classification without raw message",
			provider:   "codex",
			envKey:     "SHIORI_CODEX_BIN",
			script:     fakeCodexFailure("mysterious custom failure 9999", "other"),
			wantKind:   domain.ErrorKindUnknown,
			wantMsgSub: "mysterious custom failure 9999",
			sanitized:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			scriptPath := writeFakeScript(t, f.root, "fake-"+tc.provider, tc.script)
			t.Setenv(tc.envKey, scriptPath)

			var webhookMu sync.Mutex
			var webhookPayload map[string]any
			server := webhookTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				webhookMu.Lock()
				webhookPayload = body
				webhookMu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			}))

			// Run with --json and --notify-webhook; failed run exits non-zero but outputs JSON.
			cmd := f.command("run", "--provider", tc.provider, "--cwd", f.root, "--notify-webhook", server.URL, "--json", "test prompt")
			var runOut, runErr bytes.Buffer
			cmd.Stdout = &runOut
			cmd.Stderr = &runErr
			if err := cmd.Run(); err == nil {
				t.Fatalf("expected non-zero exit for failed %s run; out=%s", tc.provider, runOut.String())
			}

			var runThread domain.Thread
			if err := json.Unmarshal(runOut.Bytes(), &runThread); err != nil {
				t.Fatalf("run --json did not return valid JSON on failure: %v\nout=%s\nerr=%s", err, runOut.String(), runErr.String())
			}
			if runThread.Status != "error" || runThread.ErrorKind != tc.wantKind {
				t.Fatalf("runThread status=%q kind=%q, want error/%q", runThread.Status, runThread.ErrorKind, tc.wantKind)
			}
			checkSanitizedError(t, tc.sanitized, tc.wantMsgSub, runThread.Error, "run --json")
			if runThread.ErrorResetAt != tc.wantResetAt {
				t.Fatalf("runThread.ErrorResetAt = %q, want %q", runThread.ErrorResetAt, tc.wantResetAt)
			}

			// 1. shiori show <ID> (normal, --last, --all, --json)
			for _, showArgs := range [][]string{
				{"show", runThread.ID},
				{"show", runThread.ID, "--last"},
				{"show", runThread.ID, "--all"},
			} {
				out := string(f.call(showArgs...))
				if !strings.Contains(out, "[error: "+string(tc.wantKind)+"]") {
					t.Fatalf("%v missing error kind: %q", showArgs, out)
				}
				if tc.sanitized {
					if strings.Contains(out, tc.wantMsgSub) {
						t.Fatalf("%v leaked raw provider error: %q", showArgs, out)
					}
				} else if !strings.Contains(out, tc.wantMsgSub) {
					t.Fatalf("%v missing error message: %q", showArgs, out)
				}
				if tc.wantResetAt != "" && !strings.Contains(out, tc.wantResetAt) {
					t.Fatalf("%v missing resetAt %q: %q", showArgs, tc.wantResetAt, out)
				}
			}

			var showThread domain.Thread
			if err := json.Unmarshal(f.call("show", runThread.ID, "--json"), &showThread); err != nil {
				t.Fatal(err)
			}
			if showThread.ErrorKind != tc.wantKind || showThread.ErrorResetAt != tc.wantResetAt {
				t.Fatalf("show --json mismatch: %+v", showThread)
			}
			checkSanitizedError(t, tc.sanitized, tc.wantMsgSub, showThread.Error, "show --json")

			// 2. shiori list --json
			var listed []struct {
				ID           string           `json:"id"`
				Status       string           `json:"status"`
				ErrorKind    domain.ErrorKind `json:"errorKind"`
				Error        string           `json:"error"`
				ErrorResetAt string           `json:"errorResetAt"`
			}
			if err := json.Unmarshal(f.call("list", "--json"), &listed); err != nil {
				t.Fatal(err)
			}
			if len(listed) != 1 || listed[0].ID != runThread.ID || listed[0].ErrorKind != tc.wantKind || listed[0].ErrorResetAt != tc.wantResetAt {
				t.Fatalf("list --json mismatch: %+v", listed)
			}
			checkSanitizedError(t, tc.sanitized, tc.wantMsgSub, listed[0].Error, "list --json")

			// 3. shiori wait <ID> --json (already finished in error state)
			waitCmd := f.command("wait", runThread.ID, "--json")
			var waitOut, waitErr bytes.Buffer
			waitCmd.Stdout = &waitOut
			waitCmd.Stderr = &waitErr
			if err := waitCmd.Run(); err == nil {
				t.Fatalf("wait on failed thread should exit non-zero")
			}
			var waitThread domain.Thread
			if err := json.Unmarshal(waitOut.Bytes(), &waitThread); err != nil {
				t.Fatalf("wait --json did not return valid JSON on error thread: %v\nout=%s", err, waitOut.String())
			}
			if waitThread.ErrorKind != tc.wantKind || waitThread.ErrorResetAt != tc.wantResetAt {
				t.Fatalf("wait --json mismatch: %+v", waitThread)
			}
			checkSanitizedError(t, tc.sanitized, tc.wantMsgSub, waitThread.Error, "wait --json")

			// 4. Webhook payload
			webhookMu.Lock()
			gotWebhook := webhookPayload
			webhookMu.Unlock()
			if gotWebhook == nil {
				t.Fatalf("webhook was not delivered")
			}
			if gotWebhook["errorKind"] != string(tc.wantKind) {
				t.Fatalf("webhook errorKind = %v, want %q", gotWebhook["errorKind"], tc.wantKind)
			}
			if msg, _ := gotWebhook["error"].(string); tc.sanitized && msg != "Provider error" {
				t.Fatalf("webhook error = %q, want the fixed projection", msg)
			} else if !tc.sanitized && !strings.Contains(msg, tc.wantMsgSub) {
				t.Fatalf("webhook error = %q, want substring %q", msg, tc.wantMsgSub)
			}
			if tc.wantResetAt != "" && gotWebhook["errorResetAt"] != tc.wantResetAt {
				t.Fatalf("webhook errorResetAt = %v, want %q", gotWebhook["errorResetAt"], tc.wantResetAt)
			}
		})
	}
}

func TestFakeAgyACPQuotaFailureClassifiesAsUsageLimit(t *testing.T) {
	f := newFixture(t)
	fakeAgy := writeFakeScript(t, f.root, "fake-agy-quota", `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{}}'
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"agy-err-sess"}}'
      ;;
    *'"method":"session/prompt"'*)
      printf '%s\n' '{"jsonrpc":"2.0","id":3,"error":{"code":-32000,"message":"RESOURCE_EXHAUSTED: quota exceeded, try again at 2026-11-29T05:00:00Z"}}'
      exit 0
      ;;
  esac
done`)
	t.Setenv("SHIORI_AGY_BIN", fakeAgy)

	socket, cmd, _ := f.ui()
	var created struct {
		ID              string `json:"id"`
		DraftGeneration uint64 `json:"draftGeneration"`
	}
	socket.call("threads.createDraft", map[string]any{
		"cwd":   f.root,
		"draft": map[string]any{"provider": "agy", "prompt": "trigger quota"},
	}, "", &created)
	socket.call("threads.send", map[string]any{"id": created.ID, "draftGeneration": created.DraftGeneration}, "", nil)

	errored := socket.thread(created.ID, "error")
	socket.conn.Close()
	if err := waitForExit(t, cmd); err != nil {
		t.Fatal(err)
	}
	if errored.ErrorKind != domain.ErrorKindUsageLimit {
		t.Fatalf("agy errorKind = %q, want usage_limit (thread=%+v)", errored.ErrorKind, errored)
	}
	// The raw ACP error text is sanitized to the fixed projection.
	if errored.Error != "Provider error" || strings.Contains(errored.Error, "RESOURCE_EXHAUSTED") {
		t.Fatalf("agy error = %q, want sanitized projection", errored.Error)
	}
	if errored.ErrorResetAt != "2026-11-29T05:00:00Z" {
		t.Fatalf("agy errorResetAt = %q, want 2026-11-29T05:00:00Z", errored.ErrorResetAt)
	}
}
