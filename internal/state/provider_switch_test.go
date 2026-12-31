package state

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func TestSaveDraftAllowsProviderSwitchMidThread(t *testing.T) {
	root := t.TempDir()
	store, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	owner := runner.Identity{PID: os.Getpid(), PGID: os.Getpid(), UID: os.Getuid(), StartedAt: "2026-12-01T00:00:00Z"}
	model := "gpt-5"
	fast := true

	var thread domain.Thread
	var gen uint64
	if err := store.Update(func(tx *Tx) error {
		var err error
		thread, gen, err = tx.SaveUIDraft(DraftInput{
			Cwd:            root,
			PermissionMode: "sandbox_read_only",
			Fast:           &fast,
			SuggestNext:    new(bool),
			Draft: domain.Draft{
				Provider: "codex",
				Prompt:   "first turn",
				Model:    &model,
				Effort:   domain.StringJSON("high"),
				Fast:     true,
			},
		}, now)
		if err != nil {
			return err
		}
		started, err := tx.StartUI(thread.ID, gen, owner, now.Add(time.Second))
		if err != nil {
			return err
		}
		session := "codex-session-1"
		return tx.SaveOutput(thread.ID, started.Run.ID, []Event{
			{ID: "e1", Value: domain.Event{"type": "text", "text": "done"}},
			{ID: "e2", Value: domain.Event{"type": "status", "status": "idle"}},
		}, &session, &End{TurnID: started.Run.TurnID, Status: "completed"}, now.Add(2*time.Second))
	}); err != nil {
		t.Fatal(err)
	}

	// Switch provider from codex -> agy on an already-executed thread.
	agyModel := "claude-sonnet"
	var switched domain.Thread
	if err := store.Update(func(tx *Tx) error {
		var err error
		switched, gen, err = tx.SaveUIDraft(DraftInput{
			ID: thread.ID,
			Draft: domain.Draft{
				Provider: "agy",
				Prompt:   "second turn on agy",
				Model:    &agyModel,
			},
		}, now.Add(3*time.Second))
		return err
	}); err != nil {
		t.Fatalf("provider switch failed: %v", err)
	}
	if switched.Provider != "agy" {
		t.Fatalf("Provider = %q, want agy", switched.Provider)
	}
	if switched.ProviderSessionID != nil {
		t.Fatalf("ProviderSessionID = %v, want nil after provider switch", *switched.ProviderSessionID)
	}
	if switched.PermissionMode != "agy_plan" {
		t.Fatalf("PermissionMode = %q, want agy_plan translated from sandbox_read_only", switched.PermissionMode)
	}
	if switched.Model == nil || *switched.Model != agyModel || switched.Fast != nil {
		t.Fatalf("model/fast = %v/%v, want %q/nil", switched.Model, switched.Fast, agyModel)
	}
	if len(switched.Turns) != 1 {
		t.Fatalf("existing turns were lost: %d", len(switched.Turns))
	}

	// List also reflects the updated provider.
	if err := store.Read(func(tx *Tx) error {
		if next, err := tx.SuggestNext(thread.ID); err != nil || next == nil || *next {
			t.Fatalf("expected suggestions to stay disabled after provider switch, got %v, %v", next, err)
		}
		list, err := tx.List(nil)
		if err != nil {
			return err
		}
		if len(list) != 1 || list[0].Provider != "agy" {
			t.Fatalf("List = %+v, want provider=agy", list)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Run and complete a turn on the new provider; completion log must record "agy".
	if err := store.Update(func(tx *Tx) error {
		started, err := tx.StartUI(thread.ID, gen, owner, now.Add(4*time.Second))
		if err != nil {
			return err
		}
		if started.Thread.Provider != "agy" {
			t.Fatalf("started.Thread.Provider = %q, want agy", started.Thread.Provider)
		}
		session := "agy-session-1"
		return tx.SaveOutput(thread.ID, started.Run.ID, []Event{
			{ID: "e1", Value: domain.Event{"type": "text", "text": "agy reply"}},
			{ID: "e2", Value: domain.Event{"type": "status", "status": "idle"}},
		}, &session, &End{TurnID: started.Run.TurnID, Status: "completed"}, now.Add(5*time.Second))
	}); err != nil {
		t.Fatal(err)
	}

	rawCompletions, err := os.ReadFile(store.CompletionFile())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawCompletions)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 completion lines, got %d: %s", len(lines), string(rawCompletions))
	}
	var lastCompletion domain.Completion
	if err := json.Unmarshal([]byte(lines[1]), &lastCompletion); err != nil {
		t.Fatal(err)
	}
	if lastCompletion.Provider != "agy" {
		t.Fatalf("completion provider = %q, want agy", lastCompletion.Provider)
	}

	// Dangerous permission mode is never copied across providers.
	if err := store.Update(func(tx *Tx) error {
		if err := tx.SetPermissionMode(thread.ID, "allow_all"); err != nil {
			return err
		}
		// CLI SaveDraft (ui=false) without model clears stale agy model/effort/fast.
		next, _, err := tx.SaveDraft(DraftInput{
			ID:    thread.ID,
			Draft: domain.Draft{Provider: "codex", Prompt: "back to codex"},
		}, now.Add(6*time.Second))
		if err != nil {
			return err
		}
		if next.Provider != "codex" || next.PermissionMode != "inherit" || next.Model != nil || next.ProviderSessionID != nil {
			t.Fatalf("unexpected codex switch state: %+v", next)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Reopening the store cleanly replays history and local thread without diagnostics.
	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Read(func(tx *Tx) error {
		if len(tx.Diagnostics) != 0 {
			t.Fatalf("unexpected diagnostics: %+v", tx.Diagnostics)
		}
		got, err := tx.Get(thread.ID, nil)
		if err != nil {
			return err
		}
		if got.Provider != "codex" || got.PermissionMode != "inherit" || len(got.Turns) != 2 {
			t.Fatalf("reopened thread = %+v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Running thread still rejects provider and permission changes.
	if err := store.Update(func(tx *Tx) error {
		latestGen, err := tx.DraftGeneration(thread.ID)
		if err != nil {
			return err
		}
		if _, err := tx.StartUI(thread.ID, latestGen, owner, now.Add(7*time.Second)); err != nil {
			return err
		}
		if _, _, err := tx.SaveUIDraft(DraftInput{ID: thread.ID, Draft: domain.Draft{Provider: "pi", Prompt: "x"}}, now.Add(8*time.Second)); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("running provider switch err = %v, want conflict", err)
		}
		if err := tx.SetPermissionMode(thread.ID, "sandbox_read_only"); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("running permission change err = %v, want conflict", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
