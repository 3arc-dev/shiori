package cli

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

func (c *commandLine) subsession(args []string) error {
	if len(args) == 0 {
		_, err := io.WriteString(c.out, commandHelp("subsession"))
		return err
	}
	switch args[0] {
	case "spawn":
		return c.spawnSubsession(args[1:])
	case "wait":
		return c.waitSubsessions(args[1:])
	default:
		return fmt.Errorf("unknown subsession subcommand: %s", args[0])
	}
}

func (c *commandLine) spawnSubsession(args []string) error {
	opts, err := parse(args, "parent request-id provider model effort title", "json suggest-next no-suggest-next")
	if err != nil {
		return err
	}
	if opts.help {
		_, err := io.WriteString(c.out, commandHelp("subsession"))
		return err
	}
	parent := opts.get("parent")
	if !domain.ValidThreadRef(parent) {
		return errors.New("Specify a valid parent session ID with --parent")
	}
	if len(opts.args) > 1 {
		return errors.New("Specify exactly one prompt")
	}
	request := state.SubagentRequest{
		SuggestNext: opts.suggestNext,
		RequestID:   opts.get("request-id"), Provider: opts.get("provider"),
		Model: opts.get("model"), Effort: opts.get("effort"), Title: opts.get("title"),
	}
	if !opts.has("request-id") {
		request.RequestID, err = domain.NewID()
		if err != nil {
			return err
		}
	}
	if len(opts.args) == 0 || opts.args[0] == "-" {
		prompt, err := io.ReadAll(io.LimitReader(c.in, (128<<10)+1))
		if err != nil {
			return err
		}
		request.Prompt = string(prompt)
	} else {
		request.Prompt = opts.args[0]
	}
	if err := c.open(); err != nil {
		return err
	}
	result, err := app.SpawnSubsession(c.store, launchSubagentWorker, func(tx *state.Tx, reserver runner.Identity) (state.SubagentRecord, uint64, error) {
		return tx.ReserveCLISubagent(parent, request, reserver, time.Now())
	})
	if err != nil {
		return err
	}
	if opts.flag("json") {
		err = c.json(result)
	} else {
		_, err = fmt.Fprintf(c.out, "session: %s\nstatus: %s\n", result.ThreadID, result.Status)
	}
	if err != nil {
		return err
	}
	if result.Error != "" {
		return errors.New(result.Error)
	}
	return nil
}

func (c *commandLine) waitSubsessions(args []string) error {
	opts, err := parse(args, "timeout", "json")
	if err != nil {
		return err
	}
	if opts.help {
		_, err := io.WriteString(c.out, commandHelp("subsession"))
		return err
	}
	if len(opts.args) < 1 || len(opts.args) > app.MaxSubsessionWaitIDs {
		return fmt.Errorf("Specify 1 to %d subsession IDs", app.MaxSubsessionWaitIDs)
	}
	timeout := app.DefaultSubsessionWaitSecs
	if opts.has("timeout") {
		timeout, err = strconv.Atoi(opts.get("timeout"))
		if err != nil || timeout < 0 || timeout > app.MaxSubsessionWaitSecs {
			return fmt.Errorf("--timeout must be an integer from 0 to %d", app.MaxSubsessionWaitSecs)
		}
	}
	if err := c.open(); err != nil {
		return err
	}
	ids := make([]string, 0, len(opts.args))
	seen := make(map[string]bool, len(opts.args))
	if err := c.read(func(tx *state.Tx) error {
		for _, ref := range opts.args {
			id := domain.NormalizeThreadRef(ref)
			record, err := tx.Subagent(id)
			if err != nil {
				return err
			}
			if prefix, _ := domain.SplitThreadRef(ref); record == nil || prefix != "" {
				id, err = tx.ResolveThreadID(ref)
				if err != nil {
					return fmt.Errorf("subsession %s: %w", ref, err)
				}
			}
			if seen[id] {
				return fmt.Errorf("duplicate subsession ID: %s", ref)
			}
			seen[id] = true
			ids = append(ids, id)
		}
		return nil
	}); err != nil {
		return err
	}
	results, err := app.WaitSubsessions(c.ctx, c.store, ids, time.Duration(timeout)*time.Second, nil)
	if err != nil {
		return err
	}
	if opts.flag("json") {
		return c.json(map[string]any{"subsessions": results})
	}
	for _, result := range results {
		if _, err := fmt.Fprintf(c.out, "%s\t%s\n", result.ThreadID, result.Status); err != nil {
			return err
		}
		if err := c.writeBody(result.Answer + result.Error); err != nil {
			return err
		}
	}
	return nil
}
