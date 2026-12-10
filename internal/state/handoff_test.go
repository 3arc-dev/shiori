package state

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

const testMemoPrompt = "Prepare a handoff memo for pi."

func handoffParams(provider string) HandoffParams {
	return HandoffParams{Provider: provider, Model: "test-model", Effort: "high",
		Turns: 5, Prompt: "Next instruction"}
}

func beginHandoff(t *testing.T, s *Store, id string, params HandoffParams) HandoffPlan {
	t.Helper()
	var plan HandoffPlan
	update(t, s, func(tx *Tx) error {
		var err error
		plan, err = tx.HandoffBegin(id, params, testMemoPrompt, "", time.Now())
		return err
	})
	return plan
}

func runMemoTurn(t *testing.T, s *Store, id string, plan HandoffPlan, status string) string {
	t.Helper()
	start := startFixture(t, s, id, plan.MemoGeneration, testOwner)
	update(t, s, func(tx *Tx) error { return tx.HandoffMemoStarted(id, start.Run.TurnID) })
	var turnID string
	update(t, s, func(tx *Tx) error {
		turnID = start.Run.TurnID
		events := []Event{}
		if status == "completed" {
			events = append(events, Event{"e1", domain.Event{"type": "text", "text": "Memo text"}})
		}
		return tx.SaveOutput(id, start.Run.ID, events, nil, &End{TurnID: start.Run.TurnID, Status: status}, time.Now())
	})
	return turnID
}

func TestHandoffBeginValidations(t *testing.T) {
	s := newTestStore(t)

	// Reject threads that have never run.
	draftID, _ := makeDraft(t, s, "codex")
	if _, err := beginPlanErr(t, s, draftID, handoffParams("pi")); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "already run") {
		t.Fatalf("unexecuted parent accepted: %v", err)
	}

	id := finishedFixture(t, s)

	// Reject the same provider and invalid arguments.
	if _, err := beginPlanErr(t, s, id, handoffParams("codex")); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "run --thread") {
		t.Fatalf("same provider accepted: %v", err)
	}
	if _, err := beginPlanErr(t, s, id, HandoffParams{Provider: "pi", Effort: "high", Turns: 5, Prompt: "Instruction"}); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--model") {
		t.Fatalf("missing model accepted: %v", err)
	}
	if _, err := beginPlanErr(t, s, id, HandoffParams{Provider: "pi", Model: "m", Turns: 5, Prompt: "Instruction"}); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--effort") {
		t.Fatalf("missing effort accepted: %v", err)
	}
	if _, err := beginPlanErr(t, s, id, HandoffParams{Provider: "pi", Model: "m", Effort: "bogus", Turns: 5, Prompt: "Instruction"}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("bad effort accepted: %v", err)
	}
	for _, turns := range []int{0, 51} {
		params := handoffParams("pi")
		params.Turns = turns
		if _, err := beginPlanErr(t, s, id, params); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--turns") {
			t.Fatalf("turns=%d accepted: %v", turns, err)
		}
	}
	params := handoffParams("pi")
	params.Prompt = "  "
	if _, err := beginPlanErr(t, s, id, params); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "next instruction") {
		t.Fatalf("empty prompt accepted: %v", err)
	}

	// Reject a parent with an unsent draft based on its generation.
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SaveDraft(DraftInput{ID: id, Draft: domain.Draft{Prompt: "User draft"}}, time.Now())
		return err
	})
	if _, err := beginPlanErr(t, s, id, handoffParams("pi")); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "unsent draft") {
		t.Fatalf("parent with unsent draft accepted: %v", err)
	}

	// An empty unsent draft does not block handoff.
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SaveDraft(DraftInput{ID: id, Draft: domain.Draft{Prompt: ""}}, time.Now())
		return err
	})
	if _, err := beginPlanErr(t, s, id, handoffParams("pi")); err != nil {
		t.Fatalf("empty draft blocked handoff: %v", err)
	}

	// Reject a running parent.
	var runningID string
	update(t, s, func(tx *Tx) error {
		var err error
		var gen uint64
		var thread domain.Thread
		thread, gen, err = tx.SaveDraft(DraftInput{Draft: domain.Draft{Prompt: "hello", Provider: "codex"}, Cwd: s.root}, time.Now())
		if err != nil {
			return err
		}
		runningID = thread.ID
		_, err = tx.StartCLI(thread.ID, gen, testOwner, time.Now())
		return err
	})
	if _, err := beginPlanErr(t, s, runningID, handoffParams("pi")); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("running parent accepted: %v", err)
	}

	// Reject an archived parent.
	archived := finishedFixture(t, s)
	update(t, s, func(tx *Tx) error { return tx.SetArchive(archived, true, time.Now()) })
	if _, err := beginPlanErr(t, s, archived, handoffParams("pi")); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "Archived") {
		t.Fatalf("archived parent accepted: %v", err)
	}

	// Reject a parent with an unrecovered run record.
	stale := finishedFixture(t, s)
	update(t, s, func(tx *Tx) error {
		return writeJSON(tx.runPath(stale), Run{ID: "r1", TurnID: "t1", Cwd: s.root, Owner: testOwner}, true)
	})
	if _, err := beginPlanErr(t, s, stale, handoffParams("pi")); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("parent with unrecovered run accepted: %v", err)
	}

	// Threads owned by another machine are read-only.
	other := newTestStore(t)
	copyCanonicalHistory(t, s, other)
	if _, err := beginPlanErr(t, other, id, handoffParams("pi")); !errors.Is(err, domain.ErrReadOnly) {
		t.Fatalf("other machine's thread accepted: %v", err)
	}
}

