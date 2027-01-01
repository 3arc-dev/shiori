package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func BenchmarkHistoryRead(b *testing.B) {
	for _, count := range []int{100, 1000, 5000} {
		for _, cold := range []bool{true, false} {
			name := "cached"
			if cold {
				name = "replay"
			}
			b.Run(fmt.Sprintf("files=%d/%s", count, name), func(b *testing.B) {
				s, err := Open(b.TempDir())
				if err != nil {
					b.Fatal(err)
				}
				remote := "22222222-2222-4222-8222-222222222222"
				dir := filepath.Join(s.root, "history", remote)
				if err := os.Mkdir(dir, 0700); err != nil {
					b.Fatal(err)
				}
				id := "11111111-1111-4111-8111-111111111111"
				at := "2025-01-01T00:00:00.000Z"
				title := "title"
				for i := 1; i <= count; i++ {
					changes := []change{{Kind: "title", Value: &title}}
					if i == 1 {
						changes = []change{{Kind: "create", Thread: &metadata{Title: title, Provider: "codex", CreatedAt: at}}}
					}
					data, err := marshalLine(batch{version, remote, uint64(i), id, at, changes})
					if err != nil {
						b.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, fileName(uint64(i))), data, 0600); err != nil {
						b.Fatal(err)
					}
				}
				read := func(tx *Tx) error { _, err := tx.Get(id, nil); return err }
				if err := s.Read(read); err != nil {
					b.Fatal(err)
				}
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if cold {
						s.cached = nil
					}
					if err := s.Read(read); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkFreshHistoryDirectory(b *testing.B) {
	s, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	// Model an already replayed history. Only the directory names are read.
	const count = 30_000
	dir := historyPath(s)
	if err := os.MkdirAll(dir, 0700); err != nil {
		b.Fatal(err)
	}
	for seq := uint64(1); seq <= count; seq++ {
		if err := os.WriteFile(filepath.Join(dir, fileName(seq)), nil, 0600); err != nil {
			b.Fatal(err)
		}
	}
	s.cached = &Tx{applied: map[string]uint64{s.machine: count}}
	s.snap = &historySnapshot{}
	// Keep every iteration inside the fresh window, even on a slow host.
	now := time.Now().Add(100 * time.Millisecond).UnixNano()
	if ok, err := s.tryIncremental(now); !ok || err != nil {
		b.Fatalf("initial scan: %v, %v", ok, err)
	}
	for b.Loop() {
		if !s.fastUnchanged(now) {
			if ok, err := s.tryIncremental(now); !ok || err != nil {
				b.Fatalf("recheck: %v, %v", ok, err)
			}
		}
	}
}

func TestFreshMachineDirectoryRequiresPostTickScan(t *testing.T) {
	const updated = int64(time.Second + 123*time.Microsecond)
	const now = updated + int64(100*time.Millisecond)
	st := dirStamp{exists: true, modNano: updated, changeNano: updated, ino: 1}
	snap := historySnapshot{
		verified: true, machines: map[string]dirStamp{"owner": st}, scanStartedNano: updated,
	}
	if snap.machineUnchanged("owner", st, now) {
		t.Fatal("a same-tick scan could have missed a later change")
	}
	snap.scanStartedNano = now
	if !snap.machineUnchanged("owner", st, now) {
		t.Fatal("repeated scan of a verified high-resolution directory")
	}
	restored, replaced := st, st
	restored.changeNano++
	replaced.ino++
	if snap.machineUnchanged("owner", restored, now) || snap.machineUnchanged("owner", replaced, now) {
		t.Fatal("restored mtime or directory replacement went undetected")
	}
	st.modNano, st.changeNano = int64(time.Second), int64(time.Second)
	snap.machines["owner"] = st
	if snap.machineUnchanged("owner", st, now) || !snap.machineUnchanged("owner", st, now+int64(dirStatFreshWindow)) {
		t.Fatal("coarse timestamps must retain the full fresh window")
	}
}

func TestCachedHistoryDetectsExternalChanges(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	assertThread(t, s, id, func(thread domain.Thread) {})
	other, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	update(t, other, func(tx *Tx) error { return tx.SetTitle(id, "Updated title", time.Now()) })
	reloadsBeforeExternal := s.fullReloads
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Title != "Updated title" {
			t.Fatalf("stale title: %q", thread.Title)
		}
	})
	if s.fullReloads != reloadsBeforeExternal {
		t.Fatalf("external append triggered full reload: before=%d after=%d", reloadsBeforeExternal, s.fullReloads)
	}
	update(t, s, func(tx *Tx) error { return tx.SetTitle(id, "Updated by this process", time.Now()) })
	reloadsAfterOwnWrite := s.fullReloads
	assertThread(t, s, id, func(thread domain.Thread) {
		if thread.Title != "Updated by this process" {
			t.Fatalf("own write not reflected: %q", thread.Title)
		}
	})
	if s.fullReloads != reloadsAfterOwnWrite {
		t.Fatalf("own write followed by read triggered full reload: before=%d after=%d", reloadsAfterOwnWrite, s.fullReloads)
	}
}

func TestReadsShareLock(t *testing.T) {
	s := newTestStore(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- s.Read(func(*Tx) error { close(entered); <-release; return nil }) }()
	<-entered
	second := make(chan error, 1)
	go func() { second <- s.Read(func(*Tx) error { return nil }) }()
	select {
	case err := <-second:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("read blocked by another read")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCachedHistoryRejectsNonCanonicalSequence(t *testing.T) {
	s := newTestStore(t)
	finishedFixture(t, s)
	dir := historyPath(s)
	last := fileName(s.cached.seq)
	if err := os.Rename(filepath.Join(dir, last), filepath.Join(dir, "+"+last[1:])); err != nil {
		t.Fatal(err)
	}
	if err := s.Read(func(tx *Tx) error {
		if len(tx.Diagnostics) == 0 {
			t.Fatal("invalid history name was accepted as a sequence number")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCachedHistoryIgnoresLocalDraftChangesAndTempFiles(t *testing.T) {
	s := newTestStore(t)
	remote := newTestStore(t)
	remoteID := finishedFixture(t, remote)
	copyCanonicalHistory(t, remote, s)
	finishedFixture(t, s)

	// Warm the cache with both local and remote history present.
	assertThread(t, s, remoteID, func(thread domain.Thread) {})
	reloadsBefore := s.fullReloads

	// Adding a new draft from another process (simulating subsession creation),
	// leaving a temporary file, and deleting an unrelated local draft must not
	// force a full history reload.
	other, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	draftID, _ := makeDraft(t, other, "codex")
	tmpPath := filepath.Join(s.root, "local", "threads", ".shiori-tmp-12345")
	if err := os.WriteFile(tmpPath, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	assertThread(t, s, draftID, func(thread domain.Thread) {
		if thread.Status != "draft" {
			t.Fatalf("unexpected draft status: %s", thread.Status)
		}
	})
	if s.fullReloads != reloadsBefore {
		t.Fatalf("new local draft + temp file triggered full reload: before=%d after=%d", reloadsBefore, s.fullReloads)
	}
	if err := os.Remove(tmpPath); err != nil {
		t.Fatal(err)
	}
	update(t, other, func(tx *Tx) error { return tx.Delete(draftID, time.Now()) })
	if err := s.Read(func(tx *Tx) error {
		_, err := tx.Get(remoteID, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if s.fullReloads != reloadsBefore {
		t.Fatalf("deleting local draft triggered full reload: before=%d after=%d", reloadsBefore, s.fullReloads)
	}
}

func TestCachedHistoryDetectsRemoteLocalDraftConflict(t *testing.T) {
	s := newTestStore(t)
	remote := newTestStore(t)
	remoteID := finishedFixture(t, remote)
	copyCanonicalHistory(t, remote, s)

	assertThread(t, s, remoteID, func(thread domain.Thread) {})
	// Place a conflicting local draft with the exact remote thread ID.
	if err := os.MkdirAll(filepath.Join(s.root, "local", "threads"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.root, "local", "threads", remoteID+".json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Read(func(tx *Tx) error {
		if len(tx.Diagnostics) == 0 {
			t.Fatal("expected diagnostic for local draft conflicting with remote history thread")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateErrorBeforeHistoryAppendPreservesCache(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)
	assertThread(t, s, id, func(thread domain.Thread) {})
	reloadsBefore := s.fullReloads

	if err := s.Update(func(tx *Tx) error {
		return domain.ErrConflict
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	assertThread(t, s, id, func(thread domain.Thread) {})
	if s.fullReloads != reloadsBefore {
		t.Fatalf("non-mutating update error invalidated cache: before=%d after=%d", reloadsBefore, s.fullReloads)
	}
}

func TestColdPreloadRunsOutsideStateLockAndCatchesUp(t *testing.T) {
	s := newTestStore(t)
	id := finishedFixture(t, s)

	// Hold an exclusive lock on state.lock externally via another file descriptor.
	lockPath := filepath.Join(s.root, "local", "locks", "state.lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	// Open a cold store struct (bypassing Open's lock) and start a Read while
	// state.lock is held. Preloading should complete without waiting for the lock.
	cold := &Store{root: s.root, machine: s.machine}
	done := make(chan error, 1)
	go func() {
		done <- cold.Read(func(tx *Tx) error {
			thread, err := tx.Get(id, nil)
			if err != nil {
				return err
			}
			if thread.Title != "Concurrent update" {
				return fmt.Errorf("missed concurrent append: got title %q", thread.Title)
			}
			return nil
		})
	}()

	// Wait until cold has finished its lock-free preload while state.lock is still held.
	deadline := time.Now().Add(3 * time.Second)
	for {
		cold.mu.Lock()
		preloaded := cold.cached != nil && cold.snap != nil && !cold.snap.verified
		cold.mu.Unlock()
		if preloaded {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
			t.Fatal("cold preload blocked on state.lock")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Append a new history batch directly while holding state.lock, then release.
	nextSeq := s.cached.seq + 1
	title := "Concurrent update"
	data, err := marshalLine(batch{version, s.machine, nextSeq, id, domain.Timestamp(time.Now()), []change{{Kind: "title", Value: &title}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(historyPath(s), fileName(nextSeq)), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cold read did not finish after state.lock release")
	}
	if cold.fullReloads != 1 {
		t.Fatalf("expected exactly 1 full reload (outside lock) + incremental catch-up, got %d", cold.fullReloads)
	}
}

func TestProjectsAndJudgeOperationsDoNotWaitOnStateLockOrLoadHistory(t *testing.T) {
	s := newTestStore(t)
	finishedFixture(t, s)

	cold, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	notifications := 0
	cold.SetUpdateObserver(func() { notifications++ })

	// Hold state.lock exclusively from an external descriptor.
	lockPath := filepath.Join(s.root, "local", "locks", "state.lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	defer syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)

	done := make(chan error, 1)
	go func() {
		project, err := cold.SaveProject("", domain.Project{Cwd: t.TempDir()})
		if err != nil {
			done <- err
			return
		}
		projects, err := cold.Projects()
		if err != nil || len(projects) != 1 || projects[0].ID != project.ID {
			done <- fmt.Errorf("Projects: %v (%+v)", err, projects)
			return
		}
		snap, err := cold.ReserveJudgeSnapshot(nil)
		if err != nil {
			done <- err
			return
		}
		if err := cold.VerifyJudgeSnapshot(snap); err != nil {
			done <- err
			return
		}
		if err := cold.JudgeTransition(snap, func() error { return nil }); err != nil {
			done <- err
			return
		}
		ctx, cancel := cold.WatchJudgeSnapshot(context.Background(), snap, 10*time.Millisecond)
		defer cancel()
		if err := cold.UpdateLocalConfig(func(m map[string]json.RawMessage) error {
			m["probe"] = json.RawMessage(`true`)
			return nil
		}); err != nil {
			done <- err
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			done <- errors.New("WatchJudgeSnapshot did not observe config update while state.lock was held")
			return
		}
		if _, err := cold.RemoveProject(project.ID); err != nil {
			done <- err
			return
		}
		done <- nil
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("projects or judge operations blocked on state.lock")
	}
	if cold.fullReloads != 0 {
		t.Fatalf("projects/judge operations triggered %d history reloads", cold.fullReloads)
	}
	if notifications != 2 {
		t.Fatalf("expected 2 update notifications (save + remove project), got %d", notifications)
	}
}

func TestLocalMetadataHelpersSkipHistoryLoad(t *testing.T) {
	s := newTestStore(t)
	id, _ := makeDraft(t, s, "codex")
	cold, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	canDraft, err := cold.LocalThreadCanCreateDraft(id)
	if err != nil || !canDraft {
		t.Fatalf("LocalThreadCanCreateDraft: %v, %v", canDraft, err)
	}
	canSpawn, err := cold.CanSpawnSubagent(id)
	if err != nil || !canSpawn {
		t.Fatalf("CanSpawnSubagent: %v, %v", canSpawn, err)
	}
	instance, _ := domain.NewID()
	owner := runner.Identity{PID: 2, PGID: 2, UID: 0, StartedAt: "fixture"}
	if err := cold.TrackACP(instance, owner, owner); err != nil {
		t.Fatal(err)
	}
	if err := cold.ForgetACP(instance); err != nil {
		t.Fatal(err)
	}
	if cold.fullReloads != 0 {
		t.Fatalf("local metadata helpers triggered %d history reloads", cold.fullReloads)
	}
}

func TestCanonicalSequenceDoesNotWrap(t *testing.T) {
	if n, ok := parseCanonicalSeq("18446744073709551615.json"); !ok || n != ^uint64(0) {
		t.Fatalf("max sequence = %d, %v", n, ok)
	}
	if n, ok := parseCanonicalSeq("18446744073709551617.json"); ok {
		t.Fatalf("overflowing sequence accepted as %d", n)
	}
}

func TestEventReplayRejectsMixedHandoff(t *testing.T) {
	s := newTestStore(t)
	id, gen := makeDraft(t, s, "codex")
	startFixture(t, s, id, gen, testOwner)
	item := batch{
		Version: version, MachineID: s.machine, Seq: s.cached.seq + 1,
		ThreadID: id, At: domain.Timestamp(time.Now()),
		Changes: []change{{
			Kind: "events", Handoff: handoffChange{HandoffID: "unexpected"},
			Events: []Event{{ID: "e1", Value: domain.Event{"type": "text", "text": "hello"}}},
		}},
	}
	for _, exclusive := range []bool{false, true} {
		tx := &Tx{store: s, history: map[string]historyThread{}, exclusive: exclusive}
		if err := tx.loadHistory(); err != nil {
			t.Fatal(err)
		}
		if err := tx.apply(item); !errors.Is(err, errInvalidHistory) {
			t.Fatalf("exclusive=%t: mixed handoff: %v", exclusive, err)
		}
	}
}

func TestEventReplayWaitsForLastPermission(t *testing.T) {
	s := newTestStore(t)
	id, gen := makeDraft(t, s, "codex")
	startFixture(t, s, id, gen, testOwner)
	for _, exclusive := range []bool{false, true} {
		tx := &Tx{store: s, history: map[string]historyThread{}, exclusive: exclusive}
		if err := tx.loadHistory(); err != nil {
			t.Fatal(err)
		}
		a, b := watchPermission("a"), watchPermission("b")
		a.Value["decision"], b.Value["decision"] = "allow", "deny"
		for i, events := range [][]Event{
			{watchPermission("a"), watchPermission("b")},
			{a, {ID: "text", Value: domain.Event{"type": "text", "text": "progress"}}},
			{b},
		} {
			at := domain.Timestamp(time.Unix(int64(i), 0))
			item := batch{MachineID: s.machine, ThreadID: id, At: at, Changes: []change{{Kind: "events", Events: events}}}
			if err := tx.apply(item); err != nil {
				t.Fatal(err)
			}
			thread := tx.history[id].thread
			if i < 2 && thread.Status != "waiting_permission" {
				t.Fatalf("exclusive=%t batch=%d: expected pending permission, got %s", exclusive, i, thread.Status)
			}
			if i == 2 && (thread.Status != "running" || thread.Turns[0].ThinkingSince != at) {
				t.Fatalf("exclusive=%t: did not resume after the last decision", exclusive)
			}
		}
	}
}

func TestExclusiveEventReplayRejectsInvalidBatchWithoutPartialMutation(t *testing.T) {
	s := newTestStore(t)
	id, gen := makeDraft(t, s, "codex")
	started := startFixture(t, s, id, gen, testOwner)
	update(t, s, func(tx *Tx) error {
		return tx.SaveOutput(id, started.Run.ID, []Event{
			{ID: "e1", Value: domain.Event{"type": "text", "text": "hello"}},
		}, nil, nil, time.Now())
	})
	// Append a batch whose first event is valid and second event mutates e1's type illegally.
	badSeq := s.cached.seq + 1
	badBatch := batch{
		Version:   version,
		MachineID: s.machine,
		Seq:       badSeq,
		ThreadID:  id,
		At:        domain.Timestamp(time.Now()),
		Changes: []change{{Kind: "events", Events: []Event{
			{ID: "e2", Value: domain.Event{"type": "text", "text": "should-not-stick"}},
			{ID: "e1", Value: domain.Event{"type": "thought", "text": "type-mismatch"}},
		}}},
	}
	data, err := marshalLine(badBatch)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(historyPath(s), fileName(badSeq)), data, 0600); err != nil {
		t.Fatal(err)
	}

	cold, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	if err := cold.Read(func(tx *Tx) error {
		if len(tx.Diagnostics) == 0 {
			t.Fatal("expected diagnostic for invalid events batch")
		}
		thread, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if len(thread.Turns) != 1 {
			t.Fatalf("unexpected turns: %d", len(thread.Turns))
		}
		for _, ev := range thread.Turns[0].Events {
			if ev["text"] == "should-not-stick" {
				t.Fatal("invalid batch partially mutated replayed events")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func runningEventHistory() historyThread {
	return historyThread{
		thread:     domain.Thread{ID: "session", Status: "running", Turns: []domain.Turn{{ID: "turn", Status: "running"}}},
		eventIndex: map[string]int{},
	}
}

func TestApplyEventsPreservesSnapshots(t *testing.T) {
	const id = "session"
	tx := &Tx{history: map[string]historyThread{id: runningEventHistory()}}
	apply := func(events ...Event) error {
		return tx.apply(batch{ThreadID: id, At: domain.Timestamp(time.Now()),
			Changes: []change{{Kind: "events", Events: events}}})
	}
	a := Event{ID: "a", Value: domain.Event{"type": "text", "text": "first"}}
	b := Event{ID: "b", Value: domain.Event{"type": "text", "text": "second"}}
	if err := apply(a); err != nil {
		t.Fatal(err)
	}
	old := tx.history[id]
	a.Value = domain.Event{"type": "text", "text": "updated"}
	if err := apply(a); err != nil {
		t.Fatal(err)
	}
	current := tx.history[id]
	a.Value = domain.Event{"type": "text", "text": "pending"}
	pending, err := tx.WithPending(current.thread, current.thread.Turns[0].ID, []Event{b, a, b})
	if err != nil || len(pending.Turns[0].Events) != 2 || pending.Turns[0].Events[0]["text"] != "pending" ||
		pending.Turns[0].Events[1]["text"] != "second" {
		t.Fatalf("pending events: %v, %v", pending.Turns, err)
	}
	if err := apply(a, b, Event{ID: "a", Value: domain.Event{"type": "thought", "text": "bad"}}); !errors.Is(err, errInvalidHistory) {
		t.Fatalf("invalid batch: %v", err)
	}
	if len(tx.history[id].eventIndex) != 1 || len(tx.history[id].thread.Turns[0].Events) != 1 {
		t.Fatal("pending or invalid events leaked into history")
	}
	if err := apply(b); err != nil {
		t.Fatal(err)
	}
	if len(old.eventIndex) != 1 || len(current.eventIndex) != 1 || old.thread.Turns[0].Events[0]["text"] != "first" ||
		current.thread.Turns[0].Events[0]["text"] != "updated" || tx.history[id].eventIndex["b"] != 1 {
		t.Fatal("replacement or append corrupted a snapshot")
	}
}

func BenchmarkApplyLongTurn(b *testing.B) {
	const at = "2025-01-01T00:00:00.000Z"
	for _, n := range []int{500, 2000} {
		events := make([]Event, n)
		items := make([]batch, n)
		for i := range events {
			events[i] = Event{ID: fmt.Sprintf("e%d", i), Value: domain.Event{"type": "text", "text": "original"}}
			items[i] = batch{ThreadID: "session", At: at, Changes: []change{{Kind: "events", Events: []Event{
				{ID: events[i].ID, Value: domain.Event{"type": "text", "text": "updated"}},
			}}}}
		}
		for _, op := range []string{"append", "replace"} {
			b.Run(fmt.Sprintf("%s/%d", op, n), func(b *testing.B) {
				base := runningEventHistory()
				if op == "replace" {
					if err := base.applyChange(batch{At: at}, change{Kind: "events", Events: events}); err != nil {
						b.Fatal(err)
					}
				}
				tx := &Tx{history: map[string]historyThread{}}
				b.ReportAllocs()
				for b.Loop() {
					tx.history["session"] = base
					for _, item := range items {
						if err := tx.apply(item); err != nil {
							b.Fatal(err)
						}
					}
					got := tx.history["session"].thread.Turns[0].Events
					if len(got) != n || got[n-1]["text"] != "updated" {
						b.Fatal("incomplete event history")
					}
				}
			})
		}
	}
}

func BenchmarkHistoryReplayEvents(b *testing.B) {
	s, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	remote := "22222222-2222-4222-8222-222222222222"
	dir := filepath.Join(s.root, "history", remote)
	if err := os.Mkdir(dir, 0700); err != nil {
		b.Fatal(err)
	}
	id := "11111111-1111-4111-8111-111111111111"
	turnID := "33333333-3333-4333-8333-333333333333"
	at := "2025-01-01T00:00:00.000Z"
	writeBatch := func(seq uint64, changes []change) {
		data, err := marshalLine(batch{version, remote, seq, id, at, changes})
		if err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, fileName(seq)), data, 0600); err != nil {
			b.Fatal(err)
		}
	}
	writeBatch(1, []change{
		{Kind: "create", Thread: &metadata{Title: "long turn", Provider: "codex", CreatedAt: at}},
		{Kind: "start", Start: &start{TurnID: turnID, Prompt: "work", SentAt: at, Generation: 1}},
	})
	const batches = 500
	for i := 2; i <= batches+1; i++ {
		writeBatch(uint64(i), []change{{Kind: "events", Events: []Event{
			{ID: fmt.Sprintf("e%d", i), Value: domain.Event{"type": "text", "text": "chunk"}},
		}}})
	}
	writeBatch(batches+2, []change{{Kind: "finish", Finish: &End{TurnID: turnID, Status: "completed"}}})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx := &Tx{store: s, history: map[string]historyThread{}, applied: map[string]uint64{}, exclusive: true}
		if err := tx.loadHistory(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestHistoryGapPreloadsAndDetectsRepair(t *testing.T) {
	src, mirror := newTestStore(t), newTestStore(t)
	historyGapFixture(t, src, mirror)
	cold := &Store{root: mirror.root, machine: mirror.machine}
	if err := cold.preloadCache(false); err != nil {
		t.Fatal(err)
	}
	if cold.cached == nil || len(cold.cached.Diagnostics) != 1 {
		t.Fatal("gap discarded during unlocked replay")
	}
	for range 2 {
		m, err := cold.HistoryManifest(t.Context(), src.machine, 0, 0, 0)
		if err != nil || m.HighWater != 1 || m.BlockedReason != "gap" || cold.fullReloads != 1 {
			t.Fatalf("manifest %+v, reloads %d, err %v", m, cold.fullReloads, err)
		}
	}
	// A different process fills the missing file after the snapshot.
	if ok, err := receiveGapFixtureBatch(t, src, mirror, 2); err != nil || !ok {
		t.Fatalf("repair %v, %v", ok, err)
	}
	m, err := cold.HistoryManifest(t.Context(), src.machine, 0, 0, 0)
	if err != nil || m.HighWater != 3 || m.BlockedReason != "" {
		t.Fatalf("stale gap after repair: %+v, %v", m, err)
	}
}
