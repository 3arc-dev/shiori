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

func TestProjectMatcherReusesCommonDirBeforeCheckingOrigin(t *testing.T) {
	dir := t.TempDir()
	const git = `#!/bin/sh
case "$*" in
  *rev-parse*) echo common >> "$0.calls"; echo "$0.common" ;;
  *config*) echo origin >> "$0.calls"; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(git), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if NewProjectMatcher(nil).Find(dir) != nil {
		t.Fatal("matched without registered projects")
	}
	matcher := NewProjectMatcher([]domain.Project{{ID: "project", Cwd: dir}})
	for range 2 {
		if got := matcher.Find(t.TempDir()); got == nil || got.ID != "project" {
			t.Fatal("expected a common directory match")
		}
	}
	// One probe per worktree and one for the shared registered project.
	calls, err := os.ReadFile(filepath.Join(dir, "git.calls"))
	if err != nil || string(calls) != "common\ncommon\ncommon\n" {
		t.Fatalf("unexpected Git probes: %q, %v", calls, err)
	}
}
