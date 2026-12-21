package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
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
	err := app.AnswerPermissionSocket(c.ctx, c.store.Root(), thread.ID, turn.ID, args[1], args[2])
	// Only a missing worker socket is known to precede submission. Never
	// retry a rejected answer or a request whose reply may have been lost.
	if errors.Is(err, os.ErrNotExist) {
		ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
		defer cancel()
		client, dialErr := socketapi.DialUI(ctx, c.store.Root())
		if dialErr != nil {
			return fmt.Errorf("no active worker socket and could not connect to the local daemon: %w", dialErr)
		}
		defer client.Close()
		err = client.Call(ctx, "threads.answerPermission", map[string]string{
			"id": thread.ID, "turnId": turn.ID, "requestId": args[1], "optionId": args[2],
		}, nil)
		if err != nil {
			return fmt.Errorf("approval response failed or reply lost: %w; check the session before retrying", err)
		}
	} else if err != nil {
		return fmt.Errorf("could not submit the approval response: %w", err)
	}
	_, err = fmt.Fprintln(c.out, "Response sent")
	return err
}
