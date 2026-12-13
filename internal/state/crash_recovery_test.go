package state

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func TestUnknownApprovalOutcomeBlocksRecovery(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	first := startFixture(t, store, id, gen, deadOwner(t))
	update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })
	update(t, store, func(tx *Tx) error {
		rec, err := tx.crashRecovery(id)
		if err != nil {
			return err
		}
		rec.Status = domain.CrashRecoveryStatusManualRequired
		rec.Reason = CrashRecoveryApprovalOutcomeUnknown
		return tx.saveCrashRecovery(id, *rec)
	})
	update(t, store, func(tx *Tx) error {
		if err := tx.DismissCrashRecovery(id); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("dismiss: %v", err)
		}
		for _, auto := range []bool{false, true} {
			if _, err := tx.StartCrashResume(id, first.Run.TurnID, auto, testOwner, time.Now()); !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("resume auto=%v: %v", auto, err)
			}
		}
		return nil
	})
}

func deadOwner(t *testing.T) runner.Identity {
	t.Helper()
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	owner.StartedAt += "-dead"
	return owner
}

func TestCrashRecoveryPendingAndAutoResumeComplete(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	first := startFixture(t, store, id, gen, deadOwner(t))

	update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })

	var pending []string
	if err := store.Read(func(tx *Tx) error {
		var err error
		pending, err = tx.PendingCrashRecoveries()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0] != id {
		t.Fatalf("pending = %v, want [%s]", pending, id)
	}
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.Status != "stopped" || thread.CrashRecovery == nil {
			t.Fatalf("expected stopped thread with crashRecovery: %+v", thread)
		}
		if thread.CrashRecovery.Status != domain.CrashRecoveryStatusPending ||
			thread.CrashRecovery.OriginTurnID != first.Run.TurnID ||
			thread.CrashRecovery.InterruptedTurnID != first.Run.TurnID ||
			thread.CrashRecovery.Attempts != 0 ||
			thread.CrashRecovery.MaxAttempts != DefaultCrashAutoResumeLimit {
			t.Fatalf("unexpected crashRecovery: %+v", thread.CrashRecovery)
		}
	})

	// Preserve a newer unsent user draft across auto-resume.
	update(t, store, func(tx *Tx) error {
		_, _, err := tx.SaveUIDraft(DraftInput{ID: id, Draft: domain.Draft{Provider: "pi", Prompt: "user unsent draft"}}, time.Now())
		return err
	})

	var resumed Started
	update(t, store, func(tx *Tx) error {
		var err error
		resumed, err = tx.StartCrashResume(id, first.Run.TurnID, true, testOwner, time.Now())
		return err
	})
	if resumed.Thread.CrashRecovery == nil ||
		resumed.Thread.CrashRecovery.Status != domain.CrashRecoveryStatusResuming ||
		resumed.Thread.CrashRecovery.Attempts != 1 ||
		resumed.Thread.CrashRecovery.ResumeTurnID != resumed.Run.TurnID {
		t.Fatalf("unexpected resuming state: %+v", resumed.Thread.CrashRecovery)
	}
	if resumed.Thread.Draft == nil || resumed.Thread.Draft.Prompt != "user unsent draft" {
		t.Fatalf("unsent user draft was lost: %+v", resumed.Thread.Draft)
	}

	update(t, store, func(tx *Tx) error {
		return tx.SaveOutput(id, resumed.Run.ID, nil, nil, &End{TurnID: resumed.Run.TurnID, Status: "completed"}, time.Now())
	})
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.Status != "idle" || thread.CrashRecovery != nil {
			t.Fatalf("crashRecovery should clear after completion: %+v", thread)
		}
	})
}

func TestCrashRecoveryWaitingPermissionRequiresManual(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "codex")
	first := startFixture(t, store, id, gen, deadOwner(t))
	perm := Event{"perm", domain.Event{
		"type": "permission", "requestId": "req-1", "title": "Approval",
		"options": []any{map[string]any{"optionId": "accept", "name": "Allow"}},
	}}
	update(t, store, func(tx *Tx) error {
		return tx.SaveOutput(id, first.Run.ID, []Event{perm}, nil, nil, time.Now())
	})

	update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })

	var pending []string
	if err := store.Read(func(tx *Tx) error {
		var err error
		pending, err = tx.PendingCrashRecoveries()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("waiting_permission crash should not auto-resume: %v", pending)
	}
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.CrashRecovery == nil || thread.CrashRecovery.Status != domain.CrashRecoveryStatusManualRequired ||
			thread.CrashRecovery.Reason != "waiting_permission" {
			t.Fatalf("expected manual_required waiting_permission: %+v", thread.CrashRecovery)
		}
	})
}

