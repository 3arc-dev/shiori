package state

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestQueueEnqueueDequeueAndStartNext(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)

	var first, second domain.QueuedMessage
	update(t, s, func(tx *Tx) error {
		var err error
		first, err = tx.Enqueue(id, "Second instruction", nil, time.Now())
		if err != nil {
			return err
		}
		second, err = tx.Enqueue(id, "Third instruction", nil, time.Now().Add(time.Second))
		return err
	})

	// Get returns QueuedMessages.
	var got domain.Thread
	if err := s.Read(func(tx *Tx) error {
		var err error
		got, err = tx.Get(id, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(got.QueuedMessages) != 2 || got.QueuedMessages[0].ID != first.ID || got.QueuedMessages[1].ID != second.ID {
		t.Fatalf("unexpected queued messages: %+v", got.QueuedMessages)
	}

	// StartNextQueued starts the first message as a turn and leaves one message queued.
	var started Started
	var ok bool
	update(t, s, func(tx *Tx) error {
		var err error
		started, ok, err = tx.StartNextQueued(id, testOwner, time.Now())
		if err != nil {
			return err
		}
		local, err := tx.readLocal(id)
		if err == nil && local.Draft != nil {
			t.Fatal("consumed draft persisted under the new generation")
		}
		return err
	})
	if !ok {
		t.Fatal("expected queued turn to start")
	}
	if started.Prompt != "Second instruction" {
		t.Fatalf("unexpected started prompt: %q", started.Prompt)
	}
	if len(started.Thread.QueuedMessages) != 1 || started.Thread.QueuedMessages[0].ID != second.ID {
		t.Fatalf("unexpected remaining queue: %+v", started.Thread.QueuedMessages)
	}

	// Dequeue can remove the remaining message while the turn is running.
	var removed domain.QueuedMessage
	update(t, s, func(tx *Tx) error {
		var err error
		removed, err = tx.Dequeue(id, second.ID)
		return err
	})
	if removed.ID != second.ID || removed.Prompt != "Third instruction" {
		t.Fatalf("unexpected removed item: %+v", removed)
	}

	// An empty queue removes the queue file.
	queuePath := filepath.Join(s.Root(), "local", "queues", id+".json")
	if _, err := os.Stat(queuePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected queue file to be removed, stat err=%v", err)
	}
}

func TestDeniedRemoteQueueDoesNotBlockLocalMessage(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	update(t, s, func(tx *Tx) error {
		remote, err := tx.EnqueueRemote(id, "remote", "gone", time.Now())
		if err != nil {
			return err
		}
		if _, err = tx.Enqueue(id, "local", nil, time.Now()); err != nil {
			return err
		}
		started, ok, err := tx.StartNextQueued(id, testOwner, time.Now())
		if err != nil {
			return err
		}
		if !ok || started.Prompt != "local" || len(started.Thread.QueuedMessages) != 1 ||
			started.Thread.QueuedMessages[0].ID != remote.ID {
			t.Fatalf("local message did not pass a denied reservation: %+v", started)
		}
		return nil
	})
}

func TestQueueValidationsAndCleanupOnDelete(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)

	// Reject empty prompts.
	if err := s.Update(func(tx *Tx) error {
		_, err := tx.Enqueue(id, "   ", nil, time.Now())
		return err
	}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty prompt, got %v", err)
	}

	// Enforce the queue limit.
	update(t, s, func(tx *Tx) error {
		for i := 0; i < maxQueuedMessages; i++ {
			if _, err := tx.Enqueue(id, "msg", nil, time.Now()); err != nil {
				return err
			}
		}
		return nil
	})
	if err := s.Update(func(tx *Tx) error {
		_, err := tx.Enqueue(id, "overflow", nil, time.Now())
		return err
	}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on overflow, got %v", err)
	}

	// Deleting the thread also removes the queue file.
	queuePath := filepath.Join(s.Root(), "local", "queues", id+".json")
	if _, err := os.Stat(queuePath); err != nil {
		t.Fatalf("expected queue file before delete: %v", err)
	}
	update(t, s, func(tx *Tx) error {
		return tx.Delete(id, time.Now())
	})
	if _, err := os.Stat(queuePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected queue file removed on delete, stat err=%v", err)
	}
}

func TestQueueStartSpecificMessagePreservesOrder(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)

	var m1, m2, m3 domain.QueuedMessage
	update(t, s, func(tx *Tx) error {
		var err error
		m1, err = tx.Enqueue(id, "First", nil, time.Now())
		if err != nil {
			return err
		}
		m2, err = tx.Enqueue(id, "Second", nil, time.Now().Add(time.Second))
		if err != nil {
			return err
		}
		m3, err = tx.Enqueue(id, "Third", nil, time.Now().Add(2*time.Second))
		return err
	})

	// An unknown ID returns ErrNotFound.
	if err := s.Update(func(tx *Tx) error {
		_, _, err := tx.StartQueuedMessage(id, "missing-id", testOwner, time.Now())
		return err
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Starting the second message preserves the order of the first and third.
	var started Started
	var ok bool
	update(t, s, func(tx *Tx) error {
		var err error
		started, ok, err = tx.StartQueuedMessage(id, m2.ID, testOwner, time.Now())
		return err
	})
	if !ok || started.Prompt != "Second" {
		t.Fatalf("unexpected started: ok=%v prompt=%q", ok, started.Prompt)
	}
	if len(started.Thread.QueuedMessages) != 2 ||
		started.Thread.QueuedMessages[0].ID != m1.ID ||
		started.Thread.QueuedMessages[1].ID != m3.ID {
		t.Fatalf("unexpected remaining queue: %+v", started.Thread.QueuedMessages)
	}
}

func TestSendNextQueuedPreservesEditedDraft(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	var queued domain.QueuedMessage
	var saved uint64
	update(t, s, func(tx *Tx) error {
		now := time.Now()
		first, err := tx.Enqueue(id, "Edit this", []domain.Attachment{{Text: "keep the file"}}, now)
		if err != nil {
			return err
		}
		queued, err = tx.Enqueue(id, "Run this", nil, now)
		if err != nil {
			return err
		}
		edited, err := tx.Dequeue(id, first.ID)
		if err != nil {
			return err
		}
		_, saved, err = tx.SaveUIDraft(DraftInput{ID: id, Draft: domain.Draft{Provider: "codex", Prompt: edited.Prompt, Attachments: edited.Attachments}}, now)
		return err
	})
	update(t, s, func(tx *Tx) error {
		run, ok, err := tx.StartNextQueued(id, testOwner, time.Now())
		if err != nil {
			return err
		}
		if !ok || run.Run.TurnID != queued.ID || run.Prompt != queued.Prompt || len(run.Attachments) != 0 {
			t.Fatalf("started wrong prompt: %+v", run)
		}
		// Simulate an interruption after the start was published, before cleanup.
		return tx.writeQueue(id, []domain.QueuedMessage{queued})
	})
	if err := s.Read(func(tx *Tx) error {
		session, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		d := session.Draft
		if d == nil || d.Prompt != "Edit this" || len(d.Attachments) != 1 || d.Attachments[0].Text != "keep the file" || session.DraftGeneration < saved || len(session.QueuedMessages) != 0 {
			t.Fatalf("saved draft after queue start: %+v (generation %d)", d, session.DraftGeneration)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRevokedRemoteQueueSkipsToAuthorizedDevice(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	project, err := s.SaveProject("", domain.Project{Cwd: s.root})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRemoteProjectInherit(project.ID, true); err != nil {
		t.Fatal(err)
	}
	devices := []RemoteDevice{{ID: "first", Scope: domain.RemoteExecute, TokenHash: "fixture1"}, {ID: "second", Scope: domain.RemoteExecute, TokenHash: "fixture2"}}
	if err := s.SaveRemoteDevices(devices); err != nil {
		t.Fatal(err)
	}
	var first domain.QueuedMessage
	update(t, s, func(tx *Tx) error {
		var err error
		first, err = tx.EnqueueRemote(id, "sensitive", "first", time.Now())
		if err != nil {
			return err
		}
		_, err = tx.EnqueueRemote(id, "next", "second", time.Now())
		return err
	})
	devices[0].Scope = domain.RemoteReadOnly
	if err := s.SaveRemoteDevices(devices); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error {
		if _, _, err := tx.StartQueuedMessage(id, first.ID, testOwner, time.Now()); !errors.Is(err, ErrRemoteForbidden) {
			t.Fatal("explicit start bypassed revocation", err)
		}
		started, ok, err := tx.StartNextQueued(id, testOwner, time.Now())
		if err != nil {
			return err
		}
		if !ok || started.Prompt != "next" || len(started.Thread.QueuedMessages) != 1 || started.Thread.QueuedMessages[0].ID != first.ID {
			t.Fatal("wrong item started or denied input lost")
		}
		return nil
	})
	data, err := os.ReadFile(s.RemoteAudit().Path)
	if err != nil || !bytes.Contains(data, []byte(`"deviceId":"first"`)) || bytes.Contains(data, []byte("sensitive")) {
		t.Fatal("missing or unsafe audit")
	}
}

func TestDisabledProviderStillAuditsRemoteQueueDenial(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	update(t, s, func(tx *Tx) error {
		_, err := tx.EnqueueRemote(id, "never run", "revoked", time.Now())
		return err
	})
	previous := domain.DisabledProviders
	domain.DisabledProviders = []string{"codex"}
	t.Cleanup(func() { domain.DisabledProviders = previous })
	err := s.Update(func(tx *Tx) error { _, _, err := tx.StartNextQueued(id, testOwner, time.Now()); return err })
	if !errors.Is(err, ErrRemoteForbidden) {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.RemoteAudit().Path)
	if err != nil || !bytes.Contains(data, []byte("queue.start")) {
		t.Fatalf("missing denial: %v", err)
	}
}
