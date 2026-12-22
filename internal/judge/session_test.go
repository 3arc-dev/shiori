package judge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeJudgeCLI(t *testing.T, name, script string) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, name)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_"+strings.ToUpper(name)+"_BIN", bin)
	t.Setenv("JUDGE_LOG", filepath.Join(dir, "log"))
	return filepath.Join(dir, "log")
}

func TestRunSession(t *testing.T) {
	for name, required := range map[string][]string{
		"codex": {"exec", "--ephemeral", "--ignore-user-config", "--sandbox\nread-only", "project_doc_max_bytes=0",
			"mcp_servers={}", "--disable\nshell_tool", "--disable\napps", "--disable\nhooks", "--disable\nplugins",
			"tools.experimental_request_user_input.enabled=false", `model_reasoning_effort="low"`},
		"claude": {"-p", "--tools\n", "--safe-mode", "--strict-mcp-config", "--no-session-persistence", "--effort\nlow"},
		"pi":     {"-p", "--no-tools", "--no-session", "--no-mcp", "--no-extensions", "--no-context-files", "--thinking\nlow"},
	} {
		t.Run(name, func(t *testing.T) {
			log := fakeJudgeCLI(t, name, `
test "$(cat)" = 'private request'
test -z "${SHIORI_WEBHOOK_SECRET-}${GIT_DIR-}"
test -z "$(ls -A)"
pwd > "$JUDGE_LOG"
printf '%s\n' "$@" >> "$JUDGE_LOG"
echo 'diagnostics' >&2
echo 'model text'
`)
			t.Setenv("SHIORI_WEBHOOK_SECRET", "secret")
			t.Setenv("GIT_DIR", "/private/repo")
			got, err := RunSession(t.Context(), name, "vendor/model", "low", "private request")
			if err != nil || got != "model text" {
				t.Fatalf("got %q, %v", got, err)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			dir, args, _ := strings.Cut(string(data), "\n")
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("temporary cwd still exists: %s", dir)
			}
			for _, want := range append(required, "--model\nvendor/model") {
				if !strings.Contains("\n"+args, "\n"+want+"\n") {
					t.Errorf("missing %q in %q", want, args)
				}
			}
			if strings.Contains(args, "private request") || strings.Contains(args, "--bare") {
				t.Fatalf("unsafe arguments: %q", args)
			}
		})
	}
}

func TestRunSessionFailsClosed(t *testing.T) {
	for _, name := range []string{"cursor", "agy", "unknown"} {
		if _, err := sessionArgs(name, "model", ""); err == nil {
			t.Errorf("accepted unsupported provider %s", name)
		}
	}
	for _, script := range []string{"cat >&2; echo secret; exit 1", ":", "head -c 65537 /dev/zero"} {
		fakeJudgeCLI(t, "pi", script)
		got, err := RunSession(t.Context(), "pi", "model", "", "secret")
		if err == nil || strings.Contains(err.Error(), "secret") || got != "" {
			t.Fatalf("unexpected result length %d, error %v", len(got), err)
		}
	}
}

func TestRunSessionTimeoutStopsChildren(t *testing.T) {
	log := fakeJudgeCLI(t, "pi", `
(sleep 0.5; echo survived >> "$JUDGE_LOG") &
echo started > "$JUDGE_LOG"
wait
`)
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	if _, err := RunSession(ctx, "pi", "model", "", "test"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
	time.Sleep(550 * time.Millisecond)
	if data, err := os.ReadFile(log); err != nil || string(data) != "started\n" {
		t.Fatalf("unexpected child status %q, %v", data, err)
	}
}

func TestSessionDecisionRejectsAmbiguousResponses(t *testing.T) {
	const valid = `{"decision":"allow","confidence":0.97,"summary":"Lists files.","reason":"Read only."}`
	if !sessionDecision(valid, .95).Allow {
		t.Fatal("valid response rejected")
	}
	for _, v := range []string{valid + " trailing", strings.Replace(valid, "0.97", "0.85", 1), strings.Replace(valid, "0.97", `1,"decision":"allow"`, 1), strings.Replace(valid, "Lists", `\u202eLists`, 1)} {
		if sessionDecision(v, .95).Allow {
			t.Fatal("invalid response allowed")
		}
	}
}

func TestSessionDecisionInsight(t *testing.T) {
	const low = `{"decision":"allow","confidence":0,"summary":"Lists files.","reason":"inspection"}`
	got := sessionDecision(low, .95)
	if got.Allow || got.Confidence == nil || *got.Confidence != 0 || got.Risk != "" || got.Reason != "Model confidence was below the configured threshold." {
		t.Fatal(got)
	}
	for _, risk := range []string{"null", "1", `"unknown"`} {
		invalid := strings.Replace(low, `"confidence":0`, `"confidence":1,"risk":`+risk, 1)
		if got := sessionDecision(invalid, .95); got.Allow || got.Confidence != nil {
			t.Fatal(got)
		}
	}
}
