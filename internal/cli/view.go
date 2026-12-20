package cli

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

type listItem struct {
	Ref            *domain.ThreadRef     `json:"ref,omitempty"`
	ParentHandoff  *domain.HandoffLink   `json:"parentHandoff,omitempty"`
	ChildHandoffs  []domain.HandoffLink  `json:"childHandoffs,omitempty"`
	SubagentFrom   string                `json:"subagentFrom,omitempty"`
	SubagentTo     []domain.SubagentLink `json:"subagentTo,omitempty"`
	ID             string                `json:"id"`
	ShortID        string                `json:"shortId,omitempty"`
	Status         string                `json:"status"`
	Provider       string                `json:"provider"`
	Title          string                `json:"title"`
	Cwd            string                `json:"cwd"`
	UpdatedAt      string                `json:"updatedAt"`
	LastTurnStatus *string               `json:"lastTurnStatus"`
	ErrorKind      domain.ErrorKind      `json:"errorKind,omitempty"`
	Error          string                `json:"error,omitempty"`
	ErrorResetAt   string                `json:"errorResetAt,omitempty"`
	Project        *domain.ProjectRef    `json:"project"`
	OwnerMachineID string                `json:"ownerMachineId"`
	ReadOnly       bool                  `json:"readOnly"`
	ArchiveExpired bool                  `json:"archiveExpired,omitempty"`
	RewindTurnID   string                `json:"rewindTurnId,omitempty"`
	ForkFrom       string                `json:"forkFrom,omitempty"`
	ForkTurnID     string                `json:"forkTurnId,omitempty"`
	HandoffFrom    string                `json:"handoffFrom,omitempty"`
	HandoffTo      []string              `json:"handoffTo,omitempty"`
	QueuedCount    int                   `json:"queuedCount,omitempty"`
	CrashRecovery  *domain.CrashRecovery `json:"crashRecovery,omitempty"`
}

