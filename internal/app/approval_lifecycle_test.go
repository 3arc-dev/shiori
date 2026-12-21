package app

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLifecycleManualInvalidatesLateResult(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	l := newApprovalLifecycle(nil, "thread", "run")
	l.pending["request"] = &lifecycleRequest{generation: 1, reference: "private", phase: "judging", cancel: cancel}
	if !l.manual("request", 1) {
		t.Fatal("manual transition failed")
	}
	if ctx.Err() == nil {
		t.Fatal("judge not cancelled")
	}
	if err := l.allow("request", 1, false, true, func() bool { return true }, func() error { t.Fatal("late response sent"); return nil }); err == nil {
		t.Fatal("late response accepted")
	}
}
func TestLifecycleStopRacesManual(t *testing.T) {
	for i := 0; i < 100; i++ {
		l := newApprovalLifecycle(nil, "thread", "run")
		l.pending["request"] = &lifecycleRequest{generation: 1, reference: "private", phase: "judging"}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); l.stop() }()
		go func() { defer wg.Done(); l.manual("request", 1) }()
		wg.Wait()
		if err := l.allow("request", 1, true, false, func() bool { return true }, func() error { t.Fatal("response after stop"); return nil }); err == nil {
			t.Fatal("stopped lifecycle accepted response")
		}
	}
}

