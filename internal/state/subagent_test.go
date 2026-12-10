package state

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func subagentFixture(id string) SubagentRecord {
	return SubagentRecord{Version: 1, ChildID: id, ParentID: "parent", ParentTurnID: "turn", FirstTurnID: "first-turn", RequestID: "request", RequestHash: strings.Repeat("ab", 32), Status: "reserved", CreatedAt: domain.Timestamp(time.Now()), Reserver: testOwner}
}

func TestSubagentRecords(t *testing.T) {
	s := newTestStore(t)
	record := subagentFixture("child")
	update(t, s, func(tx *Tx) error { return tx.createSubagent(record) })
	update(t, s, func(tx *Tx) error {
		if err := tx.createSubagent(record); !errors.Is(err, os.ErrExist) {
			t.Fatalf("duplicate reservation: %v", err)
		}
		changed := record
		changed.ParentTurnID = "another-turn"
		if _, err := tx.ResolveSubagent(changed, "launch failed"); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("changed reservation accepted: %v", err)
		}
		_, err := tx.ResolveSubagent(record, "launch failed")
		return err
	})
	record.Status, record.Failure = "failed", "launch failed"
	if err := s.Read(func(tx *Tx) error {
		got, err := tx.subagent(record.ChildID)
		if err != nil || got == nil || *got != record {
			t.Fatalf("record = %+v, err = %v", got, err)
		}
		children, err := tx.subagents(record.ParentID)
		if err != nil || len(children) != 1 || children[0] != record {
			t.Fatalf("children = %+v, err = %v", children, err)
		}
		if err := tx.createSubagent(subagentFixture("other")); !errors.Is(err, domain.ErrReadOnly) {
			t.Fatalf("write under read lock: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSubagentValidation(t *testing.T) {
	for _, mutate := range []func(*SubagentRecord){
		func(r *SubagentRecord) { r.ParentTurnID = "../invalid" },
		func(r *SubagentRecord) { r.Reserver.PID = 0 },
		func(r *SubagentRecord) { r.RequestHash = "bad" },
		func(r *SubagentRecord) { r.FirstTurnID = "../invalid" },
	} {
		s := newTestStore(t)
		record := subagentFixture("child")
		mutate(&record)
		update(t, s, func(tx *Tx) error {
			if err := tx.createSubagent(record); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("invalid record accepted for writing: %v", err)
			}
			return writeJSON(tx.subagentPath(record.ChildID), record, false)
		})
		if err := s.Read(func(tx *Tx) error {
			_, err := tx.subagent(record.ChildID)
			return err
		}); err == nil {
			t.Fatal("invalid record accepted for reading")
		}
	}
}

func TestSubagentConfirmedFailureReleasesSlotAndIsIdempotent(t *testing.T) {
	s := newTestStore(t)
	parentID, generation := makeDraft(t, s, "codex")
	reserver, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error {
		now := time.Now()
		parent, err := tx.StartCLI(parentID, generation, testOwner, now)
		if err != nil {
			return err
		}
		reserve := func(requestID string) (SubagentRecord, uint64, error) {
			return tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: requestID}, reserver, now)
		}
		first, _, err := reserve("first")
		if err != nil {
			return err
		}
		for _, id := range []string{"second", "third", "fourth"} {
			if _, _, err := reserve(id); err != nil {
				return err
			}
		}
		if _, _, err := reserve("fifth"); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("fifth reservation accepted: %v", err)
		}
		if _, err := tx.ResolveSubagent(first, "worker executable missing"); err != nil {
			return err
		}
		retry, retryGeneration, err := reserve("first")
		if err != nil || retryGeneration != 0 || retry.ChildID != first.ChildID || retry.Status != "failed" || retry.Failure != "worker executable missing" {
			t.Fatalf("retry = %+v generation=%d err=%v", retry, retryGeneration, err)
		}
		_, _, err = reserve("fifth")
		return err
	})
}

