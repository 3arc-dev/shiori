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
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
	"golang.org/x/sys/unix"
)

type permissionSocketParams struct {
	ThreadID  string `json:"threadId"`
	TurnID    string `json:"turnId"`
	RequestID string `json:"requestId"`
	OptionID  string `json:"optionId"`
	DeviceID  string `json:"deviceId,omitempty"`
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
func StartPermissionSocket(ctx context.Context, root, threadID, turnID string, answer func(ctx context.Context, requestID, optionID, deviceID string) error) (func(), error) {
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
		if err := answer(ctx, p.RequestID, p.OptionID, p.DeviceID); err != nil {
			code := "internal"
			if errors.Is(err, domain.ErrConflict) {
				code = "conflict"
			} else if errors.Is(err, state.ErrRemoteForbidden) {
				code = "forbidden"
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
	go func() { defer close(done); _ = socketapi.ServeNamed(serverCtx, listener, methods, wire.Worker) }()
	return func() { cancel(); cleanup(); <-done }, nil
}

// AnswerPermissionSocket submits a response to a live run owned by this user.
func AnswerPermissionSocket(ctx context.Context, root, threadID, turnID, requestID, optionID string) error {
	return answerPermissionSocket(ctx, root, threadID, turnID, requestID, optionID, "")
}

func answerPermissionSocket(ctx context.Context, root, threadID, turnID, requestID, optionID, deviceID string) error {
	path, err := permissionSocketPath(root, threadID)
	if err != nil {
		return err
	}
	if !domain.ValidID(turnID) || requestID == "" || len(requestID) > 256 || optionID == "" || len(optionID) > 256 {
		return domain.ErrInvalid
	}
	return callRunSocket(ctx, path, "permission.answer", permissionSocketParams{threadID, turnID, requestID, optionID, deviceID})
}

func callRunSocket(ctx context.Context, path, method string, params any) error {
	conn, err := socketapi.DialPrivate(ctx, path)
	if err != nil {
		return fmt.Errorf("No active run can receive a response: %w", err)
	}
	defer conn.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, ok := ctx.Deadline(); !ok {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, 10*time.Second)
		defer stop()
	}
	client := socketapi.NewClient(conn)
	defer client.Close()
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
	if method == "permission.answer" {
		err = client.CheckConnection(ctx)
	}
	if err == nil {
		err = client.Call(ctx, method, params, nil)
	} else {
		// Pre-Connect workers cannot enforce device access.
		p := params.(permissionSocketParams)
		if p.DeviceID != "" || ctx.Err() != nil {
			return fmt.Errorf("Approval not sent: %w", err)
		}
		client.Close()
		var attempted bool
		attempted, err = answerLegacyWorker(ctx, path, p)
		if !attempted {
			return fmt.Errorf("Approval not sent. Could not verify worker protocol: %w", err)
		}
	}
	if err == nil {
		return nil
	}
	var failure *socketapi.Error
	if errors.As(err, &failure) && failure.Code != "response_too_large" {
		return failure
	}
	return unknown(err)
}

// answerLegacyWorker returns true once the answer write has been attempted.
// A failed HTTP/2 handshake alone says nothing about the worker protocol.
func answerLegacyWorker(ctx context.Context, path string, p permissionSocketParams) (bool, error) {
	conn, err := socketapi.DialPrivate(ctx, path)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var attempted bool
	call := func(id int, method string, params any) error {
		body, err := json.Marshal(map[string]any{"v": 1, "id": id, "method": method, "params": params})
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		attempted = method == "permission.answer"
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], uint32(len(body)))
		frames := net.Buffers{header[:], body}
		if _, err := frames.WriteTo(conn); err != nil {
			return err
		}
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return err
		}
		n := binary.BigEndian.Uint32(header[:])
		if n == 0 || n > socketapi.RequestLimit {
			return errors.New("Invalid worker response length")
		}
		body = make([]byte, n)
		if _, err := io.ReadFull(conn, body); err != nil {
			return err
		}
		var reply struct {
			V, ID  int
			Error  *socketapi.Error
			Result json.RawMessage
		}
		if json.Unmarshal(body, &reply) != nil || reply.V != 1 || reply.ID != id {
			return errors.New("Invalid worker response")
		}
		if reply.Error != nil && reply.Error.Code != "" && reply.Result == nil {
			return reply.Error
		}
		if reply.Error != nil || string(reply.Result) != "{}" {
			return errors.New("Invalid worker acknowledgement")
		}
		return nil
	}
	// The v1 method table rejects unknown methods without closing the stream.
	err = call(1, "permission.probe", nil)
	var failure *socketapi.Error
	if !errors.As(err, &failure) || failure.Code != "forbidden" || failure.Message != "This method is unavailable on this connection" {
		return false, errors.New("Unrecognized worker")
	}
	err = call(2, "permission.answer", p)
	return attempted, err
}
