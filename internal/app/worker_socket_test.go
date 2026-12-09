package app

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestUIStopsOnlyMatchingWorkerRun(t *testing.T) {
	for _, provider := range []string{"pi", "agy"} {
		t.Run(provider, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "sw-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(root)
			store, err := state.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			var thread domain.Thread
			var gen uint64
			if err := store.Update(func(tx *state.Tx) error {
				var e error
				thread, gen, e = tx.SaveDraft(state.DraftInput{Cwd: root, Draft: domain.Draft{Provider: provider, Prompt: "child"}}, time.Now())
				return e
			}); err != nil {
				t.Fatal(err)
			}
			started, err := StartCLI(store, thread.ID, gen)
			if err != nil {
				t.Fatal(err)
			}
			if provider == "agy" {
				if err := store.Update(func(tx *state.Tx) error { return tx.LinkACP(thread.ID, started.Run.ID, "acp-process-instance") }); err != nil {
					t.Fatal(err)
				}
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cleanup, err := StartWorkerControlSocket(context.Background(), store, started, cancel)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			path, _ := permissionSocketPath(root, thread.ID+"-control")
			for _, target := range []workerStopParams{{thread.ID, "wrong", started.Run.TurnID}, {thread.ID, started.Run.ID, "wrong"}} {
				if err := callRunSocket(context.Background(), path, "run.stop", target); err == nil {
					t.Fatal("stale stop accepted")
				}
			}
			if ctx.Err() != nil {
				t.Fatal("stale request cancelled worker")
			}
			ui, err := NewUI(context.Background(), store, func(error) {})
			if err != nil {
				t.Fatal(err)
			}
			defer ui.Close()
			if err := ui.Stop(thread.ID); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
				t.Fatal("worker not cancelled")
			}
			if err := store.Update(func(tx *state.Tx) error {
				return tx.SaveOutput(thread.ID, started.Run.ID, nil, nil, &state.End{TurnID: started.Run.TurnID, Status: "stopped"}, time.Now())
			}); err != nil {
				t.Fatal(err)
			}
			if err := ui.Stop(thread.ID); !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("finished stop: %v", err)
			}
			// The old worker socket cannot cancel a subsequent turn on the same thread.
			if err := store.Update(func(tx *state.Tx) error {
				var e error
				_, gen, e = tx.SaveDraft(state.DraftInput{ID: thread.ID, Draft: domain.Draft{Prompt: "again"}}, time.Now())
				return e
			}); err != nil {
				t.Fatal(err)
			}
			next, err := StartCLI(store, thread.ID, gen)
			if err != nil {
				t.Fatal(err)
			}
			if next.Run.ID == started.Run.ID {
				t.Fatal("run ID reused")
			}
			if err := ui.Stop(thread.ID); err == nil {
				t.Fatal("old socket accepted new run")
			}

		})
	}
}