func TestSubagentConcurrentReservationsAreBoundAndIdempotent(t *testing.T) {
	s := newTestStore(t)
	parentID, generation := makeDraft(t, s, "codex")
	parent := startFixture(t, s, parentID, generation, testOwner)
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		record SubagentRecord
		err    error
	}
	results := make(chan result, 5)
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var record SubagentRecord
			err := s.Update(func(tx *Tx) error {
				var err error
				record, _, err = tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: fmt.Sprintf("request-%d", i)}, owner, time.Now())
				return err
			})
			results <- result{record, err}
		}(i)
	}
	wg.Wait()
	close(results)
	var accepted []SubagentRecord
	for got := range results {
		if got.err == nil {
			accepted = append(accepted, got.record)
		}
	}
	if len(accepted) != 4 {
		t.Fatalf("accepted %d reservations, want 4", len(accepted))
	}
	if len(accepted) == 0 {
		t.Fatal("no accepted reservation")
	}
	retryRequest := accepted[0].RequestID
	var retry SubagentRecord
	if err := s.Update(func(tx *Tx) error {
		var err error
		retry, _, err = tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: retryRequest}, owner, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, record := range accepted {
		if record.RequestID == retryRequest {
			found = retry.ChildID == record.ChildID
		}
	}
	if !found {
		t.Fatalf("retry returned a different child: %+v", retry)
	}
}

func TestSubagentReservationRejectsCorruptDirectoryAndReleasesAfterOwnerExit(t *testing.T) {
	s := newTestStore(t)
	parentID, generation := makeDraft(t, s, "codex")
	parent := startFixture(t, s, parentID, generation, testOwner)
	live, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.Root(), "local", "subagents", "corrupt.json")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(tx *Tx) error {
		_, _, err := tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: "one"}, live, time.Now())
		return err
	}); err == nil {
		t.Fatal("reservation accepted with corrupt record directory")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	reserver := exec.Command("/bin/sleep", "30")
	if err := reserver.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if reserver.ProcessState == nil {
			reserver.Process.Kill()
			reserver.Wait()
		}
	}()
	exiting, err := runner.Identify(reserver.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	var first SubagentRecord
	update(t, s, func(tx *Tx) error {
		var err error
		first, _, err = tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: "one"}, exiting, time.Now())
		if err != nil {
			return err
		}
		for _, requestID := range []string{"two", "three", "four"} {
			if _, _, err := tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: requestID}, live, time.Now()); err != nil {
				return err
			}
		}
		_, _, err = tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: "five"}, live, time.Now())
		if !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("fifth accepted before owner exit: %v", err)
		}
		return nil
	})
	if err := reserver.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = reserver.Wait()
	update(t, s, func(tx *Tx) error {
		if _, _, err := tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: "five"}, live, time.Now()); err != nil {
			return err
		}
		record, err := tx.subagent(first.ChildID)
		if err != nil {
			return err
		}
		if record.Status != "failed" || !strings.Contains(record.Failure, "The process that reserved the subsession exited") {
			t.Fatalf("owner exit not persisted: %+v", record)
		}
		retry, gen, err := tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: "one"}, live, time.Now())
		if err != nil || gen != 0 || retry != *record {
			t.Fatalf("failed retry: %+v %d %v", retry, gen, err)
		}
		return nil
	})
}

