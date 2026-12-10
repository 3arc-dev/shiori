// Package socketclient implements the Go Unix socketpair client used by
// native Go UIs (such as shiori-gtk) to talk to the shiori core process.
package socketclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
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
	conn      *net.UnixConn
	cmd       *exec.Cmd
	waitDone  chan error
	closeOnce sync.Once
	closeErr  error
	stderrBuf *bytes.Buffer
	stderrMu  sync.Mutex

	writeMu sync.Mutex
	nextID  atomic.Int64

	pendMu  sync.Mutex
	pending map[int64]chan replyFrame
	closed  bool
}

type replyFrame struct {
	result json.RawMessage
	err    error
}

// ParseThreadURL extracts a validated thread ID from a shiori://thread/<id> URI.
func ParseThreadURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || strings.ToLower(u.Scheme) != "shiori" || strings.ToLower(u.Host) != "thread" {
		return "", false
	}
	id := strings.TrimPrefix(u.Path, "/")
	if strings.Contains(id, "/") || !domain.ValidID(id) {
		return "", false
	}
	return id, true
}

// LaunchCore starts the shiori binary in _serve-ui mode over an unnamed Unix socketpair.
func LaunchCore(coreBin string, env []string) (*Client, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, fmt.Errorf("Could not create a socket pair: %w", err)
	}
	for _, fd := range fds {
		unix.CloseOnExec(fd)
	}
	if err := socketapi.VerifyPeerUID(fds[0], os.Getuid()); err != nil {
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
		return nil, err
	}
	uiFile := os.NewFile(uintptr(fds[0]), "shiori-ui")
	coreFile := os.NewFile(uintptr(fds[1]), "shiori-core")
	defer coreFile.Close()

	conn, err := net.FileConn(uiFile)
	_ = uiFile.Close()
	if err != nil {
		return nil, err
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("Could not create a Unix socket connection")
	}

	cmd := exec.Command(coreBin, "_serve-ui")
	if len(env) > 0 {
		cmd.Env = env
	}
	cmd.Stdin = coreFile
	cmd.Stdout = io.Discard
	var stderrBuf bytes.Buffer
	client := &Client{
		conn:      unixConn,
		cmd:       cmd,
		waitDone:  make(chan error, 1),
		stderrBuf: &stderrBuf,
		pending:   map[int64]chan replyFrame{},
	}
	cmd.Stderr = &lockedWriter{mu: &client.stderrMu, buf: &stderrBuf}
	if err := cmd.Start(); err != nil {
		_ = unixConn.Close()
		return nil, err
	}
	_ = coreFile.Close()
	go func() { client.waitDone <- cmd.Wait() }()
	go client.readLoop()
	return client, nil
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
		c.failAll(errors.New("Socket connection closed"))
		_ = c.conn.Close()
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
	id := c.nextID.Add(1)
	req := map[string]any{"v": socketapi.Version, "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(body) > socketapi.RequestLimit {
		return errors.New("Request exceeds the 1 MiB limit")
	}

	ch := make(chan replyFrame, 1)
	c.pendMu.Lock()
	if c.closed {
		c.pendMu.Unlock()
		return errors.New("Socket connection is already closed")
	}
	c.pending[id] = ch
	c.pendMu.Unlock()

	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)))
	c.writeMu.Lock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	buffers := net.Buffers{header[:], body}
	_, writeErr := buffers.WriteTo(c.conn)
	c.writeMu.Unlock()
	if writeErr != nil {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return writeErr
	}

	select {
	case reply := <-ch:
		if reply.err != nil {
			return reply.err
		}
		if dst != nil && len(reply.result) > 0 {
			return json.Unmarshal(reply.result, dst)
		}
		return nil
	case <-ctx.Done():
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return ctx.Err()
	}
}

func (c *Client) readLoop() {
	for {
		var header [4]byte
		if _, err := io.ReadFull(c.conn, header[:]); err != nil {
			c.failAll(err)
			return
		}
		n := binary.BigEndian.Uint32(header[:])
		if n == 0 || n > socketapi.ResponseLimit {
			c.failAll(fmt.Errorf("Invalid response frame length: %d", n))
			return
		}
		body := make([]byte, n)
		if _, err := io.ReadFull(c.conn, body); err != nil {
			c.failAll(err)
			return
		}
		var env struct {
			V      int             `json:"v"`
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *RPCError       `json:"error"`
		}
		if err := json.Unmarshal(body, &env); err != nil || env.V != socketapi.Version {
			continue
		}
		c.pendMu.Lock()
		ch := c.pending[env.ID]
		delete(c.pending, env.ID)
		c.pendMu.Unlock()
		if ch != nil {
			if env.Error != nil {
				ch <- replyFrame{err: env.Error}
			} else {
				ch <- replyFrame{result: env.Result}
			}
		}
	}
}

func (c *Client) failAll(err error) {
	c.pendMu.Lock()
	if c.closed {
		c.pendMu.Unlock()
		return
	}
	c.closed = true
	all := c.pending
	c.pending = map[int64]chan replyFrame{}
	c.pendMu.Unlock()
	for _, ch := range all {
		ch <- replyFrame{err: err}
	}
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
