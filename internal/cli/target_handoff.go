package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

type handoffEnvironment struct {
	state.HandoffLocation
	ProjectDigest string `json:"projectDigest"`
	Revision      string `json:"revision,omitempty"`
	Worktree      string `json:"worktree"`
}

type prepareHandoffRequest struct {
	targetRef
	SourceID, SourceMachineID, ProjectID, Provider, PermissionMode, NextInstruction string
	Turns                                                                           int
	Snapshot                                                                        bool
}

type targetHandoffRequest struct {
	targetRef
	HandoffID, Action, Digest, ID string
	DraftGeneration               uint64
}

type handoffPreview struct {
	state.HandoffAcceptance
	state.HandoffLocation
	SourceID        string `json:"sourceId"`
	SourceMachineID string `json:"sourceMachineId"`
	SourceSequence  uint64 `json:"sourceSequence"`
	LastTurnID      string `json:"lastTurnId"`
	Snapshot        bool   `json:"snapshot"`
	ProjectID       string `json:"projectId"`
	Revision        string `json:"revision,omitempty"`
	Worktree        string `json:"worktree"`
	Provider        string `json:"provider"`
	PermissionMode  string `json:"permissionMode"`
	Prompt          string `json:"prompt"`
	Size            int    `json:"size"`
	Omitted         bool   `json:"omitted"`
	Problem         string `json:"problem,omitempty"`
}

func previewPackage(r state.OutgoingHandoff) (handoffPreview, error) {
	p := r.Package
	msg := wire.ByName("threads.acceptHandoff").Input.New().Interface()
	if err := wire.Encode(p, msg); err != nil {
		return handoffPreview{}, err
	}
	n := proto.Size(msg)
	if n > socketapi.RequestLimit {
		return handoffPreview{}, domain.Invalid(fmt.Sprintf("The handoff is %d bytes. Choose fewer turns or shorten the instruction to fit the %d byte limit", n, socketapi.RequestLimit))
	}
	return handoffPreview{
		HandoffAcceptance: state.HandoffAcceptance{HandoffID: p.HandoffID, Digest: r.Digest, State: "preview"},
		HandoffLocation:   r.Location, SourceID: p.Parent.ThreadID, SourceMachineID: p.Parent.MachineID, SourceSequence: p.SourceSequence, LastTurnID: p.LastTurnID,
		Snapshot: r.Snapshot, ProjectID: p.ProjectID, Revision: r.Revision, Worktree: r.Worktree, Provider: p.Provider, PermissionMode: p.PermissionMode,
		Prompt: p.Prompt(), Size: n, Omitted: r.Omitted,
	}, nil
}

func registerHandoffMethods(s *state.Store, methods socketapi.Methods) {
	methods["targets.listHandoffs"] = handle(func(_ context.Context, ref targetRef) (any, error) {
		t, err := selectedTarget(s, ref)
		if err != nil {
			return nil, err
		}
		records, err := s.ListOutgoingHandoffs(t.Name, t.MachineID, t.DeviceID)
		return struct {
			DeviceID string               `json:"deviceId"`
			Items    []state.SavedHandoff `json:"items"`
		}{t.DeviceID, records}, err
	})
	methods["targets.prepareHandoff"] = handle(func(ctx context.Context, req prepareHandoffRequest) (any, error) {
		return prepareTargetHandoff(ctx, s, req)
	})
	methods["targets.handoff"] = handle(func(ctx context.Context, req targetHandoffRequest) (any, error) {
		return targetHandoff(ctx, s, req)
	})
}

// The inspection request contains no conversation data. Only an explicitly
// confirmed acceptance below can transfer the package.
func prepareTargetHandoff(ctx context.Context, s *state.Store, req prepareHandoffRequest) (any, error) {
	t, err := selectedTarget(s, req.targetRef)
	if err != nil {
		return nil, err
	}
	parent := domain.ThreadRef{ThreadID: req.SourceID, MachineID: req.SourceMachineID}
	var src domain.Thread
	var seq uint64
	err = s.Read(func(tx *state.Tx) error {
		var err error
		src, seq, err = tx.HandoffSource(parent, t.MachineID, req.Snapshot)
		return err
	})
	if err != nil {
		return nil, err
	}
	body, omitted, err := app.PeerContext(src, req.Turns, req.NextInstruction)
	if err != nil {
		return nil, err
	}
	client := remote.NewClient(t)
	defer client.Close()
	var env handoffEnvironment
	params := map[string]string{"projectId": req.ProjectID, "provider": req.Provider, "permissionMode": req.PermissionMode}
	if err := client.RPC(ctx, "threads.inspectHandoffProject", params, &env); err != nil {
		return nil, err
	}
	if env.Cwd == "" || env.ProjectDigest != env.HandoffLocation.LocationDigest() {
		return nil, domain.ErrConflict
	}
	id, err := domain.NewID()
	if err != nil {
		return nil, err
	}
	p := state.HandoffPackage{HandoffID: id, TargetMachineID: t.MachineID, ProjectID: req.ProjectID, ProjectDigest: env.ProjectDigest,
		Provider: req.Provider, PermissionMode: req.PermissionMode, Parent: parent, SourceSequence: seq, LastTurnID: src.Turns[len(src.Turns)-1].ID,
		Context: body, NextInstruction: req.NextInstruction}
	record := state.OutgoingHandoff{Package: p, Digest: p.Digest(), Name: t.Name, DeviceID: t.DeviceID, CreatedAt: domain.Timestamp(time.Now()), Location: env.HandoffLocation, Revision: env.Revision, Worktree: env.Worktree, Snapshot: req.Snapshot, Omitted: omitted}
	preview, err := previewPackage(record)
	if err != nil {
		return nil, err
	}
	return preview, s.SaveOutgoingHandoff(record)
}

