package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

type liveRef struct {
	MachineID string `json:"machineId"`
	ID        string `json:"id"`
}

type liveRequest struct {
	liveRef
	KnownTurnID   string `json:"knownTurnId,omitempty"`
	IncludeModels bool   `json:"includeModels,omitempty"`
}

type liveTurn struct {
	SentAt    string         `json:"sentAt"`
	Events    []domain.Event `json:"events"`
	ID        string         `json:"id"`
	Prompt    string         `json:"prompt"`
	Output    string         `json:"output"`
	Status    string         `json:"status"`
	Error     string         `json:"error,omitempty"`
	Truncated bool           `json:"truncated"`
}

type liveSession struct {
	liveRef
	Model           string            `json:"model"`
	Effort          string            `json:"effort"`
	Fast            bool              `json:"fast"`
	CanRewind       bool              `json:"canRewind"`
	CanUndoRewind   bool              `json:"canUndoRewind"`
	RewindTurnID    string            `json:"rewindTurnId,omitempty"`
	RewindPrompt    string            `json:"rewindPrompt,omitempty"`
	CanChangeModel  bool              `json:"canChangeModel"`
	HasMoreTurns    bool              `json:"hasMoreTurns"`
	Models          *app.ModelsResult `json:"models,omitempty"`
	Name            string            `json:"name,omitempty"`
	DeviceID        string            `json:"deviceId,omitempty"`
	Online          bool              `json:"online"`
	Scope           wire.Scope        `json:"scope,omitempty"`
	Status          string            `json:"status,omitempty"`
	Provider        string            `json:"provider,omitempty"`
	PermissionMode  string            `json:"permissionMode"`
	DraftGeneration uint64            `json:"draftGeneration"`
	TurnID          string            `json:"turnId,omitempty"`
	QueuedCount     int               `json:"queuedCount"`
	CanSend         bool              `json:"canSend"`
	CanEnqueue      bool              `json:"canEnqueue"`
	CanStop         bool              `json:"canStop"`
	CanAnswer       bool              `json:"canAnswer"`
	Problem         string            `json:"problem,omitempty"`
	Turns           []liveTurn        `json:"turns"`
	Approvals       []targetApproval  `json:"approvals"`
}

type targetControl struct {
	liveRef
	targetRef
	TargetTurnID                                                          string
	Model, Effort                                                         *string
	Fast                                                                  *bool
	Action, TurnID, Provider, PermissionMode, Prompt, RequestID, OptionID string
	DraftGeneration                                                       *uint64
}

type controlResult struct {
	Outcome   string `json:"outcome"`
	Problem   string `json:"problem,omitempty"`
	TurnID    string `json:"turnId,omitempty"`
	MessageID string `json:"messageId,omitempty"`
}

func registerLiveMethods(s *state.Store, methods socketapi.Methods) {
	c := &liveController{store: s}
	methods["targets.live"] = handle(func(ctx context.Context, p liveRequest) (any, error) {
		live, _ := c.read(ctx, p)
		return live, nil
	})
	methods["targets.control"] = handle(func(ctx context.Context, p targetControl) (any, error) {
		return c.control(ctx, p), nil
	})
}

// Reuse HTTP/2 while polling the selected computer. Resolve the registration
// on every call: a cached connection must never stand in for a current grant.
type liveController struct {
	store  *state.Store
	mu     sync.Mutex
	target remote.Target
	client *remote.Client
}

func (c *liveController) connect(t remote.Target) *remote.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil || c.target != t {
		if c.client != nil {
			c.client.Close()
		}
		c.target, c.client = t, remote.NewClient(t)
	}
	return c.client
}

