package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/3arc-dev/shiori/internal/state"
)

const providerEnvFileLimit = 16 << 10

// providerEnvAllowlist is the only set of variables loaded from
// daemon.providerEnvFile. Process-control variables such as PATH are rejected
// so the file cannot redirect provider executables.
var providerEnvAllowlist = map[string]struct{}{
	"ANTHROPIC_API_KEY":  {},
	"CURSOR_API_KEY":     {},
	"GEMINI_API_KEY":     {},
	"GOOGLE_API_KEY":     {},
	"GROK_BUILD_API_KEY": {},
	"OPENAI_API_KEY":     {},
	"OPENCODE_API_KEY":   {},
	"XAI_API_KEY":        {},
}

var providerEnvKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// providerCLIEnv is the environment passed to provider CLIs. It starts from
// the current process environment and, when local/config.json opts in, adds
// allowlisted variables from a mode 0600 file. Values from that file are not
// written to the LaunchAgent plist.
func providerCLIEnv(root string) ([]string, error) {
	env := providerEnv()
	extra, err := readOptInProviderEnv(root)
	if err != nil {
		return nil, err
	}
	return mergeMissingEnv(env, extra), nil
}

func readOptInProviderEnv(root string) ([]string, error) {
	if root == "" {
		var err error
		root, err = state.DefaultRoot()
		if err != nil || root == "" {
			return nil, err
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var config struct {
		Daemon struct {
			ProviderEnvFile string `json:"providerEnvFile"`
		} `json:"daemon"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("daemon.providerEnvFile: local/config.json is invalid: %w", err)
	}
	path := strings.TrimSpace(config.Daemon.ProviderEnvFile)
	if path == "" {
		return nil, nil
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("daemon.providerEnvFile must be an absolute path")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("daemon.providerEnvFile: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("daemon.providerEnvFile must be a regular file, not a symlink")
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("daemon.providerEnvFile must be readable only by its owner (mode 0600)")
	}
	if info.Size() > providerEnvFileLimit {
		return nil, errors.New("daemon.providerEnvFile is too large")
	}
	if err := rejectUnownedProviderEnv(info); err != nil {
		return nil, err
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("daemon.providerEnvFile: %w", err)
	}
	return parseProviderEnvFile(contents)
}

func parseProviderEnvFile(data []byte) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for index, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !providerEnvKeyPattern.MatchString(key) {
			return nil, fmt.Errorf("daemon.providerEnvFile:%d: expected KEY=VALUE", index+1)
		}
		if _, allowed := providerEnvAllowlist[key]; !allowed {
			return nil, fmt.Errorf("daemon.providerEnvFile: %s is not an allowlisted provider variable", key)
		}
		if seen[key] {
			return nil, fmt.Errorf("daemon.providerEnvFile: duplicate %s", key)
		}
		seen[key] = true
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		out = append(out, key+"="+value)
	}
	return out, nil
}

func mergeMissingEnv(base, extra []string) []string {
	extraValue := map[string]string{}
	for _, item := range extra {
		key, value, _ := strings.Cut(item, "=")
		extraValue[key] = value
	}
	seen := map[string]bool{}
	for index, item := range base {
		key, value, _ := strings.Cut(item, "=")
		seen[key] = true
		if value == "" {
			if replacement, ok := extraValue[key]; ok {
				base[index] = key + "=" + replacement
			}
		}
	}
	for _, item := range extra {
		key, _, _ := strings.Cut(item, "=")
		if !seen[key] {
			base = append(base, item)
		}
	}
	return base
}
