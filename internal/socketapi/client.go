package socketapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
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
	conn, err := DialPrivate(ctx, filepath.Join(root, "local", "run", name))
	if err != nil {
		return nil, err
	}
	return NewClient(conn), nil
}

// DialPrivate verifies the socket directory, socket owner and peer UID.
func DialPrivate(ctx context.Context, path string) (net.Conn, error) {
	dir := filepath.Dir(path)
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
	return conn, nil
}

// Client multiplexes RPCs on a single verified stream.
type Client struct {
	conn      net.Conn
	ready     chan struct{}
	httpConn  *http.ClientConn
	rpc       *connect.Client
	err       error
	closeOnce sync.Once
}

// NewClient takes ownership of conn. Writing the HTTP/2 preface can block,
// so callers must be able to cancel a call or close the stream during setup.
func NewClient(conn net.Conn) *Client {
	c := &Client{conn: conn, ready: make(chan struct{})}
	go func() {
		defer close(c.ready)
		transport := &http.Transport{
			Protocols: unixProtocols(),
			HTTP2:     unixHTTP2Config(),
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return conn, nil
			},
		}
		// ClientConn bypasses the connection pool and its request retries.
		c.httpConn, c.err = transport.NewClientConn(context.Background(), "http", "localhost:80")
		if c.err != nil {
			_ = conn.Close()
			return
		}
		client := &http.Client{
			Transport:     c.httpConn,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		c.rpc = connect.NewClient(connecthttp.NewTransport(client, "http://localhost",
			connecthttp.WithSendMaxBytes(RequestLimit), connecthttp.WithReadMaxBytes(ResponseLimit)))
	}()
	return c
}

func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		select {
		case <-c.ready:
		default:
			err = c.conn.Close()
			<-c.ready
		}
		if c.httpConn != nil {
			err = c.httpConn.Close()
		}
	})
	return err
}

func (c *Client) waitReady(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ready:
		if err := ctx.Err(); err != nil {
			return err
		}
		return c.err
	}
}

func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	if err := c.waitReady(ctx); err != nil {
		return err
	}
	err := Call(ctx, c.rpc, method, params, result)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (c *Client) Watch(ctx context.Context, notify func(string, uint64)) error {
	if err := c.waitReady(ctx); err != nil {
		return err
	}
	return Watch(ctx, c.rpc, notify)
}

// CheckConnection waits for a round trip on the verified stream before a
// mutation. A worker left running across a protocol upgrade may accept the
// Unix connection but close it as soon as it reads the HTTP/2 preface.
func (c *Client) CheckConnection(ctx context.Context) error {
	if err := c.waitReady(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "http://localhost/", nil)
	if err != nil {
		return err
	}
	// The root has no handler. Even a 404 confirms the HTTP/2 handshake.
	resp, err := c.httpConn.RoundTrip(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}
