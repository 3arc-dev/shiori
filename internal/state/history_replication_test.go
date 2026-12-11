package state

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestHistoryReplicationDiagnosticsAndRecovery(t *testing.T) {
	a, b := newTestStore(t), newTestStore(t)
	if a.machine == b.machine {
		t.Fatal("machines share an identity")
	}
	aid, bid := finishedFixture(t, a), finishedFixture(t, b)
	completions := make(map[*Store][]byte)
	for _, s := range []*Store{a, b} {
		var err error
		completions[s], err = os.ReadFile(s.CompletionFile())
		if err != nil {
			t.Fatal(err)
		}
	}
	src := historyPath(a)
	dst := filepath.Join(b.root, "history", a.machine)
	if err := os.MkdirAll(dst, 0700); err != nil {
		t.Fatal(err)
	}
	copyFile := func(name string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	copyFile(fileName(2))
	conflict := filepath.Join(dst, "00000000000000000002.sync-conflict-test.json")
	if err := os.WriteFile(conflict, []byte("conflict"), 0600); err != nil {
		t.Fatal(err)
	}
	report, err := DiagnoseHistory(b.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Findings) != 2 {
		t.Fatalf("findings: %+v", report.Findings)
	}
	requireMissing(t, b, aid)
	copyFile(fileName(1))
	report, err = DiagnoseHistory(b.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Findings) != 1 || !strings.Contains(report.Findings[0].Reason, "Conflict") {
		t.Fatalf("findings: %+v", report.Findings)
	}
	original, err := os.ReadFile(filepath.Join(dst, fileName(2)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(conflict); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, fileName(2)), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	report, err = DiagnoseHistory(b.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Findings) != 1 || !strings.Contains(report.Findings[0].Reason, "Invalid") {
		t.Fatalf("findings: %+v", report.Findings)
	}
	data, _ := os.ReadFile(filepath.Join(dst, fileName(2)))
	if !bytes.Equal(data, []byte("{")) {
		t.Fatal("diagnostics changed corrupt batch")
	}
	if err := os.WriteFile(filepath.Join(dst, fileName(2)), original, 0600); err != nil {
		t.Fatal(err)
	}
	copyCanonicalHistory(t, a, b)
	copyCanonicalHistory(t, b, a)
	assertThread(t, a, bid, func(thread domain.Thread) {
		if !thread.ReadOnly {
			t.Fatal("remote thread is writable")
		}
	})
	assertThread(t, b, aid, func(thread domain.Thread) {
		if !thread.ReadOnly {
			t.Fatal("remote thread is writable")
		}
	})
	for _, s := range []*Store{a, b} {
		data, err := os.ReadFile(s.CompletionFile())
		if err != nil || !bytes.Equal(data, completions[s]) {
			t.Fatalf("sync changed completion events: %v", err)
		}
	}
}

func TestHistoryDiagnosticsDuplicateIdentityEvidence(t *testing.T) {
	a, b := newTestStore(t), newTestStore(t)
	finishedFixture(t, a)
	dst := filepath.Join(b.root, "history", a.machine)
	if err := os.MkdirAll(dst, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(historyPath(a), fileName(1)))
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte(a.machine), []byte(b.machine), 1)
	if err := os.WriteFile(filepath.Join(dst, fileName(1)), data, 0600); err != nil {
		t.Fatal(err)
	}
	report, err := DiagnoseHistory(b.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Findings) != 1 || !strings.Contains(report.Findings[0].Reason, "duplicate identity") {
		t.Fatalf("findings: %+v", report.Findings)
	}
}
