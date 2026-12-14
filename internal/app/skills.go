package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const maxSkillFileBytes = 64 * 1024

type SkillOption struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Path        string `json:"path"`
}

// ListSkills discovers SKILL.md files visible to the given provider and workspace.
// Project-scoped skills take precedence over user-scoped skills when names collide.
func ListSkills(provider, cwd string, additionalDirs []string) []SkillOption {
	home, _ := os.UserHomeDir()
	return listSkillsWithHome(provider, cwd, additionalDirs, home, os.Getenv("CODEX_HOME"))
}

func listSkillsWithHome(provider, cwd string, additionalDirs []string, home, codexHome string) []SkillOption {
	type searchDir struct {
		path   string
		source string
	}

	var dirs []searchDir
	seenDirs := map[string]bool{}
	addDir := func(dir, source string) {
		if dir == "" {
			return
		}
		cleaned := filepath.Clean(dir)
		key := source + "\x00" + cleaned
		if seenDirs[key] {
			return
		}
		seenDirs[key] = true
		dirs = append(dirs, searchDir{path: cleaned, source: source})
	}

	projectRelDirs := projectSkillRelDirs(provider)
	for _, root := range projectRoots(cwd) {
		for _, rel := range projectRelDirs {
			addDir(filepath.Join(root, rel), "project")
		}
	}
	for _, extra := range additionalDirs {
		extra = strings.TrimSpace(extra)
		if extra == "" {
			continue
		}
		for _, rel := range projectRelDirs {
			addDir(filepath.Join(extra, rel), "project")
		}
	}
	for _, dir := range userSkillDirs(provider, home, codexHome) {
		addDir(dir, "user")
	}

	seenNames := map[string]bool{}
	var projectSkills []SkillOption
	var userSkills []SkillOption

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir.path)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			entryName := entry.Name()
			if strings.HasPrefix(entryName, ".") {
				continue
			}
			skillDir := filepath.Join(dir.path, entryName)
			info, err := os.Stat(skillDir)
			if err != nil || !info.IsDir() {
				continue
			}
			skillFile := filepath.Join(skillDir, "SKILL.md")
			name, desc, ok := readSkillMetadata(skillFile, entryName)
			if !ok || name == "" || seenNames[name] {
				continue
			}
			seenNames[name] = true
			option := SkillOption{
				Name:        name,
				Description: desc,
				Source:      dir.source,
				Path:        skillFile,
			}
			if dir.source == "project" {
				projectSkills = append(projectSkills, option)
			} else {
				userSkills = append(userSkills, option)
			}
		}
	}

	sortByName := func(a, b SkillOption) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	}
	slices.SortFunc(projectSkills, sortByName)
	slices.SortFunc(userSkills, sortByName)

	result := make([]SkillOption, 0, len(projectSkills)+len(userSkills))
	result = append(result, projectSkills...)
	result = append(result, userSkills...)
	return result
}

func projectRoots(cwd string) []string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return nil
	}
	current := filepath.Clean(cwd)
	roots := []string{current}
	for {
		if _, err := os.Stat(filepath.Join(current, ".git")); err == nil {
			break
		}
		parent := filepath.Dir(current)
		if parent == current || parent == "" {
			break
		}
		current = parent
		roots = append(roots, current)
		if len(roots) >= 16 {
			break
		}
	}
	return roots
}

func projectSkillRelDirs(provider string) []string {
	switch provider {
	case "codex":
		return []string{filepath.Join(".codex", "skills"), filepath.Join(".agents", "skills")}
	case "pi":
		return []string{filepath.Join(".pi", "skills"), filepath.Join(".agents", "skills")}
	case "claude":
		return []string{filepath.Join(".claude", "skills"), filepath.Join(".agents", "skills")}
	case "cursor":
		return []string{filepath.Join(".grok", "skills"), filepath.Join(".cursor", "skills"), filepath.Join(".claude", "skills"), filepath.Join(".agents", "skills")}
	case "agy":
		return []string{filepath.Join(".gemini", "skills"), filepath.Join(".agents", "skills")}
	default:
		return []string{filepath.Join(".agents", "skills")}
	}
}

func userSkillDirs(provider, home, codexHome string) []string {
	var dirs []string
	switch provider {
	case "codex":
		if strings.TrimSpace(codexHome) != "" {
			dirs = append(dirs, filepath.Join(strings.TrimSpace(codexHome), "skills"))
		} else if home != "" {
			dirs = append(dirs, filepath.Join(home, ".codex", "skills"))
		}
	case "pi":
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".pi", "agent", "skills"))
		}
	case "claude":
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".claude", "skills"))
		}
	case "cursor":
		if grokHome := strings.TrimSpace(os.Getenv("GROK_HOME")); grokHome != "" {
			dirs = append(dirs, filepath.Join(grokHome, "skills"))
		} else if home != "" {
			dirs = append(dirs, filepath.Join(home, ".grok", "skills"))
		}
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".cursor", "skills"), filepath.Join(home, ".claude", "skills"))
		}
	case "agy":
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".gemini", "config", "skills"), filepath.Join(home, ".gemini", "skills"))
		}
	}
	if home != "" {
		dirs = append(dirs, filepath.Join(home, ".agents", "skills"))
	}
	return dirs
}

func readSkillMetadata(path, fallbackName string) (string, string, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", false
	}
	file, err := os.Open(path)
	if err != nil {
		return "", "", false
	}
	defer file.Close()

	limit := info.Size()
	if limit > maxSkillFileBytes {
		limit = maxSkillFileBytes
	}
	buf := make([]byte, limit)
	n, err := file.Read(buf)
	if err != nil && n == 0 {
		return "", "", false
	}
	name, desc := parseSkillFrontmatter(string(buf[:n]))
	if name == "" {
		name = fallbackName
	}
	return name, desc, true
}

func parseSkillFrontmatter(content string) (string, string) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(content, "---\n") {
		return "", ""
	}
	rest := content[len("---\n"):]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", ""
	}
	block := rest[:end]
	lines := strings.Split(block, "\n")

	var name, description string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			continue
		}
		key, rawVal, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val := strings.TrimSpace(rawVal)
		if key != "name" && key != "description" {
			continue
		}
		if val == ">" || val == ">-" || val == ">+" || val == "|" || val == "|-" || val == "|+" {
			folded := strings.HasPrefix(val, ">")
			var parts []string
			for i+1 < len(lines) {
				next := lines[i+1]
				if strings.TrimSpace(next) == "" {
					i++
					continue
				}
				if len(next) == 0 || (next[0] != ' ' && next[0] != '\t') {
					break
				}
				parts = append(parts, strings.TrimSpace(next))
				i++
			}
			sep := "\n"
			if folded {
				sep = " "
			}
			val = strings.Join(parts, sep)
		} else {
			val = unquoteYAMLString(val)
		}
		switch key {
		case "name":
			name = strings.TrimSpace(val)
		case "description":
			description = strings.TrimSpace(val)
		}
	}
	return name, description
}

func unquoteYAMLString(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}
