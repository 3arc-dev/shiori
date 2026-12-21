package socketapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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
			"ui.notifySubagentQueue": func(_ context.Context, _ json.RawMessage) (any, *Error) {
				time.Sleep(250 * time.Millisecond)
				return struct{}{}, nil
			},
		})
	}()
	defer func() { cancel(); listener.Close(); <-done }()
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

func TestFrameLimits(t *testing.T) {
	var buf bytes.Buffer
	if err := writeFrame(&buf, bytes.Repeat([]byte(" "), RequestLimit)); err != nil {
		t.Fatal(err)
	}
	if b, err := readFrame(&buf, RequestLimit); err != nil || len(b) != RequestLimit {
		t.Fatalf("rejected exact request limit: %d %v", len(b), err)
	}
	for _, size := range []uint32{0, RequestLimit + 1, 8} {
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], size)
		if _, err := readFrame(bytes.NewReader(header[:]), RequestLimit); err == nil {
			t.Errorf("accepted invalid/truncated frame of length %d", size)
		}
	}
}

func TestOversizeResponseReturnsSmallCorrelatedError(t *testing.T) {
	id := json.RawMessage(`"detail-42"`)
	overhead := len(encodeResponse(id, "", nil))
	body := encodeResponse(id, strings.Repeat("a", ResponseLimit-overhead), nil)
	if len(body) != ResponseLimit {
		t.Fatalf("exact response limit length = %d", len(body))
	}
	body = encodeResponse(id, strings.Repeat("a", ResponseLimit-overhead+1), nil)
	var reply response
	if err := json.Unmarshal(body, &reply); err != nil || len(body) > 1024 || string(reply.ID) != string(id) ||
		reply.Error == nil || reply.Error.Code != "response_too_large" || reply.Result != nil {
		t.Fatalf("invalid oversized response of length %d: %+v (%v)", len(body), reply.Error, err)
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
	info, err := os.Lstat(filepath.Join(root, "local", "run", "ui.sock"))
	if err != nil || !owned(info, 0600) || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("bad UI socket: %v %v", info, err)
	}
}

func TestWaitRequestsDoNotBlockControl(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	clientFile := os.NewFile(uintptr(fds[0]), "client")
	serverFile := os.NewFile(uintptr(fds[1]), "server")
	defer clientFile.Close()
	server, err := Inherited(serverFile)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 32)
	release := make(chan struct{})
	methods := Methods{
		"ui.waitChanges": func(ctx context.Context, _ json.RawMessage) (any, *Error) {
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil, nil
		},
		"threads.stop": func(context.Context, json.RawMessage) (any, *Error) { return "stopped", nil },
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ServeUI(ctx, server, methods, nil)
	for i := 0; i < 32; i++ {
		if err := writeFrame(clientFile, []byte(`{"v":1,"id":1,"method":"ui.waitChanges"}`)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 32; i++ {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("wait handler did not start")
		}
	}
	if err := writeFrame(clientFile, []byte(`{"v":1,"id":2,"method":"threads.stop"}`)); err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(int(clientFile.Fd()), false); err != nil {
		t.Fatal(err)
	}
	conn, err := net.FileConn(clientFile)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	body, err := readFrame(conn, ResponseLimit)
	if err != nil {
		t.Fatal(err)
	}
	var reply response
	if err := json.Unmarshal(body, &reply); err != nil || string(reply.ID) != "2" || reply.Error != nil {
		t.Fatalf("control response: %s %v", body, err)
	}
	close(release)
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
	}})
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
