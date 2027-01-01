package state

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func archivedHistoryFixture(t *testing.T) (*Store, string) {
	t.Helper()
	t.Setenv("SHIORI_HISTORY_COMPRESSION", "0")
	if err := os.Unsetenv("SHIORI_HISTORY_COMPRESSION"); err != nil {
		t.Fatal(err)
	}
	s := newTestStore(t)
	id := finishedFixture(t, s)
	finishedFixture(t, s)
	update(t, s, func(tx *Tx) error { return tx.SetArchive(id, true, time.Now()) })
	// Preserve noncanonical whitespace and leave a large active session interleaved.
	for _, seq := range []uint64{1, 2, 3} {
		data := append(syncFixtureBytes(t, s, s.machine, seq), bytes.Repeat([]byte(" "), BatchChunkSize+1)...)
		if err := os.WriteFile(filepath.Join(historyPath(s), fileName(seq)), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	return s, id
}

func TestCompressedHistoryRelayAndRestore(t *testing.T) {
	s, id := archivedHistoryFixture(t)
	ctx, owner := t.Context(), s.machine
	before, err := s.HistoryManifest(ctx, owner, 0, 0, 0)
	if err != nil || before.HighWater != 5 {
		t.Fatal(before, err)
	}
	plain := syncFixtureBytes(t, s, owner, 1)
	active := syncFixtureBytes(t, s, owner, 3)
	// Replace the file between chunks while StreamBatch holds its descriptor.
	var streamed []byte
	err = s.StreamBatch(ctx, owner, 1, func(offset uint64, chunk []byte) error {
		streamed = append(streamed, chunk...)
		if offset == 0 {
			return s.CompressArchivedHistory(ctx)
		}
		return nil
	})
	if err != nil || !bytes.Equal(plain, streamed) {
		t.Fatal("conversion changed in-flight stream", err)
	}
	for _, seq := range []uint64{1, 2} {
		if !bytes.HasPrefix(syncFixtureBytes(t, s, owner, seq), []byte{0x1f, 0x8b}) {
			t.Fatal("batch was not compressed", seq)
		}
	}
	if !bytes.Equal(active, syncFixtureBytes(t, s, owner, 3)) {
		t.Fatal("compressed active session")
	}
	after, err := s.HistoryManifest(ctx, owner, 0, 0, 0)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("manifest changed", err)
	}
	if err := NewWatcher(s).scan(ctx); err != nil {
		t.Fatal(err)
	}
	report, err := DiagnoseHistory(s.root)
	if err != nil || len(report.Findings) != 0 {
		t.Fatal(report, err)
	}

	hub, reader := newTestStore(t), newTestStore(t)
	pullHistoryFixture(t, s, hub, owner)
	if !bytes.Equal(plain, syncFixtureBytes(t, hub, owner, 1)) {
		t.Fatal("wire bytes changed")
	}
	if err := hub.CompressArchivedHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(plain, syncFixtureBytes(t, hub, owner, 1)) {
		t.Fatal("hub did not compress")
	}
	pullHistoryFixture(t, hub, reader, owner)
	pullHistoryFixture(t, hub, s, owner)
	assertArchived(t, reader, id, true)
	if !bytes.Equal(plain, syncFixtureBytes(t, reader, owner, 1)) {
		t.Fatal("relay bytes changed")
	}
	ok, err := hub.ReceiveBatch(ctx, before, before.Batches[0], func(put func(uint64, []byte) error) error { return s.StreamBatch(ctx, owner, 1, put) })
	if err != nil || ok {
		t.Fatal("duplicate publication", err)
	}

	// A gap can expose an already compressed suffix during receive.
	if err := os.Remove(filepath.Join(hub.historyDir(owner), fileName(1))); err != nil {
		t.Fatal(err)
	}
	hub, err = Open(hub.root)
	if err != nil {
		t.Fatal(err)
	}
	pullHistoryFixture(t, s, hub, owner)
	assertArchived(t, hub, id, true)

	s, err = Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error { return tx.SetArchive(id, false, time.Now()) })
	pullHistoryFixture(t, s, hub, owner)
	assertArchived(t, hub, id, false)
	update(t, s, func(tx *Tx) error { return tx.SetArchive(id, true, time.Now()) })
	if err := s.CompressArchivedHistory(ctx); err != nil {
		t.Fatal(err)
	}
	assertArchived(t, s, id, true)
}