func TestSubagentRejectsGrandchildAndMismatchedFirstHistoryID(t *testing.T) {
	s := newTestStore(t)
	parentID, generation := makeDraft(t, s, "codex")
	parent := startFixture(t, s, parentID, generation, testOwner)
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var reservation SubagentRecord
	var child Started
	update(t, s, func(tx *Tx) error {
		var err error
		reservation, generation, err = tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "child", RequestID: "child"}, owner, time.Now())
		if err != nil {
			return err
		}
		child, err = tx.StartSubagent(reservation, generation, owner, time.Now())
		return err
	})
	if err := s.Update(func(tx *Tx) error {
		_, _, err := tx.ReserveSubagent(child.Thread.ID, child.Run.ID, SubagentRequest{Prompt: "grandchild", RequestID: "grandchild"}, owner, time.Now())
		return err
	}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("grandchild accepted: %v", err)
	}
	var mismatch SubagentRecord
	update(t, s, func(tx *Tx) error {
		var err error
		mismatch, generation, err = tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "mismatch", RequestID: "mismatch"}, owner, time.Now())
		if err != nil {
			return err
		}
		if err := writeJSON(tx.subagentPath(mismatch.ChildID), mismatch, false); err != nil {
			return err
		}
		_, err = tx.startRunWithTurnID(mismatch.ChildID, generation, owner, time.Now(), "wrong-first-turn")
		return err
	})
	if err := s.Update(func(tx *Tx) error { return tx.Recover(time.Now()) }); err != nil {
		t.Fatal(err)
	}
	if err := s.Read(func(tx *Tx) error {
		got, err := tx.subagent(mismatch.ChildID)
		if err != nil {
			return err
		}
		if got.Status != "reserved" {
			t.Fatalf("mismatched history changed status: %+v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSubagentStartAndRecoveryMatchReservedTurn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		useWorker bool
		runOnly   bool
		unstarted bool
	}{
		{name: "matching worker turn", useWorker: true},
		{name: "unrelated turn"},
		{name: "run record without history", runOnly: true},
		{name: "parent exits before worker starts", unstarted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t)
			parentID, generation := makeDraft(t, s, "codex")
			reserver, err := runner.Identify(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}
			var record SubagentRecord
			update(t, s, func(tx *Tx) error {
				now := time.Now()
				parent, err := tx.StartCLI(parentID, generation, testOwner, now)
				if err != nil {
					return err
				}
				var gen uint64
				record, gen, err = tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: "first"}, reserver, now)
				if err != nil {
					return err
				}
				for _, start := range []func(string, uint64, runner.Identity, time.Time) (Started, error){tx.StartCLI, tx.StartUI} {
					if _, err := start(record.ChildID, gen, testOwner, now); !errors.Is(err, domain.ErrConflict) {
						t.Fatalf("manual initial start: %v", err)
					}
				}
				if err := tx.SetPermissionMode(record.ChildID, "sandbox_danger_full_access"); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("manual mode change: %v", err)
				}
				if tc.useWorker {
					started, err := tx.StartSubagent(record, gen, reserver, now)
					if err != nil || started.Run.TurnID != record.FirstTurnID || started.Thread.Turns[0].ID != record.FirstTurnID {
						t.Fatalf("started = %+v, err = %v", started, err)
					}
					// Recreate interruption after writing history and before updating the link.
					if err := writeJSON(tx.subagentPath(record.ChildID), record, false); err != nil {
						return err
					}
				} else if tc.runOnly {
					returnRunID, err := domain.NewID()
					if err != nil {
						return err
					}
					if err := writeJSON(tx.runPath(record.ChildID), Run{ID: returnRunID, TurnID: record.FirstTurnID, Cwd: parent.Thread.Cwd, Owner: reserver}, true); err != nil {
						return err
					}
				} else if !tc.unstarted {
					if _, err := tx.startRunWithTurnID(record.ChildID, gen, reserver, now, "unrelated-turn"); err != nil {
						return err
					}
				}
				return tx.SaveOutput(parentID, parent.Run.ID, nil, nil, &End{TurnID: parent.Run.TurnID, Status: "completed"}, now)
			})
			update(t, s, func(tx *Tx) error {
				if err := tx.Recover(time.Now()); err != nil {
					return err
				}
				got, err := tx.subagent(record.ChildID)
				if err != nil {
					return err
				}
				if tc.useWorker {
					if got.Status != "started" || got.FirstTurnID != record.FirstTurnID {
						t.Fatalf("recovered %+v", got)
					}
				} else if tc.runOnly || tc.unstarted {
					if got.Status != "failed" || !strings.Contains(got.Failure, "The parent turn") {
						t.Fatalf("unstarted reservation: %+v", got)
					}
				} else if got.Status != "reserved" || len(tx.Diagnostics) != 1 || tx.Diagnostics[0].Kind != "subagent" {
					t.Fatalf("mismatched record = %+v, diagnostics = %+v", got, tx.Diagnostics)
				}
				return nil
			})
		})
	}
}

