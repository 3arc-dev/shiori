package socketapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// DialUI connects only to the private UI endpoint of a same-UID daemon.
func DialUI(ctx context.Context, root string) (*Client, error) {
	return dial(ctx, root, "ui.sock")
}

// DialNamed connects to the same-UID read-only endpoint.
func DialNamed(ctx context.Context, root string) (*Client, error) {
	return dial(ctx, root, "shiori.sock")
}

func dial(ctx context.Context, root, name string) (*Client, error) {
	dir := filepath.Join(root, "local", "run")
	path := filepath.Join(dir, name)
	if len(path) >= len(unix.RawSockaddrUnix{}.Path) {
		return nil, errors.New("Unix socket path too long. Set SHIORI_STATE_DIR to a shorter path")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || !owned(info, 0700) {
		return nil, errors.New("Unix socket directory must be owned by the current user and have mode 0700")
	}
	info, err = os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSocket == 0 || !owned(info, 0600) {
		return nil, errors.New("Unix socket must be owned by the current user and have mode 0600")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	if err := verifyPeer(conn.(*net.UnixConn), os.Getuid(), false); err != nil {
		conn.Close()
		return nil, err
	}
	return NewClient(conn), nil
}

// Client multiplexes calls on one connection. A failed call is never replayed.
type Client struct {
	conn    net.Conn
	next    atomic.Uint64
	writing chan struct{}

	mu      sync.Mutex
	pending map[uint64]chan response
	err     error
}

// NewClient takes ownership of an already verified stream.
func NewClient(conn net.Conn) *Client {
	c := &Client{conn: conn, writing: make(chan struct{}, 1), pending: make(map[uint64]chan response)}
	go c.readLoop()
	return c
}

func (c *Client) Close() error { return c.shutdown(net.ErrClosed) }

func (c *Client) shutdown(err error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return nil
	}
	c.err = err
	for _, ch := range c.pending {
		close(ch)
	}
	c.pending = nil
	return c.conn.Close()
}

func (c *Client) readLoop() {
	for {
		body, err := readFrame(c.conn, ResponseLimit)
		if err != nil {
			c.shutdown(err)
			return
		}
		var r response
		var id uint64
		if !utf8.Valid(body) || json.Unmarshal(body, &r) != nil || r.Version != Version ||
			json.Unmarshal(r.ID, &id) != nil || id == 0 || id > c.next.Load() ||
			(r.Error == nil) != (r.Result != nil) {
			c.shutdown(errors.New("Invalid UI response"))
			return
		}
		c.mu.Lock()
		if ch := c.pending[id]; ch != nil {
			delete(c.pending, id)
			ch <- r
		}
		c.mu.Unlock()
	}
}

// Call cancels only the local wait once a request is sent. The server can still
// complete the operation, so discard late responses without reusing their IDs.
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if params == nil {
		params = struct{}{}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	id := c.next.Add(1)
	body, err := json.Marshal(request{Version: Version, ID: strconv.AppendUint(nil, id, 10), Method: method, Params: raw})
	if err != nil {
		return err
	}
	if len(body) > RequestLimit {
		return errors.New("UI request exceeds 1 MiB")
	}
	ch := make(chan response, 1)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case c.writing <- struct{}{}:
	}
	err = c.send(ctx, id, ch, body)
	<-c.writing
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case reply, ok := <-ch:
		if !ok {
			return c.err
		}
		if reply.Error != nil {
			return reply.Error
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(reply.Result, result)
	}
}

func (c *Client) send(ctx context.Context, id uint64, ch chan response, body []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.err != nil {
		defer c.mu.Unlock()
		return c.err
	}
	c.pending[id] = ch
	c.mu.Unlock()

	// Interrupt a stalled write, but never let its cancellation affect the next writer.
	_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = c.conn.SetWriteDeadline(time.Now())
		close(interrupted)
	})
	err := writeFrame(c.conn, body)
	if !stop() {
		<-interrupted
	}
	if err != nil {
		// A partial frame leaves the stream unusable.
		c.shutdown(err)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return err
}
