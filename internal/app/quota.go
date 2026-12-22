package app

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/3arc-dev/shiori/internal/provider"
)

type QuotaRow struct {
	Tool      string     `json:"tool"`
	Window    string     `json:"window"`
	Remaining *float64   `json:"remaining"`
	Reset     *time.Time `json:"reset"`
	Note      string     `json:"note"`
	TimeLeft  *float64   `json:"time_left"`
}

func QuotaTools() []string { return []string{"codex", "opencode", "agy", "grokbot"} }

var invalidQuota = errors.New("invalid response or unavailable")
var badPercent = errors.New("invalid quota response")
var noQuota = errors.New("quota unavailable")

func quotaRow(tool, window string, remaining, reset any, note string) (QuotaRow, error) {
	n, ok := remaining.(float64)
	if !ok || n < 0 || n > 100 {
		return QuotaRow{}, badPercent
	}
	r := QuotaRow{Tool: tool, Window: window, Remaining: &n, Note: note}
	var t time.Time
	switch v := reset.(type) {
	case nil:
		return r, nil
	case float64:
		t = time.Unix(int64(math.Floor(v)), 0)
	case string:
		var err error
		t, err = time.Parse(time.RFC3339, v)
		if err != nil {
			return QuotaRow{}, invalidQuota
		}
	default:
		return QuotaRow{}, invalidQuota
	}
	if t.Year() < 0 || t.Year() > 9999 {
		return QuotaRow{}, invalidQuota
	}
	r.Reset = new(t.Local().Truncate(time.Second))
	return r, nil
}

func quotaGroup(w string) int {
	if w == "unknown" {
		return 2
	}
	if strings.HasPrefix(w, "gemini-") {
		return 1
	}
	return 0
}

func quotaDuration(window string) time.Duration {
	w := strings.TrimPrefix(strings.TrimPrefix(window, "gemini-"), "3p-")
	switch w {
	case "weekly":
		return 168 * time.Hour
	case "monthly":
		return 720 * time.Hour
	}
	if len(w) > 1 && (strings.HasSuffix(w, "h") || strings.HasSuffix(w, "m")) {
		if n, err := strconv.Atoi(w[:len(w)-1]); err == nil && n > 0 {
			d, _ := time.ParseDuration(w)
			return d
		}
	}
	return 0
}

func (r *QuotaRow) enrich(now time.Time) {
	if r.Reset == nil {
		return
	}
	d := quotaDuration(r.Window)
	if r.Window == "monthly" {
		// Clamp the previous month to its last day, keeping the reset UTC offset.
		t := r.Reset
		days := time.Date(t.Year(), t.Month(), 0, 0, 0, 0, 0, time.UTC).Day()
		d = time.Duration(max(days, t.Day())) * 24 * time.Hour
	}
	if d > 0 {
		r.TimeLeft = new(math.Round(max(0, float64(r.Reset.Sub(now)))/float64(d)*1000) / 10)
	}
}

func CollectQuota(ctx context.Context, tools []string, key string) []QuotaRow {
	home, _ := os.UserHomeDir()
	results := make([][]QuotaRow, len(tools))
	var wg sync.WaitGroup
	for i, tool := range tools {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			var rows []QuotaRow
			var err error
			switch tool {
			case "codex":
				rows, err = codexQuota(ctx, home)
			case "opencode":
				rows, err = openCodeQuota(ctx, home, key)
			case "agy":
				rows, err = agyQuota(ctx)
			case "grokbot":
				rows, err = grokQuota(ctx, home)
			}
			if ctx.Err() != nil {
				err = errors.New("timeout")
			}
			if err != nil {
				rows = []QuotaRow{{Tool: tool, Window: "-", Note: err.Error()}}
			}
			slices.SortStableFunc(rows, func(a, b QuotaRow) int {
				return cmp.Or(cmp.Compare(quotaGroup(a.Window), quotaGroup(b.Window)), cmp.Compare(quotaDuration(a.Window), quotaDuration(b.Window)))
			})
			results[i] = rows
		})
	}
	wg.Wait()
	rows := slices.Concat(results...)
	if rows == nil {
		return []QuotaRow{}
	}
	now := time.Now()
	for i := range rows {
		rows[i].enrich(now)
	}
	return rows
}

type quotaObject = map[string]any

func codexQuotaRows(limits quotaObject, note string) ([]QuotaRow, error) {
	var rows []QuotaRow
	for _, name := range []string{"primary", "secondary"} {
		item, ok := limits[name].(quotaObject)
		if !ok {
			continue
		}
		used, minutes, reset := item["used_percent"], item["window_minutes"], item["resets_at"]
		if note == "live" {
			used, minutes, reset = item["usedPercent"], item["windowDurationMins"], item["resetsAt"]
		}
		n, ok := used.(float64)
		if !ok {
			return nil, badPercent
		}
		m, _ := minutes.(float64)
		window := "unknown"
		switch {
		case m == 10080:
			window = "weekly"
		case m > 0 && math.Mod(m, 60) == 0:
			window = fmt.Sprintf("%gh", m/60)
		case m > 0:
			window = fmt.Sprintf("%gm", m)
		}
		row, err := quotaRow("codex", window, 100-n, reset, note)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, noQuota
	}
	return rows, nil
}

