package app

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/runner"
	"golang.org/x/sys/unix"
)

// quotaScript is bundled into the Go core so the desktop app does not depend
// on the user's dotfiles checkout.
//
//go:embed ai-quota.rb
var quotaScript string

const lookupOutputLimit = 1 << 20

var ErrUnavailable = errors.New("Failed to list models")

type ModelOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}
type ModelsResult struct {
	Codex  []ModelOption `json:"codex"`
	Pi     []ModelOption `json:"pi"`
	Agy    []ModelOption `json:"agy"`
	Claude []ModelOption `json:"claude"`
	Cursor []ModelOption `json:"cursor"`
	// Errors by provider for partial failures. Models returns ErrUnavailable if every provider fails.
	Errors map[string]string `json:"errors,omitempty"`
}

type Lookup struct {
	mu     sync.Mutex
	models ModelsResult
	cached bool
	quota  map[string][]quotaLimit
	// State root used to read the OpenCodeGo API key from local/config.json.
	root string
}

func (l *Lookup) Models(ctx context.Context, refresh bool) (ModelsResult, error) {
	l.mu.Lock()
	if !refresh && l.cached {
		v := l.models
		l.mu.Unlock()
		return v, nil
	}
	l.mu.Unlock()
	var result ModelsResult
	var wg sync.WaitGroup
	var agy, pi, cursor []byte
	var agyErr, piErr, cursorErr error
	var codex []ModelOption
	var codexErr error
	// Skip running binaries or making requests for temporarily disabled providers.
	agyDisabled := domain.ProviderDisabled("agy")
	wg.Add(3)
	go func() { defer wg.Done(); codex, codexErr = lookupCodex(ctx) }()
	go func() { defer wg.Done(); pi, piErr = lookupCommand(ctx, envOr("SHIORI_PI_BIN", "pi"), "--list-models") }()
	go func() { defer wg.Done(); cursor, cursorErr = lookupCommand(ctx, provider.GrokBin(), "models") }()
	if !agyDisabled {
		wg.Add(1)
		go func() { defer wg.Done(); agy, agyErr = lookupCommand(ctx, agyBin(), "models") }()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ModelsResult{}, ctx.Err()
	}
	if cursorErr == nil && strings.Contains(string(cursor), "You are not authenticated.") {
		cursor = nil
		cursorErr = errors.New("Grok Build is not authenticated; run `grok login`")
	}
	if !agyDisabled && agyErr != nil && piErr != nil && cursorErr != nil && len(codex) == 0 {
		return ModelsResult{}, ErrUnavailable
	}
	failures := map[string]string{}
	if piErr != nil {
		failures["pi"] = piErr.Error()
	}
	if !agyDisabled && agyErr != nil {
		failures["agy"] = agyErr.Error()
	}
	// As with cursorReady, skip providers that are not installed.
	if cursorErr != nil && !errors.Is(cursorErr, exec.ErrNotFound) && !errors.Is(cursorErr, os.ErrNotExist) {
		failures["cursor"] = cursorErr.Error()
	}
	if len(failures) > 0 {
		result.Errors = failures
	}
	result.Agy = parseAgy(agy)
	var anthropic []ModelOption
	result.Pi, anthropic = parsePi(pi)
	result.Codex = codex
	result.Claude = claudeModels(anthropic)
	result.Cursor = parseCursor(cursor)
	cursorReady := cursorErr == nil || errors.Is(cursorErr, exec.ErrNotFound) || errors.Is(cursorErr, os.ErrNotExist)
	codexReady := codexErr == nil || errors.Is(codexErr, exec.ErrNotFound) || errors.Is(codexErr, os.ErrNotExist)
	if codexErr != nil && !codexReady {
		if result.Errors == nil {
			result.Errors = map[string]string{}
		}
		result.Errors["codex"] = codexErr.Error()
	}
	if (agyDisabled || agyErr == nil) && piErr == nil && cursorReady && codexReady {
		l.mu.Lock()
		l.models, l.cached = result, true
		l.mu.Unlock()
	}
	return result, nil
}

