package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestApprovalProgressLostOutcomeRequiresIndividualResolution(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	started := startFixture(t, store, id, gen, deadOwner(t))
	const ref = "provider-secret-reference"
	update(t, store, func(tx *Tx) error {
		if err := tx.BeginApproval(id, started.Run.ID, "request1", 1, ref); err != nil {
			return err
		}
		if err := tx.BeginApproval(id, started.Run.ID, "request2", 2, "second-reference"); err != nil {
			return err
		}
		if err := tx.PrepareApprovalResponse(id, started.Run.ID, "request1", 1); err != nil {
			return err
		}
		if err := tx.MarkApprovalResponseSent(id, started.Run.ID, "request1", 1); err != nil {
			return err
		}
		if err := tx.PrepareApprovalResponse(id, started.Run.ID, "request2", 2); err != nil {
			return err
		}
		return tx.MarkApprovalResponseUnknown(id, started.Run.ID, "request2", 2)
	})
	update(t, store, func(tx *Tx) error {
		data, err := os.ReadFile(tx.runPath(id))
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(ref)) {
			t.Fatal("provider reference persisted")
		}
		if err := tx.RecordApprovalOutcome(id, started.Run.ID, "request1", 1, "wrong"); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("wrong correlation: %v", err)
		}
		return tx.SaveOutput(id, started.Run.ID, nil, nil, &End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now())
	})
	update(t, store, func(tx *Tx) error {
		r, err := tx.run(id)
		if err != nil || r == nil {
			t.Fatalf("run lost: %v", err)
		}
		rec, err := tx.CrashRecovery(id)
		if err != nil || rec == nil || rec.Reason != CrashRecoveryApprovalOutcomeUnknown {
			t.Fatalf("recovery: %+v %v", rec, err)
		}
		if err := tx.DismissCrashRecovery(id); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("dismiss: %v", err)
		}
		if err := tx.ResolveApprovalOutcome(id, started.Run.ID, "request1", 1, time.Now()); err != nil {
			return err
		}
		rec, err = tx.CrashRecovery(id)
		if err != nil || rec == nil || rec.Reason != CrashRecoveryApprovalOutcomeUnknown {
			t.Fatalf("second request lost: %+v %v", rec, err)
		}
		return tx.ResolveApprovalOutcome(id, started.Run.ID, "request2", 2, time.Now())
	})
	update(t, store, func(tx *Tx) error {
		r, err := tx.run(id)
		if err != nil || r != nil {
			t.Fatalf("resolved run remains: %+v %v", r, err)
		}
		return tx.Recover(time.Now())
	})
}

func TestApprovalProgressCrashAndCorrelation(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	started := startFixture(t, store, id, gen, deadOwner(t))
	update(t, store, func(tx *Tx) error {
		if err := tx.BeginApproval(id, started.Run.ID, "request1", 1, "ref"); err != nil {
			return err
		}
		if err := tx.PrepareApprovalResponse(id, started.Run.ID, "request1", 1); err != nil {
			return err
		}
		if err := tx.PrepareApprovalResponse(id, started.Run.ID, "request1", 1); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("duplicate response permitted: %v", err)
		}
		return tx.Recover(time.Now())
	})
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.CrashRecovery == nil || thread.CrashRecovery.Reason != CrashRecoveryApprovalOutcomeUnknown {
			t.Fatalf("unexpected recovery: %+v", thread.CrashRecovery)
		}
	})
}

func TestApprovalOwnershipMissingOrCorruptRun(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "corrupt"}[corrupt], func(t *testing.T) {
			store := newTestStore(t)
			id, gen := makeDraft(t, store, "pi")
			started := startFixture(t, store, id, gen, deadOwner(t))
			update(t, store, func(tx *Tx) error {
				if corrupt {
					return os.WriteFile(tx.runPath(id), []byte("{"), 0600)
				}
				return os.Remove(tx.runPath(id))
			})
			update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })
			update(t, store, func(tx *Tx) error {
				rec, err := tx.readCrashRecoveryRaw(id)
				if err != nil || rec == nil || rec.InterruptedTurnID != started.Run.TurnID || rec.Reason != CrashRecoveryApprovalOutcomeUnknown {
					t.Fatalf("recovery: %+v %v", rec, err)
				}
				if err := tx.DismissCrashRecovery(id); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("dismiss: %v", err)
				}
				if err := tx.ResolveApprovalOutcome(id, started.Run.ID, "request1", 1, time.Now()); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("unidentifiable request resolved: %v", err)
				}
				return nil
			})
		})
	}
}

func TestApprovalMatchedOutcomeAllowsCleanup(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	started := startFixture(t, store, id, gen, deadOwner(t))
	update(t, store, func(tx *Tx) error {
		if err := tx.BeginApproval(id, started.Run.ID, "request", 1, "call"); err != nil {
			return err
		}
		if err := tx.PrepareApprovalResponse(id, started.Run.ID, "request", 1); err != nil {
			return err
		}
		if err := tx.MarkApprovalResponseSent(id, started.Run.ID, "request", 1); err != nil {
			return err
		}
		if err := tx.RecordApprovalOutcome(id, started.Run.ID, "request", 1, "call"); err != nil {
			return err
		}
		return tx.SaveOutput(id, started.Run.ID, nil, nil, &End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now())
	})
	update(t, store, func(tx *Tx) error {
		if r, err := tx.run(id); err != nil || r != nil {
			t.Fatalf("run: %+v %v", r, err)
		}
		if owner, err := tx.ownership(id); err != nil || owner != nil {
			t.Fatalf("owner: %+v %v", owner, err)
		}
		if rec, err := tx.readCrashRecoveryRaw(id); err != nil || rec != nil {
			t.Fatalf("recovery: %+v %v", rec, err)
		}
		return tx.Recover(time.Now())
	})
}

