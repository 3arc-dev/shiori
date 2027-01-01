package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"
)

// The owner and session identify the synchronized history. Text belongs to
// one particular pairing, even when another device later uses the same name.
type liveRef struct {
	MachineID string `json:"machineId"`
	ID        string `json:"id"`
}

type liveTarget struct {
	liveRef
	Name         string `json:"name"`
	DeviceID     string `json:"deviceId"`
	RewindTurnID string `json:"rewindTurnId,omitempty"`
}

type liveTurn struct {
	ID, Prompt, Output, Status, Error, SentAt string
	Events                                    []domain.Event
	Truncated                                 bool
}

type liveApproval struct {
	Masked                                                     bool
	ApprovalSource                                             string
	RequestID, Title, Command, ApprovalSummary, ApprovalReason string
	ApprovalDanger, ApprovalDangerThreshold                    *int
	Options                                                    []liveOption
}

type liveOption struct{ OptionID, Name, Kind string }

func (a liveApproval) permits(option liveOption) bool {
	return !(a.Masked || a.ApprovalSource == "secret") || option.Kind == "reject_once"
}

func (a liveApproval) score() (string, bool) {
	if a.ApprovalSource == "secret" || a.Masked && a.ApprovalSource != "model" {
		return "", false
	}
	return pendingDanger(a.ApprovalDanger, a.ApprovalDangerThreshold)
}

func liveApprovalHeading(requests []liveApproval) string {
	title := tr("Pending approvals")
	for _, a := range requests {
		if _, high := a.score(); high {
			return title + "  ·  ⚠ " + tr("High danger")
		}
	}
	return title
}

func (a liveApproval) description() string {
	score, high := a.score()
	if score == "" {
		return a.body()
	}
	if high {
		score = "⚠  " + score
	}
	return score + "\n" + a.body()
}

func (a liveApproval) body() string {
	event := domain.Event{"title": a.Title, "command": a.Command, "approvalSource": a.ApprovalSource, "masked": a.Masked, "approvalSummary": a.ApprovalSummary, "approvalReason": a.ApprovalReason}
	return approvalBody(event) + tr("\nRequest ID: ") + a.RequestID
}

func (o liveOption) label() string {
	name := approvalMessage(o.Name)
	var scope string
	switch o.Kind {
	case "allow_once":
		if o.Name != "Allow for this turn" {
			scope = approvalMessage("Allow once")
		}
	case "reject_once":
		scope = approvalMessage("Deny once")
	case "allow_always":
		scope = tr("Always allow")
	case "reject_always":
		scope = tr("Always deny")
	default:
		scope = o.Kind
	}
	if scope != "" && scope != name {
		name += " · " + scope
	}
	return name + " (" + o.OptionID + ")"
}

type liveQuery struct {
	liveRef
	KnownTurnID   string `json:"knownTurnId,omitempty"`
	IncludeModels bool   `json:"includeModels,omitempty"`
}

type liveSession struct {
	liveTarget
	Model, Effort, RewindPrompt                                  string
	Fast, CanRewind, CanUndoRewind, CanChangeModel, HasMoreTurns bool
	Models                                                       *catalog
	Online                                                       bool
	Scope, Status, Provider, PermissionMode, TurnID, Problem     string
	DraftGeneration                                              uint64
	QueuedCount                                                  *int64
	CanSend, CanEnqueue, CanStop, CanAnswer                      bool
	Turns                                                        []liveTurn
	Approvals                                                    []liveApproval
}

// Keep the exact displayed preconditions, including generation zero. Never
// reconstruct a command from a later poll or replay a saved request.
type liveControl struct {
	liveTarget
	Action          string  `json:"action"`
	TurnID          string  `json:"turnId"`
	Provider        string  `json:"provider"`
	PermissionMode  string  `json:"permissionMode"`
	DraftGeneration uint64  `json:"draftGeneration"`
	Prompt          string  `json:"prompt,omitempty"`
	RequestID       string  `json:"requestId,omitempty"`
	OptionID        string  `json:"optionId,omitempty"`
	TargetTurnID    string  `json:"targetTurnId,omitempty"`
	Model           *string `json:"model,omitempty"`
	Effort          *string `json:"effort,omitempty"`
	Fast            *bool   `json:"fast,omitempty"`
}

func (s liveSession) command(action string) liveControl {
	return liveControl{liveTarget: s.liveTarget, Action: action, TurnID: s.TurnID,
		Provider: s.Provider, PermissionMode: s.PermissionMode, DraftGeneration: s.DraftGeneration}
}

