package provider

import (
	"errors"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestClassifyErrorAllKindsAndProviders(t *testing.T) {
	cases := []struct {
		name        string
		in          ClassifyInput
		wantKind    domain.ErrorKind
		wantResetAt string
		wantMsgSub  string
	}{
		{
			name: "codex usage_limit with ISO reset",
			in: ClassifyInput{
				Provider:   "codex",
				ExitCode:   1,
				EventError: "You've hit your usage limit. Upgrade to Pro or try again at 2026-11-29T03:00:00Z.",
			},
			wantKind:    domain.ErrorKindUsageLimit,
			wantResetAt: "2026-11-29T03:00:00Z",
			wantMsgSub:  "You've hit your usage limit",
		},
		{
			name: "codex usage_limit with natural date reset",
			in: ClassifyInput{
				Provider:   "codex",
				ExitCode:   1,
				EventError: "You've hit your usage limit. Try again at Nov 29th, 2026 3:15 PM.",
			},
			wantKind:    domain.ErrorKindUsageLimit,
			wantResetAt: "Nov 29th, 2026 3:15 PM",
			wantMsgSub:  "usage limit",
		},
		{
			name: "claude usage_limit with resets phrase",
			in: ClassifyInput{
				Provider:   "claude",
				ExitCode:   1,
				EventError: "You've hit your limit · resets 3pm (Asia/Tokyo)",
			},
			wantKind:    domain.ErrorKindUsageLimit,
			wantResetAt: "3pm (Asia/Tokyo)",
			wantMsgSub:  "hit your limit",
		},
		{
			name: "pi rate limit with retry after",
			in: ClassifyInput{
				Provider:   "pi",
				ExitCode:   1,
				EventError: "429 Too Many Requests: Rate limit exceeded, retry after 45 seconds",
			},
			wantKind:    domain.ErrorKindUsageLimit,
			wantResetAt: "45 seconds",
			wantMsgSub:  "429 Too Many Requests",
		},
		{
			name: "agy quota exhausted",
			in: ClassifyInput{
				Provider:   "agy",
				ExitCode:   1,
				EventError: "RESOURCE_EXHAUSTED: quota exceeded for model gemini-2.5-pro",
			},
			wantKind:   domain.ErrorKindUsageLimit,
			wantMsgSub: "RESOURCE_EXHAUSTED",
		},
		{
			name: "localized usage limit",
			in: ClassifyInput{
				Provider:   "agy",
				EventError: "\u4f7f\u7528\u91cf\u304c\u4e0a\u9650\u306b\u9054\u3057\u307e\u3057\u305f",
			},
			wantKind: domain.ErrorKindUsageLimit,
		},
		{
			name: "grok auth required",
			in: ClassifyInput{
				Provider: "cursor",
				ExitCode: 1,
				Stderr:   "Error: Not signed in. Run `grok login` to authenticate (or `grok login --device-code` if no browser is available).",
			},
			wantKind:   domain.ErrorKindAuth,
			wantMsgSub: "Not signed in",
		},
		{
			name: "legacy cursor auth required",
			in: ClassifyInput{
				Provider: "cursor",
				ExitCode: 1,
				Stderr:   "Error: Not logged in. Please run `cursor-agent login` first.",
			},
			wantKind:   domain.ErrorKindAuth,
			wantMsgSub: "Not logged in",
		},
		{
			name: "codex auth 401",
			in: ClassifyInput{
				Provider:   "codex",
				ExitCode:   1,
				EventError: "HTTP 401 Unauthorized: invalid_api_key",
			},
			wantKind:   domain.ErrorKindAuth,
			wantMsgSub: "401 Unauthorized",
		},
		{
			name: "claude invalid model provider_error",
			in: ClassifyInput{
				Provider:   "claude",
				ExitCode:   1,
				EventError: "invalid_request_error: model 'claude-nonexistent' does not exist",
			},
			wantKind:   domain.ErrorKindProviderError,
			wantMsgSub: "does not exist",
		},
		{
			name: "pi unknown option provider_error",
			in: ClassifyInput{
				Provider: "pi",
				ExitCode: 2,
				Stderr:   "error: unrecognized option '--bad-flag'",
			},
			wantKind:   domain.ErrorKindProviderError,
			wantMsgSub: "unrecognized option",
		},
		{
			name: "network connection refused",
			in: ClassifyInput{
				Provider: "codex",
				ExitCode: 1,
				Stderr:   "Post https://api.openai.com/v1/responses: dial tcp 192.0.2.1:443: connect: connection refused",
			},
			wantKind:   domain.ErrorKindNetwork,
			wantMsgSub: "connection refused",
		},
		{
			name: "sandbox permission denied",
			in: ClassifyInput{
				Provider:   "codex",
				ExitCode:   1,
				EventError: "Command blocked by sandbox: Operation not permitted on read-only file system",
			},
			wantKind:   domain.ErrorKindSandbox,
			wantMsgSub: "blocked by sandbox",
		},
		{
			name: "canceled by flag",
			in: ClassifyInput{
				Provider: "claude",
				ExitCode: 1,
				Canceled: true,
			},
			wantKind: domain.ErrorKindCanceled,
		},
		{
			name: "canceled by SIGINT exit code 130",
			in: ClassifyInput{
				Provider: "cursor",
				ExitCode: 130,
				Stderr:   "interrupted",
			},
			wantKind:   domain.ErrorKindCanceled,
			wantMsgSub: "interrupted",
		},
		{
			name: "internal shiori save failure",
			in: ClassifyInput{
				Provider:    "codex",
				EventError:  "Failed to save output",
				InternalErr: true,
			},
			wantKind:   domain.ErrorKindInternal,
			wantMsgSub: "Failed to save output",
		},
		{
			name: "internal ACP session ended",
			in: ClassifyInput{
				Provider:   "agy",
				EventError: "agy ACP session ended",
			},
			wantKind: domain.ErrorKindInternal,
		},
		{
			name: "internal missing executable",
			in: ClassifyInput{
				Provider:   "pi",
				ExitCode:   127,
				CommandErr: errors.New(`exec: "pi": executable file not found in $PATH`),
			},
			wantKind:   domain.ErrorKindInternal,
			wantMsgSub: "executable file not found",
		},
		{
			name: "unknown preserves original message",
			in: ClassifyInput{
				Provider:   "codex",
				ExitCode:   1,
				EventError: "something completely unexpected happened in plugin xyz",
			},
			wantKind:   domain.ErrorKindUnknown,
			wantMsgSub: "something completely unexpected happened in plugin xyz",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyError(tc.in)
			if got.Kind != tc.wantKind {
				t.Fatalf("Kind = %q, want %q (got=%+v)", got.Kind, tc.wantKind, got)
			}
			if got.ResetAt != tc.wantResetAt {
				t.Fatalf("ResetAt = %q, want %q", got.ResetAt, tc.wantResetAt)
			}
			if tc.wantMsgSub != "" && !containsSub(got.Message, tc.wantMsgSub) {
				t.Fatalf("Message = %q, want substring %q", got.Message, tc.wantMsgSub)
			}
		})
	}
}

