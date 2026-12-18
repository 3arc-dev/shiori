package state

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func TestDeniedPermissionFinishesAsNeedsPermission(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "codex")
	started := startFixture(t, store, id, gen, testOwner)
	event := Event{"perm", domain.Event{"type": "permission", "requestId": "request-1", "title": "Test (dev.example.test)", "options": []any{map[string]any{"optionId": "decline", "name": "Decline"}}, "decision": "decline"}}
	update(t, store, func(tx *Tx) error {
		return tx.SaveOutput(id, started.Run.ID, []Event{event}, nil, &End{TurnID: started.Run.TurnID, Status: "needs_permission", ExitCode: 1}, time.Now())
	})
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.Status != "needs_permission" || thread.Running() || thread.Turns[0].Status != "needs_permission" {
			t.Fatalf("unexpected status: %+v", thread)
		}
	})
	data, err := os.ReadFile(store.CompletionFile())
	if err != nil || !bytes.Contains(data, []byte(`"status":"needs_permission"`)) {
		t.Fatalf("unexpected completion: %s: %v", data, err)
	}
}

func TestRecoveryCancelsPermissionAndProjectsCompletionOnce(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "codex")
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	owner.StartedAt += "-previous"
	start := startFixture(t, store, id, gen, owner)
	permission := Event{"perm", domain.Event{
		"type": "permission", "requestId": "fake-1", "title": "Read",
		"options": []any{map[string]any{"optionId": "allow", "name": "Allow"}},
	}}
	update(t, store, func(tx *Tx) error {
		return tx.SaveOutput(id, start.Run.ID, []Event{permission}, nil, nil, time.Now())
	})
	if err := os.MkdirAll(store.CompletionFile(), 0700); err != nil {
		t.Fatal(err)
	}
	update(t, store, func(tx *Tx) error {
		if err := tx.Recover(time.Now()); err != nil {
			return err
		}
		if len(tx.Diagnostics) == 0 {
			t.Fatal("completion projection failure was not diagnosed")
		}
		return nil
	})
	assertThread(t, store, id, func(thread domain.Thread) {
		turn := thread.Turns[0]
		if turn.Status != "stopped" || turn.Events[1]["decision"] != "cancelled" {
			t.Fatalf("turn was not recovered: %+v", turn)
		}
	})
	if err := os.Remove(store.CompletionFile()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.CompletionFile(), []byte("{\"broken\""), 0600); err != nil {
		t.Fatal(err)
	}
	update(t, store, func(tx *Tx) error { return tx.Recover(time.Now()) })
	data, err := os.ReadFile(store.CompletionFile())
	if err != nil || bytes.Count(data, []byte{'\n'}) != 1 || !bytes.Contains(data, []byte(start.Run.TurnID)) {
		t.Fatalf("unexpected completion projection %q: %v", data, err)
	}
	update(t, store, func(tx *Tx) error {
		if err := writeJSON(tx.runPath(id), start.Run, true); err != nil {
			return err
		}
		return tx.Recover(time.Now())
	})
	replayed, err := os.ReadFile(store.CompletionFile())
	if err != nil || !bytes.Equal(replayed, data) {
		t.Fatal("completion was duplicated")
	}
	matches, err := filepath.Glob(store.CompletionFile() + ".partial-*")
	if err != nil || len(matches) != 1 {
		t.Fatal("partial tail was not quarantined")
	}
}

func TestHistoryFilesFollowFlushCount(t *testing.T) {
	for _, chunks := range []int{10, 10000} {
		t.Run(fmt.Sprintf("%d-chunks", chunks), func(t *testing.T) {
			store := newTestStore(t)
			id, gen := makeDraft(t, store, "codex")
			turn := startFixture(t, store, id, gen, testOwner)
			for i := 0; i < 2; i++ {
				var text strings.Builder
				for j := 0; j < chunks/2; j++ {
					text.WriteString("x")
				}
				update(t, store, func(tx *Tx) error {
					events := []Event{{fmt.Sprintf("text-%d", i), domain.Event{"type": "text", "text": text.String()}}}
					return tx.SaveOutput(id, turn.Run.ID, events, nil, nil, time.Now())
				})
			}
			update(t, store, func(tx *Tx) error {
				return tx.SaveOutput(id, turn.Run.ID, nil, nil, &End{TurnID: turn.Run.TurnID, Status: "completed"}, time.Now())
			})
			files, err := os.ReadDir(historyPath(store))
			if err != nil || len(files) != 4 {
				t.Fatalf("files = %d; err = %v", len(files), err)
			}
			before := time.Now()
			assertThread(t, store, id, func(thread domain.Thread) {
				events := thread.Turns[0].Events
				if len(events) != 3 || len(events[1]["text"].(string))+len(events[2]["text"].(string)) != chunks {
					t.Fatalf("unexpected replay: %+v", events)
				}
			})
			t.Logf("chunks=%d files=%d replay=%s", chunks, len(files), time.Since(before))
		})
	}
}

