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

const testMemoPrompt = "これはハンドオフの準備です。（pi 向け）"

func handoffParams(provider string) HandoffParams {
	return HandoffParams{Provider: provider, Model: "test-model", Effort: "high",
		Turns: 5, Prompt: "次の指示"}
}

func beginHandoff(t *testing.T, s *Store, id string, params HandoffParams) HandoffPlan {
	t.Helper()
	var plan HandoffPlan
	update(t, s, func(tx *Tx) error {
		var err error
		plan, err = tx.HandoffBegin(id, params, testMemoPrompt, time.Now())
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
			events = append(events, Event{"e1", domain.Event{"type": "text", "text": "メモ本文"}})
		}
		return tx.SaveOutput(id, start.Run.ID, events, nil, &End{TurnID: start.Run.TurnID, Status: status}, time.Now())
	})
	return turnID
}

func TestHandoffBeginValidations(t *testing.T) {
	s := newTestStore(t)

	// 未実行のスレッドは拒否。
	draftID, _ := makeDraft(t, s, "codex")
	if _, err := beginPlanErr(t, s, draftID, handoffParams("pi")); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "実行済み") {
		t.Fatalf("unexecuted parent accepted: %v", err)
	}

	id := finishedFixture(t, s)

	// 同じプロバイダ・引数不正。
	if _, err := beginPlanErr(t, s, id, handoffParams("codex")); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "run --thread") {
		t.Fatalf("same provider accepted: %v", err)
	}
	if _, err := beginPlanErr(t, s, id, HandoffParams{Provider: "pi", Effort: "high", Turns: 5, Prompt: "指示"}); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--model") {
		t.Fatalf("missing model accepted: %v", err)
	}
	if _, err := beginPlanErr(t, s, id, HandoffParams{Provider: "pi", Model: "m", Turns: 5, Prompt: "指示"}); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--effort") {
		t.Fatalf("missing effort accepted: %v", err)
	}
	if _, err := beginPlanErr(t, s, id, HandoffParams{Provider: "pi", Model: "m", Effort: "bogus", Turns: 5, Prompt: "指示"}); !errors.Is(err, domain.ErrInvalid) {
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
	if _, err := beginPlanErr(t, s, id, params); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "次の指示") {
		t.Fatalf("empty prompt accepted: %v", err)
	}

	// 未送信の下書きがある親は拒否（世代ベース）。
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SaveDraft(DraftInput{ID: id, Draft: domain.Draft{Prompt: "ユーザーの下書き"}}, time.Now())
		return err
	})
	if _, err := beginPlanErr(t, s, id, handoffParams("pi")); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "未送信の下書き") {
		t.Fatalf("parent with unsent draft accepted: %v", err)
	}

	// 空の未送信下書きは妨げない。
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SaveDraft(DraftInput{ID: id, Draft: domain.Draft{Prompt: ""}}, time.Now())
		return err
	})
	if _, err := beginPlanErr(t, s, id, handoffParams("pi")); err != nil {
		t.Fatalf("empty draft blocked handoff: %v", err)
	}

	// 実行中の親は拒否。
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

	// アーカイブ済みは拒否。
	archived := finishedFixture(t, s)
	update(t, s, func(tx *Tx) error { return tx.SetArchive(archived, true, time.Now()) })
	if _, err := beginPlanErr(t, s, archived, handoffParams("pi")); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "アーカイブ") {
		t.Fatalf("archived parent accepted: %v", err)
	}

	// 未回収の run 記録がある親は拒否。
	stale := finishedFixture(t, s)
	update(t, s, func(tx *Tx) error {
		return writeJSON(tx.runPath(stale), Run{ID: "r1", TurnID: "t1", Cwd: s.root, Owner: testOwner}, true)
	})
	if _, err := beginPlanErr(t, s, stale, handoffParams("pi")); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("parent with unrecovered run accepted: %v", err)
	}

	// 他マシン所有は読み取り専用。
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
		plan, err = tx.HandoffBegin(id, params, testMemoPrompt, time.Now())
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
	// メモ下書きが保存されている（実行済みスレッドの状態は idle を維持する）。
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Draft == nil || thread.Draft.Prompt != testMemoPrompt || thread.Status != "idle" {
			t.Fatalf("memo draft not saved: status=%s draft=%+v", thread.Status, thread.Draft)
		}
	})

	// 実行開始前に中断した跡: 同じ引数で再実行するとメモ下書きをそのまま使う。
	if again := beginHandoff(t, s, id, handoffParams("pi")); again.Kind != HandoffPlanMemo || again.MemoGeneration != plan.MemoGeneration {
		t.Fatalf("unexpected resume plan: %+v", again)
	}

	// 引数不一致は拒否。
	different := handoffParams("pi")
	different.Prompt = "別の指示"
	if _, err := beginPlanErr(t, s, id, different); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "--cancel") {
		t.Fatalf("argument mismatch accepted: %v", err)
	}

	// メモ作成ターンを実行すると親は実行中になり、案内メッセージを出す。
	start := startFixture(t, s, id, plan.MemoGeneration, testOwner)
	update(t, s, func(tx *Tx) error { return tx.HandoffMemoStarted(id, start.Run.TurnID) })
	if _, err := beginPlanErr(t, s, id, handoffParams("pi")); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "メモ作成ターンが実行中") {
		t.Fatalf("memo-running parent accepted: %v", err)
	}

	// メモ完了後の再実行はメモをやり直さず子作成だけを指示する。
	update(t, s, func(tx *Tx) error {
		events := []Event{{"e1", domain.Event{"type": "text", "text": "メモ本文"}}}
		return tx.SaveOutput(id, start.Run.ID, events, nil, &End{TurnID: start.Run.TurnID, Status: "completed"}, time.Now())
	})
	resumed := beginHandoff(t, s, id, handoffParams("pi"))
	if resumed.Kind != HandoffPlanChild || resumed.MemoTurnID != start.Run.TurnID || resumed.ChildID != plan.ChildID {
		t.Fatalf("unexpected resume plan: %+v", resumed)
	}
	// 進行中のまま --new は拒否（まず --cancel）。
	newParams := handoffParams("pi")
	newParams.New = true
	if _, err := beginPlanErr(t, s, id, newParams); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--cancel") {
		t.Fatalf("--new with in-progress record accepted: %v", err)
	}
	// 子を作り終えてからなら --new で再ハンドオフできる（C-1: メモ消費済みの下書きが残っていても阻害しない）。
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
	if !strings.Contains(child.Title, "継続") {
		t.Fatalf("child title: %q", child.Title)
	}
	if child.PermissionMode == "" {
		t.Fatal("child should inherit the permission mode")
	}

	// 親子リンクの反映。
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

	// 再実行は already（冪等）。
	if again := beginHandoff(t, s, id, params); again.Kind != HandoffPlanAlready || again.ChildID != child.ID {
		t.Fatalf("unexpected already plan: %+v", again)
	}
	// 子作成の再入: レコードを途中状態に戻しても同じ子 ID を再利用し、二重に作らない。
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

	// --new で 2 つ目の子。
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
	// 親 agy: 実行済みターンを作る（StartUI 経路）。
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

	// 子 agy は codex 親から effort なしで作れる（親 agy のままでは同じ provider なので拒否される）。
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

	// 進行中レコードがないときは破棄を拒否。
	if err := s.Update(func(tx *Tx) error { return tx.HandoffCancel(id, testMemoPrompt, time.Now()) }); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("cancel without record should fail: %v", err)
	}

	// メモ下書きが未送信のままの状態で破棄すると、メモ下書きを空に戻す。
	plan := beginHandoff(t, s, id, handoffParams("pi"))
	update(t, s, func(tx *Tx) error { return tx.HandoffCancel(id, testMemoPrompt, time.Now()) })
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Draft == nil || domain.HasPrompt(thread.Draft.Prompt, thread.Draft.Attachments) {
			t.Fatalf("memo draft was not cleared: %+v", thread.Draft)
		}
		if len(thread.HandoffTo) != 0 {
			t.Fatalf("cancel must not leave links: %+v", thread.HandoffTo)
		}
	})

	// 破棄後は新しい引数で最初からやり直せる。
	renewed := handoffParams("pi")
	renewed.Prompt = "別の指示"
	if plan2 := beginHandoff(t, s, id, renewed); plan2.Kind != HandoffPlanMemo || plan2.ChildID == plan.ChildID {
		t.Fatalf("unexpected restart plan: %+v", plan2)
	}

	// メモ実行済み（child_pending 相当でない memo_pending）の破棄もできる。
	turnID := runMemoTurn(t, s, id, beginHandoff(t, s, id, renewed), "completed")
	_ = turnID
	update(t, s, func(tx *Tx) error { return tx.HandoffCancel(id, testMemoPrompt, time.Now()) })
	// レコードが消えているので再実行は最初から（メモは再実行される）。
	if plan3 := beginHandoff(t, s, id, renewed); plan3.Kind != HandoffPlanMemo {
		t.Fatalf("expected fresh memo after cancel: %+v", plan3)
	}

	// 進行中が無ければ破棄はエラー。
	update(t, s, func(tx *Tx) error { return tx.HandoffCancel(id, testMemoPrompt, time.Now()) })
	err := s.Update(func(tx *Tx) error { return tx.HandoffCancel(id, testMemoPrompt, time.Now()) })
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "破棄できる") {
		t.Fatalf("cancel without in-progress record: %v", err)
	}
}

