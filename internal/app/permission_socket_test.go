package app

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestPermissionSocketRequiresMatchingLiveRequest(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-perm-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	cleanup, err := StartPermissionSocket(context.Background(), root, "thread-1", "turn-1", func(_ context.Context, request, option, _ string) error {
		if request != "request-1" || option != "accept" {
			return domain.ErrConflict
		}
		calls.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := AnswerPermissionSocket(context.Background(), root, "thread-1", "turn-2", "request-1", "accept"); err == nil {
		t.Fatal("wrong turn accepted")
	}
	if err := AnswerPermissionSocket(context.Background(), root, "thread-1", "turn-1", "request-1", "invalid"); err == nil {
		t.Fatal("invalid option accepted")
	}
	if err := AnswerPermissionSocket(context.Background(), root, "thread-1", "turn-1", "request-1", "accept"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
	cleanup()
	if err := AnswerPermissionSocket(context.Background(), root, "thread-1", "turn-1", "request-1", "accept"); err == nil {
		t.Fatal("accepted after shutdown")
	}
}

func TestPermissionSocketFlushesFinalAnswerDuringWorkerShutdown(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-ack-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	worker, finish := context.WithCancel(t.Context())
	defer finish()
	cleanup, err := StartPermissionSocket(worker, root, "thread", "turn", func(ctx context.Context, _, _, _ string) error {
		// The provider can finish as soon as it consumes the last answer,
		// before the socket handler has returned its acknowledgement.
		finish()
		<-ctx.Done()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err := AnswerPermissionSocket(t.Context(), root, "thread", "turn", "request", "allow"); err != nil {
		t.Fatal(err)
	}
}

func TestUIAnswersCodexRunStartedByCLI(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-ui-perm-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var thread domain.Thread
	var generation uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, generation, err = tx.SaveDraft(state.DraftInput{Draft: domain.Draft{Provider: "codex", Prompt: "test"}, Cwd: root}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	started, err := StartCLI(store, thread.ID, generation)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(thread.ID, started.Run.ID, []state.Event{{ID: "permission", Value: domain.Event{
			"type": "permission", "requestId": "current", "title": "Test app", "options": []any{map[string]any{"optionId": "accept", "name": "Allow"}},
		}}}, nil, nil, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	project, err := store.SaveProject("", domain.Project{Cwd: root})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRemoteDevices([]state.RemoteDevice{{ID: "phone", TokenHash: "fixture", Scope: domain.RemoteFull}}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	release := make(chan struct{})
	cleanup, err := StartPermissionSocket(context.Background(), root, thread.ID, started.Run.TurnID, func(ctx context.Context, request, option, deviceID string) error {
		if request == "revoked" {
			// The UI already authorized this request. Revoke the project
			// while the answer is in transit to the owning worker.
			if err := store.SetRemoteProjectExecution(project.ID, false); err != nil {
				return err
			}
			return (permissionAnswer{ctx: ctx, deviceID: deviceID}).authorize(store, started)
		}
		if request == "slow" {
			<-release
			return nil
		}
		if request != "current" || option != "accept" {
			return domain.ErrConflict
		}
		calls.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ui, err := NewUI(context.Background(), store, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	var rpc *socketapi.Error
	if err := ui.AnswerFrom(t.Context(), thread.ID, started.Run.TurnID, "revoked", "accept", "phone"); !errors.As(err, &rpc) || rpc.Code != "forbidden" {
		t.Fatalf("approval after project revocation: %v", err)
	}
	if err := ui.Answer(context.Background(), thread.ID, "wrong-turn", "current", "accept"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("wrong turn: %v", err)
	}
	if err := ui.Answer(context.Background(), thread.ID, started.Run.TurnID, "stale", "accept"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stale request: %v", err)
	}
	if err := ui.Answer(context.Background(), thread.ID, started.Run.TurnID, "current", "accept"); err != nil {
		t.Fatalf("valid answer: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
	path, err := permissionSocketPath(root, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := ui.Answer(context.Background(), thread.ID, started.Run.TurnID, "current", "accept"); err == nil || errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "socket") {
		t.Fatalf("unsafe socket was reported as conflict: %v", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err = ui.Answer(ctx, thread.ID, started.Run.TurnID, "slow", "accept")
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "Could not confirm the result") {
		t.Fatalf("uncertain answer result not reported: %v", err)
	}
	cleanup()
	if err := ui.Answer(context.Background(), thread.ID, started.Run.TurnID, "current", "accept"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stopped worker: %v", err)
	}
}

// The UI can answer agy permission requests over the approval socket when
// a CLI worker runs the thread.
func TestUIAnswersAgyRunStartedByCLI(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-ui-perm-agy-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var thread domain.Thread
	var generation uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, generation, err = tx.SaveDraft(state.DraftInput{Draft: domain.Draft{Provider: "agy", Prompt: "test"}, Cwd: root}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	started, err := StartCLI(store, thread.ID, generation)
	if err != nil {
		t.Fatal(err)
	}
	requestID, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	optionID, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(thread.ID, started.Run.ID, []state.Event{{ID: "permission", Value: domain.Event{
			"type": "permission", "requestId": requestID, "title": "Test tool", "options": []any{map[string]any{"optionId": optionID, "name": "Allow"}},
		}}}, nil, nil, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	cleanup, err := StartPermissionSocket(context.Background(), root, thread.ID, started.Run.TurnID, func(_ context.Context, request, option, _ string) error {
		if request != requestID || option != optionID {
			return domain.ErrConflict
		}
		calls.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ui, err := NewUI(context.Background(), store, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	if err := ui.Answer(context.Background(), thread.ID, "wrong-turn", requestID, optionID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("wrong turn: %v", err)
	}
	if err := ui.Answer(context.Background(), thread.ID, started.Run.TurnID, "stale", optionID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stale request: %v", err)
	}
	if err := ui.Answer(context.Background(), thread.ID, started.Run.TurnID, requestID, optionID); err != nil {
		t.Fatalf("valid answer: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestPermissionSocketRejectsUnsafePath(t *testing.T) {
	root := t.TempDir()
	if _, err := permissionSocketPath(root, "../escape"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("invalid id: %v", err)
	}
	if _, err := permissionSocketPath("/tmp/"+strings.Repeat("x", 120), "thread-1"); err == nil {
		t.Fatal("long path accepted")
	}
}

func TestPermissionSocketIncompatibleWorker(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-old-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	path, err := permissionSocketPath(root, "thread")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	received := make(chan []byte, 1)
	go func() {
		conn, err := listener.AcceptUnix()
		if err != nil {
			received <- nil
			return
		}
		defer conn.Close()
		// A pre-Connect worker rejects the HTTP/2 preface as an oversized frame.
		var header [4]byte
		_, err = io.ReadFull(conn, header[:])
		if err != nil || binary.BigEndian.Uint32(header[:]) <= socketapi.RequestLimit {
			received <- nil
			return
		}
		conn.CloseWrite()
		data, _ := io.ReadAll(conn)
		received <- append(header[:], data...)
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	err = AnswerPermissionSocket(ctx, root, "thread", "turn", "request", "allow")
	listener.Close() // Unblock AcceptUnix even if dialing failed.
	if err == nil || !strings.Contains(err.Error(), "Approval not sent") {
		t.Errorf("incompatible worker: %v", err)
	}
	if data := string(<-received); !strings.HasPrefix(data, "PRI ") || strings.Contains(data, "request") {
		t.Fatalf("unexpected worker input: %q", data)
	}
}