func beginPlanErr(t *testing.T, s *Store, id string, params HandoffParams) (HandoffPlan, error) {
	t.Helper()
	var plan HandoffPlan
	var err error
	updateErr := s.Update(func(tx *Tx) error {
		plan, err = tx.HandoffBegin(id, params, testMemoPrompt, "", time.Now())
		return err
	})
	if updateErr != nil {
		return plan, updateErr
	}
	return plan, nil
}

func TestHandoffMemoPlanAndResume(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)

	plan := beginHandoff(t, s, id, handoffParams("pi"))
	if plan.Kind != HandoffPlanMemo || plan.MemoGeneration == 0 || plan.ChildID == "" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	// Saving the memo draft keeps the previously run thread idle.
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Draft == nil || thread.Draft.Prompt != testMemoPrompt || thread.Status != "idle" {
			t.Fatalf("memo draft not saved: status=%s draft=%+v", thread.Status, thread.Draft)
		}
	})

	// A retry after an upgrade can reuse a draft saved with the previous prompt.
	update(t, s, func(tx *Tx) error {
		again, err := tx.HandoffBegin(id, handoffParams("pi"), "New memo prompt", testMemoPrompt, time.Now())
		if err == nil && (again.Kind != HandoffPlanMemo || again.MemoGeneration != plan.MemoGeneration) {
			t.Fatalf("unexpected resume plan: %+v", again)
		}
		return err
	})

	// Reject mismatched arguments.
	different := handoffParams("pi")
	different.Prompt = "Different instruction"
	if _, err := beginPlanErr(t, s, id, different); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "--cancel") {
		t.Fatalf("argument mismatch accepted: %v", err)
	}

	// Starting the memo turn makes the parent active and returns a diagnostic on retry.
	start := startFixture(t, s, id, plan.MemoGeneration, testOwner)
	update(t, s, func(tx *Tx) error { return tx.HandoffMemoStarted(id, start.Run.TurnID) })
	if _, err := beginPlanErr(t, s, id, handoffParams("pi")); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "The handoff memo turn is running") {
		t.Fatalf("memo-running parent accepted: %v", err)
	}

	// After the memo completes, retrying proceeds directly to child creation.
	update(t, s, func(tx *Tx) error {
		events := []Event{{"e1", domain.Event{"type": "text", "text": "Memo text"}}}
		return tx.SaveOutput(id, start.Run.ID, events, nil, &End{TurnID: start.Run.TurnID, Status: "completed"}, time.Now())
	})
	resumed := beginHandoff(t, s, id, handoffParams("pi"))
	if resumed.Kind != HandoffPlanChild || resumed.MemoTurnID != start.Run.TurnID || resumed.ChildID != plan.ChildID {
		t.Fatalf("unexpected resume plan: %+v", resumed)
	}
	// An active handoff must be canceled before using --new.
	newParams := handoffParams("pi")
	newParams.New = true
	if _, err := beginPlanErr(t, s, id, newParams); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--cancel") {
		t.Fatalf("--new with in-progress record accepted: %v", err)
	}
	// After creating the child, --new works even if the consumed memo draft remains.
	update(t, s, func(tx *Tx) error {
		_, err := tx.HandoffCreateChild(id, "", "PKG", time.Now())
		return err
	})
	if fresh := beginHandoff(t, s, id, newParams); fresh.Kind != HandoffPlanMemo || fresh.ChildID == plan.ChildID {
		t.Fatalf("--new after completion was rejected or reused the child: %+v", fresh)
	}
}