func (c *commandLine) view(command string, args []string) error {
	var values, flags string
	switch command {
	case "list":
		values, flags = "project cwd since limit", "json archived"
	case "show":
		values, flags = "since", "last all json with-tool-logs"
	case "wait":
		values, flags = "timeout", "json"
	}
	opts, err := parse(args, values, flags)
	if err != nil {
		return err
	}
	if opts.help {
		_, err := fmt.Fprint(c.out, help)
		return err
	}
	if command == "list" && len(opts.args) != 0 {
		return errors.New("Unexpected arguments")
	}
	if command != "list" && (len(opts.args) != 1 || !domain.ValidThreadRef(opts.args[0])) {
		return errors.New("Specify a valid session ID")
	}
	if opts.flag("with-tool-logs") && opts.mode != "json" {
		return errors.New("--with-tool-logs requires --json")
	}
	var since time.Time
	if opts.has("since") {
		value := opts.get("since")
		since, err = time.Parse(time.RFC3339, value)
		if err != nil {
			d, err := time.ParseDuration(value)
			if err != nil || d <= 0 {
				return errors.New("--since requires an RFC3339 timestamp or a positive duration such as 2h or 30m")
			}
			since = time.Now().Add(-d)
		}
	}
	if err := c.open(); err != nil {
		return err
	}
	if command == "list" {
		return c.list(opts, since)
	}
	ref := opts.args[0]
	var id string
	var thread domain.Thread
	get := func() error {
		return c.read(func(tx *state.Tx) error {
			if id == "" {
				resolved, err := tx.ResolveThreadID(ref)
				if err != nil {
					return err
				}
				id = resolved
			}
			projects, err := tx.Projects()
			if err != nil {
				return err
			}
			thread, err = tx.Get(id, projects)
			return err
		})
	}
	if err := get(); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			normalized := domain.NormalizeThreadRef(ref)
			if owner, found := c.turnOwner(normalized); found {
				return fmt.Errorf("%s identifies a turn in session %s. Use shiori show %s to view the session", normalized, owner, owner)
			}
		}
		return err
	}
	if command == "wait" {
		return c.wait(id, opts, get, &thread)
	}
	if opts.has("since") {
		thread.Turns = slices.DeleteFunc(thread.Turns, func(t domain.Turn) bool { return before(t.SentAt, since) })
		thread.QueuedMessages = slices.DeleteFunc(thread.QueuedMessages, func(m domain.QueuedMessage) bool { return before(m.CreatedAt, since) })
		if before(thread.UpdatedAt, since) {
			thread.Draft = nil
		}
	}
	if opts.mode == "json" && !opts.flag("with-tool-logs") {
		for i, turn := range thread.Turns {
			thread.Turns[i].Events = slices.DeleteFunc(turn.Events, func(e domain.Event) bool {
				switch e["type"] {
				case "text", "error", "permission", "status", "usage":
					return false
				}
				return true
			})
		}
	}
	if opts.mode != "json" {
		if link := thread.ParentHandoff; link != nil {
			if _, err := fmt.Fprintf(c.stderr, "handoffFrom: %s/%s\n", link.Parent.MachineID, link.Parent.ThreadID); err != nil {
				return err
			}
		}
		for _, link := range thread.ChildHandoffs {
			if _, err := fmt.Fprintf(c.stderr, "handoffTo: %s/%s\n", link.Child.MachineID, link.Child.ThreadID); err != nil {
				return err
			}
		}
		for _, child := range thread.HandoffTo {
			if _, err := fmt.Fprintf(c.stderr, "handoffTo: %s\n", child); err != nil {
				return err
			}
		}
		if thread.HandoffFrom != "" {
			if _, err := fmt.Fprintf(c.stderr, "handoffFrom: %s\n", thread.HandoffFrom); err != nil {
				return err
			}
		}
	}
	if opts.mode == "json" {
		return c.json(thread)
	}
	if len(thread.Turns) == 0 {
		if thread.Draft != nil && domain.HasPrompt(thread.Draft.Prompt, thread.Draft.Attachments) {
			_, err := fmt.Fprintln(c.out, domain.PromptText(thread.Draft.Prompt, thread.Draft.Attachments))
			return err
		}
		return nil
	}
	if opts.mode != "all" {
		return c.writeBody(turnDisplayBody(thread.Turns[len(thread.Turns)-1]))
	}
	for index, turn := range thread.Turns {
		if _, err := fmt.Fprintf(c.out, "--- Turn %d (%s) ---\n> %s\n\n", index+1, turn.Status, domain.PromptText(turn.Prompt, turn.Attachments)); err != nil {
			return err
		}
		if err := c.writeBody(turnDisplayBody(turn)); err != nil {
			return err
		}
	}
	return nil
}

func (c *commandLine) turnOwner(id string) (string, bool) {
	var owner string
	err := c.read(func(tx *state.Tx) error {
		threads, err := tx.List(nil)
		if err != nil {
			return err
		}
		for _, t := range threads {
			for _, turn := range t.Turns {
				if turn.ID == id {
					owner = t.ID
					return nil
				}
			}
		}
		return nil
	})
	return owner, err == nil && owner != ""
}

func (c *commandLine) wait(id string, opts options, get func() error, thread *domain.Thread) error {
	var timer *time.Timer
	var expires <-chan time.Time
	if opts.has("timeout") {
		seconds, err := strconv.ParseFloat(opts.get("timeout"), 64)
		if err != nil || math.IsNaN(seconds) || seconds <= 0 || seconds > float64(math.MaxInt64)/float64(time.Second) {
			return errors.New("--timeout must be a positive number of seconds")
		}
		timer = time.NewTimer(time.Duration(seconds * float64(time.Second)))
		defer timer.Stop()
		expires = timer.C
	}
	stop := c.heartbeat(id)
	defer stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for thread.Running() {
		select {
		case <-c.ctx.Done():
			return c.ctx.Err()
		case <-expires:
			return fmt.Errorf("timed out after %s seconds: %s", opts.get("timeout"), id)
		case <-ticker.C:
			if err := get(); err != nil {
				return err
			}
		}
	}
	return c.runResult(*thread, opts.flag("json"))
}

