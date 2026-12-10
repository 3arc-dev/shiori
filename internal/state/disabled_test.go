package state

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

const disabledMessage = "agy is currently disabled"

// Verify first that disabling another provider leaves codex drafting and running available.
func TestDisabledProviderKeepsOtherProvidersWorking(t *testing.T) {
	s := newTestStore(t)
	id, generation := makeDraft(t, s, "codex")
	start := startFixture(t, s, id, generation, testOwner)
	update(t, s, func(tx *Tx) error {
		return tx.SaveOutput(id, start.Run.ID, nil, nil, &End{TurnID: start.Run.TurnID, Status: "completed"}, time.Now())
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Status != "idle" {
			t.Fatalf("codex thread status: %s", thread.Status)
		}
	})
}

func TestDisabledProviderRejectsLaunchAndDraft(t *testing.T) {
	s := newTestStore(t)
	// Disable agy explicitly because the default enables all providers.
	previous := domain.DisabledProviders
	domain.DisabledProviders = []string{"agy"}
	t.Cleanup(func() { domain.DisabledProviders = previous })
	// Reject new drafts for a disabled provider.
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SaveDraft(DraftInput{
			Draft: domain.Draft{Prompt: "hello", Provider: "agy"}, Cwd: s.root,
		}, time.Now())
		if err == nil || !strings.Contains(err.Error(), disabledMessage) {
			t.Fatalf("expected disabled rejection, got %v", err)
		}
		return nil
	})

	// Existing agy threads remain readable. Both the CLI and UI must reject new runs.
	enableAllProvidersForTest(t)
	id, generation := makeDraft(t, s, "agy")
	domain.DisabledProviders = []string{"agy"}
	err := s.Read(func(tx *Tx) error {
		thread, err := tx.Get(id, nil)
		if err != nil || thread.Provider != "agy" || thread.Status != "draft" {
			t.Fatalf("agy thread must stay readable: %+v %v", thread, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, start := range []func(*Tx) error{
		func(tx *Tx) error {
			_, err := tx.StartCLI(id, generation, testOwner, time.Now())
			return err
		},
		func(tx *Tx) error {
			_, err := tx.StartUI(id, generation, testOwner, time.Now())
			return err
		},
	} {
		if err := s.Update(start); err == nil || !strings.Contains(err.Error(), disabledMessage) {
			t.Fatalf("expected disabled launch rejection, got %v", err)
		}
	}
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Status != "draft" || len(thread.Turns) != 0 {
			t.Fatalf("agy draft was consumed: %+v", thread)
		}
	})
}

func TestHandoffDisabledProviderChild(t *testing.T) {
	s := newTestStore(t)
	previous := domain.DisabledProviders
	domain.DisabledProviders = []string{"agy"}
	t.Cleanup(func() { domain.DisabledProviders = previous })
	id := finishedFixture(t, s)
	params := handoffParams("agy")
	params.Effort = ""
	params.NoMemo = true
	if _, err := beginPlanErr(t, s, id, params); err == nil || !strings.Contains(err.Error(), disabledMessage) {
		t.Fatalf("expected disabled handoff rejection, got %v", err)
	}
	if _, err := beginPlanErr(t, s, id, params); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("disabled handoff must be an invalid request: %v", err)
	}
}
