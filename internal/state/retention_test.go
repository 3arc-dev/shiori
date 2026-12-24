package state

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func compactFixture(t *testing.T, s *Store) {
	t.Helper()
	if err := s.CompactPurgedHistory(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func reopenFixture(t *testing.T, s *Store) *Store {
	t.Helper()
	fresh, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.Read(func(tx *Tx) error {
		if len(tx.Diagnostics) > 0 {
			t.Fatal(tx.Diagnostics)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return fresh
}

func TestRetentionOfflineRelay(t *testing.T) {
	t.Setenv("SHIORI_HISTORY_PURGE", "0")
	if err := os.Unsetenv("SHIORI_HISTORY_PURGE"); err != nil {
		t.Fatal(err)
	}
	s, id := archivedHistoryFixture(t)
	owner, ctx := s.machine, t.Context()
	hub, offline, fresh := newTestStore(t), newTestStore(t), newTestStore(t)
	pullHistoryFixture(t, s, hub, owner)
	pullHistoryFixture(t, s, offline, owner)
	warm := reopenFixture(t, s)
	original := syncFixtureBytes(t, s, owner, 1)
	other := syncFixtureBytes(t, s, owner, 3)
	before, err := s.HistoryManifest(ctx, owner, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompressArchivedHistory(ctx); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error { return tx.Sweep(time.Now().Add(31*24*time.Hour), 30) })
	requireMissing(t, warm, id)
	// During the interval before replacement, a stale download must fail
	// against the old digest, and a new peer must get only receipts.
	if ok, err := fresh.ReceiveBatch(ctx, before, before.Batches[0], func(put func(uint64, []byte) error) error { return s.StreamBatch(ctx, owner, 1, put) }); ok || err == nil {
		t.Fatal("stale transfer accepted")
	}
	pullHistoryFixture(t, s, hub, owner)
	pullHistoryFixture(t, hub, fresh, owner)
	receipt := syncFixtureBytes(t, fresh, owner, 1)
	if !bytes.Contains(receipt, []byte(`"kind":"receipt"`)) || bytes.Contains(receipt, []byte("hello")) {
		t.Fatal(string(receipt))
	}
	pullHistoryFixture(t, offline, s, owner)
	compactFixture(t, s)
	pullHistoryFixture(t, offline, warm, owner)
	s = reopenFixture(t, s)
	pullHistoryFixture(t, offline, s, owner)
	pullHistoryFixture(t, fresh, offline, owner)
	t.Setenv("SHIORI_HISTORY_PURGE", "0")
	for _, store := range []*Store{s, hub, fresh, offline, warm} {
		compactFixture(t, store)
		requireMissing(t, reopenFixture(t, store), id)
		if !bytes.Equal(receipt, syncFixtureBytes(t, store, owner, 1)) || !bytes.Equal(other, syncFixtureBytes(t, store, owner, 3)) {
			t.Fatal("wrong replacement")
		}
		if ok, err := store.ReceiveBatch(ctx, before, before.Batches[0], func(put func(uint64, []byte) error) error {
			for offset := 0; offset < len(original); offset += BatchChunkSize {
				if err := put(uint64(offset), original[offset:min(offset+BatchChunkSize, len(original))]); err != nil {
					return err
				}
			}
			return nil
		}); store.machine != owner && (err != nil || ok) {
			t.Fatal("duplicate receive", err)
		}
	}
	if err := NewWatcher(s).scan(ctx); err != nil {
		t.Fatal(err)
	}
	finishedFixture(t, s)
	if _, err := os.Stat(filepath.Join(historyPath(s), fileName(8))); err != nil {
		t.Fatal(err)
	}
	before.Batches[0].SHA256[0] ^= 1
	if _, err := s.CompareHistory(ctx, hub.machine, before); err == nil {
		t.Fatal("ignored divergent original")
	}
	if _, err := os.Stat(s.stopPath()); err != nil {
		t.Fatal(err)
	}
}

func TestRetentionMixedAndSparse(t *testing.T) {
	t.Setenv("SHIORI_HISTORY_PURGE", "1")
	s := newTestStore(t)
	id := finishedFixture(t, s)
	now := time.Now()
	update(t, s, func(tx *Tx) error { return tx.SetArchive(id, true, now.Add(-31*24*time.Hour)) })
	owner := s.machine
	mixed, gap := newTestStore(t), newTestStore(t)
	copyCanonicalHistory(t, s, mixed)
	copyCanonicalHistory(t, s, gap)
	update(t, s, func(tx *Tx) error { return tx.Sweep(now, 30) })
	compactFixture(t, s)
	receipt := syncFixtureBytes(t, s, owner, 2)
	// Simulate a crash after replacing only the finish. No marker has been
	// received here, so the start must remain intact.
	for _, store := range []*Store{mixed, gap} {
		if err := os.WriteFile(filepath.Join(store.historyDir(owner), fileName(2)), receipt, 0600); err != nil {
			t.Fatal(err)
		}
	}
	mixed = reopenFixture(t, mixed)
	requireMissing(t, mixed, id)
	compactFixture(t, mixed)
	if !bytes.Contains(syncFixtureBytes(t, mixed, owner, 1), []byte("hello")) {
		t.Fatal("receipt authorized deletion")
	}
	if err := os.Remove(filepath.Join(gap.historyDir(owner), fileName(1))); err != nil {
		t.Fatal(err)
	}
	// Sequence 3 is still an original beyond the gap. A cancelled sparse
	// comparison must not read and accept it as an equivalent receipt.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	manifest, err := s.HistoryManifest(t.Context(), owner, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := gap.Read(func(tx *Tx) error {
		actual, err := tx.inspectBatch(t.Context(), owner, 3)
		if err != nil {
			return err
		}
		if tx.matchesBatch(ctx, owner, actual, manifest.Batches[2]) || !tx.matchesBatch(t.Context(), owner, actual, manifest.Batches[2]) {
			t.Fatal("sparse comparison ignored cancellation or rejected equivalent bytes")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	manifest.Batches[0].SHA256[0] ^= 1
	if _, err := s.CompareHistory(ctx, gap.machine, manifest); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.stopPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancelled comparison stopped the writer", err)
	}
	pullHistoryFixture(t, s, gap, owner)
	pullHistoryFixture(t, gap, mixed, owner)
	compactFixture(t, mixed)
	compactFixture(t, gap)
	for _, store := range []*Store{mixed, gap} {
		requireMissing(t, reopenFixture(t, store), id)
		for seq := uint64(1); seq <= 4; seq++ {
			if !bytes.Equal(syncFixtureBytes(t, s, owner, seq), syncFixtureBytes(t, store, owner, seq)) {
				t.Fatal(seq)
			}
		}
	}
	if _, problem := decodeHistoryBatch(append(receipt, ' ')); problem == "" {
		t.Fatal("accepted noncanonical receipt")
	}
}

func TestRetentionRestoreAndGuards(t *testing.T) {
	t.Setenv("SHIORI_HISTORY_PURGE", "1")
	s := newTestStore(t)
	id := finishedFixture(t, s)
	at := time.Now().Truncate(time.Millisecond)
	deadline := at.Add(30 * 24 * time.Hour)
	archive := func(on bool, when time.Time) { update(t, s, func(tx *Tx) error { return tx.SetArchive(id, on, when) }) }
	sweep := func(now time.Time) { update(t, s, func(tx *Tx) error { return tx.Sweep(now, 30) }) }
	archive(true, at)
	sweep(deadline.Add(-time.Millisecond))
	archive(false, deadline.Add(-time.Millisecond))
	sweep(deadline)
	assertArchived(t, s, id, false)
	archive(true, deadline)
	sweep(deadline)
	assertArchived(t, s, id, true)
	if err := s.Update(func(tx *Tx) error {
		return tx.append(id, domain.Timestamp(deadline), change{Kind: "delete", Purge: &purgeMarker{}})
	}); !errors.Is(err, errInvalidHistory) {
		t.Fatal(err)
	}
	later := deadline.Add(30 * 24 * time.Hour)
	for _, path := range []string{filepath.Join(s.root, "history", ".stfolder"), s.localFile("bad")} {
		if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		sweep(later)
		assertArchived(t, s, id, true)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	sweep(later)
	requireMissing(t, s, id)
	path := filepath.Join(historyPath(s), fileName(1))
	broken := bytes.Replace(syncFixtureBytes(t, s, s.machine, 1), []byte("hello"), []byte("other"), 1)
	if err := os.WriteFile(path, broken, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.CompactPurgedHistory(t.Context()); err == nil || !bytes.Equal(broken, syncFixtureBytes(t, s, s.machine, 1)) {
		t.Fatal("overwrote damaged history", err)
	}
	if !bytes.Contains(syncFixtureBytes(t, s, s.machine, 2), []byte(`"kind":"receipt"`)) {
		t.Fatal("damaged batch blocked later sequences")
	}
}

func TestRetentionLogicalDeletesStayLogical(t *testing.T) {
	for _, mode := range []string{"0", "", "true", "manual", "short"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("SHIORI_HISTORY_PURGE", "1")
			s := newTestStore(t)
			id := finishedFixture(t, s)
			original := syncFixtureBytes(t, s, s.machine, 1)
			now := time.Now()
			update(t, s, func(tx *Tx) error { return tx.SetArchive(id, true, now.Add(-40*24*time.Hour)) })
			update(t, s, func(tx *Tx) error {
				switch mode {
				case "manual":
					return tx.Delete(id, now)
				case "short":
					return tx.Sweep(now, 7)
				default:
					t.Setenv("SHIORI_HISTORY_PURGE", mode)
					return tx.Sweep(now, 30)
				}
			})
			requireMissing(t, s, id)
			t.Setenv("SHIORI_HISTORY_PURGE", "1")
			compactFixture(t, reopenFixture(t, s))
			if !bytes.Equal(original, syncFixtureBytes(t, s, s.machine, 1)) {
				t.Fatal("compacted logical delete")
			}
		})
	}
}

func TestRetentionPinsForksAndQueue(t *testing.T) {
	t.Setenv("SHIORI_HISTORY_PURGE", "1")
	s := newTestStore(t)
	queued := finishedFixture(t, s)
	parent, gen := makeDraft(t, s, "codex")
	run := startFixture(t, s, parent, gen, testOwner).Run
	now := time.Now()
	finish := func(id string, run Run) {
		update(t, s, func(tx *Tx) error {
			return tx.SaveOutput(id, run.ID, []Event{{ID: "msg", Value: domain.Event{"type": "text", "text": "answer"}}}, nil, &End{TurnID: run.TurnID, Status: "completed"}, now)
		})
	}
	finish(parent, run)
	var child domain.Thread
	update(t, s, func(tx *Tx) error {
		var err error
		child, _, err = tx.Fork(parent, run.TurnID, now)
		if err != nil {
			return err
		}
		_, err = tx.Enqueue(queued, "pending", nil, now)
		return err
	})
	for _, id := range []string{parent, queued} {
		update(t, s, func(tx *Tx) error { return tx.SetArchive(id, true, now) })
	}
	check := func() {
		update(t, s, func(tx *Tx) error {
			entries, err := tx.RetentionPreview(30)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if entry.ID != child.ID && entry.Blocked == "" {
					t.Fatal(entry)
				}
			}
			return tx.Sweep(now.Add(31*24*time.Hour), 30)
		})
		assertArchived(t, s, parent, true)
		assertArchived(t, s, queued, true)
	}
	check()
	update(t, s, func(tx *Tx) error {
		var err error
		_, gen, err = tx.SaveUIDraft(DraftInput{ID: child.ID, Cwd: s.root, Draft: domain.Draft{Prompt: "continue", Provider: "codex"}}, now)
		return err
	})
	finish(child.ID, startFixture(t, s, child.ID, gen, testOwner).Run)
	update(t, s, func(tx *Tx) error { return tx.SetArchive(child.ID, true, now) })
	check()
	compactFixture(t, s)
	s = reopenFixture(t, s)
	requireMissing(t, s, child.ID)
	check()
}

func TestRetentionPartialPreservesKnownForkSource(t *testing.T) {
	s := newTestStore(t)
	for _, tc := range []struct{ known, from string }{
		{"parent", ""}, {"parent", "other"}, {"parent", "parent"}, {"", "other"}, {"", ""},
	} {
		known, from := tc.known, tc.from
		tx := &Tx{store: s, history: map[string]historyThread{
			"child": {thread: domain.Thread{ID: "child", OwnerMachineID: s.machine, ForkFrom: known}},
		}}
		receipt := batchStamp{threadID: "child", length: 128}.receiptBytes(s.machine, 2)
		if ok, reason := tx.applyBatch(receipt, s.machine, 2, true); !ok {
			t.Fatal(reason)
		}

		marker, err := marshalLine(batch{version, s.machine, 3, "child", domain.Timestamp(time.Now()), []change{{Kind: "delete", Purge: &purgeMarker{ForkFrom: from}}}})
		if err != nil {
			t.Fatal(err)
		}
		ok, reason := tx.applyBatch(marker, s.machine, 3, true)
		if ok != (from == known) || tx.history["child"].thread.ForkFrom != known {
			t.Fatalf("fork source %q: accepted=%t, reason=%s", from, ok, reason)
		}
	}
}

func TestRetentionExpiresDraftLocally(t *testing.T) {
	t.Setenv("SHIORI_HISTORY_PURGE", "1")
	s := newTestStore(t)
	id, _ := makeDraft(t, s, "codex")
	at := time.Now().Truncate(time.Millisecond)
	deadline := at.Add(30 * 24 * time.Hour)
	update(t, s, func(tx *Tx) error { return tx.SetArchive(id, true, at) })
	update(t, s, func(tx *Tx) error { return tx.Sweep(deadline.Add(-time.Millisecond), 30) })
	assertArchived(t, s, id, true)
	update(t, s, func(tx *Tx) error { return tx.Sweep(deadline, 30) })
	requireMissing(t, s, id)
	if files, err := os.ReadDir(historyPath(s)); err != nil || len(files) != 0 {
		t.Fatal("draft published history", files, err)
	}
}