func TestHandoffNoMemoChildPendingAndLinks(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)

	params := handoffParams("pi")
	params.NoMemo = true
	plan := beginHandoff(t, s, id, params)
	if plan.Kind != HandoffPlanChild || plan.MemoTurnID != "" {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	var child domain.Thread
	update(t, s, func(tx *Tx) error {
		var err error
		child, err = tx.HandoffCreateChild(id, filepath.Join(s.root, "transcript.json"), "PACKAGE", time.Now())
		return err
	})
	if child.ID != plan.ChildID || child.Provider != "pi" || child.Status != "draft" {
		t.Fatalf("unexpected child: %+v", child)
	}
	if child.Draft == nil || child.Draft.Prompt != "PACKAGE" || child.Cwd == "" {
		t.Fatalf("child draft not set: %+v", child.Draft)
	}
	if !strings.Contains(child.Title, "continued with") {
		t.Fatalf("child title: %q", child.Title)
	}
	if child.PermissionMode == "" {
		t.Fatal("child should inherit the permission mode")
	}

	// The parent and child link to one another.
	assertThread(t, s, id, func(thread domain.Thread) {
		if len(thread.HandoffTo) != 1 || thread.HandoffTo[0] != child.ID {
			t.Fatalf("parent links: %+v", thread.HandoffTo)
		}
	})
	assertThread(t, s, child.ID, func(thread domain.Thread) {
		if thread.HandoffFrom != id {
			t.Fatalf("child link: %q", thread.HandoffFrom)
		}
	})

	// Retrying a completed handoff returns already and makes no changes.
	if again := beginHandoff(t, s, id, params); again.Kind != HandoffPlanAlready || again.ChildID != child.ID {
		t.Fatalf("unexpected already plan: %+v", again)
	}
	// An interrupted child creation reuses its child ID instead of creating a duplicate.
	update(t, s, func(tx *Tx) error {
		records, err := tx.loadHandoffs(id)
		if err != nil {
			return err
		}
		records[0].Status = handoffChildPending
		records[0].TranscriptPath = ""
		return tx.writeHandoffs(id, records)
	})
	update(t, s, func(tx *Tx) error {
		_, err := tx.HandoffCreateChild(id, filepath.Join(s.root, "transcript.json"), "PACKAGE", time.Now())
		return err
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if len(thread.HandoffTo) != 1 || thread.HandoffTo[0] != child.ID {
			t.Fatalf("child duplicated on reentry: %+v", thread.HandoffTo)
		}
	})

	// --new creates a second child.
	paramsNew := handoffParams("pi")
	paramsNew.NoMemo = true
	paramsNew.New = true
	second := beginHandoff(t, s, id, paramsNew)
	if second.Kind != HandoffPlanChild || second.ChildID == child.ID {
		t.Fatalf("unexpected --new plan: %+v", second)
	}
	update(t, s, func(tx *Tx) error {
		_, err := tx.HandoffCreateChild(id, filepath.Join(s.root, "t2.json"), "PACKAGE2", time.Now())
		return err
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if len(thread.HandoffTo) != 2 || thread.HandoffTo[0] != child.ID {
			t.Fatalf("second handoff missing: %+v", thread.HandoffTo)
		}
	})
}

