package state

import (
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
		first, err = tx.Enqueue(id, "2つ目の指示", nil, time.Now())
		if err != nil {
			return err
		}
		second, err = tx.Enqueue(id, "3つ目の指示", nil, time.Now().Add(time.Second))
		return err
	})

	// Get で QueuedMessages が読み取れる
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

	// StartNextQueued で先頭がターンとして開始され、残りは 1 件になる
	var started Started
	var ok bool
	update(t, s, func(tx *Tx) error {
		var err error
		started, ok, err = tx.StartNextQueued(id, testOwner, time.Now())
		return err
	})
	if !ok {
		t.Fatal("expected queued turn to start")
	}
	if started.Prompt != "2つ目の指示" {
		t.Fatalf("unexpected started prompt: %q", started.Prompt)
	}
	if len(started.Thread.QueuedMessages) != 1 || started.Thread.QueuedMessages[0].ID != second.ID {
		t.Fatalf("unexpected remaining queue: %+v", started.Thread.QueuedMessages)
	}

	// 実行中でも Dequeue で残りのキューを削除できる
	var removed domain.QueuedMessage
	update(t, s, func(tx *Tx) error {
		var err error
		removed, err = tx.Dequeue(id, second.ID)
		return err
	})
	if removed.ID != second.ID || removed.Prompt != "3つ目の指示" {
		t.Fatalf("unexpected removed item: %+v", removed)
	}

	// 空になったらキューファイル自体が削除されている
	queuePath := filepath.Join(s.Root(), "local", "queues", id+".json")
	if _, err := os.Stat(queuePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected queue file to be removed, stat err=%v", err)
	}
}

func TestDeniedRemoteQueueDoesNotBlockLocalMessage(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	update(t, s, func(tx *Tx) error {
		remote, err := tx.EnqueueRemote(id, "remote", time.Now())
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

	// 空プロンプトは拒否
	if err := s.Update(func(tx *Tx) error {
		_, err := tx.Enqueue(id, "   ", nil, time.Now())
		return err
	}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty prompt, got %v", err)
	}

	// 上限チェック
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

	// 削除時にキューファイルも消える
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
		m1, err = tx.Enqueue(id, "1番目", nil, time.Now())
		if err != nil {
			return err
		}
		m2, err = tx.Enqueue(id, "2番目", nil, time.Now().Add(time.Second))
		if err != nil {
			return err
		}
		m3, err = tx.Enqueue(id, "3番目", nil, time.Now().Add(2*time.Second))
		return err
	})

	// 存在しない ID は ErrNotFound
	if err := s.Update(func(tx *Tx) error {
		_, _, err := tx.StartQueuedMessage(id, "missing-id", testOwner, time.Now())
		return err
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// 2番目を指定して開始すると、1番目・3番目が順に残る
	var started Started
	var ok bool
	update(t, s, func(tx *Tx) error {
		var err error
		started, ok, err = tx.StartQueuedMessage(id, m2.ID, testOwner, time.Now())
		return err
	})
	if !ok || started.Prompt != "2番目" {
		t.Fatalf("unexpected started: ok=%v prompt=%q", ok, started.Prompt)
	}
	if len(started.Thread.QueuedMessages) != 2 ||
		started.Thread.QueuedMessages[0].ID != m1.ID ||
		started.Thread.QueuedMessages[1].ID != m3.ID {
		t.Fatalf("unexpected remaining queue: %+v", started.Thread.QueuedMessages)
	}
}