func TestCursorDaemonAuthHint(t *testing.T) {
	for _, stderr := range []string{
		"Error: Not signed in. Run `grok login` to authenticate (or `grok login --device-code` if no browser is available).",
		"Authentication required. Please run 'agent login' first, or set CURSOR_API_KEY",
	} {
		t.Run("foreground/"+stderr[:12], func(t *testing.T) {
			t.Setenv("SHIORI_DAEMON", "")
			got := ClassifyError(ClassifyInput{Provider: "cursor", ExitCode: 1, Stderr: stderr})
			if got.Kind != domain.ErrorKindAuth {
				t.Fatalf("kind = %s", got.Kind)
			}
			if strings.Contains(got.Message, "does not inherit your shell environment") {
				t.Fatalf("foreground message included the daemon hint: %s", got.Message)
			}
		})
		t.Run("daemon/"+stderr[:12], func(t *testing.T) {
			t.Setenv("SHIORI_DAEMON", "1")
			got := ClassifyError(ClassifyInput{Provider: "cursor", ExitCode: 1, Stderr: stderr})
			if got.Kind != domain.ErrorKindAuth {
				t.Fatalf("kind = %s", got.Kind)
			}
			for _, needle := range []string{"grok login", "XAI_API_KEY", "does not inherit your shell environment", "providerEnvFile", "LaunchAgent plist", stderr} {
				if !strings.Contains(got.Message, needle) {
					t.Fatalf("message missing %q: %s", needle, got.Message)
				}
			}
		})
	}
}

func TestCursorMissingSessionHint(t *testing.T) {
	stderr := "Error: No session found with ID: 00000000-0000-4000-8000-000000000001. Sessions saved to the session registry weren't searched: no live xAI login is stored here; run `grok login` to search them."
	got := ClassifyError(ClassifyInput{Provider: "cursor", ExitCode: 1, Stderr: stderr})
	if got.Kind != domain.ErrorKindProviderError {
		t.Fatalf("Kind = %q, want provider_error (got=%+v)", got.Kind, got)
	}
	for _, needle := range []string{stderr, "legacy `cursor-agent` sessions cannot be resumed", "history is preserved", "handoff"} {
		if !strings.Contains(got.Message, needle) {
			t.Fatalf("message missing %q: %s", needle, got.Message)
		}
	}
}

func containsSub(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexString(s, sub) >= 0)
}

func indexString(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestCodexActiveWriter(t *testing.T) {
	got := ClassifyError(ClassifyInput{
		Provider: "codex", ExitCode: 1,
		EventError: "thread test-id already has an active writer\n\x1b[31mERROR thread-store conflict: thread test-id already has an active writer",
	})
	if got.Kind != domain.ErrorKindProviderError || !strings.Contains(got.Message, "ChatGPT") ||
		!strings.Contains(got.Message, "retry") || strings.Contains(got.Message, "ERROR") {
		t.Fatalf("unexpected writer conflict: %+v", got)
	}
}
