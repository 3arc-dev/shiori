package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestForkReplyBoundaryAndReplay(t *testing.T) {
	s := newTestStore(t)
	save := func(id, provider, prompt string) (string, uint64) {
		var thread domain.Thread
		var generation uint64
		update(t, s, func(tx *Tx) error {
			var err error
			thread, generation, err = tx.SaveUIDraft(DraftInput{ID: id, Cwd: s.root, Draft: domain.Draft{Provider: provider, Prompt: prompt}}, time.Now())
			return err
		})
		return thread.ID, generation
	}
	finish := func(run Started, answer string) {
		update(t, s, func(tx *Tx) error {
			session := "session-" + run.Thread.ID
			return tx.SaveOutput(run.Thread.ID, run.Run.ID, []Event{
				{"msg", domain.Event{"type": "text", "text": answer}},
				{"followup", domain.Event{"type": "raw", "line": "Follow-up", "subtype": "steer", "prompt": "direction-" + answer}},
				{"hidden", domain.Event{"type": "thought", "text": "private-thought"}},
			}, &session, &End{TurnID: run.Run.TurnID, Status: "completed", CodexTurnID: "native-" + run.Run.TurnID}, time.Now())
		})
	}
	var id, cut string
	for _, msg := range []string{"one", "two", "three", "four", "later"} {
		var gen uint64
		id, gen = save(id, "codex", msg)
		run := startFixture(t, s, id, gen, testOwner)
		finish(run, "answer-"+msg)
		if msg == "four" {
			cut = run.Run.TurnID
		}
	}
	fork := func(parent string) domain.Thread {
		var child domain.Thread
		update(t, s, func(tx *Tx) error {
			var err error
			child, _, err = tx.Fork(parent, cut, time.Now())
			return err
		})
		if len(child.Turns) != 4 || child.ForkFrom != parent || child.ForkTurnID != cut || child.ProviderSessionID != nil || child.Draft == nil || child.Draft.Prompt != "" {
			t.Fatalf("bad draft: %+v", child)
		}
		return child
	}
	child := fork(id)
	_, gen := save(child.ID, "claude", "new direction")
	run := startFixture(t, s, child.ID, gen, testOwner)
	if run.CodexFork != nil || !strings.Contains(run.ForkContext, "answer-one") || !strings.Contains(run.ForkContext, "direction-answer-four") || strings.Contains(run.ForkContext, "later") || strings.Contains(run.ForkContext, "private-thought") {
		t.Fatal(run.ForkContext)
	}
	finish(run, "child reply")
	nested := fork(child.ID)
	if nested.Provider != "codex" {
		t.Fatal(nested.Provider)
	}
	_, gen = save(nested.ID, "codex", "third direction")
	native := startFixture(t, s, nested.ID, gen, testOwner)
	if native.CodexFork == nil || native.CodexFork.ThreadID != "session-"+id || native.CodexFork.TurnID != "native-"+cut {
		t.Fatal(native.CodexFork)
	}
	finish(native, "nested reply")
	remote := newTestStore(t)
	copyCanonicalHistory(t, s, remote)
	assertThread(t, remote, nested.ID, func(thread domain.Thread) {
		if !thread.ReadOnly || thread.ForkFrom != child.ID || len(thread.Turns) != 5 || thread.Turns[4].Prompt != "third direction" {
			t.Fatalf("bad replay: %+v", thread)
		}
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if len(thread.Turns) != 5 || thread.Turns[4].Prompt != "later" || *thread.ProviderSessionID != "session-"+id {
			t.Fatal("parent changed")
		}
	})
}

func TestForkOversizedTranscript(t *testing.T) {
	s := newTestStore(t)
	long := strings.Repeat("栞", forkInlineBytes)
	update(t, s, func(tx *Tx) error {
		context, err := tx.forkContext("child", []domain.Turn{{Prompt: long}, {Prompt: "recent"}}, domain.Draft{Prompt: "next"})
		if err != nil {
			return err
		}
		path := filepath.Join(s.root, "local", "forks", "child.md")
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(context, path) || !strings.Contains(context, "recent") || !utf8.ValidString(context) || len(context) > forkInlineBytes || !strings.Contains(string(data), long) || !strings.Contains(string(data), "recent") {
			t.Fatal("missing transcript or incorrect inline excerpt")
		}
		return nil
	})
}
