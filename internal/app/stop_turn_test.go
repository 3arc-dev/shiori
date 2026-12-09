package app

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestStopTurnChecksOwnershipAndTurn(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var started state.Started
	if err := store.Update(func(tx *state.Tx) error {
		thread, gen, err := tx.SaveUIDraft(state.DraftInput{Cwd: t.TempDir(), Draft: domain.Draft{Provider: "pi", Prompt: "test"}}, time.Now())
		if err != nil {
			return err
		}
		started, err = tx.StartUI(thread.ID, gen, owner, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u := &UI{store: store, active: map[string]*uiRun{started.Thread.ID: {started: started, cancel: cancel}}}
	other, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	if err := u.StopTurn(started.Thread.ID, other); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("wrong turn: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("wrong turn cancelled job")
	}
	if err := u.StopTurn(started.Thread.ID, started.Run.TurnID); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil {
		t.Fatal("matching turn not cancelled")
	}
}
