package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/3arc-dev/shiori/internal/domain"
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

func approvalText(event domain.Event) string {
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

// Render provider text as selectable plain text inside the progress area.
// Never pass arbitrary event JSON, commands or approval titles to Pango.
func activityText(t domain.Turn, readOnly bool) (string, string, bool) {
	// A synced turn can still say "running" after the owner has finished.
	running := !readOnly && t.Status == "running"
	var log, thought strings.Builder
	var last string
	var calls int
	flushThought := func() {
		if thought.Len() > 0 {
			log.WriteString(strings.TrimSpace(thought.String()) + "\n\n")
			thought.Reset()
		}
	}
	for _, e := range t.Events {
		switch e["type"] {
		case "thought":
			thought.WriteString(str(e, "text"))
		case "tool":
			flushThought()
			calls++
			last = str(e, "name", "title")
			if status := str(e, "status"); status != "" {
				last += "  ·  " + statusText(status)
			}
			log.WriteString(last + "\n")
			if e["masked"] != true {
				for _, k := range []string{"input", "output"} {
					if value := e[k]; value != nil {
						log.WriteString(pretty(value) + "\n")
					}
				}
			}
			log.WriteByte('\n')
		case "permission":
			flushThought()
			log.WriteString(tr("Approval  ·  ") + approvalText(e) + "\n\n")
		case "status":
			if text := str(e, "message", "text"); text != "" {
				last = text
			}
		}
	}
	flushThought()
	title := tr("Activity")
	switch {
	case running:
		title = tr("Working…")
		if last != "" {
			title += "  " + last
		}
	case calls == 1:
		title = tr("1 tool event")
	case calls > 1:
		title = fmt.Sprintf(tr("%d tool events"), calls)
	}
	if readOnly {
		title = fmt.Sprintf(tr("At last sync  ·  %s"), title)
	}
	return title, strings.TrimSpace(log.String()), running
}

func (w *window) expander(key, title string, content gtk.Widgetter) *gtk.Expander {
	x := gtk.NewExpander("")
	x.SetLabelWidget(line(title, "muted", "small"))
	x.SetChild(content)
	x.SetExpanded(w.expanded[key])
	x.NotifyProperty("expanded", func() { w.expanded[key] = x.Expanded() })
	return x
}

func (w *window) activity(b *gtk.Box, t domain.Turn, readOnly bool) {
	title, text, running := activityText(t, readOnly)
	if text == "" && !running {
		return
	}
	r := row(8)
	r.AddCSSClass("activity")
	if running {
		spinner := gtk.NewSpinner()
		spinner.Start()
		r.Append(spinner)
	}
	if text == "" {
		r.Append(line(title, "muted"))
	} else {
		content := column(4)
		content.SetMarginTop(8)
		// Delay creating large tool logs until the user opens them.
		exp := w.expander(t.ID, title, content)
		show := func() {
			if exp.Expanded() && content.FirstChild() == nil {
				log := paragraph(text, "monospace")
				content.Append(log)
			}
		}
		exp.NotifyProperty("expanded", show)
		show()
		exp.SetHExpand(true)
		r.Append(exp)
	}
	b.Append(r)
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

func (w *window) approval(sessionID, turnID string, event domain.Event) *gtk.Box {
	b := column(10, label(tr("Approval required"), "strong"), paragraph(approvalText(event), "monospace"))
	b.AddCSSClass("permission")
	request := str(event, "requestId")
	options, _ := event["options"].([]any)
	for _, item := range options {
		option, _ := item.(map[string]any)
		id, name := str(option, "optionId"), str(option, "name", "optionId")
		if id == "" || request == "" {
			continue
		}
		choice := button("", func() {
			args := params{"id": sessionID, "turnId": turnID, "requestId": request, "optionId": id}
			b.SetSensitive(false)
			w.rpc("threads.answerPermission", args, nil, func(err error) {
				if err != nil {
					w.notice(errorText(err))
					b.SetSensitive(true)
				}
				w.refresh()
			})
		})
		l := label(approvalMessage(name))
		l.SetWrap(true)
		choice.SetChild(l)
		b.Append(choice)
	}
	if commands := exactCandidates(event); len(commands) > 0 {
		b.Append(button(tr("Review exact commands…"), func() { w.exactRules(commands) }, "flat"))
	}
	return b
}

func (w *window) queue(s session) {
	section := column(8)
	section.AddCSSClass("queue")
	head := row(8, line(fmt.Sprintf(tr("Queued  ·  %d"), len(s.QueuedMessages)), "strong"))
	if s.writable() && !s.Running() {
		head.Append(button(tr("Send next"), func() { w.mutate("threads.sendQueued", params{"id": s.ID}, nil) }))
	}
	section.Append(head)
	for _, m := range s.QueuedMessages {
		title := strings.Join(strings.Fields(m.Prompt), " ")
		if title == "" {
			title = tr("Attachment")
		}
		info := w.question(tr("Queued"), m.Prompt, m.Attachments, m.CreatedAt, nil)
		item := w.expander("queue/"+m.ID, title, info)
		item.SetHExpand(true)
		section.Append(item)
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
		section.Append(actions)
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

func (w *window) recovery(s session) {
	c := s.CrashRecovery
	b := column(6, label(tr("Interrupted run"), "strong"))
	b.AddCSSClass("notice")
	if c.Error != "" {
		b.Append(paragraph(problemText(c.Error)))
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
