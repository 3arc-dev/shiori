package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

// Store pending messages in unsynced files under local/queues/.
// The history and localThread schemas are independent of these records.

const (
	queueVersion      = 1
	maxQueuedMessages = 20
)

type queueFile struct {
	// Legacy remote entries lack an origin and cannot execute.
	Origins  map[string]string      `json:"origins,omitempty"`
	Version  int                    `json:"version"`
	Messages []domain.QueuedMessage `json:"messages"`
}

func (tx *Tx) queueFile(id string) string {
	return filepath.Join(tx.store.root, "local", "queues", id+".json")
}

func (tx *Tx) loadQueue(id string) ([]domain.QueuedMessage, error) {
	var file queueFile
	err := readJSON(tx.queueFile(id), &file, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || file.Version != queueVersion {
		return nil, fmt.Errorf("Invalid message queue for session %s", id)
	}
	for i, msg := range file.Messages {
		if msg.Remote {
			file.Messages[i].RemoteDeviceID = file.Origins[msg.ID]
		}
		if !domain.ValidID(msg.ID) || !domain.ValidTime(msg.CreatedAt) ||
			!domain.HasPrompt(msg.Prompt, msg.Attachments) || !domain.ValidAttachments(msg.Attachments) {
			return nil, fmt.Errorf("Invalid message queue for session %s", id)
		}
	}
	// A result may be delivered as a new turn or as an event in a live turn.
	// If the core stopped before removing it, replay skips the delivered item.
	return slices.DeleteFunc(file.Messages, func(msg domain.QueuedMessage) bool {
		return tx.hasDeliveredQueueItem(id, msg.ID)
	}), nil
}

func (tx *Tx) hasDeliveredQueueItem(id, messageID string) bool {
	for _, turn := range tx.history[id].thread.Turns {
		if turn.ID == messageID {
			return true
		}
		for _, event := range turn.Events {
			if event["type"] == "raw" && event["subtype"] == "steer" && event["queueMessageId"] == messageID {
				return true
			}
		}
	}
	return false
}

func (tx *Tx) writeQueue(id string, messages []domain.QueuedMessage) error {
	if len(messages) == 0 {
		return removeFile(tx.queueFile(id))
	}
	file := queueFile{Version: queueVersion, Messages: messages}
	for _, msg := range messages {
		if msg.Remote && msg.RemoteDeviceID != "" {
			if file.Origins == nil {
				file.Origins = make(map[string]string)
			}
			file.Origins[msg.ID] = msg.RemoteDeviceID
		}
	}
	return writeJSON(tx.queueFile(id), file, false)
}

func (tx *Tx) Enqueue(id, prompt string, attachments []domain.Attachment, now time.Time) (domain.QueuedMessage, error) {
	return tx.enqueue(id, prompt, attachments, now, "")
}

func (tx *Tx) EnqueueRemote(id, prompt, deviceID string, now time.Time) (domain.QueuedMessage, error) {
	if deviceID == "" {
		return domain.QueuedMessage{}, ErrRemoteForbidden
	}
	return tx.enqueue(id, prompt, nil, now, deviceID)
}

func (tx *Tx) enqueue(id, prompt string, attachments []domain.Attachment, now time.Time, deviceID string) (domain.QueuedMessage, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return domain.QueuedMessage{}, err
	}
	if local.Rewind != nil {
		return domain.QueuedMessage{}, domain.ErrConflict
	}
	if domain.ProviderDisabled(local.Metadata.Provider) {
		return domain.QueuedMessage{}, domain.ProviderDisabledError(local.Metadata.Provider)
	}
	if domain.StringValue(h.thread.ArchivedAt) != nil || domain.StringValue(local.ArchivedAt) != nil {
		return domain.QueuedMessage{}, domain.ErrConflict
	}
	if !domain.HasPrompt(prompt, attachments) {
		return domain.QueuedMessage{}, domain.Invalid("Prompt is empty")
	}
	if !domain.ValidAttachments(attachments) {
		return domain.QueuedMessage{}, domain.Invalid("Invalid attachment format, size, or count")
	}
	messages, err := tx.loadQueue(id)
	if err != nil {
		return domain.QueuedMessage{}, err
	}
	if len(messages) >= maxQueuedMessages {
		return domain.QueuedMessage{}, domain.Invalid(fmt.Sprintf("The message queue has reached its limit of %d items", maxQueuedMessages))
	}
	msgID, err := domain.NewID()
	if err != nil {
		return domain.QueuedMessage{}, err
	}
	msg := domain.QueuedMessage{
		ID:             msgID,
		Remote:         deviceID != "",
		RemoteDeviceID: deviceID,
		Prompt:         prompt,
		Attachments:    attachments,
		CreatedAt:      domain.Timestamp(now),
	}
	messages = append(messages, msg)
	if err := tx.writeQueue(id, messages); err != nil {
		return domain.QueuedMessage{}, err
	}
	return msg, nil
}