func before(timestamp string, since time.Time) bool {
	at, err := time.Parse(time.RFC3339, timestamp)
	return err != nil || at.Before(since)
}

func (c *commandLine) list(opts options, since time.Time) error {
	var limit int
	if opts.has("limit") {
		n, err := strconv.Atoi(opts.get("limit"))
		if err != nil || n <= 0 {
			return errors.New("--limit requires a positive integer")
		}
		limit = n
	}
	var threads []domain.Thread
	var projects []domain.Project
	err := c.read(func(tx *state.Tx) error {
		var err error
		projects, err = tx.Projects()
		if err != nil {
			return err
		}
		threads, err = tx.List(projects)
		return err
	})
	if err != nil {
		return err
	}
	// Like the GUI, the list hides archived threads unless --archived is set.
	archived := func(t domain.Thread) bool { return t.ArchivedAt != nil && string(t.ArchivedAt) != "null" }
	if opts.flag("archived") {
		threads = slices.DeleteFunc(threads, func(t domain.Thread) bool { return !archived(t) })
	} else {
		threads = slices.DeleteFunc(threads, archived)
	}
	matcher := state.NewProjectMatcher(projects)
	if opts.has("project") {
		project, err := state.ResolveProject(projects, opts.get("project"))
		if err != nil {
			return err
		}
		threads = slices.DeleteFunc(threads, func(t domain.Thread) bool { ref := matcher.Find(t.Cwd); return ref == nil || ref.ID != project.ID })
	}
	if opts.has("cwd") {
		dir, err := filepath.Abs(opts.get("cwd"))
		if err != nil {
			return err
		}
		threads = slices.DeleteFunc(threads, func(t domain.Thread) bool { return t.Cwd != dir })
	}
	if opts.has("since") {
		threads = slices.DeleteFunc(threads, func(t domain.Thread) bool { return before(t.UpdatedAt, since) })
	}
	if limit > 0 && limit < len(threads) {
		threads = threads[:limit]
	}
	asJSON := opts.flag("json")
	if asJSON {
		items := make([]listItem, 0, len(threads))
		for _, t := range threads {
			item := listItem{ID: t.ID, ShortID: t.ShortID, Status: t.Status, Provider: t.Provider, Title: t.Title, Cwd: t.Cwd, UpdatedAt: t.UpdatedAt,
				ErrorKind: t.ErrorKind, Error: t.Error, ErrorResetAt: t.ErrorResetAt,
				OwnerMachineID: t.OwnerMachineID, ReadOnly: t.ReadOnly, ArchiveExpired: t.ArchiveExpired,
				Ref: t.Ref, ParentHandoff: t.ParentHandoff, ChildHandoffs: t.ChildHandoffs,
				RewindTurnID: t.RewindTurnID, ForkFrom: t.ForkFrom, ForkTurnID: t.ForkTurnID, HandoffFrom: t.HandoffFrom, HandoffTo: t.HandoffTo, SubagentFrom: t.SubagentFrom, SubagentTo: t.SubagentTo, CrashRecovery: t.CrashRecovery}
			item.Project = matcher.Find(t.Cwd)
			if len(t.Turns) > 0 {
				item.LastTurnStatus = &t.Turns[len(t.Turns)-1].Status
			}
			items = append(items, item)
		}
		return c.json(items)
	}
	if len(threads) == 0 {
		_, err := fmt.Fprintln(c.out, "No sessions")
		return err
	}
	for _, t := range threads {
		if _, err := fmt.Fprintf(c.out, "%s\t%s\t%s\t%s\t%s\n", t.Status, t.Provider, t.Title, t.Cwd, t.ID); err != nil {
			return err
		}
	}
	return nil
}