func (out *handoffPreview) unconfirmed(err error) {
	out.State = "unknown"
	out.DraftGeneration = 0
	out.Problem = fmt.Sprintf("Check handoff %s before taking any further action. %v", out.HandoffID, err)
}

func (out *handoffPreview) setReceipt(a state.HandoffAcceptance) error {
	if a.HandoffID != out.HandoffID || a.Digest != out.Digest {
		return domain.ErrConflict
	}
	switch a.State {
	case "pending":
		if a.ID != "" || a.DraftGeneration != 0 {
			return domain.ErrConflict
		}
	case "accepted", "sent", "changed", "deleted":
		if !state.CanonicalOwner(a.ID) || (a.State == "accepted") != (a.DraftGeneration > 0) {
			return domain.ErrConflict
		}
	default:
		return domain.ErrConflict
	}
	out.HandoffAcceptance = a
	return nil
}

func targetHandoff(ctx context.Context, s *state.Store, req targetHandoffRequest) (any, error) {
	t, err := selectedTarget(s, req.targetRef)
	if err != nil {
		return nil, err
	}
	r, err := s.OutgoingHandoff(req.HandoffID)
	if err != nil {
		return nil, err
	}
	p := r.Package
	if r.Name != t.Name || r.DeviceID != t.DeviceID || p.TargetMachineID != t.MachineID || (req.Action != "check" && r.Digest != req.Digest) {
		return nil, domain.ErrConflict
	}
	if req.Action != "check" && req.Action != "accept" && req.Action != "send" {
		return nil, domain.Invalid("Choose check, accept or send")
	}
	out, err := previewPackage(r)
	if err != nil {
		return nil, err
	}
	client := remote.NewClient(t)
	defer client.Close()
	var receipt state.HandoffAcceptance
	var rpcErr *socketapi.Error
	err = client.RPC(ctx, "threads.getHandoffAcceptance", map[string]string{"handoffId": p.HandoffID}, &receipt)
	switch {
	case errors.As(err, &rpcErr) && rpcErr.Code == "not_found":
		out.State = "missing"
	case err != nil:
		out.unconfirmed(err)
		return out, nil
	default:
		if err := out.setReceipt(receipt); err != nil {
			return nil, err
		}
	}
	if req.Action == "check" {
		return out, nil
	}
	current, err := selectedTarget(s, req.targetRef)
	if err != nil || current != t {
		return nil, domain.ErrConflict
	}
	if req.Action == "accept" {
		if out.State != "missing" && out.State != "pending" {
			return out, nil
		}
		// Once reserved, a recovery attempt must use the original package even
		// if the source has moved on. A fresh transfer needs a current preview.
		if out.State == "missing" {
			if err := s.Read(func(tx *state.Tx) error {
				source, _, err := tx.HandoffSource(p.Parent, p.TargetMachineID, r.Snapshot)
				if err != nil {
					return err
				}
				if source.Turns[len(source.Turns)-1].ID != p.LastTurnID {
					return domain.Invalid("The source changed. Review a new preview")
				}
				return nil
			}); err != nil {
				return nil, err
			}
		}
		if err := s.SyncOutgoingHandoffs(); err != nil {
			return nil, err
		}
		var result state.HandoffAcceptance
		if err := client.RPC(ctx, "threads.acceptHandoff", p, &result); err != nil {
			out.unconfirmed(err)
		} else if err := out.setReceipt(result); err != nil {
			out.unconfirmed(err)
		}
		return out, nil
	}
	if out.State != "accepted" || out.ID != req.ID || out.DraftGeneration != req.DraftGeneration {
		out.Problem = "The reviewed draft is no longer available for this send. Check the session on the receiving computer."
		return out, nil
	}
	sent := sendTargetDraft(ctx, client, out.ID, out.DraftGeneration)
	if !sent.Sent {
		out.unconfirmed(errors.New(sent.Problem))
	} else {
		out.State = "sent"
		out.DraftGeneration = 0
	}
	return out, nil
}
