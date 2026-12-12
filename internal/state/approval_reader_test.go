package state

import (
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestModelAuditHistoryReplayAndReplication(t *testing.T) {
	source, replica := newTestStore(t), newTestStore(t)
	id, generation := makeDraft(t, source, "pi")
	started := startFixture(t, source, id, generation, testOwner)
	event := Event{ID: "audit", Value: domain.Event{"type": "permission", "requestId": "c762c3bb-b85a-449b-a8bd-97a9e43f6591", "title": "Model decision", "options": []any{}, "decision": "allow_once", "autoApproved": true, "autoApprovedReason": "model", "reasonCode": "allowed", "model": "redacted", "command": "pwd", "latencyMs": 12, "timestamp": "2026-12-12T12:00:00Z", "outcome": "completed", "masked": false}}
	update(t, source, func(tx *Tx) error {
		return tx.SaveOutput(id, started.Run.ID, []Event{event}, nil, &End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now())
	})
	copyCanonicalHistory(t, source, replica)
	for _, store := range []*Store{source, replica} {
		// Open again to force replay, as for restoring a compatible backup.
		reopened, err := Open(store.root)
		if err != nil {
			t.Fatal(err)
		}
		assertThread(t, reopened, id, func(thread domain.Thread) {
			if len(thread.Turns) != 1 {
				t.Fatalf("turns: %+v", thread.Turns)
			}
			var audit domain.Event
			for _, e := range thread.Turns[0].Events {
				if e["autoApprovedReason"] == "model" {
					audit = e
				}
			}
			if audit == nil || audit["decision"] != "allow_once" || audit["outcome"] != "completed" || thread.Status == "waiting_permission" {
				t.Fatalf("replayed audit: %+v thread=%s", audit, thread.Status)
			}
		})
	}
}

func TestModelAuditRequiresDecisionButLegacyPermissionStillReplays(t *testing.T) {
	legacy := domain.Event{"type": "permission", "requestId": "request", "title": "Approval", "options": []any{}}
	if !validEvent(legacy) {
		t.Fatal("legacy permission rejected")
	}
	audit := domain.Event{"type": "permission", "requestId": "request", "title": "Model decision", "options": []any{}, "autoApproved": true, "autoApprovedReason": "model"}
	if validEvent(audit) {
		t.Fatal("undecided model audit would become pending")
	}
	audit["decision"] = "allow_once"
	if !validEvent(audit) {
		t.Fatal("decided audit rejected")
	}
}
