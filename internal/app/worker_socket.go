package app

import (
	"context"
	"encoding/json"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

type workerStopParams struct {
	ThreadID string `json:"threadId"`
	RunID    string `json:"runId"`
	TurnID   string `json:"turnId"`
}

// StartWorkerControlSocket cancels only the exact run owned by this worker.
func StartWorkerControlSocket(ctx context.Context, store *state.Store, started state.Started, cancel context.CancelFunc) (func(), error) {
	path, err := permissionSocketPath(store.Root(), started.Thread.ID+"-control")
	if err != nil {
		return nil, err
	}
	expected := workerStopParams{started.Thread.ID, started.Run.ID, started.Run.TurnID}
	return startRunSocket(ctx, path, socketapi.Methods{"run.stop": func(requestCtx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
		var p workerStopParams
		if json.Unmarshal(raw, &p) != nil || p != expected {
			return nil, &socketapi.Error{Code: "conflict", Message: domain.ErrConflict.Error()}
		}
		err := store.Read(func(tx *state.Tx) error {
			runID, turnID, err := tx.ActiveRunTarget(p.ThreadID)
			if err != nil {
				return err
			}
			if runID != p.RunID || turnID != p.TurnID {
				return domain.ErrConflict
			}
			return nil
		})
		if err != nil {
			return nil, &socketapi.Error{Code: "conflict", Message: err.Error()}
		}
		// The client closes after reading the acknowledgement. Cancel then so
		// worker cleanup cannot close this connection before its reply is sent.
		socketapi.AfterPeerClose(requestCtx, cancel)
		return struct{}{}, nil
	}})
}

func stopWorker(ctx context.Context, store *state.Store, id string) error {
	var target workerStopParams
	err := store.Read(func(tx *state.Tx) error {
		var err error
		target.RunID, target.TurnID, err = tx.ActiveRunTarget(id)
		target.ThreadID = id
		return err
	})
	if err != nil {
		return err
	}
	path, err := permissionSocketPath(store.Root(), id+"-control")
	if err != nil {
		return err
	}
	return callRunSocket(ctx, path, "run.stop", target)
}
