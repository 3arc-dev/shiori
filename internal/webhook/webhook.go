// Package webhook sends turn notifications using local configuration.
package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remotetls"
)

type config struct {
	Webhook struct {
		URL             string            `json:"url"`
		KeychainService string            `json:"keychainService"`
		Projects        map[string]string `json:"projects"`
	} `json:"webhook"`
}

type Permission struct {
	RequestID string `json:"requestId"`
	Title     string `json:"title"`
	Command   string `json:"command,omitempty"`
	Options   any    `json:"options"`
}

type payload struct {
	FinalText    string             `json:"finalText,omitempty"`
	Truncated    bool               `json:"truncated,omitempty"`
	PRURLs       []string           `json:"prUrls,omitempty"`
	Permission   *Permission        `json:"permission,omitempty"`
	ThreadID     string             `json:"sessionId"`
	TurnID       string             `json:"turnId"`
	Status       string             `json:"status"`
	ThreadStatus string             `json:"sessionStatus"`
	ExitCode     int                `json:"exitCode"`
	Provider     string             `json:"provider"`
	Model        *string            `json:"model"`
	Project      *domain.ProjectRef `json:"project"`
	Cwd          string             `json:"cwd"`
	Host         string             `json:"host"`
	FinishedAt   string             `json:"finishedAt"`
	ErrorKind    domain.ErrorKind   `json:"errorKind,omitempty"`
	Error        string             `json:"error,omitempty"`
	ErrorResetAt string             `json:"errorResetAt,omitempty"`
}

// NotifyWithRepoKey applies the repository-key configuration before the legacy cwd key.
func NotifyWithRepoKey(ctx context.Context, root, override, repoKey string, thread domain.Thread, turnID, status, finishedAt string, project *domain.ProjectRef) error {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return notifyRepo(ctx, client, root, override, repoKey, thread, turnID, status, finishedAt, project, nil)
}

func NotifyPermission(ctx context.Context, root, override, repoKey string, thread domain.Thread, turnID string, project *domain.ProjectRef, permission Permission) error {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return notifyRepo(ctx, client, root, override, repoKey, thread, turnID, "waiting_permission", "", project, &permission)
}

func notifyRepo(ctx context.Context, client *http.Client, root, override, repoKey string, thread domain.Thread, turnID, status, finishedAt string, project *domain.ProjectRef, permissions ...*Permission) error {
	c, err := readConfig(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	endpoint := override
	if endpoint == "" && repoKey != "" {
		endpoint = c.Webhook.Projects[repoKey]
	}
	if endpoint == "" {
		endpoint = c.Webhook.Projects[thread.Cwd]
	}
	if endpoint == "" {
		endpoint = c.Webhook.URL
	}
	if endpoint == "" {
		return nil
	}
	target, err := url.Parse(endpoint)
	if err != nil || target.Hostname() == "" || target.User != nil || target.Fragment != "" {
		return errors.New("invalid webhook URL")
	}
	if target.Scheme != "https" {
		if target.Scheme != "http" {
			return errors.New("webhook requires HTTPS or a verified Tailscale IP")
		}
		source := tailnetSource(ctx, target.Hostname())
		if !source.IsValid() {
			return errors.New("webhook requires HTTPS or a verified Tailscale IP")
		}
		// Pin the local Tailscale address and bypass environment proxies.
		dialer := &net.Dialer{LocalAddr: &net.TCPAddr{IP: source.AsSlice()}}
		transport := &http.Transport{DialContext: dialer.DialContext}
		defer transport.CloseIdleConnections()
		direct := *client
		direct.Transport = transport
		client = &direct
	}
	secret := os.Getenv("SHIORI_WEBHOOK_SECRET")
	if secret == "" {
		secret = keychain(ctx, c.Webhook.KeychainService)
	}
	if secret == "" {
		return errors.New("webhook secret is unavailable")
	}
	p := payload{
		ThreadID:     thread.ID,
		TurnID:       turnID,
		Status:       status,
		ThreadStatus: thread.Status,
		ExitCode:     exitCode(status),
		Provider:     thread.Provider,
		Model:        thread.Model,
		Project:      project,
		Cwd:          thread.Cwd,
		Host:         hostname(),
		FinishedAt:   finishedAt,
	}
	if len(permissions) > 0 {
		p.Permission = permissions[0]
	}
	if status != "waiting_permission" {
		for _, turn := range thread.Turns {
			if turn.ID == turnID {
				p.setReply(domain.TurnText(turn))
				break
			}
		}
	}
	if status == "error" || status == "stopped" {
		kind, msg, resetAt := resolvePayloadError(thread, turnID, status)
		p.ErrorKind = kind
		p.Error = msg
		p.ErrorResetAt = resetAt
	}
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	attempts := 2
	if status == "waiting_permission" {
		attempts = 1
	}
	for attempt := 0; attempt < attempts; attempt++ {
		reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodPost, target.String(), strings.NewReader(string(body)))
		if reqErr == nil {
			req.Header.Set("content-type", "application/json")
			req.Header.Set("authorization", "Bearer "+secret)
			resp, doErr := client.Do(req)
			if doErr == nil {
				resp.Body.Close()
				cancel()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					return nil
				}
			} else {
				cancel()
			}
		} else {
			cancel()
		}
	}
	return errors.New("webhook request failed")
}

