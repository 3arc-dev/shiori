package state

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

type projectsFile struct {
	Projects []domain.Project `json:"projects"`
}

func (s *Store) projectsPath() string {
	return filepath.Join(s.root, "local", "projects.json")
}

func (s *Store) readProjectsUnlocked() ([]domain.Project, error) {
	var value projectsFile
	// Allow unknown fields so existing projects.json files with legacy fields
	// such as defaultProvider and defaultModel can still be read.
	err := readJSON(s.projectsPath(), &value, false)
	if errors.Is(err, os.ErrNotExist) {
		return []domain.Project{}, nil
	}
	if err != nil || value.Projects == nil {
		return nil, errors.New("Invalid projects.json")
	}
	seen := map[string]bool{}
	for _, project := range value.Projects {
		if err := validateProject(project); err != nil || seen[project.ID] {
			return nil, fmt.Errorf("Invalid project %s", project.ID)
		}
		seen[project.ID] = true
	}
	return value.Projects, nil
}

// Projects reads registered local projects under the shared config lock without
// loading or touching the history cache.
func (s *Store) Projects() ([]domain.Project, error) {
	var projects []domain.Project
	err := s.lockedConfig(syscall.LOCK_SH, func() error {
		var err error
		projects, err = s.readProjectsUnlocked()
		return err
	})
	return projects, err
}

func (tx *Tx) Projects() ([]domain.Project, error) {
	if tx.remoteConfig != nil {
		return tx.store.readProjectsUnlocked()
	}
	return tx.store.Projects()
}

// RemoteProjects pins both project registration and grants from the first
// lookup through the authorized change. The transaction already owns state.lock.
func (tx *Tx) RemoteProjects() ([]domain.Project, error) {
	if tx.remoteConfig == nil {
		file, err := tx.store.lockFile("config.lock", syscall.LOCK_SH)
		if err != nil {
			return nil, err
		}
		tx.remoteConfig = file
	}
	return tx.Projects()
}

func ResolveProject(projects []domain.Project, query string) (domain.Project, error) {
	for _, project := range projects {
		if project.ID == query {
			return project, nil
		}
	}
	var match *domain.Project
	for i := range projects {
		if projects[i].Name != query {
			continue
		}
		if match != nil {
			return domain.Project{}, domain.Invalid("Multiple projects have that name. Specify a project ID")
		}
		match = &projects[i]
	}
	if match == nil {
		return domain.Project{}, domain.NotFound("Project not found")
	}
	return *match, nil
}

// ProjectMatcher resolves a working directory to a registered project.
type ProjectMatcher struct {
	projects   []domain.Project
	cache      map[string]*domain.ProjectRef
	commonDirs map[string]string
}

func NewProjectMatcher(projects []domain.Project) *ProjectMatcher {
	return &ProjectMatcher{
		projects:   projects,
		cache:      map[string]*domain.ProjectRef{},
		commonDirs: map[string]string{},
	}
}

func (m *ProjectMatcher) Find(cwd string) *domain.ProjectRef {
	if len(m.projects) == 0 || cwd == "" {
		return nil
	}
	if result, ok := m.cache[cwd]; ok {
		return result
	}
	var match *domain.ProjectRef
	for _, project := range m.projects {
		if filepath.Clean(cwd) == filepath.Clean(project.Cwd) {
			match = &domain.ProjectRef{ID: project.ID, Name: project.Name}
			break
		}
	}
	if match == nil {
		// Archived sessions can outlive their worktrees. Both git -C probes
		// would fail if the directory no longer exists.
		if _, err := os.Stat(cwd); errors.Is(err, os.ErrNotExist) {
			m.cache[cwd] = nil
			return nil
		}
		if common := gitCommonDir(cwd); common != "" {
			for _, project := range m.projects {
				dir, ok := m.commonDirs[project.Cwd]
				if !ok {
					dir = gitCommonDir(project.Cwd)
					m.commonDirs[project.Cwd] = dir
				}
				if dir == common {
					match = &domain.ProjectRef{ID: project.ID, Name: project.Name}
					break
				}
			}
		}
	}
	if match == nil {
		if key := RepoKey(cwd); key != "" {
			for _, project := range m.projects {
				if project.RepoKey == key {
					if match != nil {
						match = nil
						break
					}
					match = &domain.ProjectRef{ID: project.ID, Name: project.Name}
				}
			}
		}
	}
	m.cache[cwd] = match
	return match
}