func (l *Lookup) Quota(ctx context.Context, tool string) ([]json.RawMessage, error) {
	args := []string{"--json"}
	switch tool {
	case "":
	case "codex", "opencode", "agy", "grokbot":
		args = append(args, "--only", tool)
	default:
		return nil, domain.Invalid("Invalid quota lookup target")
	}
	bin := envOr("SHIORI_QUOTA_BIN", "")
	// OpenCodeGo quota lookup defaults to the opencode CLI's auth.json.
	// The opencodeGo.apiKey setting in local/config.json takes precedence.
	quotaEnv := providerEnv()
	if tool == "" || tool == "opencode" {
		if key := l.openCodeGoAPIKey(); key != "" {
			quotaEnv = append(withoutEnvKey(quotaEnv, "OPENCODE_API_KEY"), "OPENCODE_API_KEY="+key)
		}
	}
	if bin == "" {
		bin = "ruby"
		args = append([]string{"-e", quotaScript, "--"}, args...)
	}
	out, err := lookupCommandEnv(ctx, quotaEnv, bin, 20*time.Second, args...)
	if err != nil {
		return nil, err
	}
	var values []json.RawMessage
	if err := json.Unmarshal(out, &values); err != nil {
		return nil, err
	}
	if values == nil {
		return nil, errors.New("Expected an array from ai-quota")
	}
	l.recordQuota(values)
	return values, nil
}

// openCodeGoAPIKey reads the configured key for OpenCodeGo quota lookups.
// If the key is empty, ai-quota looks up credentials the same way OpenCode does.
func (l *Lookup) openCodeGoAPIKey() string {
	if l.root == "" {
		return ""
	}
	var c struct {
		OpenCodeGo struct {
			APIKey string `json:"apiKey"`
		} `json:"opencodeGo"`
	}
	b, err := os.ReadFile(filepath.Join(l.root, "local", "config.json"))
	if err != nil {
		return ""
	}
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	return strings.TrimSpace(c.OpenCodeGo.APIKey)
}

func withoutEnvKey(env []string, key string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, key+"=") {
			out = append(out, entry)
		}
	}
	return out
}

var ErrQuotaExhausted = errors.New("The selected model has no quota remaining")

type quotaLimit struct {
	Tool      string   `json:"tool"`
	Window    string   `json:"window"`
	Remaining *float64 `json:"remaining"`
	Reset     string   `json:"reset"`
	Note      string   `json:"note"`
}

