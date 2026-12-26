package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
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
		err := s.Read(func(tx *Tx) error { return tx.ValidateRemoteExecution(thread, "d") })
		if (err == nil) != want {
			t.Fatalf("thread %+v: %v", thread, err)
		}
		if err != nil && !errors.Is(err, ErrRemoteForbidden) {
			t.Fatal(err)
		}
	}
	if err := s.SaveRemoteDevices([]RemoteDevice{{ID: "d", TokenHash: "fixture", Scope: domain.RemoteExecute}}); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := s.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	tryChange := func() error {
		return s.lockedConfig(syscall.LOCK_EX|syscall.LOCK_NB, func() error { return nil })
	}
	if err := s.Update(func(tx *Tx) error {
		if err := tx.ValidateRemoteExecution(thread, "d"); err != nil {
			return err
		}
		if err := tryChange(); !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatalf("project change during authorized operation: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := tryChange(); err != nil {
		t.Fatalf("project lock outlived transaction: %v", err)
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
	check(true)
	config, _ := json.Marshal(map[string]any{"remoteProjects": map[string]any{project.ID: map[string]bool{"remoteAllowInherit": false, "remoteAllowExecution": true}}})
	if err := os.WriteFile(filepath.Join(s.root, "local", "config.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	check(true)
	thread.PermissionMode = "allow_all"
	check(true) // Legacy Codex mode resolves to inherit.
	thread.Provider = "agy"
	check(false)
	thread.PermissionMode = "agy_turbo"
	check(false)
	thread.PermissionMode = "inherit"
	thread.Cwd = t.TempDir()
	check(false)
}

func TestRemoteExecutionRejectsSymlinkEscapeAndDisabledProvider(t *testing.T) {
	s := newTestStore(t)
	project, err := s.SaveProject("", domain.Project{Cwd: s.root})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRemoteDevices([]RemoteDevice{{ID: "d", TokenHash: "fixture", Scope: domain.RemoteExecute}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	escape := filepath.Join(s.root, "escape")
	if err := os.Symlink(t.TempDir(), escape); err != nil {
		t.Fatal(err)
	}
	thread := domain.Thread{Cwd: s.root, AdditionalDirs: []string{escape}, Provider: "codex", PermissionMode: "sandbox_workspace_write"}
	check := func() {
		t.Helper()
		if err := s.Read(func(tx *Tx) error { return tx.ValidateRemoteExecution(thread, "d") }); !errors.Is(err, ErrRemoteForbidden) {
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

func TestPreviewRootsPinAuthorizedDirectory(t *testing.T) {
	s := newTestStore(t)
	allowed, denied := t.TempDir(), t.TempDir()
	project, err := s.SaveProject("", domain.Project{Cwd: allowed})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveProject("", domain.Project{Cwd: denied}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRemoteDevices([]RemoteDevice{{ID: "d", TokenHash: "fixture", Scope: domain.RemoteExecute}}); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "cwd")
	if err := os.Symlink(allowed, alias); err != nil {
		t.Fatal(err)
	}
	var roots map[string]string
	read := func(tx *Tx) error {
		var err error
		roots, err = tx.PreviewRoots(domain.Thread{Cwd: alias}, "d")
		return err
	}
	if err := s.Read(read); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(denied, alias); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(allowed)
	if err != nil || roots[alias] != real || roots[denied] != "" {
		t.Fatalf("unexpected roots: %v, %v", roots, err)
	}
	if err := s.Read(read); !errors.Is(err, ErrRemoteForbidden) {
		t.Fatalf("expected newly selected directory to be denied: %v", err)
	}
}
