package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func approvalOwnerFixture(t *testing.T) *approvalOwner {
	t.Helper()
	engine, request := approvalJudgeFixture(t)
	var thread domain.Thread
	var gen uint64
	err := engine.store.Update(func(tx *state.Tx) error {
		var err error
		thread, gen, err = tx.SaveDraft(state.DraftInput{Draft: domain.Draft{Provider: "codex", Prompt: "fixture"}, Cwd: request.Cwd}, time.Now())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	started, err := StartCLI(engine.store, thread.ID, gen)
	if err != nil {
		t.Fatal(err)
	}
	owner := newApprovalOwner(engine.store, started)
	owner.engine = engine
	t.Cleanup(owner.stop)
	return owner
}
func TestApprovalOwnerManualLifecycle(t *testing.T) {
	o := approvalOwnerFixture(t)
	id := "11111111-1111-4111-8111-111111111111"
	wait, err := o.begin(context.Background(), id, "item-a", domain.Event{"command": "unsupported"}, true)
	if err != nil || wait {
		t.Fatalf("begin: %v %v", wait, err)
	}
	if err := o.completed("item-a"); err != nil {
		t.Fatal(err)
	}
	if err := o.answer(context.Background(), id, "wrong", func() error { t.Fatal("wrong reference"); return nil }); err == nil {
		t.Fatal("accepted wrong reference")
	}
	sent := 0
	if err := o.answer(context.Background(), id, "item-a", func() error { sent++; return nil }); err != nil {
		t.Fatal(err)
	}
	if sent != 1 {
		t.Fatalf("sent %d", sent)
	}
	if err := o.completed("unrelated"); err != nil {
		t.Fatal(err)
	}
	if err := o.completed("item-a"); err != nil {
		t.Fatal(err)
	}
}

// Regression test: durable reservation monotonicity must not block manual
// answers for requests that never entered judging, including reverse order.
func TestApprovalOwnerManualAnswersInReverseOrder(t *testing.T) {
	o := approvalOwnerFixture(t)
	requests := []struct{ id, reference string }{
		{"11111111-1111-4111-8111-111111111111", "item-a"},
		{"22222222-2222-4222-8222-222222222222", "item-b"},
		{"33333333-3333-4333-8333-333333333333", "item-c"},
	}
	for _, req := range requests {
		if _, err := o.begin(context.Background(), req.id, req.reference, domain.Event{"command": "unsupported"}, true); err != nil {
			t.Fatalf("begin %s: %v", req.reference, err)
		}
	}
	// A judged request whose generation is older than later reservations ends
	// up manual too; its answer must stay valid after the newer ones reserved.
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := o.begin(ctx, "44444444-4444-4444-8444-444444444444", "item-d", domain.Event{"command": "pwd"}, true); err != nil {
		t.Fatalf("begin judged: %v", err)
	}
	cancel()
	result := <-o.results
	approved, err := o.finish(context.Background(), &result, func() error { t.Fatal("judged result sent"); return nil })
	if err != nil || approved {
		t.Fatalf("judged manual fallback: %v %v", approved, err)
	}
	// Answer in reverse order: newest request first, judged one last.
	for i := len(requests) - 1; i >= 0; i-- {
		req := requests[i]
		sent := 0
		if err := o.answer(context.Background(), req.id, req.reference, func() error { sent++; return nil }); err != nil || sent != 1 {
			t.Fatalf("answer %s: err=%v sent=%d", req.reference, err, sent)
		}
	}
	sent := 0
	if err := o.answer(context.Background(), "44444444-4444-4444-8444-444444444444", "item-d", func() error { sent++; return nil }); err != nil || sent != 1 {
		t.Fatalf("answer judged manual: err=%v sent=%d", err, sent)
	}
	// A answered request cannot be answered twice.
	if err := o.answer(context.Background(), requests[0].id, requests[0].reference, func() error { sent++; return nil }); err == nil || sent != 1 {
		t.Fatalf("duplicate answer accepted: err=%v sent=%d", err, sent)
	}
	for _, req := range append(requests, struct{ id, reference string }{"44444444-4444-4444-8444-444444444444", "item-d"}) {
		if err := o.completed(req.reference); err != nil {
			t.Fatalf("complete %s: %v", req.reference, err)
		}
	}
}

func TestApprovalOwnerLateAndStop(t *testing.T) {
	o := approvalOwnerFixture(t)
	id := "11111111-1111-4111-8111-111111111111"
	wait, err := o.begin(context.Background(), id, "item-a", domain.Event{"command": "pwd"}, true)
	if err != nil || !wait {
		t.Fatalf("begin: %v %v", wait, err)
	}
	generation := o.pending[id].generation
	if err := o.cancel(id); err != nil {
		t.Fatal(err)
	}
	approved, err := o.finish(context.Background(), &approvalJudgeCompletion{RequestID: id, Generation: generation}, func() error { t.Fatal("late send"); return nil })
	if err != nil || !approved {
		t.Fatalf("late: %v %v", approved, err)
	}
	o.stop()
	if _, err := o.begin(context.Background(), id, "item-b", domain.Event{"command": "pwd"}, true); !errors.Is(err, errApprovalStopped) {
		t.Fatalf("after stop: %v", err)
	}
}
func TestApprovalOwnerPrepareDoesNotResolveCredential(t *testing.T) {
	o := approvalOwnerFixture(t)
	called := make(chan struct{})
	o.engine.credentials.managed = func(ctx context.Context, _, _ string) (string, error) {
		close(called)
		<-ctx.Done()
		return "", ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wait, err := o.begin(ctx, "11111111-1111-4111-8111-111111111111", "item-a", domain.Event{"command": "pwd"}, true)
	if err != nil || !wait {
		t.Fatalf("begin: %v %v", wait, err)
	}
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("credential lookup not launched")
	}
	cancel()
	select {
	case result := <-o.results:
		approved, err := o.finish(context.Background(), &result, func() error { t.Fatal("unexpected send"); return nil })
		if err != nil || approved {
			t.Fatalf("finish %v %v", approved, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lookup did not cancel")
	}
}