func TestApprovalInvalidProgressBlocksFinishedCleanup(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	started := startFixture(t, store, id, gen, deadOwner(t))
	update(t, store, func(tx *Tx) error {
		r, err := tx.run(id)
		if err != nil {
			return err
		}
		r.Approvals = nil
		if err := writeJSON(tx.runPath(id), r, false); err != nil {
			return err
		}
		return tx.SaveOutput(id, started.Run.ID, nil, nil, &End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now())
	})
	update(t, store, func(tx *Tx) error {
		if r, err := tx.run(id); err != nil || r == nil {
			t.Fatalf("run removed: %+v %v", r, err)
		}
		rec, err := tx.readCrashRecoveryRaw(id)
		if err != nil || rec == nil || rec.Reason != CrashRecoveryApprovalOutcomeUnknown {
			t.Fatalf("recovery: %+v %v", rec, err)
		}
		return tx.Recover(time.Now())
	})
}

func TestApprovalPersistenceFailurePreventsResponse(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write a read-only directory")
	}
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	started := startFixture(t, store, id, gen, deadOwner(t))
	effects := 0
	update(t, store, func(tx *Tx) error {
		if err := tx.BeginApproval(id, started.Run.ID, "request", 1, "call"); err != nil {
			return err
		}
		// The existing record remains readable while publication is denied.
		dir := filepath.Dir(tx.runPath(id))
		if err := os.Chmod(dir, 0500); err != nil {
			return err
		}
		err := tx.PrepareApprovalResponse(id, started.Run.ID, "request", 1)
		if restoreErr := os.Chmod(dir, 0700); restoreErr != nil {
			return restoreErr
		}
		if err == nil {
			effects++
		}
		if effects != 0 {
			t.Fatal("response sent after persistence failure")
		}
		progress, err := tx.ApprovalProgressForRun(id, started.Run.ID)
		if err != nil {
			return err
		}
		if progress["request"].State != "judging" {
			t.Fatalf("progress: %+v", progress)
		}
		return nil
	})
}

func TestApprovalCancelledCorrelationReuse(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	started := startFixture(t, store, id, gen, deadOwner(t))
	update(t, store, func(tx *Tx) error {
		if err := tx.BeginApproval(id, started.Run.ID, "old", 1, "call"); err != nil {
			return err
		}
		if err := tx.CancelJudgingApproval(id, started.Run.ID, "old", 1); err != nil {
			return err
		}
		if err := tx.BeginApproval(id, started.Run.ID, "stale", 1, "call"); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("stale generation: %v", err)
		}
		if err := tx.BeginApproval(id, started.Run.ID, "new", 2, "call"); err != nil {
			return err
		}
		if err := tx.RecordApprovalOutcome(id, started.Run.ID, "old", 1, "call"); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("old outcome: %v", err)
		}
		if err := tx.PrepareApprovalResponse(id, started.Run.ID, "new", 2); err != nil {
			return err
		}
		if err := tx.MarkApprovalResponseSent(id, started.Run.ID, "new", 2); err != nil {
			return err
		}
		if err := tx.RecordApprovalOutcome(id, started.Run.ID, "new", 2, "call"); err != nil {
			return err
		}
		if err := tx.RecordApprovalOutcome(id, started.Run.ID, "new", 2, "call"); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("duplicate outcome: %v", err)
		}
		if err := tx.BeginApproval(id, started.Run.ID, "later", 3, "call"); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("reused sent reference: %v", err)
		}
		return nil
	})
}
func TestApprovalUnknownCannotResolveFromLateOutcome(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	started := startFixture(t, store, id, gen, deadOwner(t))
	update(t, store, func(tx *Tx) error {
		if err := tx.BeginApproval(id, started.Run.ID, "request", 1, "call"); err != nil {
			return err
		}
		if err := tx.PrepareApprovalResponse(id, started.Run.ID, "request", 1); err != nil {
			return err
		}
		if err := tx.MarkApprovalResponseUnknown(id, started.Run.ID, "request", 1); err != nil {
			return err
		}
		if err := tx.RecordApprovalOutcome(id, started.Run.ID, "request", 1, "call"); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("late ambiguous outcome: %v", err)
		}
		if err := tx.BeginApproval(id, started.Run.ID, "another", 2, "call"); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("unknown reused: %v", err)
		}
		return nil
	})
}

func TestApprovalRecoveryProjection(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "pi")
	started := startFixture(t, store, id, gen, deadOwner(t))
	update(t, store, func(tx *Tx) error {
		if err := tx.BeginApproval(id, started.Run.ID, "request", 1, "private-reference"); err != nil {
			return err
		}
		if err := tx.PrepareApprovalResponse(id, started.Run.ID, "request", 1); err != nil {
			return err
		}
		return tx.Recover(time.Now())
	})
	if err := store.Read(func(tx *Tx) error {
		r, err := tx.ApprovalRecoveryForThread(id)
		if err != nil {
			return err
		}
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		if r.RunID != started.Run.ID || len(r.Requests) != 1 || r.Requests[0].RequestID != "request" || bytes.Contains(data, []byte("private-reference")) {
			t.Fatalf("projection: %s", data)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
