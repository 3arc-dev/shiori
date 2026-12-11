package state

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/3arc-dev/shiori/internal/domain"
)

// WebhookNotification records the opt-in and optional destination for one turn.
type WebhookNotification struct {
	Override           string   `json:"override,omitempty"`
	PermissionRequests []string `json:"permissionRequests,omitempty"`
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

// ClaimWebhookPermission records an attempt without consuming the completion opt-in.
func (tx *Tx) ClaimWebhookPermission(threadID, turnID, requestID string) (*WebhookNotification, error) {
	if !domain.ValidID(threadID) || !domain.ValidID(turnID) || requestID == "" {
		return nil, domain.ErrConflict
	}
	child, err := tx.Subagent(threadID)
	if err != nil || child != nil {
		return nil, err
	}
	var n WebhookNotification
	path := filepath.Join(tx.store.root, "local", "webhook-turns", turnID+".json")
	if err := readJSON(path, &n, true); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if slices.Contains(n.PermissionRequests, requestID) {
		return nil, nil
	}
	n.PermissionRequests = append(n.PermissionRequests, requestID)
	if err := writeJSON(path, n, false); err != nil {
		return nil, err
	}
	return &n, nil
}
