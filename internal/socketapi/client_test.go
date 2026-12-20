package socketapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/wire"
	"golang.org/x/sys/unix"
)

func uiSocketPair(t *testing.T) (*Client, *net.UnixConn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	left := os.NewFile(uintptr(fds[0]), "client")
	defer left.Close()
	right := os.NewFile(uintptr(fds[1]), "server")
	server, err := Inherited(right)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	conn, err := net.FileConn(left)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(conn)
	t.Cleanup(func() { client.Close() })
	return client, server
}

func TestNamedClientConcurrentCallsAndCancellation(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-client-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	listener, cleanup, err := ListenUI(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	entered := make(chan struct{})
	canceled := make(chan struct{})
	methods := Methods{
		"app.status": func(ctx context.Context, _ json.RawMessage) (any, *Error) {
			close(entered)
			<-ctx.Done()
			close(canceled)
			return struct{}{}, nil
		},
		"threads.stop": func(context.Context, json.RawMessage) (any, *Error) {
			return map[string]string{"id": "session"}, nil
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- ServeNamed(ctx, listener, methods, wire.UI|wire.Daemon) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	client, err := DialUI(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	callCtx, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	result := make(chan error, 1)
	go func() { result <- client.Call(callCtx, "app.status", nil, nil) }()
	select {
	case <-entered:
	case err := <-result:
		t.Fatalf("status returned early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stop := func() {
		t.Helper()
		var reply struct{ ID string }
		params := map[string]string{"id": "session", "turnId": "turn"}
		if err := client.Call(ctx, "threads.stop", params, &reply); err != nil || reply.ID != "session" {
			t.Fatalf("stop: %+v, %v", reply, err)
		}
	}
	stop()
	cancelCall()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled status: %v", err)
	}
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("server did not cancel the request")
	}
	stop()
}

func TestClientDisconnectFailsAllCalls(t *testing.T) {
	client, server := uiSocketPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered := make(chan struct{}, 2)
	methods := Methods{
		"threads.stop": func(ctx context.Context, _ json.RawMessage) (any, *Error) {
			entered <- struct{}{}
			<-ctx.Done()
			return struct{}{}, nil
		},
	}
	go ServeUI(ctx, server, methods, nil)
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- client.Call(ctx, "threads.stop", map[string]string{"id": "session"}, nil) }()
	}
	for range 2 {
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("stop returned early: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	server.Close()
	for range 2 {
		if err := <-done; err == nil || ctx.Err() != nil {
			t.Fatalf("pending call: %v", err)
		}
	}
	if err := client.Call(ctx, "threads.stop", map[string]string{"id": "session"}, nil); err == nil || ctx.Err() != nil {
		t.Fatalf("call after disconnect: %v", err)
	}
}

func TestClientCancelBlockedPreface(t *testing.T) {
	left, right := net.Pipe()
	defer right.Close()
	client := NewClient(left)
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Call(ctx, "app.status", nil, nil) }()
	if err := right.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var prefix [4]byte
	if _, err := io.ReadFull(right, prefix[:]); err != nil || string(prefix[:]) != "PRI " {
		t.Fatalf("expected the HTTP/2 preface: %q, %v", prefix, err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("call did not stop during setup")
	}
}
