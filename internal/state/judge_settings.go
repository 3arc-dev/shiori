package state

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

// ResolveJudgeProject matches only explicitly registered canonical worktrees.
// Additional directories must themselves be registered; repository identity is
// deliberately not used as an authorization shortcut.
func ResolveJudgeProject(projects []domain.Project, cwd string, additional []string) (domain.Project, error) {
	canonical := func(path string) (string, error) {
		if !filepath.IsAbs(path) {
			return "", errors.New("directory must be absolute")
		}
		p, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", err
		}
		info, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", errors.New("not a directory")
		}
		return filepath.Clean(p), nil
	}
	roots := make(map[string][]domain.Project)
	for _, p := range projects {
		root, err := canonical(p.Cwd)
		if err != nil {
			// An unrelated deleted worktree cannot match the live request.
			if os.IsNotExist(err) {
				continue
			}
			return domain.Project{}, errors.New("invalid project directory")
		}
		roots[root] = append(roots[root], p)
	}
	dir, err := canonical(cwd)
	if err != nil {
		return domain.Project{}, err
	}
	if len(roots[dir]) != 1 {
		return domain.Project{}, errors.New("project directory is unregistered or ambiguous")
	}
	approved := map[string]bool{}
	if roots[dir][0].AdditionalDirs != nil {
		for _, path := range *roots[dir][0].AdditionalDirs {
			resolved, err := canonical(path)
			if err != nil {
				return domain.Project{}, err
			}
			approved[resolved] = true
		}
	}
	for _, path := range additional {
		dir, err := canonical(path)
		if err != nil {
			return domain.Project{}, err
		}
		if len(roots[dir]) != 1 || !approved[dir] {
			return domain.Project{}, errors.New("additional directory is unregistered, unapproved or ambiguous")
		}
	}
	return roots[dir][0], nil
}

// WorktreeGit inspects the named checkout independent of the launching
// process's repository, index, hook configuration and Shiori credentials.
func WorktreeGit(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-C", dir}, args...)...)
	cmd.Env = []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "GIT_") && !strings.HasPrefix(v, "SHIORI_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	return cmd
}

// IsLinkedWorktree checks both sides of Git's worktree registration. A matching
// remote, a nested directory or a .git file pointing at another checkout is insufficient.
func IsLinkedWorktree(root, dir string) bool {
	if !filepath.IsAbs(root) || !filepath.IsAbs(dir) {
		return false
	}
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	common := gitCommonDir(root)
	if common == "" {
		return false
	}
	out, err := WorktreeGit(ctx, dir, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		return false
	}
	admin, err := filepath.EvalSymlinks(strings.TrimSuffix(string(out), "\n"))
	if err != nil || filepath.Dir(admin) != filepath.Join(common, "worktrees") {
		return false
	}
	backlink, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	if err != nil {
		return false
	}
	path := strings.TrimSuffix(string(backlink), "\n")
	if !filepath.IsAbs(path) {
		path = filepath.Join(admin, path)
	}
	target, err := filepath.EvalSymlinks(path)
	return err == nil && target == filepath.Join(dir, ".git") && gitCommonDir(dir) == common
}
