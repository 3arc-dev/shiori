package state

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestProjectMatcherSkipsGitForMissingDirectories(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\n: > \"$0.called\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	registered := filepath.Join(dir, "registered")
	matcher := NewProjectMatcher([]domain.Project{{ID: "project", Cwd: registered}})
	if got := matcher.Find(registered); got == nil || got.ID != "project" {
		t.Fatal("lost direct match for missing project")
	}
	if matcher.Find(filepath.Join(dir, "removed")) != nil {
		t.Fatal("unexpected match for missing worktree")
	}
	if _, err := os.Stat(filepath.Join(dir, "git.called")); !os.IsNotExist(err) {
		t.Fatal("ran git for a missing directory")
	}
}
