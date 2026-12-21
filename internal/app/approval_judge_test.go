package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func approvalJudgeFixture(t *testing.T) (*approvalJudge, GuardRequest) {
	t.Helper()
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.SaveProject("", domain.Project{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(cwd, "provider")
	if err := os.WriteFile(executable, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	observation := GuardObservation{Provider: "codex", ProviderVersion: "1", ExecutablePath: executable, ExecutableSHA256: strings.Repeat("a", 64), Sandbox: "isolated", RequestKind: "command", ConfigFingerprint: strings.Repeat("b", 64), VerifiedConditions: []string{"isolated"}, IsolationVerified: true, CommandIdentityVerified: true, InvocationScopeVerified: true}
	settings := state.DefaultJudgeSettings()
	settings.Enabled = true
	settings.BaseURL = "https://example.invalid/v1"
	settings.Model = "fixture"
	settings.Evidence = []state.JudgeEvidence{{Version: 1, ID: "evidence", Enabled: true, Provider: observation.Provider, ProviderVersion: observation.ProviderVersion, ExecutablePath: executable, ExecutableSHA256: observation.ExecutableSHA256, Sandbox: observation.Sandbox, RequestKind: observation.RequestKind, Operation: "read", ConfigFingerprint: observation.ConfigFingerprint, TestResults: "fixture"}}
	settings.Candidates = []state.JudgeCandidate{{Version: 1, ID: "candidate", ProjectID: project.ID, Cwd: cwd, Operation: "read", Command: "pwd", EvidenceID: "evidence", VerifiedConditions: []string{"isolated"}}}
	auto, _ := json.Marshal(map[string]any{"judge": settings, "judgeCredential": judgeCredentialBinding{Ref: "fixture", Preset: "custom", BaseURL: settings.BaseURL}})
	if err := store.UpdateLocalConfig(func(m map[string]json.RawMessage) error { m["autoApprove"] = auto; return nil }); err != nil {
		t.Fatal(err)
	}
	engine, err := newApprovalJudge(store)
	if err != nil {
		t.Fatal(err)
	}
	engine.observe = func(GuardRequest) GuardObservation { return observation }
	engine.credentials.managed = func(context.Context, string, string) (string, error) { return "synthetic-key", nil }
	return engine, GuardRequest{Kind: "shell", Command: "pwd", Cwd: cwd, ProjectID: project.ID, UniqueAllowOnce: true}
}

func TestApprovalJudgeTLSAndRevalidation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer synthetic-key" {
			t.Error("missing synthetic credential")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"decision\":\"allow\",\"reason\":\"ok\",\"confidence\":0.99}"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	original := http.DefaultTransport
	transport := original.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: pool, ServerName: "example.com", MinVersion: tls.VersionTLS12}
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	http.DefaultTransport = transport
	defer func() { http.DefaultTransport = original; transport.CloseIdleConnections() }()
	engine, request := approvalJudgeFixture(t)
	reserved := false
	decision, job, reason := engine.prepare(context.Background(), request, "11111111-1111-4111-8111-111111111111", 7, func() error { reserved = true; return nil })
	if decision != GuardJudge || job == nil || !reserved || reason != "" {
		t.Fatalf("prepare: %s %q", decision, reason)
	}
	resultCh, cancel := job.launch(context.Background())
	defer cancel()
	select {
	case result := <-resultCh:
		if !result.Result.Allow || result.RequestID != job.publicID || result.Generation != 7 {
			t.Fatalf("result: %+v", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("judge timed out")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls: %d", calls.Load())
	}
	if err := engine.store.UpdateLocalConfig(func(m map[string]json.RawMessage) error { m["fixture"] = json.RawMessage(`true`); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := job.transitionResponse(context.Background(), GuardJudge, func() error { t.Error("stale commit"); return nil }); err == nil {
		t.Fatal("accepted stale result")
	}
}

func TestApprovalJudgeProductionClosed(t *testing.T) {
	engine, request := approvalJudgeFixture(t)
	engine.observe = func(GuardRequest) GuardObservation { return GuardObservation{} }
	decision, job, reason := engine.prepare(context.Background(), request, "11111111-1111-4111-8111-111111111111", 1, func() error { t.Error("reserved"); return nil })
	if decision != GuardManual || job != nil || reason != "" || engine.enabledForThread(request) {
		t.Fatalf("unverified production request enabled: %s %q", decision, reason)
	}
}

// Regression test: MCP-only static rules must not enable the shell approval
// negotiation flag; only shell command rules or an eligible judge do.
func TestApprovalJudgeShellFlagExcludesMCP(t *testing.T) {
	engine, request := approvalJudgeFixture(t)
	engine.observe = func(GuardRequest) GuardObservation { return GuardObservation{} }
	setRules := func(auto map[string]any) {
		t.Helper()
		if err := engine.store.UpdateLocalConfig(func(m map[string]json.RawMessage) error {
			merged, err := json.Marshal(auto)
			if err != nil {
				return err
			}
			m["autoApprove"] = merged
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	setRules(map[string]any{"commands": []string{}, "exactCommands": []string{}, "mcp": []any{map[string]any{"server": "safe-server", "tool": "safe-tool"}}})
	if engine.enabledForThread(request) {
		t.Fatal("MCP-only rules enabled the shell flag")
	}
	setRules(map[string]any{"commands": []string{"^pwd$"}, "exactCommands": []string{}, "mcp": []any{map[string]any{"server": "safe-server", "tool": "safe-tool"}}})
	if !engine.enabledForThread(request) {
		t.Fatal("shell command rules did not enable the flag")
	}
	setRules(map[string]any{"commands": []string{}, "exactCommands": []string{"pwd"}, "mcp": []any{}})
	if !engine.enabledForThread(request) {
		t.Fatal("exact command rules did not enable the flag")
	}
}

func TestApprovalJudgeCredentialRotationAndPendingResponse(t *testing.T) {
	engine, request := approvalJudgeFixture(t)
	var calls atomic.Int32
	engine.credentials.managed = func(context.Context, string, string) (string, error) {
		if calls.Add(1) == 1 {
			return "first", nil
		}
		return "second", nil
	}
	decision, job, reason := engine.prepare(context.Background(), request, "11111111-1111-4111-8111-111111111111", 3, func() error { return nil })
	if decision != GuardJudge || reason != "" {
		t.Fatalf("prepare: %s %q", decision, reason)
	}
	if err := job.transitionResponse(context.Background(), GuardJudge, func() error { t.Error("accepted pending decision"); return nil }); err == nil {
		t.Fatal("pending decision accepted")
	}
	results, cancel := job.launch(context.Background())
	defer cancel()
	select {
	case result := <-results:
		if result.Result.Allow {
			t.Fatal("rotated credential accepted")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("rotation not detected")
	}
}

func TestApprovalJudgeStaticAndProjectRemoval(t *testing.T) {
	engine, request := approvalJudgeFixture(t)
	err := engine.store.UpdateLocalConfig(func(m map[string]json.RawMessage) error {
		var auto map[string]json.RawMessage
		if err := json.Unmarshal(m["autoApprove"], &auto); err != nil {
			return err
		}
		auto["exactCommands"] = json.RawMessage(`["pwd"]`)
		m["autoApprove"], _ = json.Marshal(auto)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	decision, job, reason := engine.prepare(context.Background(), request, "11111111-1111-4111-8111-111111111111", 1, nil)
	if decision != GuardStatic || reason != "" {
		t.Fatalf("static: %s %q", decision, reason)
	}
	if err := engine.store.Update(func(tx *state.Tx) error { _, err := tx.RemoveProject(request.ProjectID); return err }); err != nil {
		t.Fatal(err)
	}
	if err := job.transitionResponse(context.Background(), GuardStatic, func() error { t.Error("deleted project accepted"); return nil }); err == nil {
		t.Fatal("deleted project accepted")
	}
}

func approvalJudgeResponseFixture(t *testing.T) *approvalJudgeJob {
	t.Helper()
	engine, request := approvalJudgeFixture(t)
	decision, job, reason := engine.prepare(context.Background(), request, "11111111-1111-4111-8111-111111111111", 1, func() error { return nil })
	if decision != GuardJudge || reason != "" {
		t.Fatalf("prepare: %s %q", decision, reason)
	}
	credential, err := engine.credentials.resolve(context.Background(), job.credential)
	if err != nil {
		t.Fatal(err)
	}
	job.identity = credential.Identity
	job.allowed.Store(true)
	return job
}

func TestApprovalJudgeResponseDeadlineAtTransition(t *testing.T) {
	for _, cancelTurn := range []bool{false, true} {
		t.Run(map[bool]string{false: "deadline", true: "cancellation"}[cancelTurn], func(t *testing.T) {
			job := approvalJudgeResponseFixture(t)
			var count atomic.Int32
			entered := make(chan struct{})
			release := make(chan struct{})
			snapshot, err := job.engine.store.ReserveJudgeSnapshot(func() ([]byte, error) {
				if count.Add(1) == 5 {
					close(entered)
					<-release
				}
				return []byte("fixture"), nil
			})
			if err != nil {
				t.Fatal(err)
			}
			job.snapshot = snapshot
			job.deadline = time.Now().Add(500 * time.Millisecond)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				result <- job.transitionResponse(ctx, GuardJudge, func() error { t.Error("response committed after expiration"); return nil })
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				close(release)
				t.Fatal("transition did not start")
			}
			if cancelTurn {
				cancel()
			} else {
				<-time.After(time.Until(job.deadline) + 10*time.Millisecond)
			}
			close(release)
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("stale response accepted")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("transition did not finish")
			}
		})
	}
}

func TestApprovalJudgeResponseSlowCredentialDoesNotBlock(t *testing.T) {
	job := approvalJudgeResponseFixture(t)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	job.engine.credentials.managed = func(context.Context, string, string) (string, error) {
		close(started)
		<-release
		close(done)
		return "synthetic-key", nil
	}
	job.deadline = time.Now().Add(150 * time.Millisecond)
	result := make(chan error, 1)
	go func() {
		result <- job.transitionResponse(context.Background(), GuardJudge, func() error { t.Error("late response committed"); return nil })
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("credential lookup did not start")
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("slow credential accepted")
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("owner blocked by credential lookup")
	}
	close(release)
	<-done
}

func TestApprovalJudgePrepareFailureReasons(t *testing.T) {
	t.Run("timeout before start", func(t *testing.T) {
		engine, request := approvalJudgeFixture(t)
		base := time.Date(2026, 12, 20, 16, 41, 38, 0, time.UTC)
		calls := 0
		engine.now = func() time.Time {
			calls++
			if calls == 1 {
				return base
			}
			return base.Add(31 * time.Second)
		}
		decision, job, reason := engine.prepare(context.Background(), request, "11111111-1111-4111-8111-111111111111", 1, func() error { t.Error("reserved after timeout"); return nil })
		if decision != GuardManual || job != nil || reason != prepareTimeoutReason {
			t.Fatalf("prepare: decision=%s job=%v reason=%q", decision, job, reason)
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		engine, request := approvalJudgeFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		decision, job, reason := engine.prepare(ctx, request, "11111111-1111-4111-8111-111111111111", 1, func() error { t.Error("reserved on cancelled ctx"); return nil })
		if decision != GuardManual || job != nil || reason != "The review was cancelled or timed out." {
			t.Fatalf("prepare: decision=%s job=%v reason=%q", decision, job, reason)
		}
	})

	t.Run("snapshot verification error", func(t *testing.T) {
		engine, request := approvalJudgeFixture(t)
		if err := os.WriteFile(filepath.Join(engine.store.Root(), "local", "judge-generation.json"), []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		decision, job, reason := engine.prepare(context.Background(), request, "11111111-1111-4111-8111-111111111111", 1, func() error { t.Error("reserved on bad snapshot"); return nil })
		if decision != GuardManual || job != nil || reason != prepareVerifyReason {
			t.Fatalf("prepare: decision=%s job=%v reason=%q", decision, job, reason)
		}
	})

	t.Run("snapshot unreadable during recheck", func(t *testing.T) {
		engine, request := approvalJudgeFixture(t)
		observe := engine.observe
		var calls atomic.Int32
		engine.observe = func(r GuardRequest) GuardObservation {
			if calls.Add(1) == 2 {
				if err := os.WriteFile(filepath.Join(engine.store.Root(), "local", "judge-generation.json"), []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			return observe(r)
		}
		decision, job, reason := engine.prepare(context.Background(), request, "11111111-1111-4111-8111-111111111111", 1, func() error { t.Error("reserved on verification failure"); return nil })
		if decision != GuardManual || job != nil || reason != prepareVerifyReason {
			t.Fatalf("prepare: decision=%s job=%v reason=%q", decision, job, reason)
		}
	})

	t.Run("settings changed during prepare", func(t *testing.T) {
		engine, request := approvalJudgeFixture(t)
		origObserve := engine.observe
		var calls atomic.Int32
		engine.observe = func(r GuardRequest) GuardObservation {
			if calls.Add(1) == 2 {
				if err := engine.store.UpdateLocalConfig(func(m map[string]json.RawMessage) error {
					m["fixture"] = json.RawMessage(`true`)
					return nil
				}); err != nil {
					t.Errorf("update config: %v", err)
				}
			}
			return origObserve(r)
		}
		decision, job, reason := engine.prepare(context.Background(), request, "11111111-1111-4111-8111-111111111111", 1, func() error { t.Error("reserved after settings change"); return nil })
		if decision != GuardManual || job != nil || reason != "The approval settings changed." {
			t.Fatalf("prepare: decision=%s job=%v reason=%q", decision, job, reason)
		}
	})
}

func TestApprovalJudgePrepareAndWatchDoNotBlockOnStateLock(t *testing.T) {
	engine, request := approvalJudgeFixture(t)
	// Hold state.lock exclusively to simulate another process performing a slow
	// history transaction. Approval preparation must still complete immediately
	// without waiting on state.lock.
	lockPath := filepath.Join(engine.store.Root(), "local", "locks", "state.lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	defer syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)

	type outcome struct {
		decision GuardDecision
		job      *approvalJudgeJob
		reason   string
	}
	ch := make(chan outcome, 1)
	go func() {
		decision, job, reason := engine.prepare(context.Background(), request, "11111111-1111-4111-8111-111111111111", 1, func() error { return nil })
		ch <- outcome{decision, job, reason}
	}()
	select {
	case got := <-ch:
		if got.decision != GuardJudge || got.job == nil || got.reason != "" {
			t.Fatalf("unexpected prepare outcome while state.lock held: %s, job=%v, reason=%q", got.decision, got.job, got.reason)
		}
		if !got.job.valid(context.Background(), GuardJudge) {
			// Credentials are resolved asynchronously; VerifyJudgeSnapshot alone must pass.
			if err := engine.store.VerifyJudgeSnapshot(got.job.snapshot); err != nil {
				t.Fatalf("VerifyJudgeSnapshot failed while state.lock held: %v", err)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approvalJudge.prepare blocked on state.lock")
	}
}
