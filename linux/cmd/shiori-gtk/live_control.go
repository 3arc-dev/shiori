package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	Name     string `json:"name"`
	DeviceID string `json:"deviceId"`
}

type liveTurn struct {
	ID, Prompt, Output, Status, Error string
	Truncated                         bool
}

type liveApproval struct {
	RequestID, Title, Command, ApprovalSummary, ApprovalReason string
	ApprovalDanger, ApprovalDangerThreshold                    *int
	Options                                                    []liveOption
}

type liveOption struct{ OptionID, Name, Kind string }

func (a liveApproval) score() (string, bool) {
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
	text := approvalTitle(a.Title) + tr("\nRequest ID: ") + a.RequestID
	for _, value := range []string{a.ApprovalSummary, a.ApprovalReason} {
		if value != "" {
			text += "\n" + approvalMessage(value)
		}
	}
	if a.Command != "" {
		text += tr("\nCommand:\n") + a.Command
	}
	return text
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

type liveSession struct {
	liveTarget
	Online                                                   bool
	Scope, Status, Provider, PermissionMode, TurnID, Problem string
	DraftGeneration                                          uint64
	QueuedCount                                              *int64
	CanSend, CanEnqueue, CanStop, CanAnswer                  bool
	Turns                                                    []liveTurn
	Approvals                                                []liveApproval
}

// Keep the exact displayed preconditions, including generation zero. Never
// reconstruct a command from a later poll or replay a saved request.
type liveControl struct {
	liveTarget
	Action          string `json:"action"`
	TurnID          string `json:"turnId"`
	Provider        string `json:"provider"`
	PermissionMode  string `json:"permissionMode"`
	DraftGeneration uint64 `json:"draftGeneration"`
	Prompt          string `json:"prompt,omitempty"`
	RequestID       string `json:"requestId,omitempty"`
	OptionID        string `json:"optionId,omitempty"`
}

func (s liveSession) command(action string) liveControl {
	return liveControl{liveTarget: s.liveTarget, Action: action, TurnID: s.TurnID,
		Provider: s.Provider, PermissionMode: s.PermissionMode, DraftGeneration: s.DraftGeneration}
}

// The detail can be paged. Stop at the newest shared turn, including
// only the unseen suffix of a turn still running in the replica.
func (s liveSession) updates(synced []domain.Turn) []liveTurn {
	known := make(map[string]domain.Turn, len(synced))
	for _, t := range synced {
		known[t.ID] = t
	}
	var updates []liveTurn
	for i := len(s.Turns) - 1; i >= 0; i-- {
		t := s.Turns[i]
		if prior, ok := known[t.ID]; ok {
			if prior.Status == "running" {
				t.Prompt = ""
				suffix, ok := strings.CutPrefix(t.Output, domain.TurnText(prior))
				t.Output = ""
				if ok {
					t.Output = suffix
				}
				updates = append(updates, t)
			}
			break
		}
		updates = append(updates, t)
	}
	return updates
}

func (s liveSession) canExecute() bool {
	return s.Online && s.DeviceID != "" && s.Name != "" && (s.Scope == "execute" || s.Scope == "full")
}

func (s liveSession) allows(c liveControl) bool {
	if !s.canExecute() {
		return false
	}
	base := c
	base.Prompt, base.RequestID, base.OptionID = "", "", ""
	if base != s.command(c.Action) {
		return false
	}
	switch c.Action {
	case "send":
		return s.CanSend && s.TurnID != "" && strings.TrimSpace(c.Prompt) != ""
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
					if o.OptionID == c.OptionID {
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
	if saved == nil || *saved != c {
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
	if s.CanEnqueue {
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
		if saved != nil && *saved == *s.pending {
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
		s.edit(*c, c.Prompt)
	}
}

func (s *liveState) finish(root string, c liveControl, outcome string, err error) {
	s.busy = false
	if err != nil || (outcome != "accepted" && outcome != "rejected") {
		return
	}
	if outcome == "accepted" && c.Prompt != "" && s.text[c.liveTarget] == c.Prompt {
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
		return tr("Allow remote execution for this project in Computers on the owner.")
	case "mode":
		return tr("Choose a remote-compatible mode on the owner or check permission inheritance for this project.")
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
