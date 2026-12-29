// Package socketclient connects native UI clients to the local Shiori core.
package socketclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"golang.org/x/sys/unix"
)

type RPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return e.Message }
func (e *RPCError) IsConflict() bool {
	return e != nil && e.Code == "conflict"
}
func (e *RPCError) IsResponseTooLarge() bool {
	return e != nil && e.Code == "response_too_large"
}

type ThreadSummary struct {
	ID             string             `json:"id"`
	Status         string             `json:"status"`
	Provider       string             `json:"provider"`
	Title          string             `json:"title"`
	Cwd            string             `json:"cwd"`
	UpdatedAt      string             `json:"updatedAt"`
	LastTurnStatus *string            `json:"lastTurnStatus,omitempty"`
	OwnerMachineID string             `json:"ownerMachineId,omitempty"`
	ReadOnly       bool               `json:"readOnly,omitempty"`
	ArchiveExpired bool               `json:"archiveExpired,omitempty"`
	Project        *domain.ProjectRef `json:"project"`
	ArchivedAt     json.RawMessage    `json:"archivedAt,omitempty"`
}

type ThreadDetails struct {
	domain.Thread
	DraftGeneration uint64             `json:"draftGeneration,omitempty"`
	Project         *domain.ProjectRef `json:"project"`
}

type MutationResult struct {
	ID              string `json:"id"`
	DraftGeneration uint64 `json:"draftGeneration,omitempty"`
	TurnID          string `json:"turnId,omitempty"`
}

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
}

type DraftPayload struct {
	Provider string          `json:"provider"`
	Prompt   string          `json:"prompt"`
	Model    json.RawMessage `json:"model,omitempty"`
	Effort   json.RawMessage `json:"effort,omitempty"`
	Fast     *bool           `json:"fast,omitempty"`
}

type Client struct {
	rpc       *socketapi.Client
	cmd       *exec.Cmd
	waitDone  chan error
	closeOnce sync.Once
	closeErr  error
	stderrBuf bytes.Buffer
	stderrMu  sync.Mutex
}

// Daemon reports whether closing the client leaves the core running.
func (c *Client) Daemon() bool { return c.cmd == nil }

// ParseThreadURL accepts a session link or the thread form printed by the CLI.
func ParseThreadURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "shiori" || (!strings.EqualFold(u.Host, "session") && !strings.EqualFold(u.Host, "thread")) ||
		u.User != nil || strings.ContainsAny(raw, "?#") || !strings.HasPrefix(u.Path, "/") {
		return "", false
	}
	id := strings.TrimPrefix(u.Path, "/")
	if strings.Contains(id, "/") || !(domain.ValidID(id) || strings.Contains(id, "#:") && domain.ValidThreadRef(id)) {
		return "", false
	}
	return id, true
}

// LaunchCore starts the shiori binary in _serve-ui mode over an unnamed Unix socketpair.
func LaunchCore(coreBin string, env []string) (*Client, error) {
	syscall.ForkLock.RLock()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err == nil {
		for _, fd := range fds {
			unix.CloseOnExec(fd)
		}
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	child := os.NewFile(uintptr(fds[1]), "shiori-core")
	defer child.Close()
	conn, err := socketapi.Inherited(os.NewFile(uintptr(fds[0]), "shiori-ui"))
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(coreBin, "_serve-ui")
	if len(env) > 0 {
		cmd.Env = env
	}
	c := &Client{cmd: cmd, waitDone: make(chan error, 1)}
	cmd.Stdin = child
	cmd.Stderr = &lockedWriter{mu: &c.stderrMu, buf: &c.stderrBuf}
	if err := cmd.Start(); err != nil {
		conn.Close()
		return nil, err
	}
	go func() { c.waitDone <- cmd.Wait() }()
	c.rpc = socketapi.NewClient(conn)
	return c, nil
}

type lockedWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	const limit = 16384
	origLen := len(p)
	if len(p) > limit {
		w.buf.Reset()
		p = p[len(p)-limit:]
	} else if w.buf.Len()+len(p) > limit {
		keep := limit - len(p)
		cur := w.buf.Bytes()
		if keep > 0 && len(cur) > keep {
			cur = append([]byte(nil), cur[len(cur)-keep:]...)
			w.buf.Reset()
			_, _ = w.buf.Write(cur)
		} else if keep == 0 {
			w.buf.Reset()
		}
	}
	_, err := w.buf.Write(p)
	return origLen, err
}