func (l *Lookup) recordQuota(rows []json.RawMessage) {
	grouped := map[string][]quotaLimit{}
	for _, row := range rows {
		var limit quotaLimit
		if json.Unmarshal(row, &limit) == nil && (limit.Remaining != nil || limit.Note == "disabled") {
			grouped[limit.Tool] = append(grouped[limit.Tool], limit)
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.quota == nil {
		l.quota = map[string][]quotaLimit{}
	}
	for tool, limits := range grouped {
		l.quota[tool] = limits
	}
}

func (l *Lookup) checkQuota(provider string, model *string, now time.Time) error {
	var modelID string
	if model != nil {
		modelID = strings.ToLower(*model)
	}
	tool, prefix := provider, ""
	switch provider {
	case "codex":
	case "cursor":
		tool = "grokbot"
	case "pi":
		if !strings.HasPrefix(modelID, "opencode-go/") {
			return nil
		}
		tool = "opencode"
	case "agy":
		switch {
		case strings.HasPrefix(modelID, "gemini-"):
			prefix = "gemini-"
		case strings.HasPrefix(modelID, "claude-"), strings.HasPrefix(modelID, "gpt-"):
			prefix = "3p-"
		default:
			return nil
		}
	default:
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	for _, limit := range l.quota[tool] {
		if !strings.HasPrefix(limit.Window, prefix) || limit.Remaining == nil || *limit.Remaining != 0 ||
			limit.Note == "disabled" || strings.HasPrefix(limit.Note, "stale,") {
			continue
		}
		if limit.Reset != "" {
			reset, err := time.Parse(time.RFC3339, limit.Reset)
			if err != nil || !now.Before(reset) {
				continue
			}
		}
		return ErrQuotaExhausted
	}
	return nil
}

func lookupCommand(ctx context.Context, bin string, args ...string) ([]byte, error) {
	return lookupCommandTimeout(ctx, bin, 15*time.Second, args...)
}

func lookupCommandTimeout(ctx context.Context, bin string, timeout time.Duration, args ...string) ([]byte, error) {
	return lookupCommandEnv(ctx, providerEnv(), bin, timeout, args...)
}

func lookupCommandEnv(ctx context.Context, env []string, bin string, timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	out := limitedBuffer{cancel: cancel}
	stderr := limitedBuffer{cancel: cancel}
	cmd.Stdout, cmd.Stderr = &out, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	ready := make(chan struct{})
	var identity runner.Identity
	cmd.Cancel = func() error {
		<-ready
		current, err := runner.Identify(cmd.Process.Pid)
		if err == nil && identity == current && current.PID == current.PGID && current.UID == os.Getuid() {
			return syscall.Kill(-current.PGID, syscall.SIGKILL)
		}
		return cmd.Process.Kill()
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	identity, _ = runner.Identify(cmd.Process.Pid)
	close(ready)
	err := cmd.Wait()
	if out.tooLarge || stderr.tooLarge {
		return nil, errors.New("Output exceeded the size limit")
	}
	if err != nil {
		if msg := firstStderrLine(stderr.b); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return out.b, nil
}

// firstStderrLine returns the first line of stderr for command failure diagnostics.
func firstStderrLine(b []byte) string {
	msg := strings.TrimSpace(string(b))
	if i := strings.IndexAny(msg, "\r\n"); i >= 0 {
		msg = msg[:i]
	}
	if r := []rune(msg); len(r) > 200 {
		msg = string(r[:200]) + "…"
	}
	return msg
}

type limitedBuffer struct {
	b        []byte
	tooLarge bool
	cancel   context.CancelFunc
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	if len(w.b)+len(p) > lookupOutputLimit {
		w.tooLarge = true
		w.cancel()
		return 0, errors.New("Output exceeded the size limit")
	}
	w.b = append(w.b, p...)
	return len(p), nil
}

func lookupCodex(ctx context.Context) ([]ModelOption, error) {
	models, err := codexServerModels(ctx)
	if err == nil && len(models) > 0 {
		return models, nil
	}
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		if dir, e := os.UserHomeDir(); e == nil {
			home = filepath.Join(dir, ".codex")
		}
	}
	data, readErr := os.ReadFile(filepath.Join(home, "models_cache.json"))
	if readErr == nil {
		var cache struct {
			Models []struct {
				Slug       string `json:"slug"`
				Display    string `json:"display_name"`
				Visibility string `json:"visibility"`
			} `json:"models"`
		}
		if json.Unmarshal(data, &cache) == nil {
			seen := map[string]bool{}
			for _, m := range cache.Models {
				if m.Visibility == "" || m.Visibility == "list" {
					models = appendModel(models, seen, m.Slug, m.Display)
				}
			}
			if len(models) > 0 {
				return models, nil
			}
		}
	}
	if err == nil {
		err = errors.New("Codex returned no models")
	}
	return nil, err
}

func appendModel(out []ModelOption, seen map[string]bool, id, label string) []ModelOption {
	if !domain.ValidModel(&id) || seen[id] {
		return out
	}
	seen[id] = true
	if label == "" {
		label = id
	}
	return append(out, ModelOption{id, label})
}

func codexServerModels(ctx context.Context) ([]ModelOption, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, provider.Bin("codex"), "app-server")
	cmd.Env = providerEnv()
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	enc := json.NewEncoder(in)
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 4096), lookupOutputLimit)
	request := func(id int, method string, params any) (json.RawMessage, error) {
		if err := enc.Encode(map[string]any{"id": id, "method": method, "params": params}); err != nil {
			return nil, err
		}
		for scanner.Scan() {
			var msg struct {
				ID     *int            `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if json.Unmarshal(scanner.Bytes(), &msg) != nil {
				return nil, errors.New("Invalid Codex response")
			}
			if msg.ID != nil && *msg.ID == id {
				if len(msg.Error) > 0 && string(msg.Error) != "null" {
					return nil, errors.New("Codex request failed")
				}
				return msg.Result, nil
			}
		}
		return nil, errors.New("Codex app-server closed")
	}
	if _, err = request(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": "shiori", "version": "dev"}}); err != nil {
		return nil, err
	}
	if err = enc.Encode(map[string]any{"method": "initialized"}); err != nil {
		return nil, err
	}
	var models []ModelOption
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 100; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := request(2, "model/list", params)
		if err != nil {
			return nil, err
		}
		var result struct {
			Data []struct {
				ID      string `json:"id"`
				Model   string `json:"model"`
				Display string `json:"displayName"`
				Hidden  bool   `json:"hidden"`
			} `json:"data"`
			Next string `json:"nextCursor"`
		}
		if json.Unmarshal(raw, &result) != nil {
			return nil, errors.New("Invalid Codex models")
		}
		for _, m := range result.Data {
			if !m.Hidden {
				id := m.ID
				if id == "" {
					id = m.Model
				}
				models = appendModel(models, seen, id, m.Display)
			}
		}
		if result.Next == "" {
			return models, nil
		}
		cursor = result.Next
	}
	return nil, errors.New("Codex model page limit exceeded")
}

func parseAgy(data []byte) []ModelOption {
	out := []ModelOption{}
	seen := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		p := strings.SplitN(strings.TrimSpace(sc.Text()), "\t", 2)
		if len(p) < 2 {
			continue
		}
		id, label := strings.TrimSpace(p[0]), strings.TrimSpace(p[1])
		if !domain.ValidModel(&id) || seen[id] {
			continue
		}
		seen[id] = true
		if label == "" {
			label = id
		}
		out = append(out, ModelOption{id, label})
	}
	return out
}
func parsePi(data []byte) ([]ModelOption, []ModelOption) {
	pi, anthropic := []ModelOption{}, []ModelOption{}
	seen := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 || f[0] == "provider" {
			continue
		}
		id := f[0] + "/" + f[1]
		if seen[id] || !domain.ValidModel(&id) {
			continue
		}
		seen[id] = true
		pi = append(pi, ModelOption{id, id})
		if f[0] == "anthropic" && domain.ValidModel(&f[1]) {
			anthropic = append(anthropic, ModelOption{f[1], f[1]})
		}
	}
	return pi, anthropic
}

func claudeModels(extra []ModelOption) []ModelOption {
	out := []ModelOption{
		{ID: "opus", Label: "Opus"},
		{ID: "sonnet", Label: "Sonnet"},
		{ID: "haiku", Label: "Haiku"},
		{ID: "fable", Label: "Fable"},
		{ID: "opusplan", Label: "Opus Plan"},
	}
	seen := map[string]bool{}
	for _, item := range out {
		seen[item.ID] = true
	}
	for _, item := range extra {
		if !seen[item.ID] && domain.ValidModel(&item.ID) {
			seen[item.ID] = true
			out = append(out, item)
		}
	}
	return out
}

func parseCursor(data []byte) []ModelOption {
	out := []ModelOption{}
	seen := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.Trim(sc.Text(), " \t\r\n\u200b")
		if line == "" {
			continue
		}
		// Unified grok models output lists "- <id>" and "* <id> (default)".
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			rest := strings.Trim(line[2:], " \t\r\n\u200b")
			fields := strings.Fields(rest)
			if len(fields) == 0 {
				continue
			}
			id := fields[0]
			if !domain.ValidModel(&id) || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, ModelOption{ID: id, Label: rest})
			continue
		}
		// Legacy cursor-agent models output uses "<id> - <label>".
		id, label, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		id = strings.TrimSpace(id)
		label = strings.Trim(label, " \t\r\n\u200b")
		if !domain.ValidModel(&id) || seen[id] {
			continue
		}
		seen[id] = true
		if label == "" {
			label = id
		}
		out = append(out, ModelOption{ID: id, Label: label})
	}
	return out
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func agyBin() string {
	if v := os.Getenv("SHIORI_AGY_BIN"); v != "" {
		return v
	}
	if executable("/opt/homebrew/bin/agy") {
		return "/opt/homebrew/bin/agy"
	}
	return "agy"
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && unix.Access(path, unix.X_OK) == nil
}