func (c *liveController) resolve(p liveRef) (remote.Target, string) {
	if !state.CanonicalOwner(p.MachineID) || p.MachineID == c.store.MachineID() || !domain.ValidID(p.ID) {
		return remote.Target{}, "mismatch"
	}
	targets, err := remote.ListTargets(c.store.Root())
	if err != nil {
		return remote.Target{}, "offline"
	}
	var ref targetRef
	for _, t := range targets {
		if t.MachineID == p.MachineID {
			if ref.Name != "" {
				return remote.Target{}, "ambiguous"
			}
			ref = targetRef{t.Name, t.DeviceID}
		}
	}
	if ref.Name == "" {
		return remote.Target{}, "unpaired"
	}
	t, err := selectedTarget(c.store, ref)
	if err != nil || t.MachineID != p.MachineID {
		return remote.Target{}, "changed"
	}
	return t, ""
}

func (c *liveController) read(ctx context.Context, p liveRequest) (liveSession, remote.Target) {
	t, problem := c.resolve(p.liveRef)
	live := liveSession{liveRef: p.liveRef, Name: t.Name, DeviceID: t.DeviceID, Problem: problem}
	if problem != "" {
		return live, t
	}
	snapshot, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := c.connect(t)
	detail, err := readOwnerSession(snapshot, client, t, p.ID)
	if err != nil {
		live.Problem = "offline"
		switch rpcError(err).Code {
		case "unauthorized", "forbidden":
			live.Problem = "unauthorized"
		case "not_found", "conflict", "invalid_params", "read_only":
			live.Problem = "mismatch"
		case "unimplemented":
			live.Problem = "unsupported"
		}
		return live, t
	}
	if domain.ValidID(p.KnownTurnID) {
		detail.fillGap(snapshot, client, p.KnownTurnID)
	}
	live.populate(detail)
	if p.IncludeModels {
		var models app.ModelsResult
		if err := client.RPC(ctx, "models.list", nil, &models); err == nil {
			live.Models = &models
		}
	}
	return live, t
}

// Stop at the first overlapping page. A replaced anchor may no longer
// exist, so bound the response and keep hasMoreTurns on partial reads.
func (d *ownerSession) fillGap(ctx context.Context, client *remote.Client, known string) {
	turns := d.Turns
	size := 0
	for d.HasMoreTurns && len(turns) > 0 && !slices.ContainsFunc(turns, func(t mobileTurn) bool { return t.ID == known }) {
		var page mobileTurnPage
		cursor := turns[0].ID
		if err := client.RPC(ctx, "threads.getMobileTurns", map[string]string{"id": d.ID, "beforeTurnId": cursor}, &page); err != nil || page.ThreadID != d.ID || len(page.Turns) == 0 || page.Turns[0].ID == cursor {
			break
		}
		n, err := mobileSize(page)
		if err != nil || size+n > socketapi.ResponseLimit/3 {
			break
		}
		size += n
		turns = page.Turns
		d.Turns = append(turns, d.Turns...)
		d.HasMoreTurns = page.HasMoreTurns
	}
}

