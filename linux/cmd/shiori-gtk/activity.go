package main

import (
	"encoding/json"
	"fmt"
	"strings"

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

func approvalText(event domain.Event) string {
	masked := event["masked"] == true
	if event["approvalSource"] == "secret" || masked && event["approvalSource"] != "model" {
		return "Sensitive operation\nPotential secret detected. Arguments are hidden. Review this operation manually."
	}
	var lines []string
	for _, key := range []string{"title", "command", "approvalOperations", "serverName", "appName", "approvalSummary", "approvalReason", "decision"} {
		if masked && key != "approvalSummary" && key != "approvalReason" && key != "decision" {
			continue
		}
		v := event[key]
		if v == nil {
			continue
		}
		text := pretty(v)
		if key == "decision" {
			text = "Decision  ·  " + text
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
		"xctest": "Check test results", "test": "Check test results", "build": "Verify the build",
		"gitStatus": "Review changes", "gitDiff": "Review changes", "pullRequest": "Submit changes for review",
		"install": "Prepare dependencies", "gitCommit": "Record changes", "gitPush": "Update the remote",
	}
	var lines []string
	add := func(label, value string) {
		if strings.TrimSpace(value) != "" {
			lines = append(lines, label+"  ·  "+value)
		}
	}
	add("Purpose", purpose[first])
	add("Why needed (provider)", str(c, "justification"))
	add("Actions", steps)
	if script := str(c, "script"); script != "" {
		add("Local script", script)
		add("Author’s comment", str(c, "scriptNote"))
		if scriptSteps == "" {
			scriptSteps = "Contents unverified"
		}
		add("Actions (static analysis)", scriptSteps)
	}
	return lines
}

func approvalStep(code string) string {
	switch code {
	case "xctest":
		return "Run XCTest"
	case "test":
		return "Run tests"
	case "build":
		return "Build"
	case "install":
		return "Install"
	case "gitStatus":
		return "Check Git status"
	case "gitDiff":
		return "Show Git diff"
	case "gitCommit":
		return "Commit changes"
	case "gitPush":
		return "Push to the remote"
	case "pullRequest":
		return "Create a pull request"
	case "read":
		return "Read files"
	case "search":
		return "Search"
	case "write":
		return "Write to a file"
	case "append":
		return "Append to a file"
	case "remove":
		return "Delete"
	case "copy":
		return "Copy"
	case "move":
		return "Move"
	case "network":
		return "Access the network"
	case "subprocess":
		return "Start a subprocess"
	case "script":
		return "Run a script"
	case "exitStatus":
		return "Return the saved exit code"
	case "redirect":
		return "Save output to a file"
	case "partial":
		return "Only partially analyzed"
	}
	if n, ok := strings.CutPrefix(code, "tail:"); ok {
		return "Show the last " + n + " lines"
	}
	if name, ok := strings.CutPrefix(code, "run:"); ok {
		return "Run " + name
	}
	return code
}

// Render provider text as selectable plain text inside the progress area.
// Never pass arbitrary event JSON, commands or approval titles to Pango.
func activityText(t domain.Turn) (string, string) {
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
				last += "  ·  " + status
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
			log.WriteString("Approval  ·  " + approvalText(e) + "\n\n")
		case "status":
			if text := str(e, "message", "text"); text != "" {
				last = text
			}
		}
	}
	flushThought()
	title := "Activity"
	switch {
	case t.Status == "running":
		title = "Working…"
		if last != "" {
			title += "  " + last
		}
	case calls == 1:
		title = "1 tool event"
	case calls > 1:
		title = fmt.Sprintf("%d tool events", calls)
	}
	return title, strings.TrimSpace(log.String())
}

func (w *window) expander(key, title string, content gtk.Widgetter) *gtk.Expander {
	x := gtk.NewExpander("")
	x.SetLabelWidget(line(title, "muted", "small"))
	x.SetChild(content)
	x.SetExpanded(w.expanded[key])
	x.NotifyProperty("expanded", func() { w.expanded[key] = x.Expanded() })
	return x
}