func gitCommonDir(cwd string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := WorktreeGit(ctx, cwd, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return ""
	}
	path := strings.TrimSpace(string(out))
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func (s *Store) SaveProject(query string, input domain.Project) (domain.Project, error) {
	var autoKey string
	if query == "" || input.Cwd != "" {
		cwd, err := domain.WorkDir(input.Cwd)
		if err != nil {
			return domain.Project{}, err
		}
		input.Cwd = cwd
		if input.RepoKey == "" {
			autoKey = RepoKey(cwd)
		}
	}
	var project domain.Project
	err := s.withConfigLock(func() error {
		var err error
		project, err = s.saveProjectUnlocked(query, input, autoKey)
		return err
	})
	if err == nil {
		s.notifyUpdate()
	}
	return project, err
}

func (s *Store) saveProjectUnlocked(query string, input domain.Project, autoKey string) (domain.Project, error) {
	projects, err := s.readProjectsUnlocked()
	if err != nil {
		return domain.Project{}, err
	}
	index := -1
	if query != "" {
		match, err := ResolveProject(projects, query)
		if err != nil {
			return domain.Project{}, err
		}
		for i, project := range projects {
			if project.ID == match.ID {
				index = i
				break
			}
		}
	}
	if query == "" {
		for i, project := range projects {
			if project.Cwd == input.Cwd {
				index = i
				break
			}
		}
	}
	var project domain.Project
	if index < 0 {
		id, err := domain.NewID()
		if err != nil {
			return domain.Project{}, err
		}
		dirs := []string{}
		project = domain.Project{
			ID: id, Cwd: input.Cwd, Name: filepath.Base(input.Cwd), CreatedAt: domain.Timestamp(time.Now()),
			AdditionalDirs: &dirs, RepoKey: autoKey,
		}
	} else {
		project = projects[index]
		if input.Cwd != "" && project.Cwd != input.Cwd {
			project.Cwd = input.Cwd
			project.RepoKey = autoKey
		}
	}
	if name := domain.ShortName(input.Name); name != "" {
		project.Name = name
	}
	if input.RepoKey != "" {
		project.RepoKey = input.RepoKey
	}
	if input.AdditionalDirs != nil {
		dirs, err := domain.WorkDirs(*input.AdditionalDirs, project.Cwd)
		if err != nil {
			return domain.Project{}, err
		}
		project.AdditionalDirs = &dirs
	}
	if err := validateProject(project); err != nil {
		return domain.Project{}, err
	}
	if index < 0 {
		projects = append(projects, project)
	} else {
		projects[index] = project
	}
	if err := s.advanceJudgeGeneration(); err != nil {
		return domain.Project{}, err
	}
	return project, writeJSON(s.projectsPath(), projectsFile{projects}, false)
}

// RemoveProject deletes a registered project under the config lock without
// loading or mutating the history cache.
func (s *Store) RemoveProject(query string) (domain.Project, error) {
	var match domain.Project
	err := s.withConfigLock(func() error {
		var err error
		match, err = s.removeProjectUnlocked(query)
		return err
	})
	if err == nil {
		s.notifyUpdate()
	}
	return match, err
}

func (s *Store) removeProjectUnlocked(query string) (domain.Project, error) {
	projects, err := s.readProjectsUnlocked()
	if err != nil {
		return domain.Project{}, err
	}
	match, err := ResolveProject(projects, query)
	if err != nil {
		return domain.Project{}, err
	}
	filtered := projects[:0]
	for _, project := range projects {
		if project.ID != match.ID {
			filtered = append(filtered, project)
		}
	}
	if err := s.advanceJudgeGeneration(); err != nil {
		return domain.Project{}, err
	}
	return match, writeJSON(s.projectsPath(), projectsFile{filtered}, false)
}

func (tx *Tx) RemoveProject(query string) (domain.Project, error) {
	if err := tx.requireWrite(); err != nil {
		return domain.Project{}, err
	}
	if tx.remoteConfig != nil {
		return domain.Project{}, domain.ErrConflict
	}
	var match domain.Project
	err := tx.store.withConfigLock(func() error {
		var err error
		match, err = tx.store.removeProjectUnlocked(query)
		return err
	})
	return match, err
}

// RepoKey reads one local Git origin. Only the normalized repository key is
// retained; URLs with user info and multiple origins are never exposed.
func RepoKey(cwd string) string {
	cmd := exec.Command("git", "-C", cwd, "config", "--local", "--no-includes", "--get-all", "remote.origin.url")
	cmd.Env = []string{}
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "SHIORI_WEBHOOK_SECRET=") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	values := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(values) != 1 {
		return ""
	}
	return originKey(values[0])
}

func originKey(value string) string {
	host, path := "", ""
	if strings.Contains(value, "://") {
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "https" && u.Scheme != "ssh" && u.Scheme != "http") {
			return ""
		}
		host, path = u.Hostname(), u.Path
	} else {
		h, p, ok := strings.Cut(value, ":")
		if !ok {
			return ""
		}
		if _, target, ok := strings.Cut(h, "@"); ok {
			h = target
		}
		host, path = h, p
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || strings.Count(path, "/") != 1 {
		return ""
	}
	host = strings.ToLower(host)
	key := path
	if host != "github.com" {
		key = host + "/" + path
	}
	if !domain.ValidRepoKey(key) {
		return ""
	}
	return key
}

func validateProject(project domain.Project) error {
	if !domain.ValidID(project.ID) || strings.TrimSpace(project.Name) == "" || !filepath.IsAbs(project.Cwd) || !domain.ValidTime(project.CreatedAt) {
		return domain.Invalid("Invalid project metadata")
	}
	if !domain.ValidRepoKey(project.RepoKey) {
		return domain.Invalid("Invalid project repoKey")
	}
	if project.AdditionalDirs != nil {
		for _, dir := range *project.AdditionalDirs {
			if !filepath.IsAbs(dir) {
				return domain.Invalid("Invalid additional directory for project")
			}
		}
	}
	return nil
}