// Treat the owner's window as a suffix, not a second transcript. Retain
// complete synced events and attachments where the mobile view is lossy.
func (s liveSession) merge(synced []domain.Turn) (turns []domain.Turn, gap int) {
	if !s.Online {
		return synced, -1
	}
	if len(s.Turns) == 0 {
		if s.RewindTurnID != "" {
			return nil, -1
		}
		return synced, -1
	}
	byID := make(map[string]int, len(s.Turns))
	for i, t := range s.Turns {
		if _, exists := byID[t.ID]; exists || t.ID == "" {
			return synced, -1
		}
		byID[t.ID] = i
	}
	if s.RewindTurnID == "" && s.TurnID != "" && s.TurnID != s.Turns[len(s.Turns)-1].ID {
		return synced, -1
	}
	anchor, start := -1, 0
	for i, t := range slices.Backward(synced) {
		if j, ok := byID[t.ID]; ok {
			anchor, start = i, j+1
			break
		}
	}
	for i := 0; i < anchor; i++ {
		if j, ok := byID[synced[i].ID]; ok && j >= start {
			return synced, -1
		}
	}
	prefix, gap := anchor+1, -1
	if len(synced) > prefix && s.RewindTurnID == "" {
		// An older poll must not hide the end of the synced history.
		previous, prevErr := time.Parse(time.RFC3339Nano, synced[len(synced)-1].SentAt)
		latest, latestErr := time.Parse(time.RFC3339Nano, s.Turns[len(s.Turns)-1].SentAt)
		if start == len(s.Turns) || prevErr != nil || latestErr != nil || !latest.After(previous) {
			return synced, -1
		}
		if anchor < 0 && s.HasMoreTurns {
			first, err := time.Parse(time.RFC3339Nano, s.Turns[0].SentAt)
			if err != nil || first.After(previous) {
				prefix = len(synced)
			}
		}
	}
	if anchor < 0 && s.HasMoreTurns {
		gap = prefix
	}
	turns = slices.Clone(synced[:prefix])
	if anchor >= 0 && synced[anchor].Status == "running" {
		turns[anchor] = s.Turns[start-1].project(synced[anchor])
	}
	for _, t := range s.Turns[start:] {
		next := t.project(domain.Turn{})
		turns = append(turns, next)
	}
	return turns, gap
}

func (t liveTurn) project(prev domain.Turn) domain.Turn {
	next := domain.Turn{ID: t.ID, Prompt: t.Prompt, SentAt: t.SentAt, Status: t.Status, Error: t.Error, Events: t.Events}
	text := domain.TurnText(next)
	if t.Output != "" && text == "" {
		text = t.Output
		next.Events = append(slices.Clip(next.Events), domain.Event{"type": "text", "text": text})
	}
	if prev.ID == "" {
		return next
	}
	next.Attachments = prev.Attachments
	next.Prompt = prev.Prompt
	if prev.SentAt != "" {
		next.SentAt = prev.SentAt
	}
	shown := domain.TurnText(prev)
	switch {
	case !strings.HasPrefix(text, shown):
		next.Events = prev.Events
	case t.Truncated || !slices.ContainsFunc(next.Events, func(e domain.Event) bool { return e["type"] != "text" }):
		next.Events = prev.Events
		if len(text) > len(shown) {
			next.Events = append(slices.Clip(prev.Events), domain.Event{"type": "text", "text": text[len(shown):]})
		}
	}
	return next
}

func (s liveSession) canCompose() bool {
	if !s.canExecute() || s.TurnID == "" {
		return false
	}
	if s.RewindTurnID != "" {
		return s.Scope == "full" && s.CanSend
	}
	return s.CanSend || s.CanEnqueue
}

func (s liveSession) canEditModel() bool {
	return s.canCompose() && s.CanChangeModel && s.CanSend
}

func (s liveSession) rewindable() bool {
	return s.canExecute() && s.Scope == "full" && s.CanRewind && s.RewindTurnID == "" && s.TurnID != ""
}

func (s liveSession) canExecute() bool {
	return s.Online && s.DeviceID != "" && s.Name != "" && (s.Scope == "execute" || s.Scope == "full")
}

