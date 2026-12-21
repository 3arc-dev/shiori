package socketapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/wire"
	"golang.org/x/sys/unix"
)

func TestSocketpairCredentialsAndInheritedStream(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	left := os.NewFile(uintptr(fds[0]), "UI")
	right := os.NewFile(uintptr(fds[1]), "core")
	defer left.Close()
	defer right.Close()
	for _, fd := range fds {
		uid, err := peerUID(fd)
		if err != nil || uid != os.Getuid() {
			t.Fatalf("fd %d: peer UID %d, want %d: %v", fd, uid, os.Getuid(), err)
		}
		if VerifyPeerUID(fd, os.Getuid()+1) == nil {
			t.Fatal("accepted a different peer UID")
		}
		t.Logf("%s fd %d: kernel peer UID %d matches local UID", runtime.GOOS, fd, uid)
	}
	conn, err := Inherited(right)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := left.Write([]byte("UI")); err != nil {
		t.Fatal(err)
	}
	var buf [2]byte
	if _, err := conn.Read(buf[:]); err != nil || string(buf[:]) != "UI" {
		t.Fatalf("inherited socket did not receive data: %q, %v", buf, err)
	}
}

func TestSubagentQueueNotificationAllowsSlowResume(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-notify-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	listener, cleanup, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = ServeNamed(ctx, listener, Methods{
			"threads.stop": func(context.Context, json.RawMessage) (any, *Error) {
				t.Error("notification socket exposed a UI mutation")
				return struct{}{}, nil
			},
			"ui.notifySubagentQueue": func(_ context.Context, raw json.RawMessage) (any, *Error) {
				if string(raw) != `"parent"` {
					t.Errorf("unexpected parent ID: %s", raw)
				}
				time.Sleep(250 * time.Millisecond)
				return struct{}{}, nil
			},
		}, wire.ReadSocket|wire.Notifications)
	}()
	defer func() { cancel(); listener.Close(); <-done }()
	if notify(root, "threads.stop", map[string]string{"id": "session"}, 5*time.Second) {
		t.Fatal("notification socket accepted a UI mutation")
	}
	if !NotifySubagentQueue(root, "parent") {
		t.Fatal("slow resume was mistaken for an absent UI")
	}
}

func TestNamedSocketSecurity(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-socket-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.MkdirAll(filepath.Join(root, "local", "locks"), 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := Lock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if second, err := Lock(root); err == nil {
		_ = second.Close()
		t.Fatal("second serve lock unexpectedly succeeded")
	}
	dir := filepath.Join(root, "local", "run")
	path := filepath.Join(dir, "shiori.sock")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Listen(root); err == nil {
		t.Fatal("accepted nonprivate socket directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing"), path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Listen(root); err == nil {
		t.Fatal("accepted symlink")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	listener, cleanup, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	info, err := os.Lstat(path)
	if err != nil || !owned(info, 0600) || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("bad socket mode: %v %v", info, err)
	}
	if _, _, err := Listen(root); err == nil {
		t.Fatal("removed live socket")
	}
	client, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if err := verifyPeer(server, os.Getuid(), false); err != nil {
		t.Fatal(err)
	}
	if err := verifyPeer(server, os.Getuid()+1, false); err == nil {
		t.Fatal("accepted a peer with a different UID")
	}
	if err := verifyPeer(server, os.Getuid(), true); err == nil {
		t.Fatal("accepted named connection as a UI socketpair")
	}
	cleanup()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("socket remained after shutdown: %v", err)
	}
	if _, _, err := Listen(strings.Repeat("a", 100)); err == nil || !strings.Contains(err.Error(), "SHIORI_STATE_DIR") {
		t.Fatalf("missing long path guidance: %v", err)
	}
}

func TestUIListenerUsesPrivateIndependentSocket(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-ui-socket-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	read, cleanRead, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanRead()
	ui, cleanUI, err := ListenUI(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanUI()
	if read.Addr().String() == ui.Addr().String() {
		t.Fatal("socket paths are identical")
	}
	path := filepath.Join(root, "local", "run", "ui.sock")
	info, err := os.Lstat(path)
	if err != nil || !owned(info, 0600) || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("bad UI socket: %v %v", info, err)
	}
	if err := os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	if client, err := DialUI(t.Context(), root); err == nil {
		client.Close()
		t.Fatal("dialed a group-accessible UI socket")
	}
}

func TestRequestsDoNotBlockControl(t *testing.T) {
	for _, name := range []string{"ui.waitChanges", "providers.diagnostics"} {
		t.Run(name, func(t *testing.T) { testControlCapacity(t, name) })
	}
}

func testControlCapacity(t *testing.T, name string) {
	client, server := uiSocketPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered := make(chan struct{}, 32)
	methods := Methods{
		name: func(ctx context.Context, _ json.RawMessage) (any, *Error) {
			entered <- struct{}{}
			<-ctx.Done()
			return map[string]any{"daemonInstanceId": "test", "generation": uint64(1)}, nil
		},
		"threads.stop": func(context.Context, json.RawMessage) (any, *Error) {
			return map[string]string{"id": "session"}, nil
		},
	}
	go ServeUI(ctx, server, methods, nil)
	done := make(chan error, 32)
	run := func() error {
		if name == "ui.waitChanges" {
			return client.Watch(ctx, func(string, uint64) {})
		}
		return client.Call(ctx, name, nil, nil)
	}
	for range 32 {
		go func() { done <- run() }()
	}
	for range 32 {
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("watch returned early: %v", err)
		case <-ctx.Done():
			t.Fatal("watch handler did not start")
		}
	}
	if err, ok := run().(*Error); !ok || err.Code != "capacity" {
		t.Fatalf("request over capacity: %v", err)
	}
	var reply struct{ ID string }
	if err := client.Call(ctx, "threads.stop", map[string]string{"id": "session"}, &reply); err != nil || reply.ID != "session" {
		t.Fatalf("stop: %+v, %v", reply, err)
	}
	cancel()
	for range 32 {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("watch did not stop")
		}
	}
}