func codexLiveQuota(ctx context.Context) ([]QuotaRow, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	request, closeProcess, err := codexServer(ctx)
	if err != nil {
		return nil, err
	}
	defer closeProcess()
	data, err := request(2, "account/rateLimits/read", nil)
	if err != nil {
		return nil, err
	}
	var result struct{ RateLimits quotaObject }
	if err = json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return codexQuotaRows(result.RateLimits, "live")
}

func codexQuota(ctx context.Context, home string) ([]QuotaRow, error) {
	if rows, err := codexLiveQuota(ctx); err == nil {
		return rows, nil
	}
	if !filepath.IsAbs(home) {
		return nil, errors.New("live unavailable; no saved quota")
	}
	var newest time.Time
	var rows []QuotaRow
	filepath.WalkDir(filepath.Join(home, ".codex", "sessions"), func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || d.IsDir() || filepath.Ext(path) != ".jsonl" {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		reader := bufio.NewReader(f)
		for ctx.Err() == nil {
			line, err := reader.ReadBytes('\n')
			if bytes.Contains(line, []byte("rate_limits")) {
				var event struct {
					Timestamp time.Time
					Payload   struct {
						Type   string
						Limits quotaObject `json:"rate_limits"`
					}
				}
				if json.Unmarshal(line, &event) == nil && event.Payload.Type == "token_count" && event.Timestamp.After(newest) {
					if r, e := codexQuotaRows(event.Payload.Limits, "last seen at "+event.Timestamp.Local().Format("2006-01-02 15:04")); e == nil {
						newest, rows = event.Timestamp, r
					}
				}
			}
			if err != nil {
				break
			}
		}
		return nil
	})
	if rows == nil {
		return nil, errors.New("live unavailable; no saved quota")
	}
	return rows, nil
}