func (w *window) activity(b *gtk.Box, t domain.Turn) {
	title, text := activityText(t)
	if text == "" && t.Status != "running" {
		return
	}
	r := row(8)
	r.AddCSSClass("activity")
	if t.Status == "running" {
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
	b := column(10, label("Approval required", "strong"), paragraph(approvalText(event), "monospace"))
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
					w.notice(err.Error())
					b.SetSensitive(true)
				}
				w.refresh()
			})
		})
		l := label(name)
		l.SetWrap(true)
		choice.SetChild(l)
		b.Append(choice)
	}
	if commands := exactCandidates(event); len(commands) > 0 {
		b.Append(button("Review exact commands…", func() { w.exactRules(commands) }, "flat"))
	}
	return b
}

func (w *window) queue(s session) {
	section := column(8)
	section.AddCSSClass("queue")
	head := row(8, line(fmt.Sprintf("Queued  ·  %d", len(s.QueuedMessages)), "strong"))
	if s.writable() && !s.Running() {
		head.Append(button("Send next", func() { w.mutate("threads.sendQueued", params{"id": s.ID}, nil) }))
	}
	section.Append(head)
	for _, m := range s.QueuedMessages {
		title := strings.Join(strings.Fields(m.Prompt), " ")
		if title == "" {
			title = "Attachment"
		}
		info := w.question("Queued", m.Prompt, m.Attachments, m.CreatedAt)
		item := w.expander("queue/"+m.ID, title, info)
		item.SetHExpand(true)
		section.Append(item)
		if !s.writable() {
			continue
		}
		actions := row(6, space(), button("Remove…", func() {
			confirm(w.win, "Remove queued message?", "Discard this queued prompt and its attachments. To keep editing it, choose Edit instead.", "Remove", func() {
				w.mutate("threads.dequeue", params{"id": s.ID, "messageId": m.ID}, nil)
			})
		}, "flat"), button("Edit", func() { w.dequeue(s.ID, m) }))
		if s.Running() && s.CanSteerQueued != nil && *s.CanSteerQueued {
			steer := func() { w.mutate("threads.steerQueued", params{"id": s.ID, "messageId": m.ID}, nil) }
			if s.Provider == "codex" {
				actions.Append(button("Add to current run", steer))
			} else {
				actions.Append(button("Interrupt and send…", func() {
					confirm(w.win, "Interrupt this run?", "Stop the current run and start the selected queued message.", "Interrupt and send", steer)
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
		w.notice("Finish saving or reviewing this draft first.")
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
				w.notice(err.Error())
			}
			w.scheduleSave(e)
			if w.sel == id {
				w.showEditor()
				w.prompt.GrabFocus()
			}
			w.refresh()
		}
		if err == nil && result.Message.ID != m.ID {
			err = fmt.Errorf("Invalid queue acknowledgement")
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
	b := column(6, label("Interrupted run", "strong"))
	b.AddCSSClass("notice")
	if c.Error != "" {
		b.Append(paragraph(c.Error))
	}
	if s.writable() && !s.Running() {
		if c.Reason == "approval_outcome_unknown" {
			b.Append(button("Review unresolved approvals", func() { w.resolveOutcomes(s.ID) }))
		} else {
			b.Append(row(6, button("Dismiss", func() { w.mutate("threads.dismissCrashRecovery", params{"id": s.ID}, nil) }), button("Resume", func() {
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
			w.notice(err.Error())
			return
		}
		win, b := dialog(w.win, "Unresolved approvals", 500, -1)
		b.Append(paragraph("Check the workspace and provider for side effects before marking a request reviewed. This will not restart the run."))
		for _, r := range rec.Requests {
			b.Append(row(6, paragraph(r.RequestID+"  ·  "+r.State), button("Mark reviewed", func() {
				win.Close()
				w.mutate("threads.resolveApprovalOutcome", params{"id": id, "requestId": r.RequestID, "runId": rec.RunID, "generation": r.Generation}, nil)
			})))
		}
		win.Present()
	})
}
