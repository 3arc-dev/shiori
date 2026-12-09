package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestLegacyErrorHistoryDefaultsToUnknownKind(t *testing.T) {
	s := newTestStore(t)
	id, gen := makeDraft(t, s, "codex")
	started := startFixture(t, s, id, gen, testOwner)

	// Simulate an older history batch whose finish record has no errorKind or resetAt.
	legacyFinish := map[string]any{
		"version":   1,
		"machineId": s.machine,
		"seq":       2,
		"threadId":  id,
		"at":        domain.Timestamp(time.Now()),
		"changes": []map[string]any{
			{
				"kind": "events",
				"events": []map[string]any{
					{"id": "e1", "value": map[string]any{"type": "error", "message": "legacy failure message"}},
					{"id": "e2", "value": map[string]any{"type": "status", "status": "error"}},
				},
			},
			{
				"kind": "finish",
				"finish": map[string]any{
					"turnId":   started.Run.TurnID,
					"status":   "error",
					"exitCode": 1,
					"error":    "legacy failure message",
				},
			},
		},
	}
	data, err := json.Marshal(legacyFinish)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(historyPath(s), fileName(2)), append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	// Re-open store so history is replayed from disk.
	reopened, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	assertThread(t, reopened, id, func(thread domain.Thread) {
		if thread.Status != "error" {
			t.Fatalf("status = %q, want error", thread.Status)
		}
		if thread.ErrorKind != domain.ErrorKindUnknown {
			t.Fatalf("thread.ErrorKind = %q, want unknown", thread.ErrorKind)
		}
		if thread.Error != "legacy failure message" {
			t.Fatalf("thread.Error = %q, want legacy failure message", thread.Error)
		}
		if len(thread.Turns) != 1 || thread.Turns[0].ErrorKind != domain.ErrorKindUnknown {
			t.Fatalf("turn.ErrorKind = %+v, want unknown", thread.Turns)
		}
	})
}

func TestStructuredErrorPersistedAndClearedOnNextSuccess(t *testing.T) {
	s := newTestStore(t)
	id, gen := makeDraft(t, s, "codex")
	started := startFixture(t, s, id, gen, testOwner)
	msg := "You've hit your usage limit. Try again at 2026-11-29T03:00:00Z."
	update(t, s, func(tx *Tx) error {
		return tx.SaveOutput(id, started.Run.ID, []Event{
			{ID: "e1", Value: domain.Event{"type": "error", "kind": "usage_limit", "message": msg, "resetAt": "2026-11-29T03:00:00Z"}},
			{ID: "e2", Value: domain.Event{"type": "status", "status": "error"}},
		}, nil, &End{
			TurnID:    started.Run.TurnID,
			Status:    "error",
			ExitCode:  1,
			Error:     &msg,
			ErrorKind: domain.ErrorKindUsageLimit,
			ResetAt:   "2026-11-29T03:00:00Z",
		}, time.Now())
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.ErrorKind != domain.ErrorKindUsageLimit || thread.Error != msg || thread.ErrorResetAt != "2026-11-29T03:00:00Z" {
			t.Fatalf("unexpected thread error fields: %+v", thread)
		}
	})

	// Next turn succeeds -> thread-level error is cleared, previous turn keeps its error.
	var nextGen uint64
	update(t, s, func(tx *Tx) error {
		_, g, err := tx.SaveDraft(DraftInput{ID: id, Draft: domain.Draft{Provider: "codex", Prompt: "retry"}}, time.Now())
		nextGen = g
		return err
	})
	started2 := startFixture(t, s, id, nextGen, testOwner)
	update(t, s, func(tx *Tx) error {
		return tx.SaveOutput(id, started2.Run.ID, []Event{
			{ID: "e1", Value: domain.Event{"type": "text", "text": "ok"}},
			{ID: "e2", Value: domain.Event{"type": "status", "status": "idle"}},
		}, nil, &End{TurnID: started2.Run.TurnID, Status: "completed"}, time.Now())
	})
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Status != "idle" || thread.ErrorKind != "" || thread.Error != "" || thread.ErrorResetAt != "" {
			t.Fatalf("thread error should be cleared after success: %+v", thread)
		}
		if len(thread.Turns) != 2 || thread.Turns[0].ErrorKind != domain.ErrorKindUsageLimit {
			t.Fatalf("first turn should retain its errorKind: %+v", thread.Turns)
		}
	})
}
