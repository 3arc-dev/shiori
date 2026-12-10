package state

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func TestSubagentResultRecoversAfterParentQueueWriteFailure(t *testing.T) {
	store := newTestStore(t)
	parentID, generation := makeDraft(t, store, "pi")
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var child Started
	queuePath := filepath.Join(store.Root(), "local", "queues", parentID+".json")
	update(t, store, func(tx *Tx) error {
		now := time.Now()
		parent, err := tx.StartCLI(parentID, generation, owner, now)
		if err != nil {
			return err
		}
		link, gen, err := tx.ReserveSubagent(parentID, parent.Run.ID, SubagentRequest{
			Prompt: "child task", RequestID: "test-result",
		}, owner, now)
		if err != nil {
			return err
		}
		child, err = tx.StartSubagent(link, gen, owner, now)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(queuePath, 0700); err != nil {
			return err
		}
		return tx.SaveOutput(link.ChildID, child.Run.ID, []Event{{"text", domain.Event{"type": "text", "text": "child answer"}}},
			nil, &End{TurnID: child.Run.TurnID, Status: "completed"}, now)
	})
	data, err := os.ReadFile(store.CompletionFile())
	if err != nil || !bytes.Contains(data, []byte(child.Run.TurnID)) {
		t.Fatalf("parent queue failure prevented child completion: %s %v", data, err)
	}
	if err := os.Remove(queuePath); err != nil {
		t.Fatal(err)
	}
	update(t, store, func(tx *Tx) error {
		now := time.Now()
		if err := tx.Recover(now); err != nil {
			return err
		}
		messages, err := tx.loadQueue(parentID)
		if err != nil || len(messages) != 1 || !bytes.Contains([]byte(messages[0].Prompt), []byte("child answer")) {
			t.Fatalf("deferred result was not restored: %+v %v", messages, err)
		}
		if _, err := tx.Dequeue(parentID, messages[0].ID); err != nil {
			return err
		}
		// Replaying an already published event must also be harmless when the
		// parent has no matching turn or a queue entry to deduplicate against.
		if err := writeJSON(tx.runPath(child.Thread.ID), child.Run, true); err != nil {
			return err
		}
		if err := tx.Recover(now); err != nil {
			return err
		}
		if messages, err := tx.loadQueue(parentID); err != nil || len(messages) != 0 {
			t.Fatalf("published result was queued again: %+v %v", messages, err)
		}
		return nil
	})
}

func TestSteeredSubagentResultIsNotReplayed(t *testing.T) {
	store := newTestStore(t)
	parentID, generation := makeDraft(t, store, "codex")
	now := time.Now()
	result := domain.QueuedMessage{ID: "subagent-result-test", Prompt: "result", CreatedAt: domain.Timestamp(now)}
	other := domain.QueuedMessage{ID: "subagent-result-other", Prompt: "other", CreatedAt: domain.Timestamp(now)}
	update(t, store, func(tx *Tx) error {
		started, err := tx.StartCLI(parentID, generation, testOwner, now)
		if err != nil {
			return err
		}
		if err := tx.writeQueue(parentID, []domain.QueuedMessage{result, other}); err != nil {
			return err
		}
		return tx.SaveRunOutput(parentID, started.Run.ID, []Event{{"event-1", domain.Event{
			"type": "raw", "subtype": "steer", "line": "Additional instruction", "queueMessageId": result.ID,
		}}}, nil, nil, nil, nil, now)
	})
	// The queue file and deferred record can survive a crash after the event
	// was persisted but before either file was removed.
	update(t, store, func(tx *Tx) error {
		messages, err := tx.loadQueue(parentID)
		if err != nil || len(messages) != 1 || messages[0].ID != other.ID {
			t.Fatalf("queued results after steer: %+v, %v", messages, err)
		}
		if err := tx.appendSubagentResult(parentID, result); err != nil {
			return err
		}
		path := filepath.Join(tx.deferredSubagentResultsDir(), result.ID+".json")
		if err := writeJSON(path, deferredSubagentResult{ParentID: parentID, Message: result}, false); err != nil {
			return err
		}
		if err := tx.recoverDeferredSubagentResults(); err != nil {
			return err
		}
		messages, err = tx.loadQueue(parentID)
		if err != nil || len(messages) != 1 || messages[0].ID != other.ID {
			t.Fatalf("recovered results after steer: %+v, %v", messages, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("deferred record remains: %v", err)
		}
		return nil
	})
}
