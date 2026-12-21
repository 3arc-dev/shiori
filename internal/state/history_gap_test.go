package state

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

// Batch 2 completes the first session. Batch 3 creates an independent session.
func historyGapFixture(t *testing.T, src, dst *Store) string {
	t.Helper()
	finishedFixture(t, src)
	id, gen := makeDraft(t, src, "codex")
	startFixture(t, src, id, gen, testOwner)
	if src != dst {
		copyCanonicalHistory(t, src, dst)
	}
	if err := os.Remove(filepath.Join(dst.historyDir(src.machine), fileName(2))); err != nil {
		t.Fatal(err)
	}
	return id
}

func replaceGapSuffix(t *testing.T, dst *Store, owner, old, replacement string) {
	t.Helper()
	data := syncFixtureBytes(t, dst, owner, 3)
	changed := bytes.ReplaceAll(data, []byte(old), []byte(replacement))
	if bytes.Equal(data, changed) {
		t.Fatal("batch 3 did not change")
	}
	if err := os.WriteFile(filepath.Join(dst.historyDir(owner), fileName(3)), changed, 0600); err != nil {
		t.Fatal(err)
	}
}

func receiveGapFixtureBatch(t *testing.T, src, dst *Store, seq uint64) (bool, error) {
	t.Helper()
	data := syncFixtureBytes(t, src, src.machine, seq)
	return dst.ReceiveBatch(t.Context(), Manifest{Owner: src.machine}, syncFixtureInfo(seq, data), func(put func(uint64, []byte) error) error {
		return put(0, data)
	})
}

func TestHistoryGapStopsLocalWriter(t *testing.T) {
	for _, tc := range []struct {
		localLast uint64
		reason    string
	}{
		{3, "conflicting history"},
		{1, "Missing local history"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			local, hub := newTestStore(t), newTestStore(t)
			historyGapFixture(t, local, hub)
			owner := local.machine
			if tc.localLast == 3 {
				replaceGapSuffix(t, hub, owner, "hello", "world")
			} else {
				for _, seq := range []uint64{3, 2} {
					if err := os.Remove(filepath.Join(historyPath(local), fileName(seq))); err != nil {
						t.Fatal(err)
					}
				}
			}
			m, err := hub.HistoryManifest(t.Context(), owner, 0, 0, 0)
			if err != nil || m.HighWater != 1 || m.MaxSequence != 3 || m.BlockedReason != "gap" ||
				m.BlockedSequence != 2 || len(m.Batches) != 1 || len(m.ComparisonOnly) != 1 || m.ComparisonOnly[0].Sequence != 3 {
				t.Fatalf("hub manifest = %+v, err = %v", m, err)
			}
			local, err = Open(local.root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := local.CompareHistory(t.Context(), hub.machine, m); err == nil {
				t.Fatal("accepted divergent local history")
			}
			reopened, err := Open(local.root)
			if err != nil {
				t.Fatal(err)
			}
			if err := reopened.Update(func(*Tx) error {
				t.Fatal("suspended writer entered update callback")
				return nil
			}); err == nil {
				t.Fatal("update succeeded after restart")
			}
			report, err := DiagnoseHistory(local.root)
			if err != nil || len(report.Findings) != 1 || report.Findings[0].MachineID != owner ||
				report.Findings[0].Sequence != 3 || !strings.Contains(report.Findings[0].Reason, tc.reason) {
				t.Fatalf("doctor findings = %+v, err = %v", report.Findings, err)
			}
		})
	}
}

func TestReceiveBatchRejectsGapExposingSessionCollision(t *testing.T) {
	a, b, hub := newTestStore(t), newTestStore(t), newTestStore(t)
	// A must replay first so publishing batch 2 would shadow B on reload.
	if a.machine > b.machine {
		a, b = b, a
	}
	id := historyGapFixture(t, a, hub)
	victim := finishedFixture(t, b)
	copyCanonicalHistory(t, b, hub)
	replaceGapSuffix(t, hub, a.machine, id, victim)
	published, err := receiveGapFixtureBatch(t, a, hub, 2)
	if published || err == nil || !strings.Contains(err.Error(), "#3") {
		t.Fatalf("published = %v, err = %v", published, err)
	}
	if _, err := os.Lstat(filepath.Join(hub.historyDir(a.machine), fileName(2))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("batch 2 must remain absent: %v", err)
	}
	assertThread(t, hub, victim, func(thread domain.Thread) {
		if thread.OwnerMachineID != b.machine {
			t.Fatalf("session owner = %s, want %s", thread.OwnerMachineID, b.machine)
		}
	})
}

func TestReceiveBatchWithLocalHistoryGap(t *testing.T) {
	local, remote := newTestStore(t), newTestStore(t)
	historyGapFixture(t, local, local)
	local, err := Open(local.root)
	if err != nil {
		t.Fatal(err)
	}
	id := finishedFixture(t, remote)
	if published, err := receiveGapFixtureBatch(t, remote, local, 1); !published || err != nil {
		t.Fatalf("published = %v, err = %v", published, err)
	}
	assertThread(t, local, id, func(thread domain.Thread) {
		if thread.OwnerMachineID != remote.machine || !thread.ReadOnly {
			t.Fatalf("unexpected remote session: %+v", thread)
		}
	})
}

func TestRejectConflictingSuffixArrivingDuringDownload(t *testing.T) {
	src, dst := newTestStore(t), newTestStore(t)
	historyGapFixture(t, src, dst)
	m, err := src.HistoryManifest(t.Context(), src.machine, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := dst.CompareHistory(t.Context(), src.machine, m)
	if err != nil || len(missing) != 1 || missing[0].Sequence != 2 {
		t.Fatalf("missing %v %v", missing, err)
	}
	published, err := dst.ReceiveBatch(t.Context(), m, missing[0], func(put func(uint64, []byte) error) error {
		replaceGapSuffix(t, dst, src.machine, "hello", "world")
		return put(0, syncFixtureBytes(t, src, src.machine, 2))
	})
	if published || err == nil {
		t.Fatalf("accepted conflicting suffix: %t %v", published, err)
	}
	if _, err := os.Stat(filepath.Join(dst.historyDir(src.machine), fileName(2))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("gap was filled")
	}
}

func TestHistoryStrayFileDoesNotSuspendWriter(t *testing.T) {
	local, hub := newTestStore(t), newTestStore(t)
	finishedFixture(t, local)
	copyCanonicalHistory(t, local, hub)
	for _, s := range []*Store{local, hub} {
		if err := os.WriteFile(filepath.Join(s.historyDir(local.machine), ".DS_Store"), []byte("metadata"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m, err := hub.HistoryManifest(t.Context(), local.machine, 0, 0, 0)
	if err != nil || m.BlockedReason != "" {
		t.Fatalf("unexpected blocked owner %+v %v", m, err)
	}
	if _, err := local.CompareHistory(t.Context(), hub.machine, m); err != nil {
		t.Fatal(err)
	}
	finishedFixture(t, local)
}