func TestCrashRecoveryHitsRetryLimitAndManualResumeClears(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	dead := deadOwner(t)
	first := startFixture(t, store, id, gen, dead)

	// Crash #1 -> pending (attempts 0)
	update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })

	// Auto-resume #1 -> crash #2 -> pending (attempts 1)
	var r1 Started
	update(t, store, func(tx *Tx) error {
		var err error
		r1, err = tx.StartCrashResume(id, first.Run.TurnID, true, dead, time.Now())
		return err
	})
	update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.CrashRecovery == nil || thread.CrashRecovery.Status != domain.CrashRecoveryStatusPending ||
			thread.CrashRecovery.Attempts != 1 || thread.CrashRecovery.OriginTurnID != first.Run.TurnID ||
			thread.CrashRecovery.InterruptedTurnID != r1.Run.TurnID {
			t.Fatalf("unexpected state after crash #2: %+v", thread.CrashRecovery)
		}
	})

	// Auto-resume #2 -> crash #3 -> manual_required (retry_limit)
	var r2 Started
	update(t, store, func(tx *Tx) error {
		var err error
		r2, err = tx.StartCrashResume(id, r1.Run.TurnID, true, dead, time.Now())
		return err
	})
	update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.CrashRecovery == nil || thread.CrashRecovery.Status != domain.CrashRecoveryStatusManualRequired ||
			thread.CrashRecovery.Reason != "retry_limit" || thread.CrashRecovery.Attempts != DefaultCrashAutoResumeLimit ||
			thread.CrashRecovery.InterruptedTurnID != r2.Run.TurnID {
			t.Fatalf("expected manual_required retry_limit after crash #3: %+v", thread.CrashRecovery)
		}
	})

	// Auto-resume is now rejected.
	if err := store.Update(func(tx *Tx) error {
		_, err := tx.StartCrashResume(id, r2.Run.TurnID, true, testOwner, time.Now())
		return err
	}); err == nil {
		t.Fatal("auto-resume should be rejected after hitting retry limit")
	}

	// Manual one-click resume succeeds and clears crashRecovery.
	var manual Started
	update(t, store, func(tx *Tx) error {
		var err error
		manual, err = tx.StartCrashResume(id, r2.Run.TurnID, false, testOwner, time.Now())
		return err
	})
	if manual.Thread.CrashRecovery != nil {
		t.Fatalf("manual resume should clear crashRecovery: %+v", manual.Thread.CrashRecovery)
	}
}

func TestCrashRecoveryAutoResumeErrorFallsBackToManual(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	first := startFixture(t, store, id, gen, deadOwner(t))
	update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })

	var resumed Started
	update(t, store, func(tx *Tx) error {
		var err error
		resumed, err = tx.StartCrashResume(id, first.Run.TurnID, true, testOwner, time.Now())
		return err
	})
	msg := "resume session failed"
	update(t, store, func(tx *Tx) error {
		return tx.SaveOutput(id, resumed.Run.ID, nil, nil, &End{
			TurnID: resumed.Run.TurnID, Status: "error", ExitCode: 1, ErrorKind: domain.ErrorKindProviderError, Error: &msg,
		}, time.Now())
	})
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.Status != "error" || thread.CrashRecovery == nil ||
			thread.CrashRecovery.Status != domain.CrashRecoveryStatusManualRequired ||
			thread.CrashRecovery.Reason != "resume_failed" ||
			thread.CrashRecovery.InterruptedTurnID != resumed.Run.TurnID ||
			thread.CrashRecovery.Error != msg {
			t.Fatalf("expected manual_required after auto-resume error: %+v", thread.CrashRecovery)
		}
	})

	// Manual resume from the error turn works.
	update(t, store, func(tx *Tx) error {
		_, err := tx.StartCrashResume(id, resumed.Run.TurnID, false, testOwner, time.Now())
		return err
	})
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.CrashRecovery != nil {
			t.Fatalf("manual resume should clear crashRecovery: %+v", thread.CrashRecovery)
		}
	})
}

func TestCrashRecoveryClearedByDismissAndArchive(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	_ = startFixture(t, store, id, gen, deadOwner(t))
	update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })

	update(t, store, func(tx *Tx) error { return tx.DismissCrashRecovery(id) })
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.CrashRecovery != nil {
			t.Fatalf("dismiss did not clear crashRecovery: %+v", thread.CrashRecovery)
		}
	})

	// Re-create a crash record and verify archive clears it.
	update(t, store, func(tx *Tx) error {
		_, nextGen, err := tx.SaveUIDraft(DraftInput{ID: id, Draft: domain.Draft{Provider: "pi", Prompt: "second"}}, time.Now())
		if err != nil {
			return err
		}
		_, err = tx.StartUI(id, nextGen, deadOwner(t), time.Now())
		return err
	})
	update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })
	update(t, store, func(tx *Tx) error { return tx.SetArchive(id, true, time.Now()) })
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.CrashRecovery != nil {
			t.Fatalf("archive did not clear crashRecovery: %+v", thread.CrashRecovery)
		}
	})
}