func (tx *Tx) Dequeue(id, messageID string) (domain.QueuedMessage, error) {
	if _, _, err := tx.owned(id); err != nil {
		return domain.QueuedMessage{}, err
	}
	if !domain.ValidID(messageID) {
		return domain.QueuedMessage{}, domain.Invalid("Invalid queue item ID")
	}
	messages, err := tx.loadQueue(id)
	if err != nil {
		return domain.QueuedMessage{}, err
	}
	for i, msg := range messages {
		if msg.ID == messageID {
			next := append(messages[:i:i], messages[i+1:]...)
			if err := tx.writeQueue(id, next); err != nil {
				return domain.QueuedMessage{}, err
			}
			return msg, nil
		}
	}
	return domain.QueuedMessage{}, domain.ErrNotFound
}

func (tx *Tx) QueuedMessage(id, messageID string) (domain.QueuedMessage, error) {
	if !domain.ValidID(id) || !domain.ValidID(messageID) {
		return domain.QueuedMessage{}, domain.Invalid("Invalid queue item ID")
	}
	h := tx.history[id]
	if h.deleted {
		return domain.QueuedMessage{}, domain.ErrNotFound
	}
	if h.thread.ID != "" && h.thread.OwnerMachineID != tx.store.machine {
		return domain.QueuedMessage{}, domain.ErrReadOnly
	}
	local, err := tx.readLocal(id)
	if err != nil {
		return domain.QueuedMessage{}, err
	}
	if local == nil && h.thread.ID == "" {
		return domain.QueuedMessage{}, domain.ErrNotFound
	}
	if domain.StringValue(h.thread.ArchivedAt) != nil || (local != nil && domain.StringValue(local.ArchivedAt) != nil) {
		return domain.QueuedMessage{}, domain.ErrConflict
	}
	messages, err := tx.loadQueue(id)
	if err != nil {
		return domain.QueuedMessage{}, err
	}
	for _, msg := range messages {
		if msg.ID == messageID {
			return msg, nil
		}
	}
	return domain.QueuedMessage{}, domain.ErrNotFound
}

// StartNextQueued pops the head of the thread's queue and starts a new turn
// atomically. Returns ok=false when the queue is empty.
func (tx *Tx) StartNextQueued(id string, owner runner.Identity, now time.Time) (Started, bool, error) {
	return tx.StartQueuedMessage(id, "", owner, now)
}

// StartQueuedMessage removes either the head (when messageID is empty) or the
// matching item from the thread's queue and starts it as a new turn atomically.
// Returns ok=false when the queue is empty and messageID is empty.
func (tx *Tx) StartQueuedMessage(id, messageID string, owner runner.Identity, now time.Time) (Started, bool, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return Started{}, false, err
	}
	if messageID != "" && !domain.ValidID(messageID) {
		return Started{}, false, domain.Invalid("Invalid queue item ID")
	}
	messages, err := tx.loadQueue(id)
	if err != nil {
		return Started{}, false, err
	}
	if len(messages) == 0 {
		if messageID != "" {
			return Started{}, false, domain.ErrNotFound
		}
		return Started{}, false, nil
	}
	if local.Rewind != nil {
		return Started{}, false, domain.ErrConflict
	}
	index := 0
	if messageID != "" {
		index = -1
		for i, item := range messages {
			if item.ID == messageID {
				index = i
				break
			}
		}
		if index < 0 {
			return Started{}, false, domain.ErrNotFound
		}
	}
	if h.thread.Running() || domain.StringValue(h.thread.ArchivedAt) != nil || domain.StringValue(local.ArchivedAt) != nil {
		return Started{}, false, domain.ErrConflict
	}
	msg := messages[index]
	if msg.Remote {
		t, err := tx.Get(id, nil)
		if err != nil {
			return Started{}, false, err
		}
		for msg.Remote {
			err := tx.ValidateQueuedRemote(t, msg, "queue.start")
			if err == nil {
				break
			}
			if messageID != "" || !errors.Is(err, ErrRemoteForbidden) || index+1 >= len(messages) {
				return Started{}, false, err
			}
			index++
			msg = messages[index]
		}
	}
	if !msg.Remote && !isSubagentResult(msg) {
		if err := tx.checkManualDraft(id, h); err != nil {
			return Started{}, false, err
		}
	}
	started, err := tx.startIndependent(id, h, local, msg, owner, now)
	if err != nil {
		return Started{}, false, err
	}
	remaining := append(messages[:index:index], messages[index+1:]...)
	// The turn is committed even if cleanup fails. loadQueue hides its ID.
	_ = tx.writeQueue(id, remaining)
	// Reload thread so QueuedMessages reflects the popped queue.
	started.Thread, err = tx.Get(id, nil)
	return started, true, err
}