func (l *liveSession) populate(d ownerSession) {
	latest := d.latest()
	l.Model, l.Effort, l.Fast, l.HasMoreTurns = d.Model, d.Effort, d.Fast, d.HasMoreTurns
	l.Online, l.Scope, l.Status = true, d.DeviceScope, d.Status
	l.Provider, l.PermissionMode, l.DraftGeneration = d.Provider, d.PermissionMode, d.DraftGeneration
	l.TurnID, l.QueuedCount, l.Approvals = latest.TurnID, len(d.QueuedMessages), latest.Approvals
	if d.RewindTurnID != "" && d.SupportsRewind && l.Scope.Covers(wire.Full) && d.ExecutionBlock != "project" {
		l.TurnID = d.LatestTurnID
		l.RewindTurnID = d.RewindTurnID
		if d.Draft != nil {
			l.RewindPrompt = d.Draft.Prompt
		}
	}
	for _, turn := range d.Turns {
		l.Turns = append(l.Turns, liveTurn{ID: turn.ID, Prompt: turn.Prompt, Output: turn.output(), Status: turn.Status, Error: turn.Error, Truncated: turn.Truncated, SentAt: turn.SentAt, Events: turn.Events})
	}
	switch {
	case !l.Scope.Covers(wire.ReadOnly):
		l.Problem = "unsupported"
	case d.ArchivedAt != nil:
		l.Problem = "archived"
	case !l.Scope.Covers(wire.Execute):
		l.Problem = "scope"
	case !domain.ValidID(l.TurnID) || l.Status == "draft":
		l.Problem = "no_turn"
	case d.RewindTurnID != "":
		if l.RewindTurnID == "" || d.Draft == nil || l.DraftGeneration == 0 {
			l.Problem = "rewind"
			break
		}
		l.CanUndoRewind = true
		l.Problem = d.ExecutionBlock
		l.CanSend = l.Problem == ""
		l.CanChangeModel = l.CanSend && d.SupportsContinuationSettings
	case d.CrashRecovery != nil:
		l.Problem = "recovery"
	case d.ExecutionBlock == "project":
		l.Problem = "project"
	default:
		running := (domain.Thread{Status: d.Status}).Running()
		l.CanAnswer = latest.CanAnswer && l.Scope.Covers(wire.Full) && len(l.Approvals) > 0
		l.CanStop = running && d.CanStop
		l.Problem = d.ExecutionBlock
		if l.Problem == "" {
			l.CanEnqueue = l.CanStop
			l.CanSend = !running
			l.CanChangeModel = l.CanSend && d.SupportsContinuationSettings
			l.CanRewind = l.CanSend && l.Scope.Covers(wire.Full) && d.SupportsRewind && l.QueuedCount == 0
			if running && !l.CanStop {
				l.Problem = "worker"
			}
		}
	}
}

func (l liveSession) allows(p targetControl) bool {
	if !l.Online || p.Name != l.Name || p.DeviceID != l.DeviceID || p.TurnID != l.TurnID || p.TurnID == "" {
		return false
	}
	if (p.Model != nil || p.Effort != nil || p.Fast != nil) && (p.Action != "send" || !l.CanChangeModel) {
		return false
	}
	if p.Action != "rewind" && p.TargetTurnID != "" {
		return false
	}
	switch p.Action {
	case "rewind", "undoRewind", "send", "enqueue":
		if p.DraftGeneration == nil || *p.DraftGeneration != l.DraftGeneration || p.Provider != l.Provider || p.PermissionMode != l.PermissionMode {
			return false
		}
		if p.Action == "rewind" {
			return l.CanRewind && domain.ValidID(p.TargetTurnID)
		}
		if p.Action == "undoRewind" {
			return l.CanUndoRewind
		}
		return ((p.Action == "send" && l.CanSend) || (p.Action == "enqueue" && l.CanEnqueue)) &&
			strings.TrimSpace(p.Prompt) != ""
	case "stop":
		return l.CanStop
	case "answer":
		if !l.CanAnswer || p.RequestID == "" || p.OptionID == "" {
			return false
		}
		for _, a := range l.Approvals {
			if a.RequestID == p.RequestID {
				for _, o := range a.Options {
					if o.OptionID == p.OptionID {
						return !(a.Masked || a.ApprovalSource == "secret") || o.Kind == "reject_once"
					}
				}
			}
		}
	}
	return false
}

