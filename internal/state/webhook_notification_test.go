package state

import (
	"os"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func TestWebhookNotificationPendingFlagsAndMultiple(t *testing.T) {
	for _, tc := range []struct {
		name     string
		optIn    bool
		override string
	}{
		{"disabled", false, ""}, {"notify", true, ""}, {"override", true, "https://example.invalid/hook"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			id, gen := makeDraft(t, store, "codex")
			var run Started
			update(t, store, func(tx *Tx) error {
				var err error
				if tc.optIn {
					run, err = tx.StartCLIWithWebhook(id, gen, testOwner, time.Now(), WebhookNotification{Override: tc.override})
				} else {
					run, err = tx.StartCLI(id, gen, testOwner, time.Now())
				}
				return err
			})
			event := func(id string, masked bool, decision any) Event {
				return Event{id, domain.Event{"type": "permission", "requestId": id, "title": "hidden", "masked": masked, "decision": decision, "options": []any{map[string]any{"optionId": "opaque", "name": "Deny", "kind": "reject_once"}}}}
			}
			update(t, store, func(tx *Tx) error {
				return tx.SaveOutput(id, run.Run.ID, []Event{event("first", true, nil), event("second", false, nil), event("auto", false, "accept")}, nil, nil, time.Now())
			})
			update(t, store, func(tx *Tx) error {
				for _, request := range []string{"first", "second", "auto"} {
					got, err := tx.ClaimWebhookPermission(id, run.Run.TurnID, request)
					if err != nil {
						return err
					}
					if (got != nil) != (tc.optIn && request != "auto") {
						t.Fatalf("%s: claim=%v", request, got)
					}
					if got != nil && got.Override != tc.override {
						t.Fatalf("override=%q", got.Override)
					}
					duplicate, err := tx.ClaimWebhookPermission(id, run.Run.TurnID, request)
					if err != nil {
						return err
					}
					if duplicate != nil {
						t.Fatalf("duplicate %s", request)
					}
				}
				completion, err := tx.TakeWebhookNotification(id, run.Run.TurnID)
				if err != nil {
					return err
				}
				if (completion != nil) != tc.optIn {
					t.Fatalf("completion=%v", completion)
				}
				return nil
			})
		})
	}
}

func TestWebhookNotificationSubsessionSuppressed(t *testing.T) {
	store := newTestStore(t)
	id, gen := makeDraft(t, store, "codex")
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var child Started
	update(t, store, func(tx *Tx) error {
		parent, err := tx.StartCLI(id, gen, owner, time.Now())
		if err != nil {
			return err
		}
		record, childGen, err := tx.ReserveSubagent(id, parent.Run.ID, SubagentRequest{Prompt: "child", RequestID: "request"}, owner, time.Now())
		if err != nil {
			return err
		}
		child, err = tx.StartSubagent(record, childGen, owner, time.Now())
		return err
	})
	update(t, store, func(tx *Tx) error {
		if err := tx.saveWebhookNotification(child.Run.TurnID, WebhookNotification{Override: "https://example.invalid"}); err != nil {
			return err
		}
		return tx.SaveOutput(child.Thread.ID, child.Run.ID, []Event{{"permission", domain.Event{"type": "permission", "requestId": "opaque", "title": "hidden", "options": []any{}}}}, nil, nil, time.Now())
	})
	update(t, store, func(tx *Tx) error {
		claim, err := tx.ClaimWebhookPermission(child.Thread.ID, child.Run.TurnID, "opaque")
		if err == nil && claim != nil {
			t.Fatal("subsession claimed a webhook")
		}
		return err
	})
}
