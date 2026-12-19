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
	for _, msg := range file.Messages {
		if !domain.ValidID(msg.ID) || !domain.ValidTime(msg.CreatedAt) ||
			!domain.HasPrompt(msg.Prompt, msg.Attachments) || !domain.ValidAttachments(msg.Attachments) {
			return nil, fmt.Errorf("Invalid message queue for session %s", id)
		}
	}
	// A result may be delivered as a new turn or as an event in a live turn.
	// If the core stopped before removing it, replay skips the delivered item.
	return slices.DeleteFunc(file.Messages, func(msg domain.QueuedMessage) bool {
		return (msg.Remote || isSubagentResult(msg)) && tx.hasDeliveredSubagentResult(id, msg.ID)
	}), nil
}

func (tx *Tx) hasDeliveredSubagentResult(id, messageID string) bool {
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
	return writeJSON(tx.queueFile(id), queueFile{Version: queueVersion, Messages: messages}, false)
}

func (tx *Tx) Enqueue(id, prompt string, attachments []domain.Attachment, now time.Time) (domain.QueuedMessage, error) {
	return tx.enqueue(id, prompt, attachments, now, false)
}

func (tx *Tx) EnqueueRemote(id, prompt string, now time.Time) (domain.QueuedMessage, error) {
	return tx.enqueue(id, prompt, nil, now, true)
}

func (tx *Tx) enqueue(id, prompt string, attachments []domain.Attachment, now time.Time, remote bool) (domain.QueuedMessage, error) {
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
		ID:          msgID,
		Remote:      remote,
		Prompt:      prompt,
		Attachments: attachments,
		CreatedAt:   domain.Timestamp(now),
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
	if domain.ProviderDisabled(local.Metadata.Provider) {
		return Started{}, false, domain.ProviderDisabledError(local.Metadata.Provider)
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
		if err := tx.ValidateRemoteExecution(t); err != nil {
			if messageID != "" || !errors.Is(err, ErrRemoteForbidden) {
				return Started{}, false, err
			}
			nextLocal := slices.IndexFunc(messages[index+1:], func(item domain.QueuedMessage) bool { return !item.Remote })
			if nextLocal < 0 {
				return Started{}, false, err
			}
			index += nextLocal + 1
			msg = messages[index]
		}
	}
	draft := domain.Draft{
		Provider:    local.Metadata.Provider,
		Prompt:      msg.Prompt,
		Attachments: msg.Attachments,
		Model:       local.Model,
		Effort:      local.Effort,
		Fast:        local.Fast != nil && *local.Fast,
	}
	var started Started
	preserveDraft := msg.Remote || isSubagentResult(msg)
	if preserveDraft {
		// Remote reservations and subsession results keep the separate user draft.
		generation := h.generation + 1
		if generation == 0 {
			return Started{}, false, domain.ErrConflict
		}
		if local.Draft != nil && local.Generation == generation {
			local.Generation++
			if local.Generation == 0 {
				return Started{}, false, domain.ErrConflict
			}
		}
		local.Generation = max(local.Generation, generation)
		started, err = tx.startDraftRun(id, h, local, generation, draft, owner, now, msg.ID)
	} else {
		local.Draft = &draft
		local.UpdatedAt = domain.Timestamp(now)
		local.Generation++
		if local.Generation == 0 {
			return Started{}, false, domain.ErrConflict
		}
		if err := writeJSON(tx.localFile(id), local, false); err != nil {
			return Started{}, false, err
		}
		started, err = tx.startRun(id, local.Generation, owner, now)
	}
	if err != nil {
		return Started{}, false, err
	}
	remaining := append(messages[:index:index], messages[index+1:]...)
	if err := tx.writeQueue(id, remaining); err != nil {
		if !preserveDraft {
			return Started{}, false, err
		}
		// The run is committed. It can execute even if deleting its queue item
		// fails, since loadQueue will hide the item by its committed turn ID.
	}
	// Reload thread so QueuedMessages reflects the popped queue.
	started.Thread, err = tx.Get(id, nil)
	return started, true, err
}
