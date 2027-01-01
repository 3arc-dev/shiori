package state

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestListOptionalFileDiagnostics(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "Abc00000-1111-4111-8111-111111111111"
	tx := &Tx{store: s, history: map[string]historyThread{
		id: {thread: domain.Thread{ID: id, OwnerMachineID: s.MachineID()}},
	}}
	check := func() {
		t.Helper()
		tx.Diagnostics = nil
		_, getErr := tx.Get(id, nil)
		threads, err := tx.List(nil)
		if err != nil || len(threads) != 1 {
			t.Fatalf("listed %d sessions, error %v", len(threads), err)
		}
		if getErr == nil {
			if len(tx.Diagnostics) != 0 {
				t.Fatalf("unexpected diagnostics: %v", tx.Diagnostics)
			}
		} else if len(tx.Diagnostics) != 1 || tx.Diagnostics[0].Reason != getErr.Error() {
			t.Fatalf("Get returned %v, List diagnostics: %v", getErr, tx.Diagnostics)
		}
	}
	check()
	queue := tx.queueFile(id)
	for _, path := range []string{
		tx.handoffFile(id), tx.handoffChildFile(id), tx.crashRecoveryFile(id), queue,
		filepath.Join(filepath.Dir(queue), strings.ToUpper(filepath.Base(queue))),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		check()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	// Reading names can succeed even when opening a missing file returns EACCES.
	if err := os.Chmod(filepath.Dir(queue), 0400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Dir(queue), 0700)
	check()
}

func BenchmarkList(b *testing.B) {
	for _, count := range []int{300, 3000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			s, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			tx := &Tx{store: s, history: make(map[string]historyThread, count)}
			if err := os.MkdirAll(filepath.Dir(tx.localFile("x")), 0700); err != nil {
				b.Fatal(err)
			}
			const at = "2026-01-01T00:00:00Z"
			data, err := marshalLine(localThread{
				Metadata:  metadata{Title: "Session", Provider: "codex", CreatedAt: at},
				UpdatedAt: at, Cwd: "/project", PermissionMode: "inherit",
			})
			if err != nil {
				b.Fatal(err)
			}
			for i := range count {
				id := fmt.Sprintf("%03x00000-1111-4111-8111-111111111111", i)
				tx.history[id] = historyThread{thread: domain.Thread{ID: id, OwnerMachineID: s.MachineID(), Provider: "codex", UpdatedAt: at}}
				if err := os.WriteFile(tx.localFile(id), data, 0600); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				threads, err := tx.List(nil)
				if err != nil || len(threads) != count || len(tx.Diagnostics) != 0 {
					b.Fatalf("listed %d sessions, error %v, diagnostics %v", len(threads), err, tx.Diagnostics)
				}
			}
		})
	}
}
