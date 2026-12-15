package state

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

// Keep the newest five threads and any thread updated in the past 24 hours.
func TestAutoArchiveKeepsFiveNewestOrRecent(t *testing.T) {
	s := newTestStore(t)
	now := time.Now()
	cwdA, cwdB := filepath.Join(s.root, "a"), filepath.Join(s.root, "b")
	for _, dir := range []string{cwdA, cwdB} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}

	var idsA []string
	// Directory A has seven threads, newest first. Keep t1–t5 and the recently updated t6.
	for _, age := range []int{1, 2, 3, 4, 5, 23, 49} {
		id, _ := makeDraftAt(t, s, cwdA, now.Add(-time.Duration(age)*time.Hour))
		idsA = append(idsA, id)
	}
	// All six threads in directory B are over 24 hours old. Keep its newest five.
	var idsB []string
	for _, age := range []int{30, 32, 34, 36, 38, 40} {
		id, _ := makeDraftAt(t, s, cwdB, now.Add(-time.Duration(age)*time.Hour))
		idsB = append(idsB, id)
	}

	if err := s.Update(func(tx *Tx) error { return tx.AutoArchive(now) }); err != nil {
		t.Fatal(err)
	}

	for _, id := range idsA[:6] {
		assertArchived(t, s, id, false)
	}
	assertArchived(t, s, idsA[6], true)
	for _, id := range idsB[:5] {
		assertArchived(t, s, id, false)
	}
	assertArchived(t, s, idsB[5], true)
}

func TestPinnedThreadsSkipArchiveUntilUnpinned(t *testing.T) {
	s := newTestStore(t)
	now := time.Now()
	var ids []string
	for age := 30; age < 38; age++ {
		id, _ := makeDraftAt(t, s, s.root, now.Add(-time.Duration(age)*time.Hour))
		ids = append(ids, id)
	}
	path := filepath.Join(s.root, "local", "pinned-threads.json")
	if err := writeJSON(path, []string{ids[0], ids[7]}, false); err != nil {
		t.Fatal(err)
	}
	err := s.Update(func(tx *Tx) error { return tx.SetArchive(ids[7], true, now) })
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("manual archive of pinned thread: got %v, want conflict", err)
	}
	update(t, s, func(tx *Tx) error { return tx.AutoArchive(now) })
	assertArchived(t, s, ids[5], false) // The newest pin does not consume a slot.
	assertArchived(t, s, ids[6], true)
	assertArchived(t, s, ids[7], false)

	if err := writeJSON(path, []string{}, false); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error { return tx.AutoArchive(now) })
	assertArchived(t, s, ids[7], true)
}

// Skip running and previously archived threads. Leave threads owned by another
// machine untouched and let AutoArchive continue.
func TestAutoArchiveSkipsRunningArchivedAndReadOnly(t *testing.T) {
	s := newTestStore(t)
	now := time.Now()
	cwd := filepath.Join(s.root, "a")
	if err := os.MkdirAll(cwd, 0700); err != nil {
		t.Fatal(err)
	}

	running, gen := makeDraftAt(t, s, cwd, now.Add(-48*time.Hour))
	startFixture(t, s, running, gen, testOwner)

	archived, _ := makeDraftAt(t, s, cwd, now.Add(-48*time.Hour))
	update(t, s, func(tx *Tx) error { return tx.SetArchive(archived, true, now) })

	remote := newTestStore(t)
	remoteID := finishedFixture(t, remote)
	copyCanonicalHistory(t, remote, s)

	if err := s.Update(func(tx *Tx) error { return tx.AutoArchive(now) }); err != nil {
		t.Fatalf("AutoArchive failed: %v", err)
	}

	assertArchived(t, s, running, false)
	assertArchived(t, s, archived, true)
	err := s.Read(func(tx *Tx) error {
		thread, getErr := tx.Get(remoteID, nil)
		if getErr != nil {
			return getErr
		}
		if !thread.ReadOnly {
			t.Errorf("thread %s should be read-only", remoteID)
		}
		return nil
	})
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		t.Fatal(err)
	}
}

func makeDraftAt(t *testing.T, s *Store, cwd string, now time.Time) (string, uint64) {
	t.Helper()
	var id string
	var generation uint64
	update(t, s, func(tx *Tx) error {
		thread, gen, err := tx.SaveDraft(DraftInput{
			Draft: domain.Draft{Prompt: "hello", Provider: "codex"}, Cwd: cwd,
		}, now)
		id, generation = thread.ID, gen
		return err
	})
	return id, generation
}

func assertArchived(t *testing.T, s *Store, id string, want bool) {
	t.Helper()
	err := s.Read(func(tx *Tx) error {
		thread, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if got := domain.StringValue(thread.ArchivedAt) != nil; got != want {
			t.Errorf("thread %s archived = %v, want %v", id, got, want)
		}
		return nil
	})
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		t.Fatal(err)
	}
}