// enableAllProvidersForTest clears the default disable list so the legacy agy
// flows keep coverage with synthetic data. The default rejection is covered by
// TestDisabledProviderRejectsLaunchAndDraft and TestHandoffDisabledProviderChild.
func enableAllProvidersForTest(t *testing.T) {
	t.Helper()
	previous := domain.DisabledProviders
	domain.DisabledProviders = nil
	t.Cleanup(func() { domain.DisabledProviders = previous })
}

func TestHandoffParentAgySkipsMemoAndChildAgyDraft(t *testing.T) {
	enableAllProvidersForTest(t)
	s := newTestStore(t)
	// Create a completed agy parent turn through StartUI.
	id, generation := makeDraft(t, s, "agy")
	var start Started
	update(t, s, func(tx *Tx) error {
		var err error
		start, err = tx.StartUI(id, generation, testOwner, time.Now())
		return err
	})
	update(t, s, func(tx *Tx) error {
		return tx.SaveOutput(id, start.Run.ID, nil, nil, &End{TurnID: start.Run.TurnID, Status: "completed"}, time.Now())
	})

	plan := beginHandoff(t, s, id, handoffParams("codex"))
	if plan.Kind != HandoffPlanChild || plan.MemoGeneration != 0 {
		t.Fatalf("agy parent should skip the memo: %+v", plan)
	}
	var child domain.Thread
	update(t, s, func(tx *Tx) error {
		var err error
		child, err = tx.HandoffCreateChild(id, "", "PKG", time.Now())
		return err
	})
	if child.Provider != "codex" {
		t.Fatalf("child provider: %s", child.Provider)
	}

	// A codex parent can hand off to agy without an effort value.
	if _, err := beginPlanErr(t, s, id, handoffParams("agy")); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("agy parent to agy child accepted: %v", err)
	}
	codexParent := finishedFixture(t, s)
	agyChild := handoffParams("agy")
	agyChild.Effort = ""
	agyChild.NoMemo = true
	plan = beginHandoff(t, s, codexParent, agyChild)
	if plan.Kind != HandoffPlanChild {
		t.Fatalf("agy child plan: %+v", plan)
	}
	var draft domain.Thread
	update(t, s, func(tx *Tx) error {
		var err error
		draft, err = tx.HandoffCreateChild(codexParent, "", "PKG2", time.Now())
		return err
	})
	if draft.Provider != "agy" || draft.Status != "draft" {
		t.Fatalf("agy child must stay a draft: %+v", draft)
	}
}

func TestHandoffCancel(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)

	// Canceling requires an active handoff.
	if err := s.Update(func(tx *Tx) error { return tx.HandoffCancel(id, testMemoPrompt, "", time.Now()) }); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("cancel without record should fail: %v", err)
	}

	// Canceling before the memo is sent clears its draft, even after a prompt change.
	plan := beginHandoff(t, s, id, handoffParams("pi"))
	update(t, s, func(tx *Tx) error { return tx.HandoffCancel(id, "New memo prompt", testMemoPrompt, time.Now()) })
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Draft == nil || domain.HasPrompt(thread.Draft.Prompt, thread.Draft.Attachments) {
			t.Fatalf("memo draft was not cleared: %+v", thread.Draft)
		}
		if len(thread.HandoffTo) != 0 {
			t.Fatalf("cancel must not leave links: %+v", thread.HandoffTo)
		}
	})

	// After canceling, start again with different arguments.
	renewed := handoffParams("pi")
	renewed.Prompt = "Different instruction"
	if plan2 := beginHandoff(t, s, id, renewed); plan2.Kind != HandoffPlanMemo || plan2.ChildID == plan.ChildID {
		t.Fatalf("unexpected restart plan: %+v", plan2)
	}

	// Canceling also works after the memo ran and before the record reaches child_pending.
	turnID := runMemoTurn(t, s, id, beginHandoff(t, s, id, renewed), "completed")
	_ = turnID
	update(t, s, func(tx *Tx) error { return tx.HandoffCancel(id, testMemoPrompt, "", time.Now()) })
	// Canceling removed the record, so starting over reruns the memo.
	if plan3 := beginHandoff(t, s, id, renewed); plan3.Kind != HandoffPlanMemo {
		t.Fatalf("expected fresh memo after cancel: %+v", plan3)
	}

	// Canceling with no active handoff returns an error.
	update(t, s, func(tx *Tx) error { return tx.HandoffCancel(id, testMemoPrompt, "", time.Now()) })
	err := s.Update(func(tx *Tx) error { return tx.HandoffCancel(id, testMemoPrompt, "", time.Now()) })
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "No handoff is in progress to cancel") {
		t.Fatalf("cancel without in-progress record: %v", err)
	}
}

