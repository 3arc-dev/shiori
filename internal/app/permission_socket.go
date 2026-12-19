package app

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"golang.org/x/sys/unix"
)

type permissionSocketParams struct {
	ThreadID  string `json:"threadId"`
	TurnID    string `json:"turnId"`
	RequestID string `json:"requestId"`
	OptionID  string `json:"optionId"`
}

func permissionSocketPath(root, threadID string) (string, error) {
	if !domain.ValidID(threadID) {
		return "", domain.ErrInvalid
	}
	path := filepath.Join(root, "local", "run", threadID+".sock")
	if len(path) >= len(unix.RawSockaddrUnix{}.Path) {
		return "", errors.New("Approval socket path is too long. Set SHIORI_STATE_DIR to a shorter path")
	}
	return path, nil
}

// steerSocketPath keeps the control socket shorter than the existing approval
// socket path; the handler still validates the full thread, run, and turn IDs.
func steerSocketPath(root, threadID string) (string, error) {
	if !domain.ValidID(threadID) {
		return "", domain.ErrInvalid
	}
	sum := sha256.Sum256([]byte(threadID))
	return permissionSocketPath(root, fmt.Sprintf("s-%x", sum[:8]))
}

func validOwned(info os.FileInfo, mode os.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid() && info.Mode().Perm() == mode
}

// StartPermissionSocket receives answers only for this live thread and turn.
// answer must validate that the request and option are still pending.
func StartPermissionSocket(ctx context.Context, root, threadID, turnID string, answer func(context.Context, string, string) error) (func(), error) {
	path, err := permissionSocketPath(root, threadID)
	if err != nil {
		return nil, err
	}
	if !domain.ValidID(turnID) || answer == nil {
		return nil, domain.ErrInvalid
	}
	methods := socketapi.Methods{"permission.answer": func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
		var p permissionSocketParams
		if err := json.Unmarshal(raw, &p); err != nil || p.ThreadID != threadID || p.TurnID != turnID || p.RequestID == "" || len(p.RequestID) > 256 || p.OptionID == "" || len(p.OptionID) > 256 {
			return nil, &socketapi.Error{Code: "invalid_params", Message: "Invalid permission option"}
		}
		if err := answer(ctx, p.RequestID, p.OptionID); err != nil {
			code := "internal"
			if errors.Is(err, domain.ErrConflict) {
				code = "conflict"
			}
			return nil, &socketapi.Error{Code: code, Message: err.Error()}
		}
		return struct{}{}, nil
	}}
	return startRunSocket(ctx, path, methods)
}

// startRunSocket shares the ownership and stale-socket checks used by approval
// and worker control, without exposing either method on the public socket.
func startRunSocket(ctx context.Context, path string, methods socketapi.Methods) (func(), error) {
	dir := filepath.Dir(path)
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !validOwned(info, 0700) {
		return nil, errors.New("Invalid approval socket parent directory")
	}
	if old, err := os.Lstat(path); err == nil {
		if old.Mode()&os.ModeSocket == 0 || !validOwned(old, 0600) {
			return nil, errors.New("Invalid existing approval socket")
		}
		conn, dialErr := net.DialTimeout("unix", path, time.Second)
		if dialErr == nil {
			conn.Close()
			return nil, errors.New("Approval socket is already in use")
		}
		if !errors.Is(dialErr, unix.ECONNREFUSED) {
			return nil, dialErr
		}
		current, statErr := os.Lstat(path)
		if statErr != nil || !os.SameFile(old, current) {
			return nil, errors.New("Approval socket changed")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	created, err := os.Lstat(path)
	if err != nil {
		listener.Close()
		return nil, err
	}
	cleanup := func() {
		listener.Close()
		if current, e := os.Lstat(path); e == nil && os.SameFile(created, current) {
			os.Remove(path)
		}
	}
	if err := os.Chmod(path, 0600); err != nil {
		cleanup()
		return nil, err
	}
	serverCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = socketapi.ServeNamed(serverCtx, listener, methods) }()
	return func() { cancel(); cleanup(); <-done }, nil
}

// AnswerPermissionSocket submits a response to a live run owned by this user.
func AnswerPermissionSocket(ctx context.Context, root, threadID, turnID, requestID, optionID string) error {
	path, err := permissionSocketPath(root, threadID)
	if err != nil {
		return err
	}
	if !domain.ValidID(turnID) || requestID == "" || len(requestID) > 256 || optionID == "" || len(optionID) > 256 {
		return domain.ErrInvalid
	}
	return callRunSocket(ctx, path, "permission.answer", permissionSocketParams{threadID, turnID, requestID, optionID})
}

func callRunSocket(ctx context.Context, path, method string, params any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("No active run can receive a response: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 || !validOwned(info, 0600) {
		return errors.New("Invalid approval socket")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return err
	}
	defer conn.Close()
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("Invalid approval socket connection")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return err
	}
	var peerErr error
	if err := raw.Control(func(fd uintptr) { peerErr = socketapi.VerifyPeerUID(int(fd), os.Getuid()) }); err != nil {
		return err
	}
	if peerErr != nil {
		return peerErr
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	} else {
		conn.SetDeadline(time.Now().Add(10 * time.Second))
	}
	body, err := json.Marshal(map[string]any{"v": 1, "id": 1, "method": method, "params": params})
	if err != nil {
		return err
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)))
	buffers := net.Buffers{header[:], body}
	unknown := func(err error) error {
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) && errors.Is(err, os.ErrDeadlineExceeded) {
			err = context.DeadlineExceeded
		}
		label := "approval"
		switch method {
		case "run.stop":
			label = "stop"
		case "run.steer":
			label = "steer"
		}
		return fmt.Errorf("Could not confirm the result of the %s request. Check the session status before retrying: %w", label, err)
	}
	written, err := buffers.WriteTo(conn)
	if err != nil {
		if written > 0 {
			return unknown(err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return unknown(err)
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > socketapi.ResponseLimit {
		return unknown(errors.New("Invalid response from the approval socket"))
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(conn, data); err != nil {
		return unknown(err)
	}
	var response struct {
		Version int              `json:"v"`
		ID      int              `json:"id"`
		Error   *socketapi.Error `json:"error"`
	}
	if json.Unmarshal(data, &response) != nil || response.Version != 1 || response.ID != 1 {
		return unknown(errors.New("Invalid response from the approval socket"))
	}
	if response.Error != nil {
		return response.Error
	}
	return nil
}
