package state

import (
	"slices"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

// A rewind is a local draft edit until a replacement turn commits. Keep the
// previous session out of the active settings even if the provider is unchanged.
type pendingRewind struct {
	TurnID         string                    `json:"turnId"`
	RestoreDraft   bool                      `json:"restoreDraft,omitempty"`
	BaseGeneration uint64                    `json:"baseGeneration"`
	Previous       domain.Draft              `json:"previous"`
	HadDraft       bool                      `json:"hadDraft"`
	SessionID      *string                   `json:"sessionId,omitempty"`
	PermissionMode string                    `json:"permissionMode"`
	Commands       []domain.AvailableCommand `json:"commands,omitempty"`
}

func beforePrompt(turns []domain.Turn, id string) ([]domain.Turn, error) {
	i := slices.IndexFunc(turns, func(t domain.Turn) bool { return t.ID == id })
	if i < 0 {
		return nil, domain.ErrConflict
	}
	return turns[:i:i], nil
}

func (tx *Tx) Rewind(id, turnID, lastTurnID string, expected uint64, now time.Time) (uint64, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return 0, err
	}
	turns := h.thread.Turns
	if local.Rewind != nil || h.thread.Running() || len(turns) == 0 || turns[len(turns)-1].ID != lastTurnID || domain.StringValue(h.thread.ArchivedAt) != nil || domain.StringValue(local.ArchivedAt) != nil {
		return 0, domain.ErrConflict
	}
	turn := findTurn(turns, turnID)
	if turn == nil {
		return 0, domain.ErrConflict
	}
	current, err := tx.DraftGeneration(id)
	if err != nil {
		return 0, err
	}
	if current != expected {
		return 0, domain.ErrConflict
	}
	queue, err := tx.loadQueue(id)
	if err != nil {
		return 0, err
	}
	records, err := tx.loadHandoffs(id)
	if err != nil {
		return 0, err
	}
	run, err := tx.run(id)
	if err != nil {
		return 0, err
	}
	if run != nil || len(queue) > 0 || activeHandoff(records) != nil {
		return 0, domain.ErrConflict
	}
	if err := tx.checkApprovalOutcomeRecovery(id); err != nil {
		return 0, err
	}

	settings := domain.Draft{Provider: local.Metadata.Provider, Model: local.Model, Effort: local.Effort, Fast: local.Fast != nil && *local.Fast}
	previous := settings
	if current != 0 {
		previous = *local.Draft
	}
	local.Rewind = &pendingRewind{TurnID: turnID, BaseGeneration: h.generation, Previous: previous, HadDraft: current != 0, SessionID: local.SessionID, PermissionMode: local.PermissionMode, Commands: local.AvailableCommands}
	local.SessionID, local.AvailableCommands = nil, nil
	settings.Prompt, settings.Attachments = turn.Prompt, turn.Attachments
	local.Draft = &settings
	return tx.saveRewind(id, local, now)
}

func (tx *Tx) UndoRewind(id string, expected uint64, now time.Time) (uint64, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return 0, err
	}
	rewind := local.Rewind
	if rewind == nil || local.Generation != expected || h.thread.Running() {
		return 0, domain.ErrConflict
	}
	prev := rewind.Previous
	local.Metadata.Provider, local.Model, local.Effort, local.Fast = prev.Provider, prev.Model, prev.Effort, &prev.Fast
	local.SessionID, local.PermissionMode, local.AvailableCommands = rewind.SessionID, rewind.PermissionMode, rewind.Commands
	local.Draft, local.Rewind = nil, nil
	if rewind.HadDraft {
		local.Draft = &prev
	}
	return tx.saveRewind(id, local, now)
}

func (tx *Tx) saveRewind(id string, local *localThread, now time.Time) (uint64, error) {
	local.Generation++
	if local.Generation == 0 {
		return 0, domain.ErrConflict
	}
	local.UpdatedAt = domain.Timestamp(now)
	if err := writeJSON(tx.localFile(id), local, false); err != nil {
		return 0, err
	}
	if local.Draft == nil {
		return 0, nil
	}
	return local.Generation, nil
}

// LatestTurnID is the committed tip even while the editor shows a rewind prefix.
func (tx *Tx) LatestTurnID(id string) string {
	turns := tx.history[id].thread.Turns
	if len(turns) == 0 {
		return ""
	}
	return turns[len(turns)-1].ID
}

// RestrictRemoteRewind keeps a local edit private from devices without Full
// access to this project. Those devices can still read the committed history.
func (tx *Tx) RestrictRemoteRewind(t *domain.Thread, deviceID string, scope domain.RemoteScope) bool {
	if t.RewindTurnID == "" || (scope.Covers(domain.RemoteFull) && tx.ValidateRemoteAccess(*t, deviceID, domain.RemoteFull) == nil) {
		return false
	}
	h := tx.history[t.ID].thread
	t.Turns, t.Status, t.Error, t.ErrorKind, t.ErrorResetAt = h.Turns, h.Status, h.Error, h.ErrorKind, h.ErrorResetAt
	t.RewindTurnID, t.Draft, t.DraftGeneration = "", nil, 0
	return true
}
