package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

func pretty(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

// Only LF and tab may affect the layout of an argument block.
func unsafeApprovalRune(r rune) bool {
	return r != '\n' && r != '\t' && (unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Bidi_Control, r))
}

// Keep single-line operations intact. Decode only the JSON layer around
// multiline arguments, so escapes inside the source code stay literal.
func approvalOperation(op string) string {
	if !strings.HasPrefix(op, "mcp ") && !strings.HasPrefix(op, "tool ") {
		return op
	}
	// JSON can also contain literal C1 and bidirectional controls.
	if strings.IndexFunc(op, unsafeApprovalRune) >= 0 {
		var visible strings.Builder
		for _, r := range op {
			if unsafeApprovalRune(r) {
				fmt.Fprintf(&visible, "\\u%04x", r)
			} else {
				visible.WriteRune(r)
			}
		}
		op = visible.String()
	}
	i := strings.Index(op, " {")
	var args map[string]json.RawMessage
	if i < 0 || json.Unmarshal([]byte(op[i+1:]), &args) != nil {
		return op
	}
	var out strings.Builder
	out.WriteString(op[:i])
	expanded := false
	for _, key := range slices.Sorted(maps.Keys(args)) {
		fmt.Fprintf(&out, "\n  %q:", key)
		raw := args[key]
		var value string
		if raw[0] == '"' && json.Unmarshal(raw, &value) == nil && strings.Contains(value, "\n") && strings.IndexFunc(value, unsafeApprovalRune) < 0 {
			expanded = true
			out.WriteString("\n    ")
			out.WriteString(strings.ReplaceAll(value, "\n", "\n    "))
		} else {
			out.WriteByte(' ')
			out.Write(raw)
		}
	}
	if !expanded {
		return op
	}
	return out.String()
}

func approvalOperations(v any) []string {
	switch ops := v.(type) {
	case []any:
		lines := make([]string, len(ops))
		for i, op := range ops {
			lines[i] = pretty(op)
		}
		return lines
	case []string:
		return ops
	case nil:
		return nil
	default:
		return []string{pretty(v)}
	}
}

func approvalOperationsText(ops []string) string {
	lines := make([]string, len(ops))
	for i, op := range ops {
		lines[i] = approvalOperation(op)
	}
	return strings.Join(lines, "\n")
}

func approvalAudit(model string, latency *int64, outcome string) string {
	var parts []string
	if model != "" {
		parts = append(parts, approvalMessage(domain.PublicApprovalModel(model)))
	}
	if latency != nil && *latency >= 0 && *latency <= 86_400_000 {
		parts = append(parts, fmt.Sprintf("%d ms", *latency))
	}
	switch outcome {
	case "decision_recorded", "response_sent", "completed", "outcome_unknown", "manual":
		parts = append(parts, approvalLabel(outcome))
	}
	return strings.Join(parts, "  ·  ")
}

func approvalText(event domain.Event) string {
	body := approvalBody(event)
	score, _ := approvalScore(event)
	if body == "" {
		return score
	}
	if score == "" {
		return body
	}
	return body + "\n" + score
}

func approvalBody(event domain.Event) string {
	masked := event["masked"] == true
	if event["approvalSource"] == "secret" || masked && event["approvalSource"] != "model" {
		return tr("Sensitive operation\nPotential secret detected. Arguments are hidden. Review this operation manually.")
	}
	var lines []string
	var ops []string
	if !masked {
		ops = approvalOperations(event["approvalOperations"])
	}
	for _, key := range []string{"title", "command", "approvalOperations", "serverName", "appName", "approvalSummary", "approvalReason", "decision"} {
		if masked && key != "approvalSummary" && key != "approvalReason" && key != "decision" {
			continue
		}
		v := event[key]
		if v == nil {
			continue
		}
		var text string
		if key == "approvalOperations" {
			text = approvalOperationsText(ops)
		} else {
			text = pretty(v)
		}
		switch key {
		case "title":
			if slices.Contains(ops, text) {
				continue
			}
			text = approvalTitle(text)
		case "approvalSummary", "approvalReason":
			text = approvalMessage(text)
		case "decision":
			text = tr("Decision  ·  ") + approvalLabel(text)
		}
		if text != "" && (len(lines) == 0 || text != lines[0]) {
			lines = append(lines, text)
		}
	}
	if c, ok := event["approvalContext"].(map[string]any); ok && !masked {
		lines = append(lines, approvalDetails(c)...)
	}
	if event["approvalSource"] == "model" || event["autoApprovedReason"] == "model" {
		if at := str(event, "timestamp"); len(at) <= 40 && domain.ValidTime(at) {
			lines = append(lines, localTimestamp(at))
		}
		var latency *int64
		if ms, err := strconv.ParseInt(fmt.Sprint(event["latencyMs"]), 10, 64); err == nil {
			latency = &ms
		}
		if audit := approvalAudit(str(event, "model"), latency, str(event, "outcome")); audit != "" {
			lines = append(lines, audit)
		}
	}
	return strings.Join(lines, "\n")
}

