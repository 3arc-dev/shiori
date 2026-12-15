package state

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestResolveJudgeProjectRequiresUniqueRegisteredWorktrees(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	dirs := []string{other}
	projects := []domain.Project{{ID: "removed", Cwd: filepath.Join(root, "missing")}, {ID: "one", Cwd: root, AdditionalDirs: &dirs}, {ID: "two", Cwd: other}}
	p, err := ResolveJudgeProject(projects, alias, []string{other})
	if err != nil || p.ID != "one" {
		t.Fatalf("match: %v %v", p, err)
	}
	if _, err := ResolveJudgeProject(projects, root, []string{t.TempDir()}); err == nil {
		t.Fatal("accepted unregistered additional directory")
	}
	projects = append(projects, domain.Project{ID: "three", Cwd: alias})
	if _, err := ResolveJudgeProject(projects, root, nil); err == nil {
		t.Fatal("accepted ambiguous project")
	}
}