func TestHandoffMemoFailureFallsBackToChildCreation(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	plan := beginHandoff(t, s, id, handoffParams("pi"))
	turnID := runMemoTurn(t, s, id, plan, "error")
	// メモが error でもレコードは memo_pending のまま再実行で子作成に進む。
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
	// codex 親を危険モードで実行済みにする。
	id, generation := makeDraft(t, s, "codex")
	update(t, s, func(tx *Tx) error { return tx.SetPermissionMode(id, "sandbox_danger_full_access") })
	start := startFixture(t, s, id, generation, testOwner)
	update(t, s, func(tx *Tx) error {
		return tx.SaveOutput(id, start.Run.ID, nil, nil, &End{TurnID: start.Run.TurnID, Status: "completed"}, time.Now())
	})

	// agy 子: 危険モードは写さず既定（inherit）へ。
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

	// pi 子: codex の sandbox_read_only は pi の tools_read_only へ。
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

	// defaultPermissionModes が設定されていれば通常親のハンドオフに適用され、読み取り専用親では agy_plan が優先される。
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
	if _, err := beginPlanErr(t, s, id, handoffParams("pi")); err == nil || !strings.Contains(err.Error(), "ハンドオフ記録が不正") {
		t.Fatalf("corrupt record accepted: %v", err)
	}
	err := s.Read(func(tx *Tx) error {
		_, err := tx.Get(id, nil)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "ハンドオフ記録が不正") {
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

	// 失敗した最終ターンの画像添付は、メモなし引き継ぎ時に子の下書きへ引き継がれる。
	failedID, gen := makeDraft(t, s, "codex")
	update(t, s, func(tx *Tx) error {
		var err error
		_, gen, err = tx.SaveDraft(DraftInput{
			ID: failedID,
			Draft: domain.Draft{
				Prompt:      "上限に当たる直前の依頼",
				Attachments: []domain.Attachment{{Image: img}, {Text: "補助テキスト"}},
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

	// 正常完了した最終ターンの画像は子へ重複添付しない。
	okID, okGen := makeDraft(t, s, "codex")
	update(t, s, func(tx *Tx) error {
		var err error
		_, okGen, err = tx.SaveDraft(DraftInput{
			ID: okID,
			Draft: domain.Draft{
				Prompt:      "正常完了する依頼",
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
