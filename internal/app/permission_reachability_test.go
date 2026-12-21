package app

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPermissionReachability(t *testing.T) {
	root, err := os.MkdirTemp(".", "probe-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		if got := PermissionReachability(root, "thread-1"); got != want {
			t.Fatalf("reachability = %q, want %q", got, want)
		}
	}
	stop, err := StartPermissionSocket(t.Context(), root, "thread-1", "turn-1", func(context.Context, string, string, string) error {
		t.Error("probe submitted an answer")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer stop()
		check("reachable")
	}()
	check("unreachable")
	path, err := permissionSocketPath(root, "thread-1")
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	check("unknown")
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	// Close after the HTTP/2 preface without sending a response.
	const http2Preface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
	preface := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			preface <- ""
			return
		}
		defer conn.Close()
		buf := make([]byte, len(http2Preface))
		n, _ := io.ReadFull(conn, buf)
		preface <- string(buf[:n])
	}()
	check("unreachable")
	select {
	case got := <-preface:
		if got != http2Preface {
			t.Fatalf("unexpected preface %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("missing HTTP/2 preface")
	}
	// A connected socket with no HTTP/2 response must also time out.
	start := time.Now()
	check("unreachable")
	if time.Since(start) > time.Second {
		t.Error("probe exceeded one second")
	}
}
