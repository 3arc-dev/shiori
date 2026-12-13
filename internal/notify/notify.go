// Package notify sends minimal mobile notifications through an explicitly configured ntfy endpoint.
package notify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
	"unicode"
)

type Kind string

const (
	WaitingPermission Kind = "waiting_permission"
	NeedsPermission   Kind = "needs_permission"
	Completed         Kind = "completed"
	Error             Kind = "error"
)

// Event contains no prompt, response, tool output, or error details. TurnID and
// RequestID identify a persisted permission request and are never transmitted.
type Event struct {
	Kind      Kind
	Provider  string
	Project   string
	ThreadID  string
	TurnID    string
	RequestID string
	// Pending is checked by the worker immediately before a waiting attempt.
	Pending func() bool
	// Start serializes the final live check with the run owner's stop operation.
	Start func() (context.Context, bool)
}

// Config is disabled when Endpoint is empty. CachePath is required when enabled.
// Endpoint is the complete ntfy topic URL and must be supplied explicitly.
type Config struct {
	Endpoint  string
	CachePath string
}

type Dispatcher struct {
	endpoint  string
	cachePath string
	client    *http.Client
	queue     chan Event
	done      chan struct{}
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	seen      map[string]bool // owned by the worker
}

var threadIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// New starts one worker. A malformed or unreadable cache fails closed rather than
// forgetting previously sent permission notifications.
func New(c Config) (*Dispatcher, error) {
	if c.Endpoint == "" {
		return &Dispatcher{}, nil
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Fragment != "" || c.CachePath == "" {
		return nil, errors.New("notify: invalid endpoint or cache path")
	}
	d := &Dispatcher{endpoint: c.Endpoint, cachePath: c.CachePath, queue: make(chan Event, 64), done: make(chan struct{}), seen: make(map[string]bool), client: &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	data, err := os.ReadFile(c.CachePath)
	if err == nil {
		if err = json.Unmarshal(data, &d.seen); err != nil || d.seen == nil {
			return nil, errors.New("notify: invalid cache")
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("notify: read cache: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	go d.run(ctx)
	return d, nil
}

// Enqueue never waits for disk or network. False means disabled, invalid, full, or closed.
func (d *Dispatcher) Enqueue(e Event) bool {
	if !valid(e) {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.queue == nil || d.closed {
		return false
	}
	select {
	case d.queue <- e:
		return true
	default:
		return false
	}
}

// Close cancels the current request and discards unsent notifications.
func (d *Dispatcher) Close() {
	d.mu.Lock()
	if d.queue == nil {
		d.mu.Unlock()
		return
	}
	if !d.closed {
		d.closed = true
		d.cancel()
		close(d.queue)
	}
	done := d.done
	d.mu.Unlock()
	<-done
}

func valid(e Event) bool {
	switch e.Kind {
	case WaitingPermission, NeedsPermission, Completed, Error:
	default:
		return false
	}
	if !threadIDPattern.MatchString(e.ThreadID) || !name(e.Provider, false) || !name(e.Project, true) {
		return false
	}
	return e.Kind != WaitingPermission || (name(e.TurnID, false) && name(e.RequestID, false))
}

func name(s string, optional bool) bool {
	if len(s) == 0 {
		return optional
	}
	if len(s) > 128 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func (d *Dispatcher) run(ctx context.Context) {
	defer close(d.done)
	for e := range d.queue {
		if ctx.Err() != nil {
			return
		}
		sendCtx := ctx
		var cancel context.CancelFunc
		var unregister func() bool
		if e.Kind == WaitingPermission {
			keyData, _ := json.Marshal([]string{e.ThreadID, e.TurnID, e.RequestID})
			sum := sha256.Sum256(keyData)
			key := hex.EncodeToString(sum[:])
			if d.seen[key] {
				continue
			}
			d.seen[key] = true
			if err := d.save(); err != nil {
				delete(d.seen, key)
				continue
			}
			if e.Pending != nil && !e.Pending() {
				continue
			}
			if e.Start != nil {
				ownerCtx, ok := e.Start()
				if !ok || ownerCtx == nil {
					continue
				}
				sendCtx, cancel = context.WithCancel(ownerCtx)
				unregister = context.AfterFunc(ctx, cancel)
				if ctx.Err() != nil {
					cancel()
				}
			}
		}
		d.send(sendCtx, e)
		if unregister != nil {
			unregister()
		}
		if cancel != nil {
			cancel()
		}
	}
}

// save records before sending: a crash or failed delivery may lose this alert,
// but replay cannot send the same pending permission twice.
func (d *Dispatcher) save() error {
	if err := os.MkdirAll(filepath.Dir(d.cachePath), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(d.seen)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(d.cachePath), ".notify-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), d.cachePath)
}

func (d *Dispatcher) send(ctx context.Context, e Event) {
	titles := map[Kind]string{WaitingPermission: "Permission requested", NeedsPermission: "Ended: permission needed", Completed: "Completed", Error: "Error"}
	message := e.Provider
	if e.Project != "" {
		message += " / " + e.Project
	}
	message += " / " + e.ThreadID
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint, bytes.NewBufferString(message))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("Title", titles[e.Kind])
	req.Header.Set("Tags", string(e.Kind))
	req.Header.Set("Click", "shiori://thread/"+e.ThreadID)
	resp, err := d.client.Do(req)
	if err == nil {
		resp.Body.Close()
	}
}
