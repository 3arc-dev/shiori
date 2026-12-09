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

var ErrUnavailable = errors.New("モデル一覧の取得に失敗しました")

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
	// 失敗したプロバイダごとのエラー（部分失敗時のみ。全滅時は Models が ErrUnavailable を返す）。
	Errors map[string]string `json:"errors,omitempty"`
}

type Lookup struct {
	mu     sync.Mutex
	models ModelsResult
	cached bool
	quota  map[string][]quotaLimit
	// state ルート。OpenCodeGo の明示 API キー設定（local/config.json）の読み出しに使う。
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
	// 一時無効化されたプロバイダのバイナリは実行しない（通信も発生しない）。
	agyDisabled := domain.ProviderDisabled("agy")
	wg.Add(2)
	go func() { defer wg.Done(); pi, piErr = lookupCommand(ctx, envOr("SHIORI_PI_BIN", "pi"), "--list-models") }()
	go func() { defer wg.Done(); cursor, cursorErr = lookupCommand(ctx, provider.CursorBin(), "models") }()
	if !agyDisabled {
		wg.Add(1)
		go func() { defer wg.Done(); agy, agyErr = lookupCommand(ctx, agyBin(), "models") }()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ModelsResult{}, ctx.Err()
	}
	if !agyDisabled && agyErr != nil && piErr != nil && cursorErr != nil {
		return ModelsResult{}, ErrUnavailable
	}
	failures := map[string]string{}
	if piErr != nil {
		failures["pi"] = piErr.Error()
	}
	if !agyDisabled && agyErr != nil {
		failures["agy"] = agyErr.Error()
	}
	// インストールされていないだけなら失敗に数えない（cursorReady と同じ扱い）。
	if cursorErr != nil && !errors.Is(cursorErr, exec.ErrNotFound) && !errors.Is(cursorErr, os.ErrNotExist) {
		failures["cursor"] = cursorErr.Error()
	}
	if len(failures) > 0 {
		result.Errors = failures
	}
	result.Agy = parseAgy(agy)
	var anthropic []ModelOption
	result.Pi, result.Codex, anthropic = parsePi(pi)
	result.Claude = claudeModels(anthropic)
	result.Cursor = parseCursor(cursor)
	cursorReady := cursorErr == nil || errors.Is(cursorErr, exec.ErrNotFound) || errors.Is(cursorErr, os.ErrNotExist)
	if (agyDisabled || agyErr == nil) && piErr == nil && cursorReady {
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
		return nil, domain.Invalid("利用枠の取得対象が不正です")
	}
	bin := envOr("SHIORI_QUOTA_BIN", "")
	// OpenCodeGo の利用枠は OpenCode の流儀（opencode CLI の auth.json）に従うが、
	// shiori 側の明示設定（local/config.json の opencodeGo.apiKey）があればそれを優先する。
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
		return nil, errors.New("ai-quota の出力が配列ではありません")
	}
	l.recordQuota(values)
	return values, nil
}

// openCodeGoAPIKey は OpenCodeGo 利用枠取得用の明示 API キー設定を読む。
// 既定は空で、その場合は何も渡さず ai-quota 側で OpenCode の流儀に従う。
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

var ErrQuotaExhausted = errors.New("選択したモデルの利用枠が残り 0% のため実行できません")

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
		return nil, errors.New("出力が上限を超えました")
	}
	if err != nil {
		if msg := firstStderrLine(stderr.b); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return out.b, nil
}

// firstStderrLine はコマンド失敗時の診断用に stderr の最初の行を返す。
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
		return 0, errors.New("出力が上限を超えました")
	}
	w.b = append(w.b, p...)
	return len(p), nil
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
func parsePi(data []byte) ([]ModelOption, []ModelOption, []ModelOption) {
	pi, c, anthropic := []ModelOption{}, []ModelOption{}, []ModelOption{}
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
		if f[0] == "openai-codex" && domain.ValidModel(&f[1]) {
			c = append(c, ModelOption{f[1], f[1]})
		}
		if f[0] == "anthropic" && domain.ValidModel(&f[1]) {
			anthropic = append(anthropic, ModelOption{f[1], f[1]})
		}
	}
	return pi, c, anthropic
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
		line := strings.TrimSpace(sc.Text())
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
