package state

import (
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestSharedHandoffAndForkReplayAfterRewind(t *testing.T) {
	from, to, reader := newTestStore(t), newTestStore(t), newTestStore(t)
	b, link := sharedFixture(t, from, to)
	update(t, to, func(tx *Tx) error { return tx.append(b.ThreadID, b.At, b.Changes...) })

	parent := link.Parent.ThreadID
	save := func(id, prompt string) uint64 {
		var gen uint64
		update(t, from, func(tx *Tx) error {
			var err error
			_, gen, err = tx.SaveUIDraft(DraftInput{ID: id, Cwd: from.root, Draft: domain.Draft{Provider: "codex", Prompt: prompt}}, time.Now())
			return err
		})
		return gen
	}
	run := startFixture(t, from, parent, save(parent, "original"), testOwner).Run
	update(t, from, func(tx *Tx) error {
		return tx.SaveOutput(parent, run.ID, []Event{{ID: "msg", Value: domain.Event{"type": "text", "text": "original reply"}}}, nil, &End{TurnID: run.TurnID, Status: "completed"}, time.Now())
	})

	// Publish the fork only after its source reply has been replaced.
	var fork domain.Thread
	update(t, from, func(tx *Tx) error {
		var err error
		fork, _, err = tx.Fork(parent, run.TurnID, time.Now())
		if err == nil {
			if _, _, e := tx.HandoffSource(domain.ThreadRef{MachineID: from.machine, ThreadID: fork.ID}, to.machine, false); e == nil {
				t.Fatal("handed off an unpublished fork")
			}
		}
		return err
	})
	update(t, from, func(tx *Tx) error {
		_, err := tx.Rewind(parent, run.TurnID, run.TurnID, 0, time.Now())
		return err
	})
	startFixture(t, from, parent, save(parent, "replacement"), testOwner)
	startFixture(t, from, fork.ID, save(fork.ID, "continue"), testOwner)

	copyCanonicalHistory(t, to, reader)
	copyCanonicalHistory(t, from, reader)
	assertThread(t, reader, parent, func(th domain.Thread) {
		if len(th.Turns) != 2 || th.Turns[1].Prompt != "replacement" || len(th.ChildHandoffs) != 1 || th.ChildHandoffs[0] != link {
			t.Fatalf("unexpected parent: %+v", th)
		}
	})
	assertThread(t, reader, b.ThreadID, func(th domain.Thread) {
		if th.ParentHandoff == nil || *th.ParentHandoff != link || len(th.Turns) != 0 {
			t.Fatalf("unexpected handoff: %+v", th)
		}
	})
	assertThread(t, reader, fork.ID, func(th domain.Thread) {
		if th.ForkFrom != parent || len(th.Turns) != 3 || th.Turns[1].ID != run.TurnID || domain.TurnText(th.Turns[1]) != "original reply" || th.Turns[2].Prompt != "continue" {
			t.Fatalf("unexpected fork: %+v", th)
		}
	})
}
