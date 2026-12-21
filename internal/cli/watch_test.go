package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func watchServer(t *testing.T, override socketapi.Handler) {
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
