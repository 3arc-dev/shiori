package state

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func syncFixtureBytes(t *testing.T, s *Store, owner string, seq uint64) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.root, "history", owner, fileName(seq)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func syncFixtureInfo(seq uint64, data []byte) BatchInfo {
	sum := sha256.Sum256(data)
	return BatchInfo{Sequence: seq, Length: uint64(len(data)), SHA256: sum[:]}
}

func TestHistoryManifestReplayPrefix(t *testing.T) {
	s := newTestStore(t)
	finishedFixture(t, s)
	owner := s.machine
	ctx := t.Context()
	first, err := s.HistoryManifest(ctx, owner, 0, 0, 0)
	if err != nil || first.Owner != owner || first.HighWater != 2 || len(first.Batches) != 2 {
		t.Fatalf("first manifest = %+v, err = %v", first, err)
	}
	for i, info := range first.Batches {
		seq := uint64(i + 1)
		data := syncFixtureBytes(t, s, owner, seq)
		want := syncFixtureInfo(seq, data)
		if info.Sequence != seq || info.Length != want.Length || !bytes.Equal(info.SHA256, want.SHA256) {
			t.Fatalf("batch = %+v, want %+v", info, want)
		}
		var got []byte
		err := s.StreamBatch(ctx, owner, seq, func(offset uint64, chunk []byte) error {
			if offset != uint64(len(got)) || len(chunk) == 0 {
				return errors.New("invalid stream chunk")
			}
			got = append(got, chunk...)
			return nil
		})
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("stream %d did not match committed bytes: %v", seq, err)
		}
	}

	finishedFixture(t, s)
	page, err := s.HistoryManifest(ctx, owner, 1, first.HighWater, first.MaxSequence)
	if err != nil || page.HighWater != 2 || len(page.Batches) != 1 || page.Batches[0].Sequence != 2 || page.More {
		t.Fatalf("fixed high water = %+v, err = %v", page, err)
	}

	// Keep the filename and length unchanged but invalidate the cached batch.
	path := filepath.Join(historyPath(s), fileName(2))
	data := syncFixtureBytes(t, s, owner, 2)
	data[0] = '!'
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	sent := false
	err = s.StreamBatch(ctx, owner, 2, func(uint64, []byte) error {
		sent = true
		return nil
	})
	if err == nil || sent {
		t.Fatalf("corrupt batch streamed: sent = %v, err = %v", sent, err)
	}
	prefix, err := s.HistoryManifest(ctx, owner, 0, 0, 0)
	if err != nil || prefix.HighWater != 1 || prefix.BlockedSequence != 2 || prefix.BlockedReason == "" ||
		len(prefix.Batches) != 1 || prefix.Batches[0].Sequence != 1 {
		t.Fatalf("blocked manifest = %+v, err = %v", prefix, err)
	}
}

func TestReceiveBatchConcurrentPublication(t *testing.T) {
	src, dst := newTestStore(t), newTestStore(t)
	id := finishedFixture(t, src)
	ctx, owner := t.Context(), src.machine
	data := syncFixtureBytes(t, src, owner, 1)
	var started, published, notified atomic.Int32
	dst.SetUpdateObserver(func() { notified.Add(1) })
	ready := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			ok, err := dst.ReceiveBatch(ctx, Manifest{Owner: owner}, syncFixtureInfo(1, data), func(put func(uint64, []byte) error) error {
				if err := put(0, data[:1]); err != nil {
					return err
				}
				// Both transfers must be in flight before either can publish.
				if started.Add(1) == 2 {
					close(ready)
				}
				select {
				case <-ready:
				case <-time.After(5 * time.Second):
					return errors.New("concurrent transfer timed out")
				}
				return put(1, data[1:])
			})
			if err != nil {
				t.Errorf("receive: %v", err)
			}
			if ok {
				dst.mu.Lock()
				if dst.cached == nil || dst.cached.applied[owner] != 1 || len(dst.cached.replayed[owner]) != 1 {
					t.Error("published batch missing from the committed cache")
				}
				dst.mu.Unlock()
				published.Add(1)
			}
		})
	}
	wg.Wait()
	if published.Load() != 1 || notified.Load() != 1 {
		t.Fatalf("published = %d, notified = %d", published.Load(), notified.Load())
	}
	assertThread(t, dst, id, func(thread domain.Thread) {
		if !thread.ReadOnly || thread.OwnerMachineID != owner {
			t.Fatal("received session is not owned by the peer")
		}
	})

	other := append(bytes.Clone(data), ' ')
	ok, err := dst.ReceiveBatch(ctx, Manifest{Owner: owner}, syncFixtureInfo(1, other), func(put func(uint64, []byte) error) error {
		return put(0, other)
	})
	if err == nil || ok || notified.Load() != 1 || !bytes.Equal(syncFixtureBytes(t, dst, owner, 1), data) {
		t.Fatalf("conflicting replay: published = %v, err = %v, notified = %d", ok, err, notified.Load())
	}
}

func TestReceiveBatchRejectsInvalidInput(t *testing.T) {
	src := newTestStore(t)
	id := finishedFixture(t, src)
	first := syncFixtureBytes(t, src, src.machine, 1)
	second := syncFixtureBytes(t, src, src.machine, 2)
	for _, name := range []string{
		"hash", "short", "long", "offset", "empty", "late error", "oversize",
		"gap", "finish before create", "unknown field", "self", "uppercase", "draft collision",
	} {
		t.Run(name, func(t *testing.T) {
			dst := newTestStore(t)
			owner, data, seq := src.machine, first, uint64(1)
			switch name {
			case "gap":
				seq, data = 2, bytes.Replace(first, []byte(`"seq":1`), []byte(`"seq":2`), 1)
			case "finish before create":
				data = bytes.Replace(second, []byte(`"seq":2`), []byte(`"seq":1`), 1)
			case "unknown field":
				data = bytes.Replace(first, []byte("{"), []byte(`{"unknown":true,`), 1)
			case "self", "uppercase":
				owner = dst.machine
				if name == "uppercase" {
					owner = "ABCDEF01-2345-4789-ABCD-EF0123456789"
				}
				data = bytes.ReplaceAll(first, []byte(src.machine), []byte(owner))
			case "draft collision":
				draft, _ := makeDraft(t, dst, "codex")
				data = bytes.ReplaceAll(first, []byte(id), []byte(draft))
			}
			info := syncFixtureInfo(seq, data)
			switch name {
			case "hash":
				info.SHA256[0] ^= 1
			case "short":
				info.Length++
			case "long":
				info.Length--
			case "oversize":
				info.Length = MaxBatchSize + 1
			}
			ok, err := dst.ReceiveBatch(t.Context(), Manifest{Owner: owner}, info, func(put func(uint64, []byte) error) error {
				switch name {
				case "oversize":
					t.Error("oversized transfer started")
				case "offset":
					if err := put(0, data[:1]); err != nil {
						return err
					}
					return put(2, data[1:])
				case "empty":
					if err := put(0, nil); err != nil {
						return err
					}
				}
				if err := put(0, data); err != nil {
					return err
				}
				if name == "late error" {
					return errors.New("stream failed after final chunk")
				}
				return nil
			})
			if err == nil || ok {
				t.Fatalf("published = %v, err = %v", ok, err)
			}
			if _, err := os.Lstat(filepath.Join(dst.root, "history", owner, fileName(seq))); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected no committed file, stat error = %v", err)
			}
		})
	}
}
