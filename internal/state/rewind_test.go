package state

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestRewindUndoAndCommit(t *testing.T) {
	s := newTestStore(t)
	var id string
	save := func(threadID, provider, prompt string) uint64 {
		var gen uint64
		update(t, s, func(tx *Tx) error {
			model := "current"
			d := domain.Draft{Provider: provider, Prompt: prompt, Model: &model, Attachments: []domain.Attachment{{Text: "attachment-" + prompt}}}
			thread, g, err := tx.SaveUIDraft(DraftInput{ID: threadID, Cwd: s.root, Draft: d}, time.Now())
			if id == "" {
				id = thread.ID
			}
			gen = g
			return err
		})
		return gen
	}
	finish := func(run Started) {
		update(t, s, func(tx *Tx) error {
			session := "session-" + run.Thread.ID
			return tx.SaveOutput(run.Thread.ID, run.Run.ID, []Event{{ID: "msg", Value: domain.Event{"type": "text", "text": "answer-" + run.Prompt}}}, &session, &End{TurnID: run.Run.TurnID, Status: "completed", CodexTurnID: "provider-" + run.Run.TurnID}, time.Now())
		})
	}
	var ids []string
	for _, prompt := range []string{"one", "two", "three", "four", "replace", "later"} {
		gen := save(id, "codex", prompt)
		run := startFixture(t, s, id, gen, testOwner)
		finish(run)
		ids = append(ids, run.Run.TurnID)
	}
	var child domain.Thread
	update(t, s, func(tx *Tx) error {
		var err error
		child, _, err = tx.Fork(id, ids[5], time.Now())
		return err
	})
	saved := save(id, "codex", "original draft")
	var original domain.Thread
	assertThread(t, s, id, func(thread domain.Thread) { original = thread })
	rewind := func(target string, expected uint64) uint64 {
		var gen uint64
		update(t, s, func(tx *Tx) error {
			var err error
			gen, err = tx.Rewind(id, target, ids[5], expected, time.Now())
			return err
		})
		return gen
	}
	update(t, s, func(tx *Tx) error {
		for _, bad := range []struct {
			target, last string
			gen          uint64
		}{{"missing", ids[5], saved}, {ids[3], ids[4], saved}, {ids[2], ids[5], saved - 1}} {
			if _, err := tx.Rewind(id, bad.target, bad.last, bad.gen, time.Now()); !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("stale rewind: %v", err)
			}
		}
		return nil
	})
	gen := rewind(ids[0], saved)
	var err error
	s, err = Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.RewindTurnID != ids[0] || len(thread.Turns) != 0 || thread.ProviderSessionID != nil || thread.Draft.Prompt != "one" || thread.Draft.Attachments[0].Text != "attachment-one" || *thread.Draft.Model != "current" {
			t.Fatalf("rewind: %+v", thread)
		}
	})
	edited := save(id, "claude", "discard this")
	update(t, s, func(tx *Tx) error {
		if _, err := tx.UndoRewind(id, gen, time.Now()); !errors.Is(err, domain.ErrConflict) {
			t.Fatal("stale undo accepted")
		}
		if _, _, err := tx.Fork(id, ids[5], time.Now()); !errors.Is(err, domain.ErrConflict) {
			t.Fatal("hidden fork target accepted")
		}
		saved, err = tx.UndoRewind(id, edited, time.Now())
		return err
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.RewindTurnID != "" || !reflect.DeepEqual(thread.Turns, original.Turns) || !reflect.DeepEqual(thread.Draft, original.Draft) || *thread.ProviderSessionID != *original.ProviderSessionID || thread.Provider != original.Provider {
			t.Fatal("undo did not restore prior state")
		}
	})
	rewind(ids[4], saved)
	edited = save(id, "claude", "new prompt")
	replacement := startFixture(t, s, id, edited, testOwner)
	if replacement.CodexFork != nil || replacement.Thread.ProviderSessionID != nil || len(replacement.PriorTurns) != 0 || !strings.Contains(replacement.ForkContext, "answer-one") || !strings.Contains(replacement.ForkContext, "answer-four") || strings.Contains(replacement.ForkContext, "replace") || strings.Contains(replacement.ForkContext, "later") {
		t.Fatalf("wrong context: %s", replacement.ForkContext)
	}
	finish(replacement)
	update(t, s, func(tx *Tx) error {
		if _, err := tx.UndoRewind(id, edited, time.Now()); !errors.Is(err, domain.ErrConflict) {
			t.Fatal("undo after send accepted")
		}
		return nil
	})
	// A draft forked before the rewind still points into the original history.
	fork := startFixture(t, s, child.ID, save(child.ID, "claude", "continue fork"), testOwner)
	if !strings.Contains(fork.ForkContext, "answer-later") || strings.Contains(fork.ForkContext, "new prompt") {
		t.Fatal(fork.ForkContext)
	}
	finish(fork)
	remote := newTestStore(t)
	copyCanonicalHistory(t, s, remote)
	assertThread(t, remote, id, func(thread domain.Thread) {
		if len(thread.Turns) != 5 || thread.Turns[4].Prompt != "new prompt" || thread.RewindTurnID != "" {
			t.Fatalf("replay: %+v", thread)
		}
	})
	assertThread(t, remote, child.ID, func(thread domain.Thread) {
		if len(thread.Turns) != 7 || thread.Turns[5].ID != ids[5] {
			t.Fatal("fork prefix changed")
		}
	})
	// Rewind again, preserving current provider, then switch back to Codex.
	update(t, s, func(tx *Tx) error {
		_, err := tx.Rewind(id, ids[3], replacement.Run.TurnID, 0, time.Now())
		return err
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Draft.Provider != "claude" {
			t.Fatal("changed provider")
		}
	})
	native := startFixture(t, s, id, save(id, "codex", "alternative"), testOwner)
	if native.CodexFork == nil || native.CodexFork.TurnID != "provider-"+ids[2] || native.Thread.ProviderSessionID != nil {
		t.Fatal("wrong checkpoint")
	}
}

func TestRewindFirstPromptStartsFresh(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	var turn string
	assertThread(t, s, id, func(thread domain.Thread) { turn = thread.Turns[0].ID })
	var gen uint64
	update(t, s, func(tx *Tx) error {
		var err error
		gen, err = tx.Rewind(id, turn, turn, 0, time.Now())
		if err != nil {
			return err
		}
		if _, err := tx.Enqueue(id, "queue", nil, time.Now()); !errors.Is(err, domain.ErrConflict) {
			t.Fatal("queued during rewind")
		}
		if _, err := tx.UndoRewind(id, gen, time.Now()); err != nil {
			return err
		}
		gen, err = tx.Rewind(id, turn, turn, 0, time.Now())
		return err
	})
	run := startFixture(t, s, id, gen, testOwner)
	if run.Prompt != "hello" || len(run.Thread.Turns) != 1 || run.CodexFork != nil || run.ForkContext != "" || len(run.PriorTurns) != 0 || run.Thread.RewindTurnID != "" {
		t.Fatalf("first prompt: %+v", run)
	}
}
