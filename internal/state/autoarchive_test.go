package state

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestAutoArchiveAndSweepListsOnceWhenUnchanged(t *testing.T) {
	s := newTestStore(t)
	now := time.Now()
	stale := now.Add(-31 * 24 * time.Hour)
	expired, _ := makeDraftAt(t, s, s.root, stale)
	bad, _ := makeDraftAt(t, s, s.root, now)
	update(t, s, func(tx *Tx) error {
		if err := tx.SetArchive(expired, true, stale); err != nil {
			return err
		}
		// Each List reports the malformed draft once.
		if err := os.WriteFile(tx.localFile(bad), []byte("{"), 0600); err != nil {
			return err
		}
		if err := tx.AutoArchiveAndSweep(now, 30); err != nil {
			return err
		}
		if len(tx.Diagnostics) != 1 {
			t.Fatalf("expected one diagnostic, got %v", tx.Diagnostics)
		}
		return nil
	})
	requireMissing(t, s, expired)
}

func TestAutoArchiveAndSweepExpiresDraftDespitePinError(t *testing.T) {
	s := newTestStore(t)
	now := time.Now()
	stale := now.Add(-31 * 24 * time.Hour)
	id, _ := makeDraftAt(t, s, s.root, stale)
	update(t, s, func(tx *Tx) error { return tx.SetArchive(id, true, stale) })
	if err := os.WriteFile(filepath.Join(s.root, "local", "pinned-threads.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(tx *Tx) error { return tx.AutoArchiveAndSweep(now, 30) }); err == nil {
		t.Fatal("expected a pin read error")
	}
	requireMissing(t, s, id)
}

func BenchmarkAutoArchiveAndSweep(b *testing.B) {
	s, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := s.Update(func(tx *Tx) error {
		input := DraftInput{Draft: domain.Draft{Prompt: "hello", Provider: "codex"}, Cwd: s.root}
		for i := range 300 {
			if _, _, err := tx.SaveDraft(input, now.Add(-time.Duration(i)*time.Minute)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"separate", "combined"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := s.Update(func(tx *Tx) error {
					if mode == "separate" {
						return errors.Join(tx.AutoArchive(now), tx.Sweep(now, 30))
					}
					return tx.AutoArchiveAndSweep(now, 30)
				}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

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

func TestPinnedThreadsSkipAutoArchiveAndUnpinOnManualArchive(t *testing.T) {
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
	update(t, s, func(tx *Tx) error { return tx.AutoArchive(now) })
	assertArchived(t, s, ids[5], false) // The newest pin does not consume a slot.
	assertArchived(t, s, ids[6], true)
	assertArchived(t, s, ids[7], false)

	update(t, s, func(tx *Tx) error { return tx.SetArchive(ids[7], true, now) })
	assertArchived(t, s, ids[7], true)
	var pins []string
	if err := readJSON(path, &pins, true); err != nil || !slices.Equal(pins, ids[:1]) {
		t.Fatalf("pins after manual archive: %v, err: %v", pins, err)
	}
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

func TestAutoArchiveLocalSettings(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	var ids []string
	for _, age := range []int{25, 47, 48, 49, 50, 51} {
		id, _ := makeDraftAt(t, s, s.root, now.Add(-time.Duration(age)*time.Hour))
		ids = append(ids, id)
	}
	path := filepath.Join(s.root, "local", "auto-archive.json")
	run := func(data string) error {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return s.Update(func(tx *Tx) error { return tx.AutoArchive(now) })
	}
	for _, bad := range []string{
		`{`,
		`{"keep":0,"hours":1}`,
		`{"keep":1001,"hours":1}`,
		`{"keep":1,"hours":0}`,
		`{"keep":1,"hours":8761}`,
		`{"keep":1,"hours":1,"extra":true}`,
	} {
		if err := run(bad); err != nil {
			t.Fatal(err)
		}
		assertArchived(t, s, ids[5], false)
	}
	if err := run(`{"keep":1,"hours":48}`); err != nil {
		t.Fatal(err)
	}
	for i, id := range ids {
		assertArchived(t, s, id, i >= 2)
	}
	if err := run(`{"keep":1,"hours":24}`); err != nil {
		t.Fatal(err)
	}
	assertArchived(t, s, ids[0], false)
	assertArchived(t, s, ids[1], true)
}