func TestUIDisconnectCancelsAndJoinsHandlers(t *testing.T) {
	client, server := uiSocketPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	disconnected := make(chan struct{})
	canceled := make(chan struct{})
	hold, release := context.WithCancel(ctx)
	defer release()
	done := make(chan struct{})
	waiting := make(chan struct{})
	first := true
	methods := Methods{
		"ui.waitChanges": func(ctx context.Context, _ json.RawMessage) (any, *Error) {
			if first {
				first = false
			} else {
				close(waiting)
				<-ctx.Done()
				close(canceled)
				<-hold.Done()
			}
			return map[string]any{"daemonInstanceId": "test", "generation": uint64(1)}, nil
		},
	}
	go func() {
		ServeUI(ctx, server, methods, func() { close(disconnected) })
		close(done)
	}()
	observed := make(chan bool, 1)
	go func() {
		_ = client.Watch(ctx, func(instance string, generation uint64) {
			observed <- instance == "test" && generation == 1
		})
	}()
	select {
	case ok := <-observed:
		if !ok {
			t.Error("unexpected initial change")
		}
	case <-ctx.Done():
		t.Fatal("missing initial change")
	}
	select {
	case <-waiting:
	case <-ctx.Done():
		t.Fatal("watch did not wait for the next change")
	}
	client.Close()
	for _, signal := range []chan struct{}{disconnected, canceled} {
		select {
		case <-signal:
		case <-ctx.Done():
			t.Fatal("disconnect did not cancel the UI and watch")
		}
	}
	select {
	case <-done:
		t.Fatal("ServeUI returned before its handler exited")
	default:
	}
	release()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("ServeUI did not return after disconnect")
	}
}

func TestRejectJSONAndUnknownRequests(t *testing.T) {
	route := wire.ByName("threads.stop")
	mux := NewMux(wire.UI, Methods{route.Name: func(context.Context, json.RawMessage) (any, *Error) { t.Fatal("unexpected dispatch"); return nil, nil }}, ResponseLimit)
	for _, tc := range []struct {
		path, codec, body string
		status            int
	}{
		{route.Procedure, "application/json", `{"unknown":true}`, http.StatusUnsupportedMediaType},
		{route.Procedure, "application/proto", "\xf8\x07\x01", http.StatusBadRequest},
		{strings.TrimSuffix(route.Procedure, "Stop") + "Unknown", "application/proto", "", http.StatusNotImplemented},
	} {
		r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.codec)
		r.Header.Set("Connect-Protocol-Version", "1")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s %s status=%d, %s", tc.path, tc.codec, w.Code, w.Body.String())
		}
	}
}

func TestWatchDisconnectCancelsRPC(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "watch-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	listener, cleanup, err := Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, stopped := make(chan struct{}), make(chan struct{})
	go ServeNamed(ctx, listener, Methods{"events.watch": func(ctx context.Context, _ json.RawMessage) (any, *Error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return nil, nil
	}}, wire.ReadSocket)
	client, err := DialNamed(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	go client.Call(ctx, "events.watch", nil, nil)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	client.Close()
	select {
	case <-stopped:
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
