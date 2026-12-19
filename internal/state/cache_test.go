package state

import (
	"fmt"
	"github.com/3arc-dev/shiori/internal/domain"
	"os"
	"path/filepath"
	"testing"
	"time"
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
