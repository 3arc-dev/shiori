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

	// Reject whitespace-only and empty titles.
	for _, blank := range []string{"", "   ", "\n\t\r "} {
		err := s.Update(func(tx *Tx) error {
			return tx.SetTitle(id, blank, time.Now())
		})
		if !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("SetTitle(%q) = %v, want ErrInvalid", blank, err)
		}
	}

	// Collapse line breaks and tabs into spaces and trim surrounding whitespace.
	update(t, s, func(tx *Tx) error {
		return tx.SetTitle(id, "  Line one\nLine two\tLine three  ", time.Now())
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Title != "Line one Line two Line three" {
			t.Fatalf("normalized title = %q", thread.Title)
		}
	})

	// Truncate titles longer than 80 runes to their first 80 runes.
	longTitle := strings.Repeat("\u3042", 95)
	update(t, s, func(tx *Tx) error {
		return tx.SetTitle(id, longTitle, time.Now())
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		want := strings.Repeat("\u3042", 80)
		if thread.Title != want {
			t.Fatalf("truncated title len=%d, want 80", len([]rune(thread.Title)))
		}
	})

	// Setting the same title leaves UpdatedAt unchanged.
	var beforeUpdatedAt string
	assertThread(t, s, id, func(thread domain.Thread) {
		beforeUpdatedAt = thread.UpdatedAt
	})
	update(t, s, func(tx *Tx) error {
		return tx.SetTitle(id, strings.Repeat("\u3042", 80), time.Now().Add(time.Hour))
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
			Draft: domain.Draft{Provider: "codex", Prompt: "First prompt"},
			Cwd:   cwd,
		}, now)
		if err != nil {
			return err
		}
		draftID = thread.ID
		return nil
	})

	// Editing the draft updates an automatic title.
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SaveUIDraft(DraftInput{
			ID:    draftID,
			Draft: domain.Draft{Provider: "codex", Prompt: "Edited prompt"},
			Cwd:   cwd,
		}, now.Add(time.Second))
		return err
	})
	assertThread(t, s, draftID, func(thread domain.Thread) {
		if thread.Title != "Edited prompt" {
			t.Fatalf("auto title should follow draft edit, got %q", thread.Title)
		}
	})

	// Editing a draft preserves a manually set title.
	update(t, s, func(tx *Tx) error {
		return tx.SetTitle(draftID, "Custom title", now.Add(2*time.Second))
	})
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SaveUIDraft(DraftInput{
			ID:    draftID,
			Draft: domain.Draft{Provider: "codex", Prompt: "Another prompt"},
			Cwd:   cwd,
		}, now.Add(3*time.Second))
		return err
	})
	assertThread(t, s, draftID, func(thread domain.Thread) {
		if thread.Title != "Custom title" {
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
			Draft: domain.Draft{Provider: "codex", Prompt: "Running thread"},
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
		return tx.SetTitle(id, "Title changed during a run", now.Add(2*time.Second))
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Title != "Title changed during a run" {
			t.Fatalf("running thread title = %q", thread.Title)
		}
		if !thread.Running() {
			t.Fatalf("thread should remain running, got %s", thread.Status)
		}
	})
}

func TestDraftAutoTitleSkipsLeadingSkills(t *testing.T) {
	for prompt, want := range map[string]string{
		" /review Check the diff":             "Check the diff",
		"$u1tnk-review\nCheck the diff\nMore": "Check the diff",
		"/skill:review /test Check":           "Check",
		"/review":                             "/review",
		"Run /review":                         "Run /review",
		"/tmp/file Check":                     "/tmp/file Check",
	} {
		if got := draftAutoTitle(&domain.Draft{Prompt: prompt}); got != want {
			t.Errorf("draftAutoTitle(%q) = %q, want %q", prompt, got, want)
		}
	}
}
