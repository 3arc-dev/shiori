package app

import (
	"context"
	"github.com/3arc-dev/shiori/internal/notify"
	"github.com/3arc-dev/shiori/internal/state"
)

type mobileNotifications struct {
	dispatcher     *notify.Dispatcher
	includeProject bool
}

// enqueueSaved is called only after the output transaction succeeds.
func (n *mobileNotifications) enqueueSaved(store *state.Store, started state.Started, job *uiRun, events []state.Event, end *state.End) {
	var outgoing []notify.Event
	base := notify.Event{ThreadID: started.Thread.ID, Provider: started.Thread.Provider}
	if end != nil {
		switch end.Status {
		case "completed":
			base.Kind = notify.Completed
		case "error":
			base.Kind = notify.Error
		case "needs_permission":
			base.Kind = notify.NeedsPermission
		}
		if base.Kind != "" {
			outgoing = append(outgoing, base)
		}
	} else {
		for _, item := range events {
			event := item.Value
			if event["type"] != "permission" || event["decision"] != nil {
				continue
			}
			id, _ := event["requestId"].(string)
			e := base
			e.Kind, e.TurnID, e.RequestID = notify.WaitingPermission, started.Run.TurnID, id
			e.Start = func() (context.Context, bool) {
				return job.startNotification(func() bool {
					live := false
					err := store.Read(func(tx *state.Tx) error {
						var err error
						live, err = tx.LivePendingPermission(started.Thread.ID, started.Run.TurnID, id)
						return err
					})
					return err == nil && live
				})
			}
			outgoing = append(outgoing, e)
		}
	}
	if len(outgoing) == 0 {
		return
	}
	project := ""
	if n.includeProject {
		_ = store.Read(func(tx *state.Tx) error {
			projects, err := tx.Projects()
			if err != nil {
				return err
			}
			for _, p := range projects {
				if p.Cwd == started.Thread.Cwd {
					project = p.Name
					break
				}
			}
			return nil
		})
	}
	for _, event := range outgoing {
		event.Project = project
		n.dispatcher.Enqueue(event)
	}
}
