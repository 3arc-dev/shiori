package state

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

type projectsFile struct {
	Projects []domain.Project `json:"projects"`
}

func (tx *Tx) projectsPath() string {
	return filepath.Join(tx.store.root, "local", "projects.json")
}

func (tx *Tx) Projects() ([]domain.Project, error) {
	var value projectsFile
	// 旧スキーマの defaultProvider / defaultModel 等が残っている既存 projects.json を
	// そのまま読み込めるよう strict=false にする。
	err := readJSON(tx.projectsPath(), &value, false)
	if errors.Is(err, os.ErrNotExist) {
		return []domain.Project{}, nil
	}
	if err != nil || value.Projects == nil {
		return nil, errors.New("projects.json が不正です")
	}
	seen := map[string]bool{}
	for _, project := range value.Projects {
		if err := validateProject(project); err != nil || seen[project.ID] {
			return nil, fmt.Errorf("プロジェクト %s が不正です", project.ID)
		}
		seen[project.ID] = true
	}
	return value.Projects, nil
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
			return domain.Project{}, domain.Invalid("同名のプロジェクトが複数あります。ID で指定してください")
		}
		match = &projects[i]
	}
	if match == nil {
		return domain.Project{}, domain.NotFound("プロジェクトが見つかりません")
	}
	return *match, nil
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
	err := s.Update(func(tx *Tx) error {
		var err error
		project, err = tx.saveProject(query, input, autoKey)
		return err
	})
	return project, err
}

func (tx *Tx) saveProject(query string, input domain.Project, autoKey string) (domain.Project, error) {
	if err := tx.requireWrite(); err != nil {
		return domain.Project{}, err
	}
	projects, err := tx.Projects()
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
	return project, writeJSON(tx.projectsPath(), projectsFile{projects}, false)
}

func (tx *Tx) RemoveProject(query string) (domain.Project, error) {
	if err := tx.requireWrite(); err != nil {
		return domain.Project{}, err
	}
	projects, err := tx.Projects()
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
	return match, writeJSON(tx.projectsPath(), projectsFile{filtered}, false)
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
		return domain.Invalid("プロジェクトの基本項目が不正です")
	}
	if !domain.ValidRepoKey(project.RepoKey) {
		return domain.Invalid("プロジェクトの repoKey が不正です")
	}
	if project.AdditionalDirs != nil {
		for _, dir := range *project.AdditionalDirs {
			if !filepath.IsAbs(dir) {
				return domain.Invalid("プロジェクトの追加ディレクトリが不正です")
			}
		}
	}
	return nil
}