func lifecycleFixture(t *testing.T) (*approvalLifecycle, *approvalJudgeJob, string) {
	t.Helper()
	engine, request := approvalJudgeFixture(t)
	var thread domain.Thread
	var generation uint64
	err := engine.store.Update(func(tx *state.Tx) error {
		var e error
		thread, generation, e = tx.SaveDraft(state.DraftInput{Draft: domain.Draft{Provider: "codex", Prompt: "fixture"}, Cwd: request.Cwd}, time.Now())
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	started, err := StartCLI(engine.store, thread.ID, generation)
	if err != nil {
		t.Fatal(err)
	}
	l := newApprovalLifecycle(engine.store, thread.ID, started.Run.ID)
	id, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	decision, job, reason := engine.prepare(context.Background(), request, id, 1, func() error { return l.reserve(id, "private-provider-reference", 1, nil) })
	if decision != GuardJudge || job == nil || reason != "" {
		t.Fatalf("prepare: %s %q", decision, reason)
	}
	// Mirror the launch flow: the credential identity is bound before any
	// revalidation can compare against it.
	c, err := engine.credentials.resolve(context.Background(), job.credential)
	if err != nil || !c.Refreshable {
		t.Fatalf("fixture credential: %v", err)
	}
	job.identity = c.Identity
	job.allowed.Store(true)
	if !job.valid(context.Background(), GuardJudge) {
		t.Fatal("fixture job invalid immediately")
	}
	return l, job, id
}
func lifecycleProgress(t *testing.T, l *approvalLifecycle, id string) state.ApprovalProgress {
	t.Helper()
	var p state.ApprovalProgress
	if err := l.store.Read(func(tx *state.Tx) error { m, err := tx.ApprovalProgressForRun(l.thread, l.run); p = m[id]; return err }); err != nil {
		t.Fatal(err)
	}
	return p
}
func lifecycleHistory(t *testing.T, l *approvalLifecycle) {
	t.Helper()
	l.audit = func(a lifecycleAudit) error {
		event := state.Event{ID: a.RequestID, Value: domain.Event{"type": "permission", "requestId": a.RequestID, "title": "Model decision", "options": []any{}, "autoApproved": true, "autoApprovedReason": "model", "decision": "allow_once", "reasonCode": a.ReasonCode, "masked": false, "command": a.Command, "model": a.Model, "latencyMs": a.LatencyMS, "timestamp": a.Timestamp, "outcome": a.State}}
		return l.store.Update(func(tx *state.Tx) error {
			return tx.SaveOutput(l.thread, l.run, []state.Event{event}, nil, nil, time.Now())
		})
	}
}
func TestLifecycleJobHistoryAndCompletion(t *testing.T) {
	l, job, id := lifecycleFixture(t)
	lifecycleHistory(t, l)
	var published []string
	l.publish = func(a lifecycleAudit) { published = append(published, a.State) }
	sent := 0
	if err := l.allowJob(context.Background(), id, 1, job, GuardJudge, func() error { sent++; return nil }); err != nil {
		t.Fatal(err)
	}
	if sent != 1 || lifecycleProgress(t, l, id).State != "response_sent" {
		t.Fatal("response not persisted")
	}
	if err := l.completed("unrelated"); err != nil {
		t.Fatal(err)
	}
	if err := l.completed("private-provider-reference"); err != nil {
		t.Fatal(err)
	}
	if lifecycleProgress(t, l, id).State != "completed" || !reflect.DeepEqual(published, []string{"decision_recorded", "response_sent", "completed"}) {
		t.Fatalf("publication: %v", published)
	}
	var thread domain.Thread
	if err := l.store.Read(func(tx *state.Tx) error { var e error; thread, e = tx.Get(l.thread, nil); return e }); err != nil {
		t.Fatal(err)
	}
	events := thread.Turns[0].Events
	found := false
	for _, event := range events {
		if event["requestId"] == id {
			found = true
			if event["outcome"] != "completed" || event["model"] != "redacted" || event["command"] != "pwd" || event["decision"] != "allow_once" || event["reasonCode"] != "allowed" || event["masked"] != false {
				t.Fatalf("audit: %#v", event)
			}
		}
	}
	if !found {
		t.Fatal("missing audit")
	}
}
func TestLifecyclePreSendFallback(t *testing.T) {
	l, job, id := lifecycleFixture(t)
	lifecycleHistory(t, l)
	if err := l.store.UpdateLocalConfig(func(m map[string]json.RawMessage) error { m["fixture"] = json.RawMessage(`true`); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := l.allowJob(context.Background(), id, 1, job, GuardJudge, func() error { t.Fatal("sent stale decision"); return nil }); err == nil {
		t.Fatal("stale job accepted")
	}
	if lifecycleProgress(t, l, id).State != "judging" || l.pending[id].phase != "manual" {
		t.Fatal("did not restore manual state")
	}
	if err := l.allow(id, 1, true, false, func() bool { return true }, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
}
func TestLifecycleAmbiguousSendAndStop(t *testing.T) {
	l, job, id := lifecycleFixture(t)
	lifecycleHistory(t, l)
	sends := 0
	if err := l.allowJob(context.Background(), id, 1, job, GuardJudge, func() error { sends++; return errors.New("transport") }); err == nil {
		t.Fatal("send error lost")
	}
	if lifecycleProgress(t, l, id).State != "outcome_unknown" {
		t.Fatal("ambiguous response not retained")
	}
	_ = l.allowJob(context.Background(), id, 1, job, GuardJudge, func() error { sends++; return nil })
	if sends != 1 {
		t.Fatal("response retried")
	}
}
func TestLifecycleAuditFailureAfterPublication(t *testing.T) {
	l, job, id := lifecycleFixture(t)
	lifecycleHistory(t, l)
	save := l.audit
	published := false
	l.audit = func(a lifecycleAudit) error {
		if err := save(a); err != nil {
			return err
		}
		return errors.New("directory sync failed")
	}
	l.publish = func(lifecycleAudit) { published = true }
	if err := l.allowJob(context.Background(), id, 1, job, GuardJudge, func() error { t.Fatal("sent after failed audit"); return nil }); err == nil {
		t.Fatal("missing audit error")
	}
	if published || lifecycleProgress(t, l, id).State != "resolving" {
		t.Fatal("failed audit was published or state cleared")
	}
}
func TestLifecycleStopCancelsOnlyUnsent(t *testing.T) {
	l, job, id := lifecycleFixture(t)
	lifecycleHistory(t, l)
	if err := l.allowJob(context.Background(), id, 1, job, GuardJudge, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	next, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	if err := l.reserve(next, "second-reference", 2, nil); err != nil {
		t.Fatal(err)
	}
	if err := l.stop(); err != nil {
		t.Fatal(err)
	}
	if lifecycleProgress(t, l, id).State != "response_sent" || lifecycleProgress(t, l, next).State != "cancelled" {
		t.Fatal("incorrect stop states")
	}
}

func TestLifecycleDurablePrepareFailure(t *testing.T) {
	l, job, id := lifecycleFixture(t)
	lifecycleHistory(t, l)
	published := false
	l.publish = func(lifecycleAudit) { published = true }
	path := filepath.Join(l.store.Root(), "local", "active-runs", l.thread+".json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := l.allowJob(context.Background(), id, 1, job, GuardJudge, func() error { t.Fatal("sent without durable reservation"); return nil }); err == nil {
		t.Fatal("missing error")
	}
	if published || !l.stopped {
		t.Fatal("failed prepare did not stop")
	}
}
func TestLifecycleDurableAfterSendFailure(t *testing.T) {
	l, job, id := lifecycleFixture(t)
	lifecycleHistory(t, l)
	path := filepath.Join(l.store.Root(), "local", "active-runs", l.thread+".json")
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sends := 0
	err = l.allowJob(context.Background(), id, 1, job, GuardJudge, func() error { sends++; return os.Remove(path) })
	if err == nil || sends != 1 || !l.stopped {
		t.Fatal("failed sent-state persistence accepted")
	}
	if err := os.WriteFile(path, saved, 0600); err != nil {
		t.Fatal(err)
	}
	if lifecycleProgress(t, l, id).State != "resolving" {
		t.Fatal("unresolved response lost")
	}
	_ = l.allowJob(context.Background(), id, 1, job, GuardJudge, func() error { sends++; return nil })
	if sends != 1 {
		t.Fatal("resent")
	}
}
func TestLifecycleManualRacesJudge(t *testing.T) {
	l, job, id := lifecycleFixture(t)
	lifecycleHistory(t, l)
	var wg sync.WaitGroup
	wg.Add(2)
	var sends atomic.Int32
	go func() { defer wg.Done(); l.manual(id, 1) }()
	go func() {
		defer wg.Done()
		_ = l.allowJob(context.Background(), id, 1, job, GuardJudge, func() error { sends.Add(1); return nil })
	}()
	wg.Wait()
	if sends.Load() > 1 {
		t.Fatal("duplicate response")
	}
	if sends.Load() == 0 && l.pending[id].phase != "manual" {
		t.Fatal("lost manual request")
	}
}