func TestCompressionGuards(t *testing.T) {
	s, id := archivedHistoryFixture(t)
	owner := s.machine
	before := syncFixtureBytes(t, s, owner, 1)
	for _, setting := range []string{"", "0", "true"} {
		t.Setenv("SHIORI_HISTORY_COMPRESSION", setting)
		if err := s.CompressArchivedHistory(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, syncFixtureBytes(t, s, owner, 1)) {
			t.Fatalf("compressed with setting %q", setting)
		}
	}
	t.Setenv("SHIORI_HISTORY_COMPRESSION", "1")
	var snapshot *Tx
	if err := s.Read(func(tx *Tx) error { snapshot = tx; return nil }); err != nil {
		t.Fatal(err)
	}
	dir, err := readDirStamp(historyPath(s))
	if err != nil {
		t.Fatal(err)
	}
	stale := func() {
		t.Helper()
		if err := snapshot.compressBatch(t.Context(), owner, 1, snapshot.replayed[owner][0], &dir, gzip.NewWriter(io.Discard)); !errors.Is(err, errStaleCompression) {
			t.Fatal(err)
		}
		if !bytes.Equal(before, syncFixtureBytes(t, s, owner, 1)) {
			t.Fatal("overwrote stale batch")
		}
	}
	marker := filepath.Join(s.root, "history", ".stfolder")
	if err := os.Mkdir(marker, 0700); err != nil {
		t.Fatal(err)
	}
	stale()
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error { return tx.SetArchive(id, false, time.Now()) })
	stale()
	files, err := os.ReadDir(filepath.Join(s.root, "local", "sync-tmp"))
	if err != nil || len(files) != 0 {
		t.Fatal("orphaned staging files", err)
	}
}

func TestHistorySyncRejectsExtraMemberAfterReset(t *testing.T) {
	s, _ := archivedHistoryFixture(t)
	ctx := t.Context()
	if err := s.CompressArchivedHistory(ctx); err != nil {
		t.Fatal(err)
	}
	valid, err := s.HistoryManifest(ctx, s.machine, 0, 0, 0)
	if err != nil || valid.HighWater != 5 {
		t.Fatal(valid, err)
	}
	// Reset restores multistream mode. An empty second member would pass
	// both the length and digest checks if that mode were left enabled.
	var extra bytes.Buffer
	if err := gzip.NewWriter(&extra).Close(); err != nil {
		t.Fatal(err)
	}
	data := append(syncFixtureBytes(t, s, s.machine, 2), extra.Bytes()...)
	if err := os.WriteFile(filepath.Join(historyPath(s), fileName(2)), data, 0600); err != nil {
		t.Fatal(err)
	}
	m, err := s.HistoryManifest(ctx, s.machine, 0, 0, 0)
	if err != nil || m.HighWater != 1 || m.BlockedSequence != 2 || m.BlockedReason != "invalid" {
		t.Fatal(m, err)
	}
	if _, err := s.CompareHistory(ctx, newTestStore(t).machine, valid); err == nil {
		t.Fatal("accepted extra gzip member")
	}
}

