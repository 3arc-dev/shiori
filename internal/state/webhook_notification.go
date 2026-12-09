package state

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/3arc-dev/shiori/internal/domain"
)

// WebhookNotification records the opt-in and optional destination for one turn.
type WebhookNotification struct {
	Override string `json:"override,omitempty"`
}

func (tx *Tx) saveWebhookNotification(turnID string, notification WebhookNotification) error {
	return writeJSON(filepath.Join(tx.store.root, "local", "webhook-turns", turnID+".json"), notification, true)
}

// TakeWebhookNotification consumes the opt-in under the state write lock.
func (tx *Tx) TakeWebhookNotification(threadID, turnID string) (*WebhookNotification, error) {
	if !domain.ValidID(threadID) || !domain.ValidID(turnID) {
		return nil, domain.ErrConflict
	}
	child, err := tx.Subagent(threadID)
	if err != nil || child != nil {
		return nil, err
	}
	var notification WebhookNotification
	path := filepath.Join(tx.store.root, "local", "webhook-turns", turnID+".json")
	err = readJSON(path, &notification, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := removeFile(path); err != nil {
		return nil, err
	}
	return &notification, nil
}