// The daemon supplies display hints. Keep the original command visible and
// never use these descriptions as permission options or rule candidates.
func approvalDetails(c domain.Event) []string {
	actions := func(key string) (string, string) {
		steps, _ := c[key].([]any)
		var labels []string
		first := ""
		for _, raw := range steps {
			if code, ok := raw.(string); ok && code != "" {
				if first == "" {
					first = code
				}
				labels = append(labels, approvalStep(code))
			}
		}
		return first, strings.Join(labels, " → ")
	}
	first, steps := actions("steps")
	scriptFirst, scriptSteps := actions("scriptSteps")
	if first == "script" {
		first = scriptFirst
	}
	purpose := map[string]string{
		"xctest": tr("Check test results"), "test": tr("Check test results"), "build": tr("Verify the build"),
		"gitStatus": tr("Review changes"), "gitDiff": tr("Review changes"), "pullRequest": tr("Submit changes for review"),
		"install": tr("Prepare dependencies"), "gitCommit": tr("Record changes"), "gitPush": tr("Update the remote"),
	}
	var lines []string
	add := func(label, value string) {
		if strings.TrimSpace(value) != "" {
			lines = append(lines, label+"  ·  "+value)
		}
	}
	add(tr("Purpose"), purpose[first])
	add(tr("Why needed (provider)"), str(c, "justification"))
	add(tr("Actions"), steps)
	if script := str(c, "script"); script != "" {
		add(tr("Local script"), script)
		add(tr("Author’s comment"), str(c, "scriptNote"))
		if scriptSteps == "" {
			scriptSteps = tr("Contents unverified")
		}
		add(tr("Actions (static analysis)"), scriptSteps)
	}
	return lines
}

func approvalStep(code string) string {
	switch code {
	case "xctest":
		return tr("Run XCTest")
	case "test":
		return tr("Run tests")
	case "build":
		return tr("Build")
	case "install":
		return tr("Install")
	case "gitStatus":
		return tr("Check Git status")
	case "gitDiff":
		return tr("Show Git diff")
	case "gitCommit":
		return tr("Commit changes")
	case "gitPush":
		return tr("Push to the remote")
	case "pullRequest":
		return tr("Create a pull request")
	case "read":
		return tr("Read files")
	case "search":
		return tr("Search")
	case "write":
		return tr("Write to a file")
	case "append":
		return tr("Append to a file")
	case "remove":
		return tr("Delete")
	case "copy":
		return tr("Copy")
	case "move":
		return tr("Move")
	case "network":
		return tr("Access the network")
	case "subprocess":
		return tr("Start a subprocess")
	case "script":
		return tr("Run a script")
	case "exitStatus":
		return tr("Return the saved exit code")
	case "redirect":
		return tr("Save output to a file")
	case "partial":
		return tr("Only partially analyzed")
	}
	if n, ok := strings.CutPrefix(code, "tail:"); ok {
		return fmt.Sprintf(tr("Show the last %s lines"), n)
	}
	if name, ok := strings.CutPrefix(code, "run:"); ok {
		return fmt.Sprintf(tr("Run %s"), name)
	}
	return code
}

// Tool updates replace an event at its original index in the core.
// Keep that identity while the input, output and final status change.
type activitySummary struct {
	title, reviewURL                      string
	started                               time.Time
	failed, files                         []string
	hasDetails, review, approval, working bool
}

func maskedTool(e domain.Event) bool {
	return e["masked"] == true || e["approvalSource"] == "secret"
}

func toolTitle(e domain.Event) string {
	if maskedTool(e) {
		return tr("Sensitive operation  ·  arguments hidden")
	}
	name := str(e, "name", "title")
	fields, _ := e["input"].(map[string]any)
	detail := str(fields, "command", "cmd", "CommandLine", "path", "Path", "file_path", "image_path", "displayName", "pattern", "Pattern", "query", "Query", "url")
	if detail == "" {
		detail = str(e, "input")
	}
	if detail != "" && detail != name {
		name += "  ·  " + strings.Join(strings.Fields(detail), " ")
	}
	return name
}