// Continuation binds the command to the owner state shown in the remote editor.
type Continuation struct {
	Model          *string `json:"model,omitempty"`
	Effort         *string `json:"effort,omitempty"`
	Fast           *bool   `json:"fast,omitempty"`
	RewindTurnID   string  `json:"rewindTurnId,omitempty"`
	TurnID         string  `json:"turnId"`
	Provider       string  `json:"provider"`
	PermissionMode string  `json:"permissionMode"`
	Prompt         string  `json:"prompt"`
}

// ApplySettings resolves explicit defaults before quota and worker selection.
func (next Continuation) ApplySettings(t *domain.Thread) error {
	if next.Model != nil {
		t.Model = next.Model
		if *next.Model == "" {
			t.Model = nil
		}
		if !domain.ValidModel(t.Model) {
			return domain.Invalid("Invalid model")
		}
	}
	if next.Effort != nil {
		t.Effort = nil
		if *next.Effort != "" {
			if !domain.ValidEffort(*next.Effort) {
				return domain.Invalid("Invalid effort")
			}
			t.Effort = domain.StringJSON(*next.Effort)
		}
	}
	if next.Fast != nil {
		t.Fast = next.Fast
	}
	return nil
}

// StartContinuation runs in the same transaction as ValidateRemoteExecution.
func (tx *Tx) StartContinuation(t domain.Thread, expected uint64, next Continuation, owner runner.Identity, now time.Time) (Started, error) {
	h, local, err := tx.owned(t.ID)
	if err != nil {
		return Started{}, err
	}
	if len(h.thread.Turns) == 0 || h.thread.Turns[len(h.thread.Turns)-1].ID != next.TurnID ||
		t.RewindTurnID != next.RewindTurnID || t.CrashRecovery != nil || t.DraftGeneration != expected ||
		t.Provider != next.Provider || t.PermissionMode != next.PermissionMode {
		return Started{}, domain.ErrConflict
	}
	local.Model, local.Effort, local.Fast = t.Model, t.Effort, t.Fast
	if local.Rewind != nil {
		if local.Rewind.TurnID != next.RewindTurnID || local.Draft == nil || expected == 0 || expected == ^uint64(0) {
			return Started{}, domain.ErrConflict
		}
		if err := tx.checkManualDraft(t.ID, h); err != nil {
			return Started{}, err
		}
		draft := *local.Draft
		draft.Prompt, draft.Model, draft.Effort, draft.Fast = next.Prompt, t.Model, t.Effort, t.Fast != nil && *t.Fast
		if local.Rewind.HadDraft {
			if local.Rewind.Previous.Provider != t.Provider {
				return Started{}, domain.ErrConflict
			}
			local.Rewind.RestoreDraft = true
		}
		return tx.startDraftRun(t.ID, h, local, expected, draft, owner, now, "")
	}
	return tx.startIndependent(t.ID, h, local, domain.QueuedMessage{Prompt: next.Prompt}, owner, now)
}

// Queue items and direct continuations have their own payload. Keep a separate
// draft newer than the generation being published, including any attachments.
func (tx *Tx) startIndependent(id string, h historyThread, local *localThread, msg domain.QueuedMessage, owner runner.Identity, now time.Time) (Started, error) {
	if domain.ProviderDisabled(local.Metadata.Provider) {
		return Started{}, domain.ProviderDisabledError(local.Metadata.Provider)
	}
	draft := domain.Draft{
		Provider:    local.Metadata.Provider,
		Prompt:      msg.Prompt,
		Attachments: msg.Attachments,
		Model:       local.Model,
		Effort:      local.Effort,
		Fast:        local.Fast != nil && *local.Fast,
	}
	generation := h.generation + 1
	if generation == 0 {
		return Started{}, domain.ErrConflict
	}
	// Do not republish an already consumed draft if the history append fails.
	if local.Generation <= h.generation {
		local.Draft = nil
	} else if local.Draft != nil && local.Generation == generation {
		local.Generation++
		if local.Generation == 0 {
			return Started{}, domain.ErrConflict
		}
	}
	local.Generation = max(local.Generation, generation)
	return tx.startDraftRun(id, h, local, generation, draft, owner, now, msg.ID)
}
