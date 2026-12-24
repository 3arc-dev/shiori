package socketclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/cli"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/socketclient"
	"github.com/3arc-dev/shiori/internal/wire"
)

// Exercise the real CLI entry point on a connected stdin without installing it.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "_serve-ui" && os.Getenv("SHIORI_TEST_CORE") == "1" {
		if err := cli.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "shiori-desktop-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("SHIORI_STATE_DIR", root)
	t.Setenv("HOME", t.TempDir())
	return root
}

func TestOpenInheritedCore(t *testing.T) {
	root := testRoot(t)
	t.Setenv("SHIORI_TEST_CORE", "1")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	startup, stop := context.WithCancel(ctx)
	c, err := socketclient.Open(startup, binary)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var status struct{ StateRoot string }
	if err := c.Call(ctx, "app.status", nil, &status); err != nil || status.StateRoot != root || c.Daemon() {
		t.Fatalf("unexpected core status %+v: %v", status, err)
	}
	if err := c.Call(ctx, "threads.list", nil, nil); err != nil {
		t.Fatal(err)
	}
	if second, err := socketclient.Open(ctx, binary); err == nil {
		second.Close()
		t.Fatal("second core acquired serve.lock")
	} else if !strings.Contains(err.Error(), "daemon.enabled") {
		t.Fatalf("missing guidance for a busy state directory: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	lock, err := socketapi.Lock(root)
	if err != nil {
		t.Fatalf("child still owns serve.lock: %v", err)
	}
	lock.Close()
}

func writeFile(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

func daemonFixture(t *testing.T) (string, string) {
	t.Helper()
	root := testRoot(t)
	if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "local/config.json"), `{"daemon":{"enabled":true}}`, 0600)
	binary := filepath.Join(root, "shiori")
	writeFile(t, binary, `#!/bin/sh
set -eu
cd "$SHIORI_STATE_DIR"
case "$*" in
  --version) echo test ;;
  "daemon start") echo start >> launches; mv local/run/ready.sock local/run/ui.sock ;;
  *) echo "$*" >> launches; exit 1 ;;
esac
`, 0700)
	return root, binary
}

func serveStatus(t *testing.T, root string, status map[string]any) string {
	t.Helper()
	listener, cleanup, err := socketapi.ListenUI(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- socketapi.ServeNamed(ctx, listener, socketapi.Methods{
			"app.status": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
				return status, nil
			},
		}, wire.UI|wire.Daemon)
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		cleanup()
	})
	return filepath.Join(root, "local/run/ui.sock")
}

func TestDaemonAutoStart(t *testing.T) {
	root, binary := daemonFixture(t)
	path := serveStatus(t, root, map[string]any{
		"stateRoot": root, "daemonInstanceId": "instance", "version": "older",
		"capabilities": []string{"daemon", "draft-generation", "stop-turn"},
	})
	// Make the listener reachable only after the simulated service start.
	if err := os.Rename(path, filepath.Join(root, "local/run/ready.sock")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := socketclient.Open(ctx, binary)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !c.Daemon() {
		t.Fatal("expected daemon connection")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := socketclient.Open(ctx, binary)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	if data, err := os.ReadFile(filepath.Join(root, "launches")); err != nil || string(data) != "start\n" {
		t.Fatalf("unexpected launches: %q, %v", data, err)
	}
}

func TestRejectUnsafeOrIncompatibleDaemonWithoutFallback(t *testing.T) {
	for _, kind := range []string{"root", "instance", "capabilities", "directory", "socket", "symlink", "config"} {
		t.Run(kind, func(t *testing.T) {
			root, binary := daemonFixture(t)
			status := map[string]any{
				"stateRoot": root, "daemonInstanceId": "instance", "version": "test",
				"capabilities": []string{"daemon", "draft-generation", "stop-turn"},
			}
			switch kind {
			case "root":
				status["stateRoot"] = root + "/other"
			case "instance":
				delete(status, "daemonInstanceId")
			case "capabilities":
				status["capabilities"] = []string{"daemon", "draft-generation"}
			case "config":
				writeFile(t, filepath.Join(root, "local/config.json"), `{"daemon":{"enabled":null}}`, 0600)
			}
			path := serveStatus(t, root, status)
			var err error
			switch kind {
			case "directory":
				err = os.Chmod(filepath.Dir(path), 0755)
			case "socket":
				err = os.Chmod(path, 0666)
			case "symlink":
				if err = os.Rename(path, path+".other"); err == nil {
					err = os.Symlink(path+".other", path)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if c, err := socketclient.Open(ctx, binary); err == nil {
				c.Close()
				t.Fatal("unexpectedly opened a client")
			} else if ctx.Err() != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, "launches")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected daemon start or socketpair fallback")
			}
		})
	}
}

func TestOpenStartupDeadline(t *testing.T) {
	root, binary := daemonFixture(t)
	if _, err := socketclient.Open(t.Context(), "shiori"); err == nil {
		t.Fatal("accepted a relative binary path")
	}
	// No listener is staged, so the simulated start fails. The outer deadline
	// must also interrupt the grace period for a concurrent launcher.
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if c, err := socketclient.Open(ctx, binary); !errors.Is(err, context.DeadlineExceeded) {
		if c != nil {
			c.Close()
		}
		t.Fatalf("expected startup deadline, got %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "launches")); err != nil || string(data) != "start\n" {
		t.Fatalf("unexpected launches: %q, %v", data, err)
	}
}