func (s liveSession) allows(c liveControl) bool {
	if !s.canExecute() || s.TurnID == "" {
		return false
	}
	base := c
	base.Prompt, base.RequestID, base.OptionID = "", "", ""
	if c.Model != nil || c.Effort != nil || c.Fast != nil {
		if c.Action != "send" || !s.canEditModel() || c.Model == nil || c.Effort == nil || c.Fast == nil {
			return false
		}
		base.Model, base.Effort, base.Fast = nil, nil, nil
	}
	if c.Action == "rewind" {
		base.TargetTurnID = ""
	}
	if base != s.command(c.Action) {
		return false
	}
	if s.RewindTurnID != "" && (s.Scope != "full" || c.Action != "send" && c.Action != "undoRewind") {
		return false
	}
	switch c.Action {
	case "rewind":
		return s.rewindable() && c.TargetTurnID != ""
	case "undoRewind":
		return s.Scope == "full" && s.RewindTurnID != "" && s.CanUndoRewind
	case "send":
		return s.CanSend && strings.TrimSpace(c.Prompt) != ""
	case "enqueue":
		return s.CanEnqueue && s.TurnID != "" && strings.TrimSpace(c.Prompt) != ""
	case "stop":
		return s.CanStop && s.TurnID != ""
	case "answer":
		if s.Scope != "full" || !s.CanAnswer || s.TurnID == "" || c.RequestID == "" || c.OptionID == "" {
			return false
		}
		for _, a := range s.Approvals {
			if a.RequestID == c.RequestID {
				for _, o := range a.Options {
					if o.OptionID == c.OptionID && a.permits(o) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (r liveRef) path(root string) string {
	key, _ := json.Marshal(r)
	return filepath.Join(root, "local", fmt.Sprintf("gtk-control-%x.json", sha256.Sum256(key)))
}

func (r liveRef) restore(root string) (*liveControl, error) {
	data, err := os.ReadFile(r.path(root))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c liveControl
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	if c.liveRef != r || c.DeviceID == "" || c.Name == "" || c.Action == "" {
		return nil, errors.New("invalid pending control")
	}
	return &c, nil
}

// Publish a complete private record without replacing an unresolved action.
func (c liveControl) save(root string) error {
	path := c.path(root)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".gtk-control-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(c)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Link(f.Name(), path); err != nil {
		return err
	}
	return syncControlDir(dir)
}

func syncControlDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (c liveControl) remove(root string) error {
	saved, err := c.liveRef.restore(root)
	if err != nil {
		return err
	}
	if saved == nil || !reflect.DeepEqual(*saved, c) {
		return errors.New("pending control changed")
	}
	path := c.path(root)
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncControlDir(filepath.Dir(path))
}

type liveResult struct {
	Outcome, Problem string
	saveErr, rpcErr  error
}

func (c liveControl) issue(ctx context.Context, root, method string, call func(context.Context, string, any, any) error) (result liveResult) {
	if result.saveErr = c.save(root); result.saveErr != nil {
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if method == "targets.answer" {
		args := params{"name": c.Name, "deviceId": c.DeviceID, "id": c.ID, "turnId": c.TurnID, "requestId": c.RequestID, "optionId": c.OptionID}
		result.rpcErr = call(ctx, method, args, nil)
		if result.rpcErr == nil {
			result.Outcome = "accepted"
		}
	} else {
		// The rewind ID distinguishes local drafts. The owner checks the tip and draft generation.
		c.RewindTurnID = ""
		result.rpcErr = call(ctx, method, c, &result)
	}
	var rpc *socketclient.RPCError
	// targets.answer also forwards definitive owner rejections.
	if errors.As(result.rpcErr, &rpc) {
		switch rpc.Code {
		case "request_too_large", "capacity", "quota_exhausted", "unauthorized":
			return liveResult{Outcome: "rejected", Problem: rpc.Code}
		case "forbidden", "read_only", "conflict", "not_found":
			return liveResult{Outcome: "rejected", Problem: "changed"}
		case "invalid_params":
			return liveResult{Outcome: "rejected", Problem: "invalid"}
		}
	}
	return result
}

type liveState struct {
	draftPath             string
	draftsDirty, accepted bool
	text                  map[liveTarget]string
	contexts              map[liveTarget]liveControl
	pending               *liveControl
	busy                  bool
	message               string
	storageErr            error
}

func (s *liveState) locked() bool {
	return s.busy || s.pending != nil || s.storageErr != nil
}

func (s *liveState) edit(c liveControl, text string) {
	if s.contexts == nil {
		s.contexts = make(map[liveTarget]liveControl)
	}
	if strings.TrimSpace(text) == "" {
		delete(s.contexts, c.liveTarget)
	} else if s.contexts[c.liveTarget].Action == "" {
		c.Prompt = ""
		s.contexts[c.liveTarget] = c
	}
	s.text[c.liveTarget] = text
	s.persistDrafts()
}

func (s *liveState) persistDrafts() {
	if s.draftPath == "" {
		return
	}
	var drafts []liveControl
	for target, c := range s.contexts {
		c.Prompt = s.text[target]
		drafts = append(drafts, c)
	}
	s.storageErr = saveJSON(s.draftPath, drafts)
	s.draftsDirty = s.storageErr != nil
}

func (s *liveState) needsReview(c liveControl) bool {
	initial, ok := s.contexts[c.liveTarget]
	c.Prompt = ""
	return ok && initial != c
}

func (s liveSession) promptCommand() liveControl {
	if s.CanEnqueue && s.RewindTurnID == "" {
		return s.command("enqueue")
	}
	return s.command("send")
}

func (s *liveState) restore(root string, r liveRef) {
	// Retry the in-memory edit before reading stale drafts from disk.
	if s.draftsDirty {
		s.persistDrafts()
		if s.storageErr != nil {
			return
		}
	}
	if s.accepted && s.pending != nil {
		saved, err := r.restore(root)
		if err != nil {
			s.storageErr = err
			return
		}
		if saved != nil && reflect.DeepEqual(*saved, *s.pending) {
			s.clearPending(root, *s.pending)
			if s.storageErr != nil {
				return
			}
		}
		s.accepted = false
	}
	s.draftPath = r.path(root) + ".drafts"
	data, err := os.ReadFile(s.draftPath)
	if err == nil {
		var drafts []liveControl
		if s.storageErr = json.Unmarshal(data, &drafts); s.storageErr != nil {
			return
		}
		if s.contexts == nil {
			s.contexts = make(map[liveTarget]liveControl)
		}
		for _, c := range drafts {
			if c.liveRef != r {
				s.storageErr = errors.New("invalid draft owner")
				return
			}
			if _, exists := s.text[c.liveTarget]; !exists {
				s.text[c.liveTarget] = c.Prompt
				c.Prompt = ""
				s.contexts[c.liveTarget] = c
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		s.storageErr = err
		return
	}
	s.pending, s.storageErr = r.restore(root)
	if c := s.pending; c != nil && c.Prompt != "" && s.text[c.liveTarget] == "" {
		base := *c
		base.Model, base.Effort, base.Fast = nil, nil, nil
		s.edit(base, c.Prompt)
	}
}

func (s *liveState) finish(root string, c liveControl, outcome string, err error) {
	s.busy = false
	if err != nil || (outcome != "accepted" && outcome != "rejected") {
		return
	}
	draft := s.contexts[c.liveTarget]
	undo := c.Action == "undoRewind" && draft.TurnID == c.TurnID && draft.DraftGeneration == c.DraftGeneration
	if outcome == "accepted" && (undo || c.Prompt != "" && s.text[c.liveTarget] == c.Prompt) {
		s.accepted = true
		delete(s.text, c.liveTarget)
		delete(s.contexts, c.liveTarget)
		s.persistDrafts()
		if s.storageErr != nil {
			return
		}
	}
	s.clearPending(root, c)
}

func (s *liveState) clearPending(root string, c liveControl) {
	s.storageErr = c.remove(root)
	if s.storageErr == nil {
		s.pending = nil
		s.accepted = false
	}
}

func liveAction(action string) string {
	switch action {
	case "rewind":
		return tr("Rewind")
	case "undoRewind":
		return tr("Undo rewind")
	case "send":
		return tr("Send")
	case "enqueue":
		return tr("Queue")
	case "stop":
		return tr("Stop current run")
	case "answer":
		return tr("Send answer")
	}
	return action
}

func liveProblem(code string) string {
	switch code {
	case "":
		return ""
	case "unpaired":
		return tr("Pair this computer with the owner in Settings.")
	case "ambiguous":
		return tr("Several registrations match. Remove duplicate registrations in Settings.")
	case "offline":
		return tr("The owner is offline. Check the network and the owner's daemon.")
	case "unauthorized":
		return tr("Access denied. Check the pairing and permissions on the owner.")
	case "unsupported":
		return tr("Live control is unavailable. Update Shiori on both computers.")
	case "mismatch":
		return tr("The owner or session did not match. Check the registration and sync again.")
	case "archived":
		return tr("Restore the archived session on the owner.")
	case "scope":
		return tr("Insufficient access. Ask the owner for Execute or Full access. Answers require Full access.")
	case "project":
		return tr("Allow remote execution for this project in Device Sharing on the owner.")
	case "mode":
		return tr("Choose a remote-compatible permission mode on the owner.")
	case "provider":
		return tr("The provider is unavailable. Check its settings on the owner.")
	case "rewind":
		return tr("Resolve the rewind on the owner before continuing.")
	case "recovery":
		return tr("Complete session recovery on the owner.")
	case "worker":
		return tr("The worker is unavailable. Check the running session on the owner.")
	case "no_turn":
		return tr("No active turn. Check the latest session state.")
	case "changed":
		return tr("The session changed. Review the latest state before acting.")
	case "quota_exhausted":
		return tr("Usage limit reached")
	case "capacity":
		return tr("Busy")
	case "request_too_large":
		return tr("Request too large")
	case "invalid":
		return tr("Invalid request. Check the prompt and the selected operation.")
	default:
		return tr("Check the session on the owner before taking further action.")
	}
}