var replyURL = regexp.MustCompile(`https?://[^\s<>()\[\]"'\x60、。]+`)
var pullRequestURL = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9-]+/[A-Za-z0-9_.-]+/pull/[0-9]+\b`)

func (p *payload) setReply(text string) {
	seen := make(map[string]bool)
	for _, candidate := range replyURL.FindAllString(text, -1) {
		link := pullRequestURL.FindString(candidate)
		if link != "" && !seen[link] {
			p.PRURLs = append(p.PRURLs, link)
			seen[link] = true
		}
	}
	const maxBytes = 4096
	if len(text) > maxBytes {
		n := maxBytes
		for !utf8.RuneStart(text[n]) {
			n--
		}
		text = text[:n]
		p.Truncated = true
	}
	p.FinalText = text
}

func tailnetSource(ctx context.Context, host string) netip.Addr {
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Zone() != "" || !remotetls.IsTailscaleIP(addr) {
		return netip.Addr{}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tailscale", "status", "--json")
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(item string) bool {
		return strings.HasPrefix(item, "SHIORI_WEBHOOK_SECRET=")
	})
	out, err := cmd.Output()
	if err != nil {
		return netip.Addr{}
	}
	type node struct {
		TailscaleIPs []netip.Addr
	}
	var status struct {
		BackendState string
		Self         node
		Peer         map[string]node
	}
	if json.Unmarshal(out, &status) != nil || status.BackendState != "Running" {
		return netip.Addr{}
	}
	addr = addr.Unmap()
	var source netip.Addr
	for _, ip := range status.Self.TailscaleIPs {
		if ip.Unmap() == addr {
			return addr
		}
		if remotetls.IsTailscaleIP(ip) && ip.Unmap().Is4() == addr.Is4() {
			source = ip.Unmap()
		}
	}
	for _, peer := range status.Peer {
		for _, ip := range peer.TailscaleIPs {
			if ip.Unmap() == addr {
				return source
			}
		}
	}
	return netip.Addr{}
}

func readConfig(root string) (config, error) {
	b, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if err != nil {
		return config{}, err
	}
	var c config
	if err := json.Unmarshal(b, &c); err != nil {
		return config{}, fmt.Errorf("invalid webhook config: %w", err)
	}
	return c, nil
}

type secretCommand func(context.Context, string, ...string) ([]byte, error)

func lookupSecret(ctx context.Context, service string, command secretCommand) string {
	if service == "" {
		service = "shiori-webhook"
	}
	name, args := secretLookupCommand(service)
	if name == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := command(ctx, name, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func keychain(ctx context.Context, service string) string {
	return lookupSecret(ctx, service, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).Output()
	})
}

func hostname() string { h, _ := os.Hostname(); return h }
func exitCode(status string) int {
	if status == "completed" {
		return 0
	}
	return 1
}

func resolvePayloadError(thread domain.Thread, turnID, status string) (domain.ErrorKind, string, string) {
	kind := thread.ErrorKind
	msg := thread.Error
	resetAt := thread.ErrorResetAt
	for i := len(thread.Turns) - 1; i >= 0; i-- {
		turn := thread.Turns[i]
		if turnID != "" && turn.ID != turnID {
			continue
		}
		if turn.ErrorKind != "" {
			kind = turn.ErrorKind
		}
		if turn.Error != "" {
			msg = turn.Error
		}
		if turn.ErrorResetAt != "" {
			resetAt = turn.ErrorResetAt
		}
		if msg == "" {
			for j := len(turn.Events) - 1; j >= 0; j-- {
				ev := turn.Events[j]
				if ev["type"] == "error" {
					if m, ok := ev["message"].(string); ok && m != "" {
						msg = m
						break
					}
				}
			}
		}
		break
	}
	if status == "error" && kind == "" {
		kind = domain.ErrorKindUnknown
	}
	if status == "stopped" && kind == "" {
		kind = domain.ErrorKindCanceled
	}
	return kind, msg, resetAt
}
