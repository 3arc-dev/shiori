package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/runner"
)

const lookupOutputLimit = 1 << 20

var ErrUnavailable = errors.New("Failed to list models")

type ModelOption struct {
	ResolvedModel string   `json:"resolvedModel,omitempty"`
	ID            string   `json:"id"`
	Label         string   `json:"label"`
	Efforts       []string `json:"efforts"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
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
	var agy, cursor []byte
	var pi []ModelOption
	var claude []ModelOption
	var agyErr, piErr, cursorErr error
	var codex []ModelOption
	var codexErr, claudeErr error
	// Skip running binaries or making requests for temporarily disabled providers.
	agyDisabled := domain.ProviderDisabled("agy")
	wg.Add(4)
	go func() { defer wg.Done(); codex, codexErr = lookupCodex(ctx) }()
	go func() { defer wg.Done(); pi, piErr = lookupPi(ctx) }()
	go func() { defer wg.Done(); claude, claudeErr = lookupClaude(ctx) }()
	go func() { defer wg.Done(); cursor, cursorErr = lookupCommand(ctx, provider.Bin("cursor"), "models") }()
	if !agyDisabled {
		if agyBin := provider.Bin("agy"); agyBin == "" {
			agyErr = provider.ErrAgyEditor
		} else {
			wg.Add(1)
			go func() { defer wg.Done(); agy, agyErr = lookupCommand(ctx, agyBin, "models") }()
		}
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ModelsResult{}, ctx.Err()
	}
	if cursorErr == nil && strings.Contains(string(cursor), "You are not authenticated.") {
		cursor = nil
		cursorErr = errors.New("Grok Build is not authenticated; run `grok login`")
	}
	if !agyDisabled && agyErr != nil && piErr != nil && cursorErr != nil && len(codex) == 0 && len(claude) == 0 {
		return ModelsResult{}, ErrUnavailable
	}
	failures := map[string]string{}
	if piErr != nil {
		failures["pi"] = piErr.Error()
	}
	if !agyDisabled && agyErr != nil {
		failures["agy"] = agyErr.Error()
	}
	// Skip providers that are not installed.
	if cursorErr != nil && !errors.Is(cursorErr, exec.ErrNotFound) && !errors.Is(cursorErr, os.ErrNotExist) {
		failures["cursor"] = cursorErr.Error()
	}
	if claudeErr != nil && !errors.Is(claudeErr, exec.ErrNotFound) && !errors.Is(claudeErr, os.ErrNotExist) {
		failures["claude"] = claudeErr.Error()
	}
	if len(failures) > 0 {
		result.Errors = failures
	}
	result.Agy = parseAgy(agy)
	result.Pi = pi
	result.Codex = codex
	result.Claude = claudeModels(claude, pi)
	result.Cursor = parseGrokModels(cursor)

	codexReady := codexErr == nil || errors.Is(codexErr, exec.ErrNotFound) || errors.Is(codexErr, os.ErrNotExist)
	if codexErr != nil && !codexReady {
		if result.Errors == nil {
			result.Errors = map[string]string{}
		}
		result.Errors["codex"] = codexErr.Error()
	}
	if len(result.Errors) == 0 {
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
	key := ""
	if tool == "" || tool == "opencode" {
		key = l.openCodeGoAPIKey()
	}
	if bin == "" {
		tools := QuotaTools()
		if tool != "" {
			tools = []string{tool}
		}
		rows := CollectQuota(ctx, tools, key)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		values := make([]json.RawMessage, len(rows))
		for i, row := range rows {
			data, err := json.Marshal(row)
			if err != nil {
				return nil, err
			}
			values[i] = data
		}
		l.recordQuota(values)
		return values, nil
	}
	quotaEnv := providerEnv()
	if key != "" {
		quotaEnv = append(withoutEnvKey(quotaEnv, "OPENCODE_API_KEY"), "OPENCODE_API_KEY="+key)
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
				Default    string `json:"default_reasoning_level"`
				Levels     []struct {
					Effort string `json:"effort"`
				} `json:"supported_reasoning_levels"`
			} `json:"models"`
		}
		if json.Unmarshal(data, &cache) == nil {
			seen := map[string]bool{}
			for _, m := range cache.Models {
				if m.Visibility == "" || m.Visibility == "list" {
					option := ModelOption{ID: m.Slug, Label: m.Display, DefaultEffort: m.Default}
					for _, level := range m.Levels {
						option.Efforts = append(option.Efforts, level.Effort)
					}
					models = appendModel(models, seen, option)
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

func appendModel(out []ModelOption, seen map[string]bool, m ModelOption) []ModelOption {
	if !domain.ValidModel(&m.ID) || seen[m.ID] {
		return out
	}
	seen[m.ID] = true
	if m.Label == "" {
		m.Label = m.ID
	}
	m.Efforts = slices.DeleteFunc(m.Efforts, func(level string) bool { return !domain.ValidEffort(level) })
	if !slices.Contains(m.Efforts, m.DefaultEffort) {
		m.DefaultEffort = ""
	}
	return append(out, m)
}

func modelProcess(ctx context.Context, name string, args ...string) (*json.Encoder, *bufio.Scanner, func(), error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	if err := ctx.Err(); err != nil {
		cancel()
		return nil, nil, nil, err
	}
	cmd := exec.Command(provider.Bin(name), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = providerEnv()
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	if err = cmd.Start(); err != nil {
		cancel()
		return nil, nil, nil, err
	}
	// Keep the leader unreaped until the group is signaled, so its PID
	// cannot be reused even if a wrapper exits while a child holds stdout.
	stopped := make(chan struct{})
	context.AfterFunc(ctx, func() {
		_ = out.Close()
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			_ = cmd.Process.Kill()
		}
		close(stopped)
	})
	closeProcess := func() {
		cancel()
		<-stopped
		_ = cmd.Wait()
	}
	enc := json.NewEncoder(in)
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 4096), lookupOutputLimit)
	return enc, scanner, closeProcess, nil
}

func codexServer(ctx context.Context) (func(int, string, any) (json.RawMessage, error), func(), error) {
	enc, scanner, closeProcess, err := modelProcess(ctx, "codex", "app-server")
	if err != nil {
		return nil, nil, err
	}

	request := func(id int, method string, params any) (json.RawMessage, error) {
		message := map[string]any{"id": id, "method": method}
		if params != nil {
			message["params"] = params
		}
		if err := enc.Encode(message); err != nil {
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
		closeProcess()
		return nil, nil, err
	}
	if err = enc.Encode(map[string]any{"method": "initialized"}); err != nil {
		closeProcess()
		return nil, nil, err
	}
	return request, closeProcess, nil
}

func codexServerModels(ctx context.Context) ([]ModelOption, error) {
	request, closeProcess, err := codexServer(ctx)
	if err != nil {
		return nil, err
	}
	defer closeProcess()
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
				Default string `json:"defaultReasoningEffort"`
				Levels  []struct {
					Effort string `json:"reasoningEffort"`
				} `json:"supportedReasoningEfforts"`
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
				option := ModelOption{ID: id, Label: m.Display, DefaultEffort: m.Default}
				for _, level := range m.Levels {
					option.Efforts = append(option.Efforts, level.Effort)
				}
				models = appendModel(models, seen, option)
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
		out = append(out, ModelOption{ID: id, Label: label})
	}
	return out
}

// Pi's table only reports yes/no. Query the active registry with Pi's own
// thinking helpers so custom providers and per-model settings are included.
const piModelExtension = `import { writeFileSync } from "node:fs"
import { getSupportedThinkingLevels, clampThinkingLevel } from "@earendil-works/pi-ai"
import { SettingsManager } from "@earendil-works/pi-coding-agent"

export default function (pi) {
  pi.on("session_start", (_, ctx) => {
    const settings = SettingsManager.create(ctx.cwd, undefined, { projectTrusted: false })
    const models = ctx.modelRegistry.getAvailable().map(model => {
      const id = model.provider + "/" + model.id
      if (!model.reasoning) return { id, efforts: [] }
      const level = settings.getModelThinkingLevel?.(model.provider, model.id) ?? settings.getDefaultThinkingLevel() ?? "medium"
      return { id, efforts: getSupportedThinkingLevels(model), defaultEffort: clampThinkingLevel(model, level) }
    })
    // RPC mode redirects console and process.stdout to stderr.
    writeFileSync(1, "SHIORI_MODELS " + JSON.stringify(models) + "\n")
    ctx.shutdown()
  })
}
`

func lookupPi(ctx context.Context) ([]ModelOption, error) {
	dir, err := os.MkdirTemp("", "shiori-pi-models-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "models.ts")
	if err := os.WriteFile(path, []byte(piModelExtension), 0600); err != nil {
		return nil, err
	}
	data, err := lookupCommand(ctx, provider.Bin("pi"), "--mode", "rpc", "--no-session", "--extension", path)
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		raw, ok := strings.CutPrefix(line, "SHIORI_MODELS ")
		if !ok {
			continue
		}
		var options []ModelOption
		if err := json.Unmarshal([]byte(raw), &options); err != nil {
			return nil, err
		}
		models := []ModelOption{}
		seen := map[string]bool{}
		for _, m := range options {
			models = appendModel(models, seen, m)
		}
		return models, nil
	}
	return nil, errors.New("Pi did not return its model registry")
}

func lookupClaude(ctx context.Context) ([]ModelOption, error) {
	enc, scanner, closeProcess, err := modelProcess(ctx, "claude", "--safe-mode", "-p", "--no-session-persistence", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json")
	if err != nil {
		return nil, err
	}
	defer closeProcess()
	// Wait for set_model to complete before reading its applied settings.
	sequence := 0
	request := func(subtype, model string, result any) error {
		sequence++
		id := fmt.Sprint(sequence)
		params := map[string]string{"subtype": subtype}
		if model != "" {
			params["model"] = model
		}
		if err := enc.Encode(map[string]any{"type": "control_request", "request_id": id, "request": params}); err != nil {
			return err
		}
		for scanner.Scan() {
			var msg struct {
				Response struct {
					ID      string          `json:"request_id"`
					Subtype string          `json:"subtype"`
					Data    json.RawMessage `json:"response"`
				} `json:"response"`
			}
			if json.Unmarshal(scanner.Bytes(), &msg) != nil || msg.Response.ID != id {
				continue
			}
			if msg.Response.Subtype != "success" {
				return errors.New("Claude rejected " + subtype)
			}
			if result == nil {
				return nil
			}
			return json.Unmarshal(msg.Response.Data, result)
		}
		return errors.New("Claude closed during " + subtype)
	}
	var init struct {
		Models []struct {
			ID       string   `json:"value"`
			Label    string   `json:"displayName"`
			Resolved string   `json:"resolvedModel"`
			Supports *bool    `json:"supportsEffort"`
			Efforts  []string `json:"supportedEffortLevels"`
		} `json:"models"`
	}
	if err := request("initialize", "", &init); err != nil {
		return nil, err
	}
	var models []ModelOption
	seen := map[string]bool{}
	targets := map[string]bool{}
	for _, m := range init.Models {
		if seen[m.ID] || !domain.ValidModel(&m.ID) {
			continue
		}
		option := ModelOption{ID: m.ID, Label: m.Label}
		if m.ID != "default" && m.Resolved != m.ID && domain.ValidModel(&m.Resolved) {
			option.ResolvedModel = m.Resolved
			targets[m.Resolved] = true
		}
		if m.Supports != nil && !*m.Supports {
			option.Efforts = []string{}
		} else if len(m.Efforts) > 0 {
			option.Efforts = m.Efforts
		}
		models = appendModel(models, seen, option)
	}
	// Keep built-in and live aliases even when another alias resolves to them.
	for _, alias := range claudeBuiltIns {
		delete(targets, alias.ID)
	}
	models = slices.DeleteFunc(models, func(m ModelOption) bool { return targets[m.ID] && m.ResolvedModel == "" && m.ID != "default" })
	for i, m := range models {
		if len(m.Efforts) == 0 {
			continue
		}
		var settings struct {
			Applied struct {
				Effort string `json:"effort"`
			} `json:"applied"`
		}
		if err = request("set_model", m.ID, nil); err != nil {
			break
		}
		if err = request("get_settings", "", &settings); err != nil {
			break
		}
		models[i].DefaultEffort = settings.Applied.Effort
	}
	return models, err
}

var claudeBuiltIns = []ModelOption{
	{ID: "opus", Label: "Opus"}, {ID: "sonnet", Label: "Sonnet"}, {ID: "haiku", Label: "Haiku"},
	{ID: "fable", Label: "Fable"}, {ID: "opusplan", Label: "Opus Plan"},
}

func claudeModels(claude []ModelOption, pi []ModelOption) []ModelOption {
	seen := map[string]bool{}
	var models []ModelOption
	for _, m := range claude {
		models = appendModel(models, seen, m)
	}
	for _, m := range claudeBuiltIns {
		models = appendModel(models, seen, m)
	}
	for _, m := range claude {
		if m.ResolvedModel != "" {
			seen[m.ResolvedModel] = true
		}
	}
	for _, m := range pi {
		if id, ok := strings.CutPrefix(m.ID, "anthropic/"); ok {
			models = appendModel(models, seen, ModelOption{ID: id, Label: id})
		}
	}
	return models
}

// grok models lists available IDs, but only the agent host cache includes their menus.
func grokEfforts() map[string]ModelOption {
	home := os.Getenv("GROK_HOME")
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		home = filepath.Join(userHome, ".grok")
	}
	data, err := os.ReadFile(filepath.Join(home, "agent-host", "models_cache.json"))
	if err != nil {
		return nil
	}
	var cache struct {
		Models map[string]struct {
			Name                 string
			ParameterDefinitions []struct {
				ID            string
				ParameterType struct {
					EnumParameter struct{ Values []struct{ Value string } }
				}
			}
			Variants []struct {
				IsDefaultNonMaxConfig bool
				ParameterValues       []struct{ ID, Value string }
			}
		}
	}
	if json.Unmarshal(data, &cache) != nil {
		return nil
	}
	models := map[string]ModelOption{}
	for _, m := range cache.Models {
		option := ModelOption{Efforts: []string{}}
		for _, p := range m.ParameterDefinitions {
			switch p.ID {
			case "effort", "reasoning", "reasoning_effort":
			default:
				continue
			}
			for _, v := range p.ParameterType.EnumParameter.Values {
				option.Efforts = append(option.Efforts, grokEffort(v.Value))
			}
			for _, variant := range m.Variants {
				if !variant.IsDefaultNonMaxConfig {
					continue
				}
				for _, v := range variant.ParameterValues {
					if v.ID == p.ID {
						option.DefaultEffort = grokEffort(v.Value)
					}
				}
			}
		}
		models[m.Name] = option
	}
	return models
}

func grokEffort(value string) string {
	switch value {
	case "none":
		return "off"
	case "extra-high":
		return "xhigh"
	}
	return value
}

func parseGrokModels(data []byte) []ModelOption {
	out := []ModelOption{}
	if len(data) == 0 {
		return out
	}
	menu := grokEfforts()
	seen := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.Trim(sc.Text(), " \t\r\n\u200b")
		if !strings.HasPrefix(line, "- ") && !strings.HasPrefix(line, "* ") {
			continue
		}
		label := strings.TrimSpace(line[2:])
		id, _, _ := strings.Cut(label, " ")
		option := menu[id]
		option.ID, option.Label = id, label
		out = appendModel(out, seen, option)
	}
	return out
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
