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
	live, err := tx.LivePendingPermission(threadID, turnID, requestID)
	if err != nil || !live {
		return nil, err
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

// LivePendingPermission checks the current turn and its unresolved events under
// the caller's state transaction. It does not reserve a network attempt.
func (tx *Tx) LivePendingPermission(threadID, turnID, requestID string) (bool, error) {
	if !domain.ValidID(threadID) || !domain.ValidID(turnID) || requestID == "" {
		return false, domain.ErrConflict
	}
	thread, err := tx.Get(threadID, nil)
	if err != nil {
		return false, err
	}
	if !thread.Running() || len(thread.Turns) == 0 {
		return false, nil
	}
	turn := thread.Turns[len(thread.Turns)-1]
	if turn.ID != turnID {
		return false, nil
	}
	for _, event := range turn.Events {
		if event["type"] == "permission" && event["requestId"] == requestID && event["decision"] == nil {
			return true, nil
		}
	}
	return false, nil
}