func TestHandoffMemoFailureFallsBackToChildCreation(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	plan := beginHandoff(t, s, id, handoffParams("pi"))
	turnID := runMemoTurn(t, s, id, plan, "error")
	// A failed memo stays memo_pending and a retry proceeds to child creation.
	resumed := beginHandoff(t, s, id, handoffParams("pi"))
	if resumed.Kind != HandoffPlanChild || resumed.MemoTurnID != turnID {
		t.Fatalf("memo failure should fall back: %+v", resumed)
	}
	var child domain.Thread
	update(t, s, func(tx *Tx) error {
		var err error
		child, err = tx.HandoffCreateChild(id, "", "PKG", time.Now())
		return err
	})
	if child.ID == "" {
		t.Fatal("child was not created after memo failure")
	}
}

func TestHandoffChildPermissionModeIsTranslatedForChildProvider(t *testing.T) {
	enableAllProvidersForTest(t)
	s := newTestStore(t)
	// Complete a codex parent turn in an unrestricted mode.
	id, generation := makeDraft(t, s, "codex")
	update(t, s, func(tx *Tx) error { return tx.SetPermissionMode(id, "sandbox_danger_full_access") })
	start := startFixture(t, s, id, generation, testOwner)
	update(t, s, func(tx *Tx) error {
		return tx.SaveOutput(id, start.Run.ID, nil, nil, &End{TurnID: start.Run.TurnID, Status: "completed"}, time.Now())
	})

	// The agy child uses the default inherit mode.
	agyChild := handoffParams("agy")
	agyChild.Effort = ""
	agyChild.NoMemo = true
	plan := beginHandoff(t, s, id, agyChild)
	if plan.Kind != HandoffPlanChild {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	var child domain.Thread
	update(t, s, func(tx *Tx) error {
		var err error
		child, err = tx.HandoffCreateChild(id, "", "PKG", time.Now())
		return err
	})
	if child.Provider != "agy" || child.PermissionMode != "inherit" {
		t.Fatalf("agy child should not inherit the dangerous mode: %s %s", child.Provider, child.PermissionMode)
	}

	// Codex sandbox_read_only maps to tools_read_only for the pi child.
	update(t, s, func(tx *Tx) error { return tx.SetPermissionMode(id, "sandbox_read_only") })
	piChild := handoffParams("pi")
	piChild.NoMemo = true
	piChild.New = true
	second := beginHandoff(t, s, id, piChild)
	if second.Kind != HandoffPlanChild {
		t.Fatalf("unexpected plan: %+v", second)
	}
	update(t, s, func(tx *Tx) error {
		var err error
		child, err = tx.HandoffCreateChild(id, "", "PKG2", time.Now())
		return err
	})
	if child.Provider != "pi" || child.PermissionMode != "tools_read_only" {
		t.Fatalf("pi child should get the read-only translation: %s %s", child.Provider, child.PermissionMode)
	}

	// Use defaultPermissionModes for regular parents. Read-only parents take precedence and use agy_plan.
	if _, err := s.SaveDefaultPermissionModes(map[string]string{"agy": "allow_all"}); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error { return tx.SetPermissionMode(id, "inherit") })
	agyDefault := handoffParams("agy")
	agyDefault.Effort = ""
	agyDefault.NoMemo = true
	agyDefault.New = true
	if plan := beginHandoff(t, s, id, agyDefault); plan.Kind != HandoffPlanChild {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	update(t, s, func(tx *Tx) error {
		var err error
		child, err = tx.HandoffCreateChild(id, "", "PKG3", time.Now())
		return err
	})
	if child.Provider != "agy" || child.PermissionMode != "allow_all" {
		t.Fatalf("agy handoff child should use configured default mode: %s %s", child.Provider, child.PermissionMode)
	}

	update(t, s, func(tx *Tx) error { return tx.SetPermissionMode(id, "sandbox_read_only") })
	if plan := beginHandoff(t, s, id, agyDefault); plan.Kind != HandoffPlanChild {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	update(t, s, func(tx *Tx) error {
		var err error
		child, err = tx.HandoffCreateChild(id, "", "PKG4", time.Now())
		return err
	})
	if child.Provider != "agy" || child.PermissionMode != "agy_plan" {
		t.Fatalf("read-only parent handoff to agy should stay agy_plan: %s %s", child.Provider, child.PermissionMode)
	}
}

func TestHandoffRecordFileValidation(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	if err := os.MkdirAll(filepath.Join(s.root, "local", "handoffs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.root, "local", "handoffs", id+".json"), []byte("{\"version\":1,\"records\":[{\"status\":\"bogus\"}]}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := beginPlanErr(t, s, id, handoffParams("pi")); err == nil || !strings.Contains(err.Error(), "Invalid handoff record") {
		t.Fatalf("corrupt record accepted: %v", err)
	}
	err := s.Read(func(tx *Tx) error {
		_, err := tx.Get(id, nil)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "Invalid handoff record") {
		t.Fatalf("corrupt record should break reads: %v", err)
	}
}

func tinyJPEGForHandoffTest(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestHandoffCarriesFailedLastTurnImages(t *testing.T) {
	s := newTestStore(t)
	img := tinyJPEGForHandoffTest(t)

	// A memo-free handoff carries images from the failed final turn into the child draft.
	failedID, gen := makeDraft(t, s, "codex")
	update(t, s, func(tx *Tx) error {
		var err error
		_, gen, err = tx.SaveDraft(DraftInput{
			ID: failedID,
			Draft: domain.Draft{
				Prompt:      "Request before reaching the limit",
				Attachments: []domain.Attachment{{Image: img}, {Text: "Supporting text"}},
			},
		}, time.Now())
		return err
	})
	started := startFixture(t, s, failedID, gen, testOwner)
	limitMsg := "limit"
	update(t, s, func(tx *Tx) error {
		return tx.SaveOutput(failedID, started.Run.ID, nil, nil, &End{
			TurnID: started.Run.TurnID, Status: "error", ErrorKind: domain.ErrorKindUsageLimit, Error: &limitMsg,
		}, time.Now())
	})
	params := handoffParams("pi")
	params.NoMemo = true
	beginHandoff(t, s, failedID, params)
	var failedChild domain.Thread
	update(t, s, func(tx *Tx) error {
		var err error
		failedChild, err = tx.HandoffCreateChild(failedID, "", "PKG", time.Now())
		return err
	})
	if failedChild.Draft == nil || len(failedChild.Draft.Attachments) != 1 || !bytes.Equal(failedChild.Draft.Attachments[0].Image, img) {
		t.Fatalf("failed turn image not carried over: %+v", failedChild.Draft)
	}

	// The child does not repeat images attached to a completed final turn.
	okID, okGen := makeDraft(t, s, "codex")
	update(t, s, func(tx *Tx) error {
		var err error
		_, okGen, err = tx.SaveDraft(DraftInput{
			ID: okID,
			Draft: domain.Draft{
				Prompt:      "Completed request",
				Attachments: []domain.Attachment{{Image: img}},
			},
		}, time.Now())
		return err
	})
	okStarted := startFixture(t, s, okID, okGen, testOwner)
	update(t, s, func(tx *Tx) error {
		return tx.SaveOutput(okID, okStarted.Run.ID, nil, nil, &End{
			TurnID: okStarted.Run.TurnID, Status: "completed",
		}, time.Now())
	})
	beginHandoff(t, s, okID, params)
	var okChild domain.Thread
	update(t, s, func(tx *Tx) error {
		var err error
		okChild, err = tx.HandoffCreateChild(okID, "", "PKG2", time.Now())
		return err
	})
	if okChild.Draft == nil || len(okChild.Draft.Attachments) != 0 {
		t.Fatalf("completed turn image should not be carried over: %+v", okChild.Draft)
	}
}