func toolFiles(e domain.Event) []string {
	if maskedTool(e) || e["status"] != "completed" {
		return nil
	}
	var paths []string
	input, _ := e["input"].(map[string]any)
	switch strings.ToLower(str(e, "name")) {
	case "file_change":
		changes, _ := input["changes"].([]any)
		for _, change := range changes {
			item, _ := change.(map[string]any)
			if path := str(item, "path"); path != "" {
				paths = append(paths, path)
			}
		}
	case "write", "edit", "write_file", "edit_file", "write_to_file", "replace_file_content", "multi_replace_file_content", "str_replace_editor":
		if path := str(input, "path", "file_path", "Path", "TargetFile", "AbsolutePath"); path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

// This is a display hint only. A review link must point to a loopback HTTP
// server and is never opened without a click.
var critCommand = regexp.MustCompile(`(?:^|[;&|\n])\s*(?:(?:env|nohup|time|\w+=\S+)\s+)*(?:\S*/)?crit(?:\s+([^\s;&|]+))?(?:\s|$|[;&|])`)
var critConnection = regexp.MustCompile(`Connected to crit daemon at (https?://(?:127\.0\.0\.1|localhost):[0-9]+)(?:\s|$)`)

func awaitingReview(e domain.Event, connected bool) bool {
	if !domain.IsRunningTool(e) || maskedTool(e) {
		return false
	}
	fields, _ := e["input"].(map[string]any)
	command := str(fields, "command", "cmd", "CommandLine")
	if command == "" {
		command = str(e, "input")
	}
	command = strings.TrimSpace(command)
	if words := strings.SplitN(command, " ", 3); len(words) == 3 && strings.HasPrefix(words[1], "-") && strings.HasSuffix(words[1], "c") && slices.Contains([]string{"sh", "bash", "zsh"}, filepath.Base(words[0])) {
		command = strings.Trim(strings.TrimSpace(words[2]), "\"'")
	}
	for _, match := range critCommand.FindAllStringSubmatch(command, -1) {
		switch match[1] {
		case "status", "comment", "share", "help", "version", "-h", "--help", "-v", "--version":
			continue
		}
		return true
	}
	return (connected || strings.Contains(command, "crit")) && strings.Contains(command, "sleep") && (strings.Contains(command, "cat ") || strings.Contains(command, "tail "))
}

func summarizeActivity(t domain.Turn, readOnly bool) activitySummary {
	a := activitySummary{title: tr("Activity")}
	// Synced history can still say "running" after the owner has finished.
	running := !readOnly && t.Status == "running"
	var last string
	var live []domain.Event
	calls := 0
	for _, e := range t.Events {
		switch e["type"] {
		case "thought":
			a.hasDetails = a.hasDetails || strings.TrimSpace(str(e, "text")) != ""
		case "permission":
			a.hasDetails = true
			if running && e["decision"] == nil {
				a.approval = true
			}
		case "tool":
			a.hasDetails = true
			calls++
			if e["status"] == "failed" || e["status"] == "error" {
				a.failed = append(a.failed, toolTitle(e))
			}
			for _, path := range toolFiles(e) {
				if !slices.Contains(a.files, path) {
					a.files = append(a.files, path)
				}
			}
			if running && !maskedTool(e) {
				if domain.IsRunningTool(e) {
					live = append(live, e)
				}
				if match := critConnection.FindStringSubmatch(str(e, "output")); match != nil {
					a.reviewURL = match[1]
				}
			}
		case "status":
			if text := str(e, "message", "text"); text != "" {
				last = text
			}
		}
	}
	switch {
	case a.approval:
		a.title = tr("Approval required")
	case running:
		var current domain.Event
		for _, e := range live {
			review := awaitingReview(e, a.reviewURL != "")
			started, _ := time.Parse(time.RFC3339, str(e, "startedAt"))
			if current == nil || review || !a.review && !started.IsZero() && (a.started.IsZero() || started.Before(a.started)) {
				current, a.started, a.review = e, started, review
			}
		}
		if current != nil {
			last = toolTitle(current)
		}
		if a.started.IsZero() {
			a.started, _ = time.Parse(time.RFC3339, t.SentAt)
		}
		a.title = tr("Working…")
		if a.review {
			a.title = tr("Waiting for crit review")
		}
		if last != "" {
			a.title += "  " + last
		}
	case calls == 1:
		a.title = tr("1 tool event")
	case calls > 1:
		a.title = fmt.Sprintf(tr("%d tool events"), calls)
	}
	if readOnly {
		a.title = fmt.Sprintf(tr("At last sync  ·  %s"), a.title)
	}
	a.working = running && !a.review && !a.approval
	return a
}

func (w *window) expander(key, title string, content gtk.Widgetter) *gtk.Expander {
	x := gtk.NewExpander("")
	x.SetLabelWidget(line(title, "muted", "small"))
	x.SetChild(content)
	x.SetExpanded(w.expanded[key])
	x.NotifyProperty("expanded", func() { w.expanded[key] = x.Expanded() })
	keys := gtk.NewEventControllerKey()
	keys.SetPropagationPhase(gtk.PhaseCapture)
	keys.ConnectKeyPressed(func(k, _ uint, mod gdk.ModifierType) bool {
		if x.HasFocus() && bindings.action("activity", k, mod) == "toggle" {
			x.SetExpanded(!x.Expanded())
			return true
		}
		return false
	})
	x.AddController(keys)
	return x
}

type logPosition struct {
	text     *gtk.Label
	scroll   *gtk.ScrolledWindow
	from, to int
	focused  bool
}

func (w *window) toolBlock(parent *gtk.Box, title, key, value string, running bool) {
	if value == "" {
		return
	}
	log := paragraph(value, "monospace")
	scroll := scroller(log)
	scroll.SetVExpand(false)
	scroll.SetMaxContentHeight(230)
	scroll.SetPropagateNaturalHeight(true)
	scroll.SetHasFrame(true)
	parent.Append(row(4, line(title, "small", "strong"), icon("edit-copy", tr("Copy")+" "+title, func() { copyText(value) })))
	parent.Append(scroll)
	// Do not carry a selection across a replacement with different text.
	if previous, ok := w.liveLogs[key]; ok {
		if strings.HasPrefix(value, previous.text.Text()) {
			if y := previous.scroll.VAdjustment().Value(); y > 0 || previous.from != previous.to {
				glib.IdleAdd(func() {
					if !log.Mapped() {
						return
					}
					if previous.focused {
						log.GrabFocus()
					}
					if previous.from != previous.to {
						log.SelectRegion(previous.from, previous.to)
					}
					scroll.VAdjustment().SetValue(y)
				})
			}
		}
		delete(w.liveLogs, key)
	}
	if running {
		w.liveLogs[key] = logPosition{text: log, scroll: scroll}
	}
}

func (w *window) activityDetails(content *gtk.Box, t domain.Turn, working, readOnly bool) {
	live := !readOnly && t.Status == "running"
	var thought strings.Builder
	flush := func() {
		if s := strings.TrimSpace(thought.String()); s != "" {
			note := column(0, w.message(s, nil))
			note.AddCSSClass("muted")
			content.Append(note)
		}
		thought.Reset()
	}
	for i, e := range t.Events {
		if e["type"] == "thought" {
			thought.WriteString(str(e, "text"))
			continue
		}
		flush()
		switch e["type"] {
		case "permission":
			content.Append(paragraph(tr("Approval  ·  ") + approvalText(e)))
		case "tool":
			target := content
			status := str(e, "status")
			if domain.IsRunningTool(e) {
				status = "running"
				if working {
					target = row(5, runningMark(gtk.AlignStart))
					content.Append(target)
				}
			}
			title := statusText(status) + "  ·  " + toolTitle(e)
			if readOnly && status == "running" {
				title = fmt.Sprintf(tr("At last sync  ·  %s"), title)
			}
			if maskedTool(e) || e["input"] == nil && e["output"] == nil {
				target.Append(line(title, "small"))
				continue
			}
			key := fmt.Sprintf("%s/tool/%d", t.ID, i)
			blocks := column(4)
			exp := w.expander(key, title, blocks)
			exp.SetHExpand(true)
			draw := func() {
				if !exp.Expanded() || blocks.FirstChild() != nil {
					return
				}
				if input := e["input"]; input != nil {
					w.toolBlock(blocks, tr("Input"), key+"/in", pretty(input), live)
				}
				if output := e["output"]; output != nil {
					w.toolBlock(blocks, tr("Output"), key+"/out", pretty(output), live)
				}
			}
			exp.NotifyProperty("expanded", draw)
			draw()
			target.Append(exp)
		}
	}
	flush()
}

func (w *window) activity(b *gtk.Box, t domain.Turn, readOnly bool) {
	a := summarizeActivity(t, readOnly)
	if !a.hasDetails && !a.working {
		return
	}
	card := column(5)
	card.AddCSSClass("activity")
	r := row(8)
	card.Append(r)
	if a.working {
		r.Append(runningMark(gtk.AlignStart))
	} else if a.review || a.approval {
		mark := label("!", "warning", "strong")
		mark.SetVAlign(gtk.AlignStart)
		r.Append(mark)
	}
	if !a.hasDetails {
		r.Append(line(a.title, "muted"))
	} else {
		content := column(8)
		content.SetMarginTop(8)
		exp := w.expander(t.ID, a.title, content)
		// Keep tool output out of the GTK widget tree until it is requested.
		show := func() {
			if exp.Expanded() && content.FirstChild() == nil {
				w.activityDetails(content, t, a.working, readOnly)
			}
		}
		exp.NotifyProperty("expanded", show)
		show()
		exp.SetHExpand(true)
		r.Append(exp)
	}
	if !a.started.IsZero() {
		timer := label("", "small", "muted")
		timer.SetVAlign(gtk.AlignStart)
		update := func() {
			timer.SetText(max(0, time.Since(a.started).Truncate(time.Second)).String())
		}
		update()
		glib.TimeoutAdd(1000, func() bool {
			if !timer.Mapped() {
				return false
			}
			update()
			return true
		})
		r.Append(timer)
	}
	if a.review {
		card.Append(paragraph(tr("Finish the review in crit to continue."), "warning"))
		if a.reviewURL != "" {
			card.Append(gtk.NewLinkButton(a.reviewURL))
		}
	}
	if len(a.failed) > 0 {
		failed := line(fmt.Sprintf(tr("Failed tools  ·  %d"), len(a.failed))+"  ·  "+a.failed[0], "warning", "strong")
		failed.SetTooltipText(strings.Join(a.failed, "\n"))
		card.Append(failed)
	}
	if len(a.files) > 0 {
		files := line(fmt.Sprintf(tr("Edit targets  ·  %d"), len(a.files))+"  ·  "+strings.Join(a.files, ", "), "small")
		files.SetTooltipText(strings.Join(a.files, "\n"))
		card.Append(files)
	}
	b.Append(card)
}

func exactCandidates(event domain.Event) []string {
	if event["masked"] == true || event["approvalSource"] == "secret" {
		return nil
	}
	// Only offer the literals identified by the core. The permission title
	// may contain a directory, an explanation or several shell operations.
	values, _ := event["commandCandidates"].([]any)
	var commands []string
	for _, v := range values {
		if cmd, ok := v.(string); ok && strings.TrimSpace(cmd) != "" {
			commands = append(commands, cmd)
		}
	}
	return commands
}

func (w *window) queue(s session) {
	section := column(8)
	section.AddCSSClass("queue")
	title := fmt.Sprintf(tr("Queued  ·  %d"), len(s.QueuedMessages))
	head := row(8)
	items := column(8)
	if w.compact {
		details := w.expander("queue", title, items)
		details.SetHExpand(true)
		head.Append(details)
	} else {
		head.Append(line(title, "strong"))
	}
	if s.writable() && !s.Running() {
		head.Append(button(tr("Send next"), func() { w.mutate("threads.sendQueued", params{"id": s.ID}, nil) }))
	}
	section.Append(head)
	if !w.compact {
		section.Append(items)
	}
	for _, m := range s.QueuedMessages {
		title := strings.Join(strings.Fields(m.Prompt), " ")
		if title == "" {
			title = tr("Attachment")
		}
		info := w.question(tr("Queued"), m.Prompt, m.Attachments, m.CreatedAt, nil)
		item := w.expander("queue/"+m.ID, title, info)
		item.SetHExpand(true)
		items.Append(item)
		if !s.writable() {
			continue
		}
		actions := row(6, space(), button(tr("Remove…"), func() {
			confirm(w.win, tr("Remove queued message?"), tr("Discard this queued prompt and its attachments. To keep editing it, choose Edit instead."), tr("Remove"), func() {
				w.mutate("threads.dequeue", params{"id": s.ID, "messageId": m.ID}, nil)
			})
		}, "flat"), button(tr("Edit"), func() { w.dequeue(s.ID, m) }))
		if s.Running() && s.CanSteerQueued != nil && *s.CanSteerQueued {
			steer := func() { w.mutate("threads.steerQueued", params{"id": s.ID, "messageId": m.ID}, nil) }
			if s.Provider == "codex" {
				actions.Append(button(tr("Add to current run"), steer))
			} else {
				actions.Append(button(tr("Interrupt and send…"), func() {
					confirm(w.win, tr("Interrupt this run?"), tr("Stop the current run and start the selected queued message."), tr("Interrupt and send"), steer)
				}))
			}
		}
		items.Append(actions)
	}
	w.tail.Append(section)
}

func (w *window) dequeue(id string, m domain.QueuedMessage) {
	e := w.edits[id]
	if e == nil || e.busy || e.sending != nil || e.problem != "" || e.awaiting {
		w.notice(tr("Finish saving or reviewing this draft first."))
		return
	}
	w.stopTimer(e)
	e.busy, e.taking = true, true
	w.showStatus()
	var result mutation
	w.rpc("threads.dequeue", params{"id": id, "messageId": m.ID}, &result, func(err error) {
		finish := func(fresh *session) {
			e.takeMessage(m, fresh, err)
			w.epoch++
			if err != nil {
				w.notice(errorText(err))
			}
			w.scheduleSave(e)
			if w.sel == id {
				w.showEditor()
				w.prompt.GrabFocus()
			}
			w.refresh()
		}
		if err == nil && result.Message.ID != m.ID {
			err = errors.New(tr("Invalid queue acknowledgement"))
		}
		if err == nil {
			finish(nil)
			return
		}
		var fresh session
		w.rpc("threads.get", params{"id": id}, &fresh, func(readErr error) {
			if readErr == nil {
				finish(&fresh)
			} else {
				finish(nil)
			}
		})
	})
}

func recoveryText(c *domain.CrashRecovery) string {
	if !japanese || c.Error == "" {
		return c.Error
	}
	switch c.Reason {
	case "approval_resolved":
		return tr("The approval outcome was reviewed. Check the workspace before resuming.")
	case "approval_outcome_unknown":
		return tr("The approval outcome is unknown. Check the workspace and provider for side effects.")
	case "waiting_permission":
		return tr("Automatic resume was paused because Shiori exited while waiting for approval.")
	case "retry_limit":
		return fmt.Sprintf(tr("Automatic resume stopped after reaching the limit of %d attempts."), c.MaxAttempts)
	case "resume_failed":
		if c.Error == "The automatically resumed turn ended with an error." {
			return tr("The automatically resumed turn ended with an error.")
		}
	}
	return problemText(c.Error)
}

func (w *window) recovery(s session) {
	c := s.CrashRecovery
	b := column(6, label(tr("Interrupted run"), "strong"))
	b.AddCSSClass("notice")
	if c.Error != "" {
		b.Append(paragraph(recoveryText(c)))
	}
	if s.writable() && !s.Running() {
		if c.Reason == "approval_outcome_unknown" {
			b.Append(button(tr("Review unresolved approvals"), func() { w.resolveOutcomes(s.ID) }))
		} else {
			b.Append(row(6, button(tr("Dismiss"), func() { w.mutate("threads.dismissCrashRecovery", params{"id": s.ID}, nil) }), button(tr("Resume"), func() {
				w.mutate("threads.resumeInterrupted", params{"id": s.ID, "turnId": c.InterruptedTurnID}, nil)
			})))
		}
	}
	w.tail.Append(b)
}

func (w *window) resolveOutcomes(id string) {
	var rec struct {
		RunID    string
		Requests []struct {
			RequestID, State string
			Generation       uint64
		}
	}
	w.rpc("threads.approvalRecovery", params{"id": id}, &rec, func(err error) {
		if err != nil {
			w.notice(errorText(err))
			return
		}
		win, b := dialog(w.win, tr("Unresolved approvals"), 500, -1)
		b.Append(paragraph(tr("Check the workspace and provider for side effects before marking a request reviewed. This will not restart the run.")))
		for _, r := range rec.Requests {
			b.Append(row(6, paragraph(r.RequestID+"  ·  "+approvalLabel(r.State)), button(tr("Mark reviewed"), func() {
				win.Close()
				w.mutate("threads.resolveApprovalOutcome", params{"id": id, "requestId": r.RequestID, "runId": rec.RunID, "generation": r.Generation}, nil)
			})))
		}
		win.Present()
	})
}
