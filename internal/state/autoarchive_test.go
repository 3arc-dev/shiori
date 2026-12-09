package state

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

// 最新 5 セッションか 24 時間以内の更新のどちらかを満たすスレッドだけを残す。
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
	// cwd A: 新しい順に 7 件（1 時間前が最新）。t1〜t5 は最新 5 件、t6 は 24 時間以内なので残す。
	for _, age := range []int{1, 2, 3, 4, 5, 23, 49} {
		id, _ := makeDraftAt(t, s, cwdA, now.Add(-time.Duration(age)*time.Hour))
		idsA = append(idsA, id)
	}
	// cwd B: 6 件すべて 24 時間超だが、各グループの最新 5 件は残す。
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

// 実行中と既にアーカイブ済みのスレッドは対象外。読み取り専用（他マシン）の
// スレッドは書き込まず、AutoArchive 全体も失敗させない。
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
