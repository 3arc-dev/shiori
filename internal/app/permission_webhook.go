package app

import (
	"context"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/webhook"
)

// notifySavedPermissions only sends fields displayed on an approval card.
func notifySavedPermissions(store *state.Store, started state.Started, events []state.Event) {
	for _, item := range events {
		event := item.Value
		id, _ := event["requestId"].(string)
		if event["type"] != "permission" || event["decision"] != nil || id == "" {
			continue
		}
		var notification *state.WebhookNotification
		var thread domain.Thread
		var project *domain.ProjectRef
		var repoKey string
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
		if err != nil || notification == nil {
			continue
		}
		title, _ := event["title"].(string)
		// Only the option fields needed to answer are exposed, never provider metadata.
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
		permission := webhook.Permission{RequestID: id, Title: title, Command: command, Options: options}
		go func() {
			_ = webhook.NotifyPermission(context.Background(), store.Root(), notification.Override, repoKey, thread, started.Run.TurnID, project, permission)
		}()
	}
}
