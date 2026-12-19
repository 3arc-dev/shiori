package cli

import (
	"errors"
	"fmt"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func (c *commandLine) answerPermission(args []string) error {
	if len(args) != 3 || !domain.ValidThreadRef(args[0]) || args[1] == "" || args[2] == "" {
		return errors.New("Usage: shiori answer <session-id> <request-id> <option-id>")
	}
	if err := c.open(); err != nil {
		return err
	}
	var thread domain.Thread
	if err := c.read(func(tx *state.Tx) error {
		id, err := tx.ResolveThreadID(args[0])
		if err != nil {
			return err
		}
		thread, err = tx.Get(id, nil)
		return err
	}); err != nil {
		return err
	}
	if thread.ReadOnly || thread.Status != "waiting_permission" || len(thread.Turns) == 0 {
		return domain.ErrConflict
	}
	turn := thread.Turns[len(thread.Turns)-1]
	found := false
	for _, event := range turn.Events {
		if event["type"] != "permission" || event["requestId"] != args[1] || event["decision"] != nil {
			continue
		}
		options, _ := event["options"].([]any)
		for _, raw := range options {
			option, _ := raw.(map[string]any)
			if option["optionId"] == args[2] {
				found = true
			}
		}
	}
	if !found {
		return domain.ErrConflict
	}
	if err := app.AnswerPermissionSocket(c.ctx, c.store.Root(), thread.ID, turn.ID, args[1], args[2]); err != nil {
		return fmt.Errorf("could not submit the approval response: %w", err)
	}
	_, err := fmt.Fprintln(c.out, "Response sent")
	return err
}