func (c *liveController) control(ctx context.Context, p targetControl) controlResult {
	live, t := c.read(ctx, liveRequest{liveRef: p.liveRef})
	if !live.allows(p) {
		problem := live.Problem
		if problem == "" {
			problem = "changed"
		}
		return controlResult{Outcome: "rejected", Problem: problem}
	}
	// The target may have been removed or replaced while fetching the snapshot.
	if current, problem := c.resolve(p.liveRef); problem != "" || current != t {
		return controlResult{Outcome: "rejected", Problem: "changed"}
	}
	method := "threads." + p.Action
	params := map[string]any{"id": p.ID, "turnId": p.TurnID}
	switch p.Action {
	case "rewind", "undoRewind":
		params = map[string]any{"id": p.ID, "lastTurnId": p.TurnID, "provider": p.Provider, "permissionMode": p.PermissionMode, "expectedDraftGeneration": *p.DraftGeneration}
		if p.Action == "rewind" {
			params["turnId"] = p.TargetTurnID
		}
	case "send":
		method = "threads.continue"
		if p.Model != nil {
			params["model"] = *p.Model
		}
		if p.Effort != nil {
			params["effort"] = *p.Effort
		}
		if p.Fast != nil {
			params["fast"] = *p.Fast
		}
		if live.RewindTurnID != "" {
			params["rewindTurnId"] = live.RewindTurnID
		}
		params["prompt"], params["provider"] = p.Prompt, p.Provider
		params["permissionMode"], params["expectedDraftGeneration"] = p.PermissionMode, *p.DraftGeneration
	case "enqueue":
		params["prompt"] = p.Prompt
	case "answer":
		method = "threads.answerPermission"
		params["requestId"], params["optionId"] = p.RequestID, p.OptionID
	case "stop":
	default:
		return controlResult{Outcome: "rejected", Problem: "invalid"}
	}
	var ack struct{ ID, TurnID, MessageID string }
	err := c.connect(t).RPC(ctx, method, params, &ack)
	return controlOutcome(p, ack.ID, ack.TurnID, ack.MessageID, err)
}

// The receiver may already have published a turn or renamed the queue file
// when a storage error or disconnect occurs. Never infer a rejection from it.
func controlOutcome(p targetControl, id, turnID, messageID string, err error) controlResult {
	unknown := controlResult{Outcome: "unknown", Problem: "unknown"}
	if err != nil {
		var rpc *socketapi.Error
		if errors.As(err, &rpc) {
			switch rpc.Code {
			case "unauthorized":
				return controlResult{Outcome: "rejected", Problem: "unauthorized"}
			case "invalid_params", "request_too_large":
				return controlResult{Outcome: "rejected", Problem: "invalid"}
			case "forbidden", "read_only", "conflict", "not_found":
				return controlResult{Outcome: "rejected", Problem: "changed"}
			case "quota_exhausted", "capacity":
				return controlResult{Outcome: "rejected", Problem: rpc.Code}
			}
		}
		return unknown
	}
	if id != p.ID {
		return unknown
	}
	switch p.Action {
	case "send":
		if !domain.ValidID(turnID) || turnID == p.TurnID {
			return unknown
		}
	case "enqueue":
		if !domain.ValidID(messageID) {
			return unknown
		}
	case "stop", "answer", "rewind", "undoRewind":
		if turnID != p.TurnID {
			return unknown
		}
	default:
		return unknown
	}
	return controlResult{Outcome: "accepted", TurnID: turnID, MessageID: messageID}
}

// These labels are local presentation data, never routing keys.
type ownerLabel struct {
	Name   string `json:"ownerDisplayName,omitempty"`
	Prefix string `json:"ownerPrefix,omitempty"`
}

func ownerLabels(local string, threads []domain.Thread, targets []remote.Target) map[string]ownerLabel {
	names := map[string]string{}
	for _, t := range threads {
		if id := t.OwnerMachineID; id != "" && id != local {
			names[id] = id
		}
	}
	registered := map[string]bool{}
	for _, t := range targets {
		if t.MachineID != local {
			if registered[t.MachineID] {
				names[t.MachineID] = t.MachineID
				continue
			}
			registered[t.MachineID] = true
			names[t.MachineID] = t.Name
		}
	}
	// Display names may collide, including with an unregistered owner ID.
	counts := map[string]int{}
	for _, name := range names {
		counts[name]++
	}
	for id, name := range names {
		if counts[name] > 1 {
			names[id] = name + "@" + id
		}
	}
	labels := map[string]ownerLabel{}
	for id, name := range names {
		labels[id] = ownerLabel{Name: name}
	}
	return labels
}
