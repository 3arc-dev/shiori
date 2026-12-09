package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestRemoteExecutionPolicy(t *testing.T) {
	s := newTestStore(t)
	extra := []string{t.TempDir()}
	project, err := s.SaveProject("", domain.Project{Cwd: s.root, AdditionalDirs: &extra})
	if err != nil {
		t.Fatal(err)
	}
	otherDir := t.TempDir()
	otherExtra := []string{t.TempDir()}
	if _, err := s.SaveProject("", domain.Project{Cwd: otherDir, AdditionalDirs: &otherExtra}); err != nil {
		t.Fatal(err)
	}
	thread := domain.Thread{Cwd: s.root, Provider: "codex", PermissionMode: "sandbox_workspace_write"}
	check := func(want bool) {
		t.Helper()
		err := s.Read(func(tx *Tx) error { return tx.ValidateRemoteExecution(thread) })
		if (err == nil) != want {
			t.Fatalf("thread %+v: %v", thread, err)
		}
		if err != nil && !errors.Is(err, ErrRemoteForbidden) {
			t.Fatal(err)
		}
	}
	check(true)
	thread.AdditionalDirs = extra
	check(true)
	thread.AdditionalDirs = otherExtra
	check(false)
	thread.AdditionalDirs = []string{otherDir}
	check(false)
	thread.AdditionalDirs = []string{t.TempDir()}
	check(false)
	thread.AdditionalDirs = nil
	thread.PermissionMode = "sandbox_danger_full_access"
	check(false)
	thread.PermissionMode = "inherit"
	check(false)
	config, _ := json.Marshal(map[string]any{"remoteProjects": map[string]any{project.ID: map[string]bool{"remoteAllowInherit": true}}})
	if err := os.WriteFile(filepath.Join(s.root, "local", "config.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	check(true)
	thread.Cwd = t.TempDir()
	check(false)
}

func TestRemoteExecutionRejectsSymlinkEscapeAndDisabledProvider(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.SaveProject("", domain.Project{Cwd: s.root}); err != nil {
		t.Fatal(err)
	}
	escape := filepath.Join(s.root, "escape")
	if err := os.Symlink(t.TempDir(), escape); err != nil {
		t.Fatal(err)
	}
	thread := domain.Thread{Cwd: s.root, AdditionalDirs: []string{escape}, Provider: "codex", PermissionMode: "sandbox_workspace_write"}
	check := func() {
		t.Helper()
		if err := s.Read(func(tx *Tx) error { return tx.ValidateRemoteExecution(thread) }); !errors.Is(err, ErrRemoteForbidden) {
			t.Fatalf("expected forbidden: %v", err)
		}
	}
	check()
	thread.AdditionalDirs = nil
	previous := domain.DisabledProviders
	domain.DisabledProviders = []string{"codex"}
	t.Cleanup(func() { domain.DisabledProviders = previous })
	check()
}
