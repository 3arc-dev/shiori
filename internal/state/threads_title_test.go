package state

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func TestSetTitleNormalizationAndValidation(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)

	// 空白のみ・空文字は拒否する。
	for _, blank := range []string{"", "   ", "\n\t\r "} {
		err := s.Update(func(tx *Tx) error {
			return tx.SetTitle(id, blank, time.Now())
		})
		if !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("SetTitle(%q) = %v, want ErrInvalid", blank, err)
		}
	}

	// 改行・タブを半角空白へ畳み、前後トリムする。
	update(t, s, func(tx *Tx) error {
		return tx.SetTitle(id, "  1行目\n2行目\t3列目  ", time.Now())
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Title != "1行目 2行目 3列目" {
			t.Fatalf("normalized title = %q", thread.Title)
		}
	})

	// 80 ルーン超は先頭 80 ルーンへ切り詰める。
	longTitle := strings.Repeat("あ", 95)
	update(t, s, func(tx *Tx) error {
		return tx.SetTitle(id, longTitle, time.Now())
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		want := strings.Repeat("あ", 80)
		if thread.Title != want {
			t.Fatalf("truncated title len=%d, want 80", len([]rune(thread.Title)))
		}
	})

	// 同じタイトルの再設定は no-op（UpdatedAt が変わらない）。
	var beforeUpdatedAt string
	assertThread(t, s, id, func(thread domain.Thread) {
		beforeUpdatedAt = thread.UpdatedAt
	})
	update(t, s, func(tx *Tx) error {
		return tx.SetTitle(id, strings.Repeat("あ", 80), time.Now().Add(time.Hour))
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.UpdatedAt != beforeUpdatedAt {
			t.Fatalf("no-op SetTitle updated UpdatedAt: before=%s after=%s", beforeUpdatedAt, thread.UpdatedAt)
		}
	})
}

func TestSetTitleOnDraftPreservesCustomTitleAcrossDraftSaves(t *testing.T) {
	s := newTestStore(t)
	cwd := t.TempDir()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	var draftID string
	update(t, s, func(tx *Tx) error {
		thread, _, err := tx.SaveUIDraft(DraftInput{
			Draft: domain.Draft{Provider: "codex", Prompt: "最初のプロンプト"},
			Cwd:   cwd,
		}, now)
		if err != nil {
			return err
		}
		draftID = thread.ID
		return nil
	})

	// 自動タイトルのままなら、下書き編集でタイトルが追従する。
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SaveUIDraft(DraftInput{
			ID:    draftID,
			Draft: domain.Draft{Provider: "codex", Prompt: "書き換えたプロンプト"},
			Cwd:   cwd,
		}, now.Add(time.Second))
		return err
	})
	assertThread(t, s, draftID, func(thread domain.Thread) {
		if thread.Title != "書き換えたプロンプト" {
			t.Fatalf("auto title should follow draft edit, got %q", thread.Title)
		}
	})

	// 手動でセッション名を変更した後は、下書き編集してもカスタムタイトルを保持する。
	update(t, s, func(tx *Tx) error {
		return tx.SetTitle(draftID, "手動で付けた名前", now.Add(2*time.Second))
	})
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SaveUIDraft(DraftInput{
			ID:    draftID,
			Draft: domain.Draft{Provider: "codex", Prompt: "さらに別のプロンプト"},
			Cwd:   cwd,
		}, now.Add(3*time.Second))
		return err
	})
	assertThread(t, s, draftID, func(thread domain.Thread) {
		if thread.Title != "手動で付けた名前" {
			t.Fatalf("custom draft title was overwritten: %q", thread.Title)
		}
	})
}

func TestSetTitleAllowedWhileRunning(t *testing.T) {
	s := newTestStore(t)
	cwd := t.TempDir()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	var id string
	var gen uint64
	update(t, s, func(tx *Tx) error {
		thread, g, err := tx.SaveDraft(DraftInput{
			Draft: domain.Draft{Provider: "codex", Prompt: "実行中スレッド"},
			Cwd:   cwd,
		}, now)
		if err != nil {
			return err
		}
		id, gen = thread.ID, g
		return nil
	})
	update(t, s, func(tx *Tx) error {
		_, err := tx.StartUI(id, gen, runner.Identity{PID: 100, PGID: 100, UID: 501, StartedAt: "2026-12-03T12:00:00.000Z"}, now.Add(time.Second))
		return err
	})

	update(t, s, func(tx *Tx) error {
		return tx.SetTitle(id, "実行中に変更した名前", now.Add(2*time.Second))
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Title != "実行中に変更した名前" {
			t.Fatalf("running thread title = %q", thread.Title)
		}
		if !thread.Running() {
			t.Fatalf("thread should remain running, got %s", thread.Status)
		}
	})
}
