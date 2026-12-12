package app

import (
	"context"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/webhook"
)

func (j *uiRun) stopNotifications() {
	if j == nil {
		return
	}
	j.notificationMu.Lock()
	j.notificationStopped = true
	if j.notificationCancel != nil {
		j.notificationCancel()
	}
	j.notificationMu.Unlock()
}

// startNotification commits a waiting attempt while serialized with stop.
// The caller performs network I/O only after this function returns.
func (j *uiRun) startNotification(check func() bool) (context.Context, bool) {
	if j == nil {
		return context.Background(), check()
	}
	j.notificationMu.Lock()
	defer j.notificationMu.Unlock()
	if j.notificationStopped || j.notificationContext != nil && j.notificationContext.Err() != nil || !check() {
		return nil, false
	}
	if j.notificationContext == nil {
		j.notificationContext, j.notificationCancel = context.WithCancel(context.Background())
	}
	if j.notificationContext.Err() != nil {
		return nil, false
	}
	return j.notificationContext, true
}

// notifySavedPermissions only sends fields displayed on an approval card.
func notifySavedPermissions(store *state.Store, started state.Started, job *uiRun, events []state.Event) {
	for _, item := range events {
		event := item.Value
		id, _ := event["requestId"].(string)
		if event["type"] != "permission" || event["decision"] != nil || id == "" {
			continue
		}
		title, _ := event["title"].(string)
		options := []map[string]string{}
		if raw, ok := event["options"].([]any); ok {
			for _, entry := range raw {
				value, ok := entry.(map[string]any)
				if !ok {
					continue
				}
				option := map[string]string{}
				for _, key := range []string{"optionId", "name", "kind"} {
					if v, ok := value[key].(string); ok {
						option[key] = v
					}
				}
				options = append(options, option)
			}
		}
		command, _ := event["command"].(string)
		permission := webhook.Permission{RequestID: id, Title: title, Command: command, Options: options, Masked: event["masked"] == true}
		go func() {
			var notification *state.WebhookNotification
			var thread domain.Thread
			var project *domain.ProjectRef
			var repoKey string
			ctx, allowed := job.startNotification(func() bool {
				err := store.Update(func(tx *state.Tx) error {
					var err error
					notification, err = tx.ClaimWebhookPermission(started.Thread.ID, started.Run.TurnID, id)
					if err != nil || notification == nil {
						return err
					}
					thread, err = tx.Get(started.Thread.ID, nil)
					if err != nil {
						return err
					}
					repoKey = tx.ThreadRepoKey(thread.ID)
					projects, err := tx.Projects()
					if err != nil {
						return err
					}
					for _, p := range projects {
						if p.Cwd == thread.Cwd {
							project = &domain.ProjectRef{ID: p.ID, Name: p.Name}
							break
						}
					}
					return nil
				})
				return err == nil && notification != nil
			})
			if !allowed {
				return
			}
			_ = webhook.NotifyPermission(ctx, store.Root(), notification.Override, repoKey, thread, started.Run.TurnID, project, permission)
		}()
	}
}