func TestSubagentListSkipsCorruptionAndOrdersByTime(t *testing.T) {
	s := newTestStore(t)
	if err := s.Read(func(tx *Tx) error {
		children, err := tx.subagents("parent")
		if err != nil || len(children) != 0 {
			t.Fatalf("empty list: %v, %v", children, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	early, late := subagentFixture("early"), subagentFixture("late")
	early.CreatedAt, late.CreatedAt = "2026-01-01T01:00:00+01:00", "2026-01-01T00:00:01Z"
	other := subagentFixture("other")
	other.ParentID = "other-parent"
	update(t, s, func(tx *Tx) error {
		for _, record := range []SubagentRecord{late, early, other} {
			if err := tx.createSubagent(record); err != nil {
				return err
			}
		}
		return writeJSON(tx.subagentPath("broken"), map[string]string{"invalid": "record"}, false)
	})
	if err := os.Mkdir(filepath.Join(s.Root(), "local", "subagents", "directory.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Read(func(tx *Tx) error {
		grouped, err := tx.subagentsByParent()
		if err != nil {
			return err
		}
		if len(grouped["parent"]) != 2 || grouped["parent"][0].ChildID != "early" || grouped["parent"][1].ChildID != "late" || len(grouped["other-parent"]) != 1 {
			t.Fatalf("grouped: %+v", grouped)
		}
		if len(tx.Diagnostics) != 2 || tx.Diagnostics[0].Kind != "subagent" || tx.Diagnostics[1].Kind != "subagent" {
			t.Fatalf("diagnostics: %+v", tx.Diagnostics)
		}
		if _, err := tx.subagent("broken"); err == nil {
			t.Fatal("corrupt record accepted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSubagentConcurrentReplayReservesOneChild(t *testing.T) {
	s := newTestStore(t)
	parentID, gen := makeDraft(t, s, "codex")
	parent := startFixture(t, s, parentID, gen, testOwner)
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		record     SubagentRecord
		generation uint64
		err        error
	}
	results := make(chan result, 8)
	for range 8 {
		go func() {
			var r result
			r.err = s.Update(func(tx *Tx) error {
				var err error
				r.record, r.generation, err = tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{Prompt: "same", RequestID: "same"}, owner, time.Now())
				return err
			})
			results <- r
		}()
	}
	childID := ""
	launches := 0
	for range 8 {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		if childID != "" && childID != r.record.ChildID {
			t.Fatal("concurrent replay created another child")
		}
		childID = r.record.ChildID
		if r.generation != 0 {
			launches++
		}
	}
	if launches != 1 {
		t.Fatalf("launches = %d", launches)
	}
}

func TestFailedSubagentAllowsManualRestart(t *testing.T) {
	for _, ui := range []bool{false, true} {
		t.Run(fmt.Sprintf("ui=%v", ui), func(t *testing.T) {
			s := newTestStore(t)
			id, gen := makeDraft(t, s, "codex")
			update(t, s, func(tx *Tx) error {
				now := time.Now()
				parent, err := tx.StartCLI(id, gen, testOwner, now)
				if err != nil {
					return err
				}
				child, childGen, err := tx.ReserveSubagent(id, parent.Run.ID, SubagentRequest{Prompt: "delegate", RequestID: "restart"}, testOwner, now)
				if err != nil {
					return err
				}
				input := DraftInput{ID: child.ChildID, Draft: domain.Draft{Prompt: "retry"}}
				if _, _, err := tx.SaveDraft(input, now); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("reserved draft: %v", err)
				}
				for _, start := range []func(string, uint64, runner.Identity, time.Time) (Started, error){tx.StartCLI, tx.StartUI} {
					if _, err := start(child.ChildID, childGen, testOwner, now); !errors.Is(err, domain.ErrConflict) {
						t.Fatalf("reserved start: %v", err)
					}
				}
				if _, err := tx.ResolveSubagent(child, "launch failed"); err != nil {
					return err
				}
				if err := tx.SetPermissionMode(child.ChildID, "sandbox_danger_full_access"); err != nil {
					return err
				}
				_, childGen, err = tx.SaveDraft(input, now)
				if err != nil {
					return err
				}
				start := tx.StartCLI
				if ui {
					start = tx.StartUI
				}
				if _, err := start(child.ChildID, childGen, testOwner, now); err != nil {
					return err
				}
				got, err := tx.Get(child.ChildID, nil)
				if err != nil {
					return err
				}
				if got.Status == "error" || len(got.Turns) != 1 {
					t.Fatalf("manual restart projection: %+v", got)
				}
				allowed, err := tx.CanSpawnSubagent(child.ChildID)
				if err != nil || allowed {
					t.Fatalf("child delegation: %v %v", allowed, err)
				}
				return nil
			})
		})
	}
}

func TestSubagentReservationRejectsPreviouslyDiagnosedCorruption(t *testing.T) {
	s := newTestStore(t)
	id, gen := makeDraft(t, s, "codex")
	parent := startFixture(t, s, id, gen, testOwner)
	if err := os.MkdirAll(filepath.Join(s.Root(), "local/subagents/bad.json"), 0700); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error {
		if _, err := tx.Get(id, nil); err != nil {
			return err
		}
		if _, _, err := tx.ReserveSubagent(id, parent.Run.ID, SubagentRequest{Prompt: "child", RequestID: "new"}, testOwner, time.Now()); err == nil || !strings.Contains(err.Error(), "Repair the delegation records") {
			t.Fatalf("reservation error: %v", err)
		}
		if len(tx.Diagnostics) != 1 {
			t.Fatalf("diagnostics: %+v", tx.Diagnostics)
		}
		return nil
	})
}
