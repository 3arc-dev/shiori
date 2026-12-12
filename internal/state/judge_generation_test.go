package state

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestJudgeGenerationProcess(t *testing.T) {
	if os.Getenv("SHIORI_JUDGE_CHILD") != "1" {
		return
	}
	s, err := Open(os.Getenv("SHIORI_STATE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateLocalConfig(func(m map[string]json.RawMessage) error { m["fixture"] = json.RawMessage(`true`); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestJudgeGenerationBoundaries(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.ReserveJudgeSnapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	// A completed mutation wins over a queued send.
	if err := s.UpdateLocalConfig(func(m map[string]json.RawMessage) error { m["fixture"] = json.RawMessage(`1`); return nil }); err != nil {
		t.Fatal(err)
	}
	called := false
	if err := s.JudgeTransition(snapshot, func() error { called = true; return nil }); !errors.Is(err, ErrJudgeStateChanged) || called {
		t.Fatalf("stale transition: %v, called=%v", err, called)
	}

	snapshot, err = s.ReserveJudgeSnapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := s.WatchJudgeSnapshot(context.Background(), snapshot, time.Millisecond*10)
	defer cancel()
	// Simulated slow HTTP runs outside the state lock, after the start transition.
	started := make(chan struct{})
	finished := make(chan struct{})
	if err := s.JudgeTransition(snapshot, func() error { go func() { close(started); <-ctx.Done(); close(finished) }(); return nil }); err != nil {
		t.Fatal(err)
	}
	<-started
	cmd := exec.Command(os.Args[0], "-test.run=^TestJudgeGenerationProcess$")
	cmd.Env = append(os.Environ(), "SHIORI_JUDGE_CHILD=1", "SHIORI_STATE_DIR="+root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v: %s", err, out)
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("cross-process change did not cancel")
	}
	if err := s.JudgeTransition(snapshot, func() error { return nil }); !errors.Is(err, ErrJudgeStateChanged) {
		t.Fatalf("response accepted: %v", err)
	}
}

func TestJudgeGenerationProjectRemovalAndExternalChanges(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.SaveProject("", domain.Project{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.ReserveJudgeSnapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(tx *Tx) error { _, err := tx.RemoveProject(p.ID); return err }); err != nil {
		t.Fatal(err)
	}
	if err := s.JudgeTransition(snapshot, func() error { return nil }); !errors.Is(err, ErrJudgeStateChanged) {
		t.Fatalf("project removal: %v", err)
	}
	snapshot, err = s.ReserveJudgeSnapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "local", "config.json"), []byte(`{"external":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.JudgeTransition(snapshot, func() error { return nil }); !errors.Is(err, ErrJudgeStateChanged) {
		t.Fatalf("external edit: %v", err)
	}
}

func TestJudgeGenerationExternalIdentity(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	value := []byte("synthetic")
	snap, err := s.ReserveJudgeSnapshot(func() ([]byte, error) { return append([]byte(nil), value...), nil })
	if err != nil {
		t.Fatal(err)
	}
	value = []byte("changed")
	if err := s.JudgeTransition(snap, func() error { return nil }); !errors.Is(err, ErrJudgeStateChanged) {
		t.Fatalf("identity change: %v", err)
	}
}

func TestJudgeGenerationPersistsAndRejectsInvalidSnapshot(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateLocalConfig(func(map[string]json.RawMessage) error { return nil }); err != nil {
		t.Fatal(err)
	}
	before, err := s.readJudgeGeneration()
	if err != nil || before == 0 {
		t.Fatalf("generation: %d %v", before, err)
	}
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateLocalConfig(func(map[string]json.RawMessage) error { return nil }); err != nil {
		t.Fatal(err)
	}
	after, err := s.readJudgeGeneration()
	if err != nil || after <= before {
		t.Fatalf("generation: %d -> %d (%v)", before, after, err)
	}
	if err := os.WriteFile(filepath.Join(root, "local", "config.json"), []byte(`[]`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveJudgeSnapshot(nil); err == nil {
		t.Fatal("invalid config accepted")
	}
}