func (c *Client) Stderr() string {
	c.stderrMu.Lock()
	defer c.stderrMu.Unlock()
	return strings.TrimSpace(c.stderrBuf.String())
}

// Close closes the UI socket (sending EOF to the core) and waits for core exit.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.rpc.Close()
		if c.cmd == nil {
			return
		}
		select {
		case err := <-c.waitDone:
			c.closeErr = err
		case <-time.After(15 * time.Second):
			_ = c.cmd.Process.Signal(syscall.SIGTERM)
			select {
			case err := <-c.waitDone:
				c.closeErr = err
			case <-time.After(time.Second):
				_ = c.cmd.Process.Kill()
				c.closeErr = <-c.waitDone
			}
		}
	})
	return c.closeErr
}

func (c *Client) Call(ctx context.Context, method string, params any, dst any) error {
	err := c.rpc.Call(ctx, method, params, dst)
	if rpcErr, ok := err.(*socketapi.Error); ok {
		return (*RPCError)(rpcErr)
	}
	return err
}

func (c *Client) Watch(ctx context.Context, notify func(string, uint64)) error {
	return c.rpc.Watch(ctx, notify)
}

func (c *Client) ListThreads(ctx context.Context) ([]ThreadSummary, error) {
	var out []ThreadSummary
	return out, c.Call(ctx, "threads.list", nil, &out)
}

func (c *Client) GetThread(ctx context.Context, id string) (ThreadDetails, error) {
	var out ThreadDetails
	return out, c.Call(ctx, "threads.get", map[string]string{"id": id}, &out)
}

func (c *Client) CreateDraft(ctx context.Context, cwd, projectID string, draft DraftPayload) (MutationResult, error) {
	params := map[string]any{"cwd": cwd, "draft": draft}
	if projectID != "" {
		params["projectId"] = projectID
	}
	var out MutationResult
	return out, c.Call(ctx, "threads.createDraft", params, &out)
}

func (c *Client) SaveDraft(ctx context.Context, id, cwd string, draft DraftPayload) (MutationResult, error) {
	params := map[string]any{"id": id, "draft": draft}
	if cwd != "" {
		params["cwd"] = cwd
	}
	var out MutationResult
	return out, c.Call(ctx, "threads.saveDraft", params, &out)
}

func (c *Client) SendThread(ctx context.Context, id string, draftGeneration uint64) (MutationResult, error) {
	var out MutationResult
	return out, c.Call(ctx, "threads.send", map[string]any{"id": id, "draftGeneration": draftGeneration}, &out)
}

func (c *Client) StopThread(ctx context.Context, id string) error {
	return c.Call(ctx, "threads.stop", map[string]string{"id": id}, nil)
}

func (c *Client) SetPermissionMode(ctx context.Context, id, mode string) error {
	return c.Call(ctx, "threads.setPermissionMode", map[string]string{"id": id, "permissionMode": mode}, nil)
}

func (c *Client) AnswerPermission(ctx context.Context, id, turnID, requestID, optionID string) error {
	return c.Call(ctx, "threads.answerPermission", map[string]string{
		"id": id, "turnId": turnID, "requestId": requestID, "optionId": optionID,
	}, nil)
}

func (c *Client) ArchiveThread(ctx context.Context, id string) error {
	return c.Call(ctx, "threads.archive", map[string]string{"id": id}, nil)
}

func (c *Client) UnarchiveThread(ctx context.Context, id string) error {
	return c.Call(ctx, "threads.unarchive", map[string]string{"id": id}, nil)
}

func (c *Client) DeleteThread(ctx context.Context, id string) error {
	return c.Call(ctx, "threads.delete", map[string]string{"id": id}, nil)
}

func (c *Client) ListProjects(ctx context.Context) ([]domain.Project, error) {
	var out []domain.Project
	return out, c.Call(ctx, "projects.list", nil, &out)
}

func (c *Client) ListModels(ctx context.Context, refresh bool) (ModelsResult, error) {
	var out ModelsResult
	return out, c.Call(ctx, "models.list", map[string]bool{"refresh": refresh}, &out)
}

func (c *Client) GetQuota(ctx context.Context) ([]json.RawMessage, error) {
	var res struct {
		Rows []json.RawMessage `json:"rows"`
	}
	return res.Rows, c.Call(ctx, "quota.get", nil, &res)
}