func openCodeQuota(ctx context.Context, home, key string) ([]QuotaRow, error) {
	if key == "" {
		key = os.Getenv("OPENCODE_API_KEY")
	}
	if key == "" && filepath.IsAbs(home) {
		var auth struct {
			Go struct{ Key string } `json:"opencode-go"`
		}
		data, err := os.ReadFile(filepath.Join(home, ".local/share/opencode/auth.json"))
		if err == nil && json.Unmarshal(data, &auth) == nil {
			key = auth.Go.Key
		}
	}
	if key == "" {
		return nil, errors.New("API key unavailable")
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://opencode.ai/inference/go/v1/usage", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("timeout")
		}
		return nil, invalidQuota
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var data struct{ Usage map[string]quotaObject }
	if json.NewDecoder(resp.Body).Decode(&data) != nil {
		return nil, invalidQuota
	}
	var rows []QuotaRow
	for _, name := range []string{"rolling", "weekly", "monthly"} {
		item := data.Usage[name]
		reset, exists := item["resetsAt"]
		if !exists {
			return nil, invalidQuota
		}
		used, ok := item["percent"].(float64)
		if !ok {
			return nil, badPercent
		}
		if name == "rolling" {
			name = "5h"
		}
		row, err := quotaRow("opencode", name, 100-used, reset, "live")
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// Resolve against the same PATH passed to the CLI, skipping working-directory entries.
func quotaBin(env []string, name string) string {
	if filepath.IsAbs(name) && provider.IsExecutable(name) {
		return name
	}
	if name == "" || filepath.Base(name) != name {
		return ""
	}
	for _, entry := range env {
		if path, ok := strings.CutPrefix(entry, "PATH="); ok {
			for _, dir := range filepath.SplitList(path) {
				if filepath.IsAbs(dir) && provider.IsExecutable(filepath.Join(dir, name)) {
					return filepath.Join(dir, name)
				}
			}
		}
	}
	return ""
}

func agyQuotaBin(ctx context.Context, env []string, fallback, bundle string) (string, error) {
	override := cmp.Or(provider.ConfiguredPaths()["agy"], os.Getenv("SHIORI_AGY_BIN"))
	var bin string
	if override != "" {
		bin = quotaBin(env, override)
	} else {
		var path string
		for _, entry := range env {
			if value, ok := strings.CutPrefix(entry, "PATH="); ok {
				path = value
			}
		}
		bin = provider.AgyCandidate(path + ":" + fallback)
		if bin == "" || provider.IsAgyEditor(bin) {
			err := filepath.WalkDir(bundle, func(path string, d fs.DirEntry, err error) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil || d.Name() != "agy" || !provider.IsExecutable(path) {
					return nil
				}
				bin = path
				if provider.IsAgyEditor(bin) {
					return nil
				}
				return fs.SkipAll
			})
			if err != nil {
				return "", err
			}
		}
	}
	if bin == "" {
		return "", errors.New("agy not found")
	}
	if provider.IsAgyEditor(bin) {
		return "", provider.ErrAgyEditor
	}
	return bin, nil
}

func agyQuota(ctx context.Context) ([]QuotaRow, error) {
	env := providerEnv()
	bin, err := agyQuotaBin(ctx, env, "/opt/homebrew/bin", "/Applications/Antigravity.app")
	if err != nil {
		return nil, err
	}
	version, err := lookupCommandEnv(ctx, env, bin, 15*time.Second, "--version")
	if err != nil {
		return nil, errors.New("command failed")
	}
	m := regexp.MustCompile(`(?i)^(?:agy\s+)?(\d+)\.(\d+)\.(\d+)$`).FindStringSubmatch(strings.TrimSpace(string(version)))
	if m == nil {
		return nil, errors.New("agy version unknown")
	}
	var v []int
	for _, s := range m[1:] {
		n, _ := strconv.Atoi(s)
		v = append(v, n)
	}
	if slices.Compare(v, []int{1, 1, 11}) < 0 {
		return nil, errors.New("agy version older than 1.1.11")
	}
	raw, err := lookupCommandEnv(ctx, env, bin, 15*time.Second, "-p", "/usage", "--output-format", "json")
	if err != nil {
		return nil, errors.New("command failed")
	}
	var data struct {
		Command struct {
			Data struct {
				Groups []struct{ Buckets []quotaObject }
			}
		}
	}
	if json.Unmarshal(raw, &data) != nil || data.Command.Data.Groups == nil {
		return nil, invalidQuota
	}
	var rows []QuotaRow
	for _, group := range data.Command.Data.Groups {
		if group.Buckets == nil {
			return nil, invalidQuota
		}
		for _, b := range group.Buckets {
			id, _ := b["id"].(string)
			switch id {
			case "gemini-5h", "gemini-weekly", "3p-5h", "3p-weekly":
			default:
				return nil, errors.New("invalid bucket id")
			}
			if b["disabled"] == true {
				rows = append(rows, QuotaRow{Tool: "agy", Window: id, Note: "disabled"})
				continue
			}
			fraction, ok := b["remaining_fraction"].(float64)
			reset, exists := b["reset_time"]
			if !ok || !exists {
				return nil, invalidQuota
			}
			row, err := quotaRow("agy", id, fraction*100, reset, "live")
			if err != nil {
				return nil, err
			}
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil, noQuota
	}
	return rows, nil
}

func grokQuota(ctx context.Context, home string) ([]QuotaRow, error) {
	now := time.Now()
	env := providerEnv()
	candidates := []string{"grok"}
	if filepath.IsAbs(home) {
		candidates = append(candidates, filepath.Join(home, ".grok/bin/grok"), filepath.Join(home, ".local/bin/grok"))
	}
	if override := cmp.Or(provider.ConfiguredPaths()["cursor"], os.Getenv("SHIORI_GROK_BIN")); override != "" {
		candidates = []string{override}
	}
	for _, candidate := range candidates {
		bin := quotaBin(env, candidate)
		if bin == "" {
			continue
		}
		raw, err := lookupCommandEnv(ctx, env, bin, 8*time.Second, "usage", "--json")
		var data struct {
			Status, Period string
			UsedPercent    *float64
			ResetsAt       any
		}
		if err == nil && json.Unmarshal(raw, &data) == nil && data.Status == "ok" && data.UsedPercent != nil {
			if data.Period == "" {
				data.Period = "weekly"
			}
			if row, e := quotaRow("grokbot", data.Period, 100-*data.UsedPercent, data.ResetsAt, "live"); e == nil {
				return []QuotaRow{row}, nil
			}
		}
		break
	}
	state := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(state) {
		if !filepath.IsAbs(home) {
			return nil, errors.New("no saved quota")
		}
		state = filepath.Join(home, ".local/state")
	}
	path := filepath.Join(state, "ai-quota", "grokbot.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("no saved quota")
	}
	var cache struct {
		Checked   time.Time `json:"checked_at"`
		Reset     string    `json:"resets_at"`
		Remaining any       `json:"remaining_percent"`
	}
	if err != nil || json.Unmarshal(raw, &cache) != nil || cache.Checked.IsZero() || cache.Reset == "" {
		return nil, invalidQuota
	}
	row, err := quotaRow("grokbot", "weekly", cache.Remaining, cache.Reset, "bot read "+cache.Checked.Local().Format("01-02 15:04"))
	if err != nil {
		return nil, err
	}
	if now.Sub(cache.Checked) > 26*time.Hour || row.Reset.Before(now) {
		row.Note = "stale, " + row.Note
	}
	return []QuotaRow{row}, nil
}
