package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

type listItem struct {
	ownerLabel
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

func (c *commandLine) daemonRead(method string, params, result any) bool {
	root, err := state.DefaultRoot()
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(c.ctx, time.Second)
	defer cancel()
	client, err := socketapi.DialUI(ctx, root)
	if err != nil {
		return false
	}
	defer client.Close()
	return client.Call(ctx, method, params, result) == nil
}

func (c *commandLine) daemonThread(ref string, waiting bool) (domain.Thread, bool) {
	var raw json.RawMessage
	if !c.daemonRead("threads.get", map[string]string{"id": ref}, &raw) {
		return domain.Thread{}, false
	}
	var detail struct {
		domain.Thread
		ExecutionOwner    string `json:"executionOwner"`
		FinishedTurnCount *int   `json:"finishedTurnCount"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	prefix, _ := domain.SplitThreadRef(ref)
	if decoder.Decode(&detail) != nil || (prefix != "" && prefix != detail.OwnerPrefix) || detail.FinishedTurnCount != nil ||
		!domain.ValidID(detail.ID) || !strings.HasPrefix(strings.ToLower(detail.ID), strings.ToLower(domain.NormalizeThreadRef(ref))) ||
		detail.Turns == nil {
		return domain.Thread{}, false
	}
	// Only the daemon owning the current turn can include its buffered events.
	// Keep local recovery for other active runs and ordinary show output.
	if detail.Running() && !(waiting && detail.ExecutionOwner == "daemon") {
		return domain.Thread{}, false
	}
	return detail.Thread, true
}

func (c *commandLine) view(command string, args []string) error {
	var values, flags string
	switch command {
	case "list":
		values, flags = "project cwd since limit", "json archived waiting"
	case "show":
		values, flags = "since", "last all json with-tool-logs waiting"
	case "wait":
		values, flags = "timeout", "json return-on-permission"
	}
	opts, err := parse(args, values, flags)
	if err != nil {
		return err
	}
	if opts.help {
		_, err := fmt.Fprint(c.out, commandHelp(command))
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
	if command == "show" && opts.flag("waiting") && (opts.mode != "json" || opts.has("since") || opts.flag("with-tool-logs")) {
		return errors.New("show --waiting requires --json and excludes --since and --with-tool-logs")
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
	if command == "list" {
		return c.list(opts, since)
	}
	ref := opts.args[0]
	if command == "show" {
		thread, ok := c.daemonThread(ref, opts.flag("waiting"))
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if ok {
			return c.show(thread, opts, since)
		}
	}
	if err := c.open(); err != nil {
		return err
	}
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
	return c.show(thread, opts, since)
}

func (c *commandLine) show(thread domain.Thread, opts options, since time.Time) error {
	if opts.flag("waiting") {
		requests := []domain.Event{}
		if !thread.ReadOnly && thread.Status == "waiting_permission" && len(thread.Turns) > 0 {
			for _, e := range thread.Turns[len(thread.Turns)-1].Events {
				if e["type"] != "permission" || e["decision"] != nil || e["autoApproved"] == true || e["autoApprovedReason"] == "model" {
					continue
				}
				request := domain.Event{}
				copyApprovalScores(request, e)
				for _, key := range []string{"requestId", "masked", "title", "command", "appName", "bundleId", "serverName", "approvalSummary", "approvalReason", "options"} {
					if value, ok := e[key]; ok {
						request[key] = value
					}
				}
				requests = append(requests, request)
			}
		}
		return c.json(requests)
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

var ErrWaitingPermission = errors.New("waiting_permission")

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
		if opts.flag("return-on-permission") && thread.Status == "waiting_permission" {
			if opts.flag("json") {
				if err := c.json(thread); err != nil {
					return err
				}
			}
			return fmt.Errorf("%w: %s", ErrWaitingPermission, id)
		}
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

type sessionFilter struct {
	projectID string
	cwd       string
	matcher   *state.ProjectMatcher
}

func newSessionFilter(opts options, projects []domain.Project) (sessionFilter, error) {
	var filter sessionFilter
	if projects != nil {
		filter.matcher = state.NewProjectMatcher(projects)
	}
	if opts.has("project") {
		project, err := state.ResolveProject(projects, opts.get("project"))
		if err != nil {
			return filter, err
		}
		filter.projectID = project.ID
	}
	if opts.has("cwd") {
		dir, err := filepath.Abs(opts.get("cwd"))
		if err != nil {
			return filter, err
		}
		filter.cwd = dir
	}
	return filter, nil
}

func (f sessionFilter) matches(cwd string) bool {
	if f.cwd != "" && cwd != f.cwd {
		return false
	}
	if f.projectID != "" {
		ref := f.matcher.Find(cwd)
		return ref != nil && ref.ID == f.projectID
	}
	return true
}

func (c *commandLine) archive(args []string) error {
	opts, err := parse(args, "project cwd", "")
	if err != nil {
		return err
	}
	if opts.help {
		_, err := fmt.Fprint(c.out, commandHelp("archive"))
		return err
	}
	if len(opts.args) != 0 || len(opts.values["project"])+len(opts.values["cwd"]) != 1 ||
		(opts.get("project") == "" && opts.get("cwd") == "") {
		return errors.New("Specify exactly one of --project NAME|ID or --cwd DIR")
	}
	if err := c.openStore(); err != nil {
		return err
	}
	var ids []string
	err = c.store.Update(func(tx *state.Tx) error {
		projects, err := tx.Projects()
		if err != nil {
			return err
		}
		scope, err := newSessionFilter(opts, projects)
		if err != nil {
			return err
		}
		threads, err := tx.List(projects)
		if err != nil {
			return err
		}
		for _, thread := range threads {
			if thread.ReadOnly || domain.StringValue(thread.ArchivedAt) != nil || !scope.matches(thread.Cwd) {
				continue
			}
			if thread.Running() {
				return fmt.Errorf("session %s is running", thread.ID)
			}
			ids = append(ids, thread.ID)
		}
		now := time.Now()
		for _, id := range ids {
			if err := tx.SetArchive(id, true, now); err != nil {
				return err
			}
		}
		if scope.projectID != "" {
			_, err = tx.RemoveProject(scope.projectID)
		}
		return err
	})
	if err != nil {
		return err
	}
	socketapi.Notify(c.store.Root())
	_, err = fmt.Fprintf(c.out, "Archived %d sessions\n", len(ids))
	return err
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
	var rows []listRow
	var projects []domain.Project
	ok := !opts.has("project") && c.daemonRead("threads.list", struct{}{}, &rows) && rows != nil
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if !ok || slices.ContainsFunc(rows, func(r listRow) bool {
		return !domain.ValidID(r.ID)
	}) {
		var err error
		rows, projects, err = c.localList()
		if err != nil {
			return err
		}
	}
	scope, err := newSessionFilter(opts, projects)
	if err != nil {
		return err
	}
	rows = slices.DeleteFunc(rows, func(r listRow) bool {
		archived := r.ArchivedAt != nil && string(r.ArchivedAt) != "null"
		return archived != opts.flag("archived") || (opts.flag("waiting") && (r.ReadOnly || r.Status != "waiting_permission")) || !scope.matches(r.Cwd)
	})
	if opts.has("since") {
		rows = slices.DeleteFunc(rows, func(t listRow) bool { return before(t.UpdatedAt, since) })
	}
	if limit > 0 && limit < len(rows) {
		rows = rows[:limit]
	}
	if opts.mode == "json" {
		items := make([]listItem, 0, len(rows))
		for _, r := range rows {
			if scope.matcher != nil {
				r.Project = scope.matcher.Find(r.Cwd)
			}
			r.QueuedCount = 0
			items = append(items, r.listItem)
		}
		return c.json(items)
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintln(c.out, "No sessions")
		return err
	}
	for _, t := range rows {
		if _, err := fmt.Fprintf(c.out, "%s\t%s\t%s\t%s\t%s#:%s\t%s\n", t.Status, t.Provider, t.Title, t.Cwd, t.Prefix, t.ShortID, t.ID); err != nil {
			return err
		}
	}
	return nil
}

type listRow struct {
	listItem
	ArchivedAt json.RawMessage `json:"archivedAt,omitempty"`
}

func (c *commandLine) localList() ([]listRow, []domain.Project, error) {
	if err := c.open(); err != nil {
		return nil, nil, err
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
		return nil, nil, err
	}

	rows := make([]listRow, 0, len(threads))
	for _, t := range threads {
		item := listItem{ownerLabel: ownerLabel{Prefix: t.OwnerPrefix}, ID: t.ID, ShortID: t.ShortID, Status: t.Status, Provider: t.Provider, Title: t.Title, Cwd: t.Cwd, UpdatedAt: t.UpdatedAt,
			ErrorKind: t.ErrorKind, Error: t.Error, ErrorResetAt: t.ErrorResetAt,
			OwnerMachineID: t.OwnerMachineID, ReadOnly: t.ReadOnly, ArchiveExpired: t.ArchiveExpired,
			Ref: t.Ref, ParentHandoff: t.ParentHandoff, ChildHandoffs: t.ChildHandoffs,
			RewindTurnID: t.RewindTurnID, ForkFrom: t.ForkFrom, ForkTurnID: t.ForkTurnID, HandoffFrom: t.HandoffFrom, HandoffTo: t.HandoffTo, SubagentFrom: t.SubagentFrom, SubagentTo: t.SubagentTo, CrashRecovery: t.CrashRecovery}
		if len(t.Turns) > 0 {
			item.LastTurnStatus = &t.Turns[len(t.Turns)-1].Status
		}

		rows = append(rows, listRow{listItem: item, ArchivedAt: t.ArchivedAt})
	}
	return rows, projects, nil
}