func TestCompressedHistoryCorruption(t *testing.T) {
	s, _ := archivedHistoryFixture(t)
	ctx := t.Context()
	if err := s.CompressArchivedHistory(ctx); err != nil {
		t.Fatal(err)
	}
	data := syncFixtureBytes(t, s, s.machine, 1)
	path := filepath.Join(historyPath(s), fileName(1))
	f, err := s.openBatch(s.machine, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := copyHistoryBatch(ctx, f, io.Discard, 4096); err == nil {
		t.Fatal("ignored expansion limit")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.CompressArchivedHistory(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := readHistoryBatchContext(cancelled, path); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	valid, err := s.HistoryManifest(ctx, s.machine, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	badCRC := bytes.Clone(data)
	badCRC[len(data)-8] ^= 1
	for name, broken := range map[string][]byte{
		"checksum": badCRC, "truncated": data[:len(data)-1],
		"trailing": append(bytes.Clone(data), 0), "multistream": append(bytes.Clone(data), data...),
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(path, broken, 0600); err != nil {
				t.Fatal(err)
			}
			err := s.StreamBatch(ctx, s.machine, 1, func(uint64, []byte) error { t.Fatal("sent invalid content"); return nil })
			if err == nil {
				t.Fatal("stream accepted damaged gzip")
			}
			m, err := s.HistoryManifest(ctx, s.machine, 0, 0, 0)
			if err != nil || m.HighWater != 0 || m.BlockedSequence != 1 {
				t.Fatal(m, err)
			}
			report, err := DiagnoseHistory(s.root)
			if err != nil || len(report.Findings) == 0 || report.Findings[0].Sequence != 1 {
				t.Fatal(report, err)
			}
		})
	}
	if err := os.WriteFile(path, badCRC, 0600); err != nil {
		t.Fatal(err)
	}
	dst := newTestStore(t)
	if _, err := s.CompareHistory(ctx, dst.machine, valid); err == nil {
		t.Fatal("accepted damaged local batch")
	}
	if _, err := os.Stat(s.stopPath()); err != nil {
		t.Fatal("local writer not stopped", err)
	}
	ok, err := dst.ReceiveBatch(ctx, Manifest{Owner: s.machine}, syncFixtureInfo(1, data), func(put func(uint64, []byte) error) error { return put(0, data) })
	if err == nil || ok {
		t.Fatal("accepted gzip over the wire")
	}
}

func TestCompressionSkipsOnlyAffectedOwner(t *testing.T) {
	s, _ := archivedHistoryFixture(t)
	remote, _ := archivedHistoryFixture(t)
	damaged, _ := archivedHistoryFixture(t)
	copyCanonicalHistory(t, remote, s)
	copyCanonicalHistory(t, damaged, s)
	if err := os.WriteFile(filepath.Join(s.historyDir(damaged.machine), fileName(7)), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.StopDuplicateWriter(); err == nil {
		t.Fatal("expected writer suspension")
	}
	if err := s.CompressArchivedHistory(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{s.machine, remote.machine, damaged.machine} {
		compressed := bytes.HasPrefix(syncFixtureBytes(t, s, owner, 1), []byte{31, 139})
		if compressed != (owner == remote.machine) {
			t.Fatal("unexpected owner selection", owner)
		}
	}
}

func TestCompressionContinuesAfterOwnerFailure(t *testing.T) {
	s, _ := archivedHistoryFixture(t)
	other, _ := archivedHistoryFixture(t)
	healthy, _ := archivedHistoryFixture(t)
	copyCanonicalHistory(t, other, s)
	copyCanonicalHistory(t, healthy, s)
	if err := s.Read(func(*Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	// In-place changes invalidate the replay digest without changing directory
	// stamps. Two broken owners exercise continuation regardless of map order.
	for _, owner := range []string{s.machine, other.machine} {
		data := syncFixtureBytes(t, s, owner, 1)
		data[len(data)-1] = '\n'
		if err := os.WriteFile(filepath.Join(s.historyDir(owner), fileName(1)), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	err := s.CompressArchivedHistory(t.Context())
	if err == nil || !strings.Contains(err.Error(), s.machine) || !strings.Contains(err.Error(), other.machine) {
		t.Fatal("missing owner errors", err)
	}
	if !bytes.HasPrefix(syncFixtureBytes(t, s, healthy.machine, 1), []byte{31, 139}) {
		t.Fatal("healthy owner skipped")
	}
}

func TestCompressionRejectsSymlink(t *testing.T) {
	s, _ := archivedHistoryFixture(t)
	before := syncFixtureBytes(t, s, s.machine, 1)
	link := filepath.Join(s.root, "link")
	if err := os.Symlink(historyPath(s), link); err != nil {
		t.Fatal(err)
	}
	if err := syncCompressionDir(link); err == nil {
		t.Fatal("followed owner symlink")
	}
	if err := os.Symlink(historyPath(s), filepath.Join(s.root, "local", "sync-tmp")); err != nil {
		t.Fatal(err)
	}
	if err := s.CompressArchivedHistory(t.Context()); err == nil {
		t.Fatal("followed staging symlink")
	}
	if !bytes.Equal(before, syncFixtureBytes(t, s, s.machine, 1)) {
		t.Fatal("changed source through symlink")
	}
}

func TestCompressedHistoryRejectsOversizedExpansion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oversized.json")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	block := make([]byte, 1<<20)
	for range MaxBatchSize / len(block) {
		if _, err := z.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := z.Write(block[:1]); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	if data, err := readHistoryBatch(path); !errors.Is(err, errInvalidHistory) || data != nil {
		t.Fatal("accepted oversized expansion", err)
	}
}
