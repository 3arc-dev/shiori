package socketapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func Lock(root string) (*os.File, error) {
	path := filepath.Join(root, "local", "locks", "serve.lock")
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil || !owned(info, 0600) || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, errors.New("Invalid serve.lock file type, owner, or permissions")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("Could not acquire serve.lock. Stop the running shiori serve process or UI: %w", err)
	}
	return file, nil
}

func owned(info os.FileInfo, mode os.FileMode) bool {
	if info == nil {
		return false
	}
	return ownedUID(info) && info.Mode().Perm() == mode
}

func ownedUID(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid()
}

func Listen(root string) (*net.UnixListener, func(), error) {
	return listen(root, "shiori.sock")
}

// ListenUI creates a same-UID local UI endpoint with the same protections as
// the read-only endpoint. Its method table must be supplied separately.
func ListenUI(root string) (*net.UnixListener, func(), error) {
	return listen(root, "ui.sock")
}

func listen(root, name string) (*net.UnixListener, func(), error) {
	dir := filepath.Join(root, "local", "run")
	path := filepath.Join(dir, name)
	if len(path) >= len(unix.RawSockaddrUnix{}.Path) {
		return nil, nil, errors.New("The Unix socket path is too long. Set SHIORI_STATE_DIR to a shorter path")
	}
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !owned(info, 0700) || !info.IsDir() {
		return nil, nil, errors.New("The socket's parent directory must be owned by the current user and have mode 0700")
	}
	old, err := os.Lstat(path)
	if err == nil {
		if !ownedUID(old) || old.Mode()&os.ModeSocket == 0 {
			return nil, nil, errors.New("Invalid type or owner for the existing socket")
		}
		conn, dialErr := net.DialTimeout("unix", path, time.Second)
		if dialErr == nil {
			_ = conn.Close()
			return nil, nil, errors.New("The socket is already listening")
		}
		if !errors.Is(dialErr, unix.ECONNREFUSED) {
			return nil, nil, fmt.Errorf("Could not confirm that the existing socket is stale: %w", dialErr)
		}
		now, err := os.Lstat(path)
		if err != nil || !os.SameFile(old, now) {
			return nil, nil, errors.New("The socket changed during the connection check")
		}
		if err := os.Remove(path); err != nil {
			return nil, nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, nil, err
	}
	listener.SetUnlinkOnClose(false)
	created, err := os.Lstat(path)
	cleanup := func() {
		_ = listener.Close()
		if current, err := os.Lstat(path); err == nil && created != nil && os.SameFile(created, current) {
			_ = os.Remove(path)
		}
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		cleanup()
		return nil, nil, err
	}
	return listener, cleanup, nil
}

func ServeNamed(ctx context.Context, listener *net.UnixListener, methods Methods) error {
	ctx, cancel := context.WithCancel(ctx)
	var clients sync.WaitGroup
	defer func() {
		cancel()
		clients.Wait()
	}()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if err := verifyPeer(conn, os.Getuid(), false); err != nil {
			_ = conn.Close()
			continue
		}
		clients.Add(1)
		go func() {
			defer clients.Done()
			serveConnection(ctx, conn, methods, nil)
		}()
	}
}

// Inherited accepts only a connected, unnamed Unix stream on the passed FD.
// FileConn duplicates the descriptor so the original is closed immediately.
func Inherited(file *os.File) (*net.UnixConn, error) {
	conn, err := net.FileConn(file)
	_ = file.Close()
	if err != nil {
		return nil, fmt.Errorf("The UI requires a socket pair on standard input: %w", err)
	}
	stream, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("Standard input is not a Unix socket")
	}
	if err := verifyPeer(stream, os.Getuid(), true); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return stream, nil
}

func ServeUI(ctx context.Context, conn *net.UnixConn, methods Methods, disconnect context.CancelFunc) {
	serveConnection(ctx, conn, methods, disconnect)
}

func VerifyPeerUID(fd int, expectedUID int) error {
	uid, err := peerUID(fd)
	if err != nil {
		return fmt.Errorf("Could not verify peer credentials: %w", err)
	}
	if uid != expectedUID {
		return errors.New("Peer UID does not match")
	}
	return nil
}

func verifyPeer(conn *net.UnixConn, expectedUID int, unnamed bool) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var verifyErr error
	if err := raw.Control(func(fd uintptr) {
		uid, err := peerUID(int(fd))
		if err != nil {
			verifyErr = fmt.Errorf("Could not verify peer credentials: %w", err)
			return
		}
		if uid != expectedUID {
			verifyErr = errors.New("Peer UID does not match")
			return
		}
		if unnamed {
			kind, kindErr := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_TYPE)
			if kindErr != nil || kind != unix.SOCK_STREAM || !unnamedEnds(int(fd)) {
				verifyErr = errors.New("The UI connection requires an unnamed Unix stream socket")
			}
		}
	}); err != nil {
		return err
	}
	return verifyErr
}

// Notify asks a running UI core to refresh after an external store write.
// A missing, stale, or read-only serve socket must not affect the CLI operation.
func Notify(root string) {
	notify(root, "ui.notify", nil, 100*time.Millisecond)
}

// NotifySubagentQueue asks the UI to handle a queued result when it owns the
// execution environment. False lets a CLI caller use its background worker.
func NotifySubagentQueue(root, parentID string) bool {
	params, _ := json.Marshal(parentID)
	// Resuming the queue may wait for the store lock and persist a new turn.
	// Keep the ordinary refresh notification short, but allow this request to
	// finish before deciding that a separate worker must take over.
	return notify(root, "ui.notifySubagentQueue", params, 30*time.Second)
}

func notify(root, method string, params json.RawMessage, timeout time.Duration) bool {
	conn, err := net.DialTimeout("unix", filepath.Join(root, "local", "run", "shiori.sock"), 100*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	if err := verifyPeer(conn.(*net.UnixConn), os.Getuid(), false); err != nil {
		return false
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	body, err := json.Marshal(request{Version: Version, ID: json.RawMessage("1"), Method: method, Params: params})
	if err != nil || writeFrame(conn, body) != nil {
		return false
	}
	data, err := readFrame(conn, RequestLimit)
	var reply response
	return err == nil && json.Unmarshal(data, &reply) == nil &&
		reply.Version == Version && string(reply.ID) == "1" && reply.Error == nil
}
