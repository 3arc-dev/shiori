package state

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func update(t *testing.T, s *Store, change func(*Tx) error) {
	t.Helper()
	if err := s.Update(change); err != nil {
		t.Fatal(err)
	}
}

func historyPath(s *Store) string {
	return filepath.Join(s.root, "history", s.machine)
}

// Simulate exchanging files selected by the documented synchronization
// allowlist. Real Syncthing integration is independent of the state reader.
func copyCanonicalHistory(t *testing.T, from, to *Store) {
	t.Helper()
	src := historyPath(from)
	dst := filepath.Join(to.root, "history", from.machine)
	files, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if !file.Type().IsRegular() || !seqPattern.MatchString(file.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, file.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, file.Name()), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func makeDraft(t *testing.T, s *Store, provider string) (string, uint64) {
	t.Helper()
	var id string
	var generation uint64
	update(t, s, func(tx *Tx) error {
		thread, gen, err := tx.SaveDraft(DraftInput{
			Draft: domain.Draft{Prompt: "hello", Provider: provider}, Cwd: s.root,
		}, time.Now())
		id, generation = thread.ID, gen
		return err
	})
	return id, generation
}

var testOwner = runner.Identity{PID: 2, PGID: 2, UID: 0, StartedAt: "fixture"}

func startFixture(t *testing.T, s *Store, id string, generation uint64, owner runner.Identity) Started {
	t.Helper()
	var start Started
	update(t, s, func(tx *Tx) error {
		var err error
		start, err = tx.StartCLI(id, generation, owner, time.Now())
		return err
	})
	return start
}

func finishedFixture(t *testing.T, s *Store) string {
	t.Helper()
	id, generation := makeDraft(t, s, "codex")
	start := startFixture(t, s, id, generation, testOwner)
	update(t, s, func(tx *Tx) error {
		return tx.SaveOutput(id, start.Run.ID, nil, nil, &End{TurnID: start.Run.TurnID, Status: "completed"}, time.Now())
	})
	return id
}

func assertThread(t *testing.T, s *Store, id string, inspect func(domain.Thread)) {
	t.Helper()
	if err := s.Read(func(tx *Tx) error {
		thread, err := tx.Get(id, nil)
		if err == nil {
			inspect(thread)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func requireMissing(t *testing.T, s *Store, id string) {
	t.Helper()
	err := s.Read(func(tx *Tx) error {
		_, err := tx.Get(id, nil)
		return err
	})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected missing thread %s, got %v", id, err)
	}
}

func TestArchiveExpiredAtRetentionBoundary(t *testing.T) {
	archived := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	thread := domain.Thread{ArchivedAt: domain.StringJSON(archived.Format(time.RFC3339))}
	deadline := archived.Add(30 * 24 * time.Hour)
	for _, tc := range []struct {
		offset  time.Duration
		expired bool
	}{
		{-time.Millisecond, false},
		{0, true},
		{time.Millisecond, true},
	} {
		if got := archiveExpired(thread, deadline.Add(tc.offset), 30); got != tc.expired {
			t.Errorf("archiveExpired at offset %v = %t, want %t", tc.offset, got, tc.expired)
		}
	}
}

func TestRemoteHistoryReadonlyAndDeletion(t *testing.T) {
	t.Setenv("SHIORI_HISTORY_PURGE", "0") // Exercise logical deletion with external folder sync.
	t.Setenv("SHIORI_ARCHIVE_RETENTION_DAYS", "30")
	a, b := newTestStore(t), newTestStore(t)
	localID, remoteID := finishedFixture(t, b), finishedFixture(t, a)
	stale := time.Now().Add(-60 * 24 * time.Hour)
	for store, id := range map[*Store]string{a: remoteID, b: localID} {
		update(t, store, func(tx *Tx) error { return tx.SetArchive(id, true, stale) })
		for _, name := range []string{".shiori-tmp-test.json", "note.json", "00000000000000000003.sync-conflict-sample.json"} {
			if err := os.WriteFile(filepath.Join(historyPath(store), name), []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	copyCanonicalHistory(t, a, b)
	copyCanonicalHistory(t, b, a)
	for _, pair := range [][2]*Store{{a, b}, {b, a}} {
		dir := filepath.Join(pair[1].root, "history", pair[0].machine)
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 3 {
			t.Fatalf("canonical exchange = %v, %v", entries, err)
		}
		// Remove the simulated local conflicts before writing new batches.
		if err := os.Remove(filepath.Join(historyPath(pair[0]), "00000000000000000003.sync-conflict-sample.json")); err != nil {
			t.Fatal(err)
		}
	}
	assertThread(t, b, remoteID, func(thread domain.Thread) {
		if !thread.ReadOnly || thread.OwnerMachineID != a.machine || thread.Cwd != "" || !thread.ArchiveExpired {
			t.Fatalf("unexpected remote view: %+v", thread)
		}
	})
	writeAttempts := map[string]func(*Tx) error{
		"archive":    func(tx *Tx) error { return tx.SetArchive(remoteID, false, time.Now()) },
		"delete":     func(tx *Tx) error { return tx.Delete(remoteID, time.Now()) },
		"permission": func(tx *Tx) error { return tx.SetPermissionMode(remoteID, "ask") },
		"draft": func(tx *Tx) error {
			_, _, err := tx.SaveDraft(DraftInput{ID: remoteID, Draft: domain.Draft{Provider: "codex", Prompt: "edit"}}, time.Now())
			return err
		},
		"start": func(tx *Tx) error { _, err := tx.StartCLI(remoteID, 2, testOwner, time.Now()); return err },
	}
	for label, attempt := range writeAttempts {
		if err := b.Update(attempt); !errors.Is(err, domain.ErrReadOnly) {
			t.Errorf("%s accepted: %v", label, err)
		}
	}
	update(t, b, func(tx *Tx) error { return tx.Sweep(time.Now(), 30) })
	requireMissing(t, b, localID)
	assertThread(t, b, remoteID, func(thread domain.Thread) {
		if !thread.ArchiveExpired {
			t.Fatal("remote archive expiry disappeared")
		}
	})
	update(t, a, func(tx *Tx) error { return tx.Sweep(time.Now(), 30) })
	copyCanonicalHistory(t, a, b)
	requireMissing(t, b, remoteID)
	copyCanonicalHistory(t, a, b)
	requireMissing(t, b, remoteID)
}

func TestSweepContinuesAfterCorruptThread(t *testing.T) {
	t.Setenv("SHIORI_HISTORY_PURGE", "0") // Physical retention skips unreadable local state.
	s := newTestStore(t)
	bad, good := finishedFixture(t, s), finishedFixture(t, s)
	stale := time.Now().Add(-60 * 24 * time.Hour)
	for _, id := range []string{bad, good} {
		update(t, s, func(tx *Tx) error { return tx.SetArchive(id, true, stale) })
	}
	if err := os.WriteFile(filepath.Join(s.root, "local", "threads", bad+".json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	err := s.Update(func(tx *Tx) error { return tx.Sweep(time.Now(), 30) })
	if err == nil {
		t.Fatal("expected an error for the corrupt thread")
	}
	requireMissing(t, s, good)
}

func TestMissingSequenceDiagnosedAndRepairable(t *testing.T) {
	owner, mirror := newTestStore(t), newTestStore(t)
	id := finishedFixture(t, owner)
	copyCanonicalHistory(t, owner, mirror)
	seq := filepath.Join(historyPath(owner), fileName(1))
	missing := filepath.Join(mirror.root, "history", owner.machine, fileName(1))
	data, err := os.ReadFile(seq)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(missing); err != nil {
		t.Fatal(err)
	}
	requireMissing(t, mirror, id)
	if err := mirror.Read(func(tx *Tx) error {
		if len(tx.Diagnostics) != 1 || tx.Diagnostics[0].Seq != 1 {
			t.Fatalf("diagnostics = %+v", tx.Diagnostics)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(seq); err != nil {
		t.Fatal(err)
	}
	if err := owner.Update(func(tx *Tx) error {
		t.Fatal("own damaged history allowed a write")
		return nil
	}); err == nil {
		t.Fatal("expected a write error")
	}
	if err := os.WriteFile(seq, data, 0600); err != nil {
		t.Fatal(err)
	}
	copyCanonicalHistory(t, owner, mirror)
	assertThread(t, mirror, id, func(thread domain.Thread) {
		if thread.Status != "idle" {
			t.Fatalf("status = %s", thread.Status)
		}
	})
}

func TestParallelWritersConsumeGenerationOnce(t *testing.T) {
	store := newTestStore(t)
	const writers = 8
	ids := make([]string, writers)
	gens := make([]uint64, writers)
	for i := range ids {
		ids[i], gens[i] = makeDraft(t, store, "codex")
	}
	errs := make(chan error, writers+1)
	var group sync.WaitGroup
	for i := 0; i <= writers; i++ {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			index := i % writers
			errs <- store.Update(func(tx *Tx) error {
				_, err := tx.StartCLI(ids[index], gens[index], testOwner, time.Now())
				return err
			})
		}(i)
	}
	group.Wait()
	close(errs)
	conflicts := 0
	for err := range errs {
		if errors.Is(err, domain.ErrConflict) {
			conflicts++
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if conflicts != 1 {
		t.Fatalf("conflicts = %d", conflicts)
	}
	for seq := 1; seq <= writers; seq++ {
		if _, err := os.Stat(filepath.Join(historyPath(store), fileName(uint64(seq)))); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCLIStartAllowsAgy(t *testing.T) {
	enableAllProvidersForTest(t)
	s := newTestStore(t)
	id, gen := makeDraft(t, s, "agy")
	var started Started
	err := s.Update(func(tx *Tx) error {
		var startErr error
		started, startErr = tx.StartCLI(id, gen, testOwner, time.Now())
		return startErr
	})
	if err != nil {
		t.Fatalf("agy CLI launch rejected: %v", err)
	}
	if started.Run.TurnID == "" {
		t.Fatalf("agy start missing turn: %+v", started)
	}
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Status != "running" || len(thread.Turns) != 1 {
			t.Fatalf("agy start did not commit a running turn: %+v", thread)
		}
	})
}

func TestRecentApprovalEvents(t *testing.T) {
	store := newTestStore(t)
	a, ga := makeDraft(t, store, "codex")
	b, gb := makeDraft(t, store, "codex")
	first := startFixture(t, store, a, ga, testOwner)
	second := startFixture(t, store, b, gb, testOwner)
	now := time.Now()
	save := func(id string, run Started, key, title string) {
		now = now.Add(time.Second)
		event := Event{key, domain.Event{"type": "permission", "requestId": key, "title": title, "options": []any{}, "approvalSource": "manual", "decision": "allow"}}
		update(t, store, func(tx *Tx) error {
			return tx.SaveOutput(id, run.Run.ID, []Event{event}, nil, nil, now)
		})
	}
	save(a, first, "old", "old")
	save(a, first, "same", "pending")
	save(b, second, "same", "second")
	save(a, first, "same", "updated")
	if err := store.Read(func(tx *Tx) error {
		got := tx.RecentApprovalEvents(2)
		if len(got) != 2 || got[0]["title"] != "updated" || got[1]["title"] != "second" || got[0]["requestId"] == got[1]["requestId"] || len(tx.RecentApprovalEvents(100)) != 3 {
			t.Fatalf("unexpected recent approvals: %v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
