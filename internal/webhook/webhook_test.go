package webhook

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWebhookRejectsPlainHTTPOutsideTailnet(t *testing.T) {
	client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("rejected destination received a request")
		return nil, nil
	})}
	for _, endpoint := range []string{"http://127.0.0.1/hook", "http://192.0.2.1/hook", "http://example.invalid/hook", "http://example.ts.net/hook"} {
		if err := notifyRepo(context.Background(), client, t.TempDir(), endpoint, "", domain.Thread{}, "", "", "", nil); err == nil {
			t.Errorf("accepted %s", endpoint)
		}
	}
}

func TestTailnetSourceRequiresKnownPeerIP(t *testing.T) {
	// Use the Tailscale range starts for self and adjacent addresses for peers.
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("SHIORI_WEBHOOK_SECRET", "fixture")
	script := `#!/bin/sh
[ -z "$SHIORI_WEBHOOK_SECRET" ] || exit 1
printf '%s\n' '{"BackendState":"Running","Self":{"TailscaleIPs":["100.64.0.0","fd7a:115c:a1e0::"]},"Peer":{"test":{"TailscaleIPs":["100.64.0.1","fd7a:115c:a1e0::1"]}}}'
`
	if err := os.WriteFile(filepath.Join(bin, "tailscale"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{"100.64.0.0": "100.64.0.0", "100.64.0.1": "100.64.0.0", "fd7a:115c:a1e0::1": "fd7a:115c:a1e0::", "100.64.0.2": "invalid IP"} {
		if got := tailnetSource(context.Background(), host).String(); got != want {
			t.Errorf("tailnetSource(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestNeedsPermissionWebhook(t *testing.T) {
	t.Setenv("SHIORI_WEBHOOK_SECRET", "synthetic-test-bearer")
	var got map[string]any
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	thread := domain.Thread{ID: "test", Provider: "codex", Status: "needs_permission", Cwd: "/synthetic"}
	if err := notifyRepo(context.Background(), client, t.TempDir(), "https://shiori.invalid/hook", "", thread, "turn", "needs_permission", "timestamp", nil); err != nil {
		t.Fatal(err)
	}
	if got["status"] != "needs_permission" || got["sessionStatus"] != "needs_permission" || got["exitCode"] != float64(1) {
		t.Fatalf("unexpected webhook: %#v", got)
	}
}

func TestWebhookPriorityPayloadAndRetry(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	config := `{"webhook":{"url":"https://shiori.invalid/global","projects":{"test/repo":"https://shiori.invalid/repo","/synthetic":"https://shiori.invalid/cwd"}}}`
	if err := os.WriteFile(filepath.Join(root, "local", "config.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_WEBHOOK_SECRET", "synthetic-test-bearer")
	thread := domain.Thread{ID: "fixture", Provider: "pi", Status: "idle", Cwd: "/synthetic", Draft: &domain.Draft{Prompt: "private prompt"}}
	for _, scenario := range []struct{ name, override, repo, cwd, target string }{
		{"override", "https://shiori.invalid/override", "test/repo", "/synthetic", "/override"},
		{"repo", "", "test/repo", "/synthetic", "/repo"},
		{"legacy cwd", "", "", "/synthetic", "/cwd"},
		{"global", "", "", "/other", "/global"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var attempts int
			client := &http.Client{
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
				Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
					attempts++
					if r.Method != http.MethodPost || r.URL.Path != scenario.target || r.Header.Get("Authorization") != "Bearer synthetic-test-bearer" {
						t.Errorf("unexpected notification request")
					}
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					expected := []string{"sessionId", "turnId", "status", "sessionStatus", "exitCode", "provider", "model", "project", "cwd", "host", "finishedAt"}
					if len(body) != len(expected) {
						t.Errorf("payload field count = %d", len(body))
					}
					for _, field := range expected {
						if _, ok := body[field]; !ok {
							t.Errorf("missing payload field %s", field)
						}
					}
					for field, value := range map[string]any{"sessionId": "fixture", "turnId": "turn", "status": "completed", "sessionStatus": "idle", "exitCode": float64(0), "cwd": scenario.cwd} {
						if !reflect.DeepEqual(body[field], value) {
							t.Errorf("wrong %s", field)
						}
					}
					status := http.StatusNoContent
					if attempts == 1 {
						status = http.StatusFound
					}
					return &http.Response{StatusCode: status, Header: http.Header{"Location": {"/redirected"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
				}),
			}
			thread.Cwd = scenario.cwd
			if err := notifyRepo(context.Background(), client, root, scenario.override, scenario.repo, thread, "turn", "completed", "timestamp", nil); err != nil || attempts != 2 {
				t.Fatalf("expected one retry after a refused redirect: attempts=%d err=%v", attempts, err)
			}
		})
	}
}

func TestWebhookFailureDoesNotExposeURL(t *testing.T) {
	t.Setenv("SHIORI_WEBHOOK_SECRET", "synthetic-test-bearer")
	n := 0
	client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		n++
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	err := notifyRepo(context.Background(), client, t.TempDir(), "https://shiori.invalid/url-marker", "", domain.Thread{}, "turn", "error", "", nil)
	if n != 2 || err == nil || strings.Contains(err.Error(), "url-marker") || strings.Contains(err.Error(), "synthetic-test-bearer") {
		t.Fatalf("unsafe failure or wrong attempt count: %d", n)
	}
}

func TestWebhookErrorPayloadIncludesKindMessageAndResetAt(t *testing.T) {
	t.Setenv("SHIORI_WEBHOOK_SECRET", "synthetic-test-bearer")
	var captured map[string]any
	client := &http.Client{
		Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
				t.Fatal(err)
			}
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
		}),
	}
	thread := domain.Thread{
		ID:           "t1",
		Provider:     "codex",
		Status:       "error",
		Cwd:          "/synthetic",
		ErrorKind:    domain.ErrorKindUsageLimit,
		Error:        "You've hit your usage limit. Try again at 2026-11-29T03:00:00Z.",
		ErrorResetAt: "2026-11-29T03:00:00Z",
		Turns: []domain.Turn{
			{
				ID:           "turn-1",
				Status:       "error",
				ErrorKind:    domain.ErrorKindUsageLimit,
				Error:        "You've hit your usage limit. Try again at 2026-11-29T03:00:00Z.",
				ErrorResetAt: "2026-11-29T03:00:00Z",
			},
		},
	}
	if err := notifyRepo(context.Background(), client, t.TempDir(), "https://shiori.invalid/hook", "", thread, "turn-1", "error", "2026-11-28T10:00:00.000Z", nil); err != nil {
		t.Fatal(err)
	}
	if captured["errorKind"] != "usage_limit" || captured["errorResetAt"] != "2026-11-29T03:00:00Z" || !strings.Contains(captured["error"].(string), "usage limit") {
		t.Fatalf("unexpected error webhook payload: %+v", captured)
	}

	// Legacy error thread without ErrorKind falls back to unknown.
	captured = nil
	legacy := domain.Thread{
		ID:       "t2",
		Provider: "codex",
		Status:   "error",
		Cwd:      "/synthetic",
		Turns: []domain.Turn{
			{
				ID:     "turn-2",
				Status: "error",
				Events: []domain.Event{{"type": "error", "message": "old failure"}},
			},
		},
	}
	if err := notifyRepo(context.Background(), client, t.TempDir(), "https://shiori.invalid/hook", "", legacy, "turn-2", "error", "2026-11-28T10:00:00.000Z", nil); err != nil {
		t.Fatal(err)
	}
	if captured["errorKind"] != "unknown" || captured["error"] != "old failure" {
		t.Fatalf("legacy error webhook payload = %+v", captured)
	}
}

func TestWebhookReply(t *testing.T) {
	t.Setenv("SHIORI_WEBHOOK_SECRET", "fixture")
	const link = "https://github.com/example/demo/pull/42"
	const other = "https://github.com/example/another.repo/pull/7"
	prefix := strings.Repeat("a", 4095)
	thread := domain.Thread{Turns: []domain.Turn{
		{ID: "target", Events: []domain.Event{
			{"type": "text", "text": prefix},
			{"type": "tool", "text": "private"},
			{"type": "text", "text": "栞 https://example.invalid/?next=https://github.com/example/demo/pull/99 "},
			{"type": "text", "text": "栞 [" + link + "](" + link + ") " + other + "/files"},
		}},
		{ID: "different", Events: []domain.Event{{"type": "text", "text": "different reply"}}},
	}}
	for _, status := range []string{"completed", "error", "stopped", "waiting_permission"} {
		var got map[string]any
		client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Fatal(err)
			}
			return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
		})}
		var permission *Permission
		if status == "waiting_permission" {
			permission = &Permission{RequestID: "req"}
		}
		if err := notifyRepo(context.Background(), client, t.TempDir(), "https://example.invalid/hook", "", thread, "target", status, "", nil, permission); err != nil {
			t.Fatal(err)
		}
		if permission != nil {
			if got["permission"] == nil || got["finalText"] != nil || got["truncated"] != nil || got["prUrls"] != nil {
				t.Fatal("unexpected approval payload")
			}
		} else if got["finalText"] != prefix || got["truncated"] != true || !reflect.DeepEqual(got["prUrls"], []any{link, other}) {
			t.Errorf("incorrect reply for %s", status)
		}
	}
	var p payload
	p.setReply(prefix + "b")
	if p.Truncated || p.FinalText != prefix+"b" || len(p.PRURLs) != 0 {
		t.Error("unexpected truncation at limit")
	}
}
