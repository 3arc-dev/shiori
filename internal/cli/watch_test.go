package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func watchServer(t *testing.T, override socketapi.Handler) *state.Store {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "watch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("SHIORI_STATE_DIR", root)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	c := commandLine{store: store}
	warn := func(err error) { t.Error(err) }
	if c.readMethods(nil, warn)["events.watch"] != nil {
		t.Fatal("watch exposed in shared methods")
	}
	methods := c.namedMethods(nil, warn)
	if override != nil {
		methods["events.watch"] = override
	}
	listener, cleanup, err := socketapi.Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- socketapi.ServeNamed(ctx, listener, methods, wire.ReadSocket) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		cleanup()
	})
	return store
}

func TestWatchSnapshot(t *testing.T) {
	watchServer(t, nil)
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"watch", "--timeout", "0"}, nil, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var result state.WatchResult
	if json.Unmarshal(out.Bytes(), &result) != nil || result.Cursor == "" || result.Events == nil || len(result.Events) != 0 {
		t.Fatal(out.String())
	}
	for _, args := range [][]string{{"--timeout=91s"}, {"--session=short"}, {"--types=unknown"}, {"--since=!"}} {
		var rpc *socketapi.Error
		err := Run(t.Context(), append([]string{"watch", "--timeout=0"}, args...), nil, io.Discard, io.Discard)
		if !errors.As(err, &rpc) || rpc.Code != "invalid_params" {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestWatchExpired(t *testing.T) {
	watchServer(t, handle(func(_ context.Context, q state.WatchQuery) (any, error) {
		if q.Timeout != 50*time.Second || q.Since != "old" || q.Project != "demo" || q.Session != "id" || len(q.Types) != 2 || q.Types[0] != "permission" || q.Types[1] != "turn_failed" {
			t.Errorf("query: %+v", q)
		}
		return nil, state.ErrCursorExpired
	}))
	var out bytes.Buffer
	err := Run(t.Context(), []string{"watch", "--since=old", "--project", "demo", "--session=id", "--types=permission,turn_failed"}, nil, &out, io.Discard)
	if err == nil || out.String() != "{\"error\":\"cursor_expired\"}\n" {
		t.Fatalf("%v %q", err, out.String())
	}
}

func TestWaitPermission(t *testing.T) {
	var out bytes.Buffer
	c := commandLine{ctx: t.Context(), out: &out, stderr: io.Discard}
	thread := domain.Thread{ID: "test", Status: "waiting_permission"}
	for _, early := range []bool{false, true} {
		opts := options{flags: map[string]bool{"json": true, "return-on-permission": early}, values: map[string][]string{"timeout": {"0.01"}}}
		err := c.wait(thread.ID, opts, nil, &thread)
		if early {
			var got domain.Thread
			if !errors.Is(err, ErrWaitingPermission) || json.Unmarshal(out.Bytes(), &got) != nil || got.Status != thread.Status {
				t.Fatalf("%v %s", err, out.String())
			}
		} else if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatal(err)
		}
	}
}

func TestWaitRunningToPermission(t *testing.T) {
	c := commandLine{ctx: t.Context(), out: io.Discard, stderr: io.Discard}
	thread := domain.Thread{ID: "test", Status: "running"}
	opts := options{flags: map[string]bool{"return-on-permission": true}, values: map[string][]string{"timeout": {"5"}}}
	err := c.wait(thread.ID, opts, func() error { thread.Status = "waiting_permission"; return nil }, &thread)
	if !errors.Is(err, ErrWaitingPermission) {
		t.Fatal(err)
	}
}

func TestWatchReplyWire(t *testing.T) {
	store := watchServer(t, nil)
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"watch", "--timeout=0"}, nil, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var result state.WatchResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	const link = "https://github.com/example/repo/pull/7"
	prefix := strings.Repeat("栞", 1365)
	id := syncSession(t, store, prefix+"栞 "+link)
	out.Reset()
	if err := Run(t.Context(), []string{"watch", "--timeout=0", "--since", result.Cursor, "--session", "#:" + id[:8], "--include-result"}, nil, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(out.Bytes(), &result) != nil || len(result.Events) != 1 {
		t.Fatal(out.String())
	}
	reply := result.Events[0].WatchReply
	if reply == nil || reply.ShortID == "" || reply.FinalText != prefix || !reply.Truncated || len(reply.PRURLs) != 1 || reply.PRURLs[0] != link {
		t.Fatal(out.String())
	}
}

func TestWatchResultWirePresence(t *testing.T) {
	watchServer(t, handle(func(_ context.Context, q state.WatchQuery) (any, error) {
		event := state.WatchEvent{Type: "turn_completed"}
		if q.IncludeResult {
			event.WatchReply = &state.WatchReply{ShortID: "ab", PRURLs: []string{}}
		}
		return state.WatchResult{Events: []state.WatchEvent{event}}, nil
	}))
	for _, include := range []bool{true, false} {
		var out bytes.Buffer
		args := []string{"watch", "--timeout=0"}
		if include {
			args = append(args, "--include-result")
		}
		if err := Run(t.Context(), args, nil, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{`"shortId":"ab"`, `"truncated":false`, `"finalText":""`, `"prUrls":[]`} {
			if strings.Contains(out.String(), field) != include {
				t.Fatal(out.String())
			}
		}
	}
}