func TestFollowUpDraftPreservesThreadStatus(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "codex")
	started := startFixture(t, store, id, gen, testOwner)
	update(t, store, func(tx *Tx) error {
		return tx.SaveOutput(id, started.Run.ID, nil, nil, &End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now())
	})
	update(t, store, func(tx *Tx) error {
		_, _, err := tx.SaveUIDraft(DraftInput{ID: id, Draft: domain.Draft{Provider: "codex", Prompt: "follow up"}}, time.Now())
		return err
	})
	assertThread(t, store, id, func(thread domain.Thread) {
		if thread.Status != "idle" || thread.Draft == nil || thread.Draft.Prompt != "follow up" {
			t.Fatalf("follow-up draft changed thread state: %+v", thread)
		}
	})
}

func TestAttachRejectsAGYOnJSONLPath(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "agy")
	started := startFixture(t, store, id, gen, testOwner)
	update(t, store, func(tx *Tx) error {
		err := tx.Attach(id, started.Run.ID, runner.Identity{PID: testOwner.PID, PGID: testOwner.PGID, UID: testOwner.UID, StartedAt: "child"})
		if !errors.Is(err, domain.ErrJSONLRunnerNotAGY) {
			t.Fatalf("attach error = %v", err)
		}
		if strings.Contains(err.Error(), "cannot be launched from the CLI") {
			t.Fatalf("stale agy message: %v", err)
		}
		return nil
	})
}

func TestClaimWebhookPermissionOnceWithoutConsumingCompletion(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "codex")
	var started Started
	update(t, store, func(tx *Tx) error {
		var err error
		started, err = tx.StartCLIWithWebhook(id, gen, testOwner, time.Now(), WebhookNotification{Override: "https://example.invalid"})
		return err
	})
	update(t, store, func(tx *Tx) error {
		claim, err := tx.ClaimWebhookPermission(id, started.Run.TurnID, "same-request")
		if err == nil && claim != nil {
			t.Fatal("claimed a request that was not pending")
		}
		return err
	})
	update(t, store, func(tx *Tx) error {
		return tx.SaveOutput(id, started.Run.ID, []Event{{"perm", domain.Event{"type": "permission", "requestId": "same-request", "title": "Test", "options": []any{}}}}, nil, nil, time.Now())
	})
	update(t, store, func(tx *Tx) error {
		first, err := tx.ClaimWebhookPermission(id, started.Run.TurnID, "same-request")
		if err != nil {
			return err
		}
		if first == nil {
			t.Fatal("first claim missing")
		}
		second, err := tx.ClaimWebhookPermission(id, started.Run.TurnID, "same-request")
		if err != nil {
			return err
		}
		if second != nil {
			t.Fatal("duplicate claim")
		}
		done, err := tx.TakeWebhookNotification(id, started.Run.TurnID)
		if err != nil {
			return err
		}
		if done == nil || done.Override != "https://example.invalid" {
			t.Fatal("completion notification was consumed")
		}
		return nil
	})
}

func TestDiskFullAfterHistoryCommit(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "codex")
	started := startFixture(t, store, id, gen, testOwner)
	file := store.CompletionFile()
	if err := os.MkdirAll(file, 0700); err != nil {
		t.Fatal(err)
	}
	err := store.Update(func(tx *Tx) error {
		return tx.SaveOutput(id, started.Run.ID, nil, nil, &End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now())
	})
	if err == nil {
		t.Fatal("expected completion write failure")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	got, err := store.FinishDiskFull(t.Context(), started, nil, nil)
	if err != nil || got.Status != "idle" {
		t.Fatalf("committed result changed: %+v %v", got, err)
	}
	data, err := os.ReadFile(file)
	if err != nil || bytes.Count(data, []byte(started.Run.TurnID)) != 1 {
		t.Fatalf("completion: %s %v", data, err)
	}
}
