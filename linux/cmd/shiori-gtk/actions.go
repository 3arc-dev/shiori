package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

func (w *window) mutate(method string, args params, done func(mutation)) {
	key := method + "/" + fmt.Sprint(args["id"])
	if w.pending[key] {
		return
	}
	w.pending[key] = true
	var result mutation
	w.rpc(method, args, &result, func(err error) {
		delete(w.pending, key)
		if result.TurnID != "" {
			w.runStarting = true
		}
		w.epoch++
		if err != nil {
			w.notice(errorText(err))
		} else if done != nil {
			done(result)
		}
		w.refresh()
	})
}

func (w *window) renderHeader() {
	clear(w.header)
	w.header.Append(icon("sidebar-show", tr("Toggle sidebar"), func() { w.sidebar.SetVisible(!w.sidebar.Visible()) }))
	w.shortcutButton = icon("input-keyboard", tr("Keyboard shortcuts"), func() { w.showShortcuts(w.sideFocus()) })
	w.shortcutButton.SetFocusOnClick(false)
	defer w.header.Append(w.shortcutButton)
	s := w.detail
	if s == nil {
		title := tr("New session")
		if w.sel != "" {
			title = tr("Loading session…")
			if e := w.edits[w.sel]; e != nil && e.unavailable {
				title = tr("Session unavailable")
			}
		}
		w.header.Append(line(title, "title"))
		if w.edits[""] != nil && w.sel == "" {
			w.header.Append(w.sessionLocation(nil))
		}
		return
	}
	title := column(2, line(s.name(), "title"), w.sessionLocation(s))
	title.SetTooltipText(s.name() + "\n" + s.Cwd)
	w.header.Append(title)
	ref := button(s.ref(), func() { copyText(s.ref()) }, "flat", "accent")
	ref.SetTooltipText(tr("Copy session reference"))
	w.header.Append(ref)
	symbol, state, color, showSpinner := w.statusSession(*s).displayStatus()
	if showSpinner {
		w.header.Append(row(5, runningMark(gtk.AlignCenter), label(state, color, "small")))
	} else {
		w.header.Append(label(symbol+"  "+state, color, "small"))
	}
	w.header.Append(menu("view-more-symbolic", tr("Session actions"), w.sessionActions(*s)...))
}

func (w *window) saved(id string) bool {
	if e := w.edits[id]; e != nil && (e.dirty() || e.busy || e.problem != "" || e.sending != nil || e.awaiting) {
		w.notice(tr("Wait for the draft to finish saving or review any unsaved changes."))
		return false
	}
	return true
}

// Pin a family by its root. An existing child pin can still be removed.
func (w *window) canTogglePin(s session, pinned bool) bool {
	parent, nested := w.seen[s.sidebarParent()]
	return !s.archived() && (pinned || !nested || parent.sidebarGroup() != s.sidebarGroup())
}

func (w *window) sessionActions(s session) []action {
	id := s.ID
	args := params{"id": id}
	pin := tr("Pin session")
	pinned := slices.Contains(w.prefs.Pinned, id)
	if pinned {
		pin = tr("Unpin session")
	}
	actions := []action{
		{tr("Copy session reference"), func() { copyText(s.ref()) }},
		{tr("Copy session link"), func() { copyText("shiori://session/" + id) }},
	}
	if w.canTogglePin(s, pinned) {
		actions = append(actions, action{pin, func() { w.pin(id, !pinned) }})
	}
	if targets := w.peerHandoffActions(s); len(targets) > 0 {
		actions = append(actions, action{tr("Hand off to another machine…"), func() {
			win, b := dialog(w.win, tr("Hand off a session"), 440, 320)
			list := column(5)
			b.Append(paragraph(s.name(), "heading"))
			b.Append(scroller(list))
			for _, target := range targets {
				list.Append(button(target.label, func() { win.Close(); target.run() }))
			}
			win.Present()
		}})
	}
	if s.ReadOnly {
		return actions
	}
	actions = append(actions, action{}, action{tr("Copy working directory"), func() { copyText(s.Cwd) }})
	if s.ID == w.sel {
		actions = append(actions, action{tr("Approval history and rules…"), func() { w.openSettings("Auto-approval") }})
	}
	if s.archived() {
		actions = append(actions, action{tr("Restore session"), func() { w.mutate("threads.unarchive", args, nil) }})
	} else {
		if s.finishedCount() > 0 {
			actions = append(actions, action{tr("Fork from latest reply"), func() { w.fork(s, "") }})
		}
		actions = append(actions, action{tr("Rename…"), func() { w.rename(s) }})
		if !s.Running() {
			if s.canHandoff() {
				actions = append(actions, action{tr("Hand off to another provider…"), func() {
					if !w.saved(id) {
						return
					}
					if len(s.Turns) > 0 {
						w.handoff(s)
						return
					}
					// Sidebar summaries omit the turns and model needed by the dialog.
					var detail session
					w.rpc("threads.get", args, &detail, func(err error) {
						if err != nil {
							w.notice(errorText(err))
						} else if detail.ID != id || !detail.canHandoff() {
							w.notice(tr("This session is no longer available for handoff."))
						} else if w.saved(id) {
							w.handoff(detail)
						}
					})
				}})
				actions = append(actions, action{tr("Cancel pending handoff…"), func() {
					confirm(w.win, tr("Cancel pending handoff?"), tr("Discard the pending handoff for this session."), tr("Cancel handoff"), func() {
						w.mutate("threads.handoff", params{"id": id, "cancel": true}, nil)
					})
				}})
			}
			actions = append(actions, action{tr("Archive"), func() { w.archive(s, false) }})
		}
	}
	if !s.Running() {
		actions = append(actions, action{tr("Delete…"), func() {
			if !w.saved(id) {
				return
			}
			confirm(w.win, tr("Delete session?"), fmt.Sprintf(tr("Permanently delete %s “%s” and its pending messages?"), s.ref(), s.name()), tr("Delete"), func() {
				w.mutate("threads.delete", args, func(_ mutation) {
					delete(w.edits, id)
					w.setDestination(id, peerDraft{})
					if pinned {
						w.pin(id, false)
					}
					if w.sel == id {
						w.open("")
					}
				})
			})
		}})
	}
	return actions
}

func (w *window) archive(s session, ask bool) {
	if !s.writable() || s.Running() || !w.saved(s.ID) {
		return
	}
	archive := func() { w.mutate("threads.archive", params{"id": s.ID}, nil) }
	if slices.Contains(w.prefs.Pinned, s.ID) {
		message := tr("Archiving this session also removes its pin.")
		if ask {
			message = s.ref() + "  " + s.name() + "\n" + message
		}
		confirm(w.win, tr("Archive pinned session?"), message, tr("Archive"), archive)
	} else if ask {
		confirm(w.win, tr("Archive session?"), s.ref()+"  "+s.name(), tr("Archive"), archive)
	} else {
		archive()
	}
}

func (w *window) rename(s session) {
	if !s.writable() || w.renaming || w.pending["threads.setTitle/"+s.ID] {
		return
	}
	for _, busy := range w.answering {
		if busy {
			return
		}
	}
	w.renaming = true
	win, b := dialog(w.win, tr("Rename session"), 440, -1)
	win.ConnectHide(func() { w.renaming = false })
	name := field(s.Title, tr("Untitled session"))
	apply := func() {
		if strings.TrimSpace(name.Text()) == "" {
			return
		}
		win.Close()
		w.mutate("threads.setTitle", params{"id": s.ID, "title": name.Text()}, nil)
	}
	name.ConnectActivate(apply)
	b.Append(name)
	b.Append(row(6, space(), button(tr("Cancel"), win.Close), button(tr("Rename"), apply, "suggested-action")))
	win.Present()
	name.SelectRegion(0, -1)
}

func (s session) latestReply() string {
	for _, t := range slices.Backward(s.Turns) {
		if t.Status == "completed" && strings.TrimSpace(domain.TurnText(t)) != "" {
			return t.ID
		}
	}
	return ""
}

func (w *window) fork(source session, turnID string) {
	selection := w.sel
	key := "threads.fork/" + source.ID
	if !source.writable() || w.pending[key] || !w.saved(selection) {
		return
	}
	create := func(turn string) {
		w.mutate("threads.fork", params{"id": source.ID, "turnId": turn}, func(m mutation) {
			if w.sel == selection {
				w.open(m.ID)
			}
		})
	}
	if turnID != "" {
		create(turnID)
		return
	}
	// A sidebar summary has no turns, and the most recent page can contain
	// only stopped, failed or empty replies. Resolve the boundary on demand.
	w.pending[key] = true
	var detail session
	w.rpc("threads.get", params{"id": source.ID}, &detail, func(err error) {
		delete(w.pending, key)
		if err != nil {
			w.notice(errorText(err))
		} else if reply := detail.latestReply(); reply == "" || !detail.writable() || !matchesSession(detail, source.ID, source.Ref) {
			w.notice(tr("No completed reply is available to fork."))
		} else {
			create(reply)
		}
	})
}

func (w *window) rewind(turnID string) {
	if p := w.live; p != nil {
		c := p.session.command("rewind")
		c.TargetTurnID = turnID
		if !p.session.allows(c) || p.state.locked() || p.refreshing {
			return
		}
		p.page().confirm(tr("Rewind session?"), c.description()+"\n"+tr("Restore this prompt as a draft. Sending it replaces subsequent turns. Files in the working directory will remain unchanged."), tr("Rewind"), func() { p.control(c) })
		return
	}
	s := w.detail
	if s == nil || !w.saved(s.ID) {
		return
	}
	if !s.canRewind() {
		w.notice(tr("Finish the current run, queue or rewind first."))
		return
	}
	generation := w.edits[s.ID].generation
	confirm(w.win, tr("Rewind session?"), tr("Restore this prompt as a draft. Sending it replaces subsequent turns. Files in the working directory will remain unchanged."), tr("Rewind"), func() {
		w.mutate("threads.rewind", params{"id": s.ID, "turnId": turnID, "lastTurnId": s.last().ID, "expectedDraftGeneration": generation}, nil)
	})
}

func (w *window) undoRewind() {
	s := w.detail
	if s == nil || !w.saved(s.ID) {
		return
	}
	generation := w.edits[s.ID].generation
	confirm(w.win, tr("Undo rewind?"), tr("Discard edits to the rewound prompt and restore the previous conversation and draft."), tr("Undo rewind"), func() {
		w.mutate("threads.undoRewind", params{"id": s.ID, "expectedDraftGeneration": generation}, nil)
	})
}

func handoffInstruction(s session, text string, memo bool) string {
	if strings.TrimSpace(text) != "" {
		return text
	}
	if memo {
		return ""
	}
	if s.Status == "error" || s.Status == "stopped" || s.last().Status == "error" || s.last().Status == "stopped" {
		return "Pick up the interrupted request from the last unfinished turn and complete it."
	}
	return "Continue the work from the most recent turns."
}

func (w *window) handoff(s session) {
	available := slices.DeleteFunc(w.enabledProviders(""), func(p string) bool { return p == s.Provider })
	if len(available) == 0 {
		w.notice(tr("Enable another provider in Settings first."))
		return
	}
	if w.handingOff[s.ID] {
		w.notice(tr("A handoff is already in progress."))
		return
	}
	win, b := dialog(w.win, tr("Hand off session"), 560, -1)
	b.Append(paragraph(fmt.Sprintf(tr("Continue %s in a child session. The next provider receives recent turns and your instruction, and runs in the same workspace."), s.ref())))
	d := domain.Draft{Provider: available[0]}
	b.Append(w.agentForm(&d, available, true))
	canMemo := s.Provider != "agy"
	kind, _, _ := domain.ResolveTurnError(s.last())
	memo := check(tr("Run the current provider to prepare a handoff note"), canMemo && kind != domain.ErrorKindUsageLimit)
	memo.SetVisible(canMemo)
	b.Append(memo)
	count := field("5", tr("Turns"))
	b.Append(namedField(tr("Recent turns"), count))
	newChild := check(tr("Start another child even if already handed off"), false)
	newChild.SetVisible(len(s.HandoffTo) > 0)
	b.Append(newChild)
	prompt, area := textArea("", 90)
	instruction := paragraph("")
	updateInstruction := func() {
		if memo.Active() {
			instruction.SetText(tr("Next instruction (required)"))
		} else {
			instruction.SetText(tr("Next instruction. If blank: ") + handoffInstruction(s, "", false))
		}
	}
	memo.ConnectToggled(updateInstruction)
	updateInstruction()
	b.Append(instruction)
	b.Append(area)
	errorLabel := paragraph("", "error")
	b.Append(errorLabel)
	start := func() {
		n, err := strconv.Atoi(count.Text())
		if err != nil || n < 1 || n > 50 || d.Model == nil || !domain.ValidModel(d.Model) {
			errorLabel.SetText(tr("Choose a model or enter a valid model ID and select 1 to 50 turns."))
			return
		}
		text := handoffInstruction(s, body(prompt), memo.Active())
		if text == "" {
			errorLabel.SetText(tr("Enter the instruction for the receiving provider."))
			return
		}
		if remaining, ok := w.lowQuota(d); ok && remaining == 0 {
			errorLabel.SetText(tr("The destination model has no remaining quota."))
			return
		}
		if remaining, ok := w.lowQuota(s.draft()); memo.Active() && ok && remaining == 0 {
			errorLabel.SetText(tr("The current provider has no quota for a handoff note. Uncheck that option for a quick handoff."))
			return
		}
		if w.handingOff[s.ID] {
			return
		}
		args := params{"id": s.ID, "provider": d.Provider, "model": textValue(d.Model), "effort": textValue(domain.StringValue(d.Effort)), "fast": d.Fast,
			"noMemo": !memo.Active(), "turns": n, "newChild": newChild.Active(), "prompt": text}
		w.handingOff[s.ID] = true
		win.SetVisible(false)
		w.notice(fmt.Sprintf(tr("Preparing a handoff for %s…"), s.ref()))
		var result mutation
		w.rpc("threads.handoff", args, &result, func(err error) {
			delete(w.handingOff, s.ID)
			w.notice("")
			if err != nil {
				if w.sel == s.ID && !w.closing {
					errorLabel.SetText(errorText(err) + tr(" Check the destination before trying again."))
					win.Present()
				} else {
					win.Close()
					w.notice(errorText(err))
				}
				w.refresh()
				return
			}
			win.Close()
			if !domain.ValidID(result.ID) || result.DraftGeneration == 0 {
				w.notice(tr("Check the child session before sending. No draft was acknowledged."))
				w.refresh()
				return
			}
			if result.MemoFailed {
				w.notice(tr("The memo failed. Continuing with recent turns."))
			}
			w.mutate("threads.send", params{"id": result.ID, "draftGeneration": result.DraftGeneration}, nil)
			if w.sel == s.ID {
				w.open(result.ID)
			}
		})
		w.requestRefresh()
	}
	b.Append(row(6, space(), button(tr("Cancel"), win.Close), button(tr("Hand off and send"), start, "suggested-action")))
	win.Present()
}

func (w *window) canRewind() bool {
	if p := w.live; p != nil {
		return p.session.rewindable() && !p.state.locked() && !p.refreshing
	}
	s := w.detail
	return s != nil && s.canRewind()
}

func (w *window) pickRewind() {
	if !w.canRewind() || w.live == nil && !w.saved(w.sel) {
		return
	}
	s := w.conversationSession()
	p := w.live
	var expected liveControl
	if p != nil {
		expected = p.session.command("rewind")
	}
	if s.earlierCount() > 0 {
		w.loadHistory(w.pickRewind)
		return
	}
	win, b := dialog(w.win, tr("Rewind to a prompt"), 590, 420)
	b.Append(paragraph(tr("Choose a prompt to review the rewind."), "dim-label"))
	list := gtk.NewListBox()
	list.SetSelectionMode(gtk.SelectionSingle)
	list.SetActivateOnSingleClick(false)
	scroll := scroller(list)
	b.Append(scroll)
	ids := make([]string, 0, len(s.Turns))
	for _, t := range slices.Backward(s.Turns) {
		if subsessionResult(t.Prompt) {
			continue
		}
		title := strings.Join(strings.Fields(t.Prompt), " ")
		if title == "" {
			title = tr("Attachment")
		}
		item := row(12, label(prettyTime(t.SentAt), "dim-label"), line(title))
		margin(&item.Widget, 10, 10)
		list.Append(item)
		ids = append(ids, t.ID)
	}
	choose := func(r *gtk.ListBoxRow) {
		if r == nil || r.Index() < 0 || r.Index() >= len(ids) {
			return
		}
		id := ids[r.Index()]
		win.Close()
		if w.sel == s.ID && w.detail != nil && w.live == p && (p == nil && w.detail.last().ID == s.last().ID || p != nil && p.session.command("rewind") == expected) {
			w.rewind(id)
		}
	}
	list.ConnectRowActivated(choose)
	bindPicker(win, "rewind", nil, list, scroll, choose, nil)
	b.Append(row(8, space(), button(tr("Cancel"), win.Close), button(tr("Rewind…"), func() { choose(list.SelectedRow()) }, "suggested-action")))
	if len(ids) == 0 {
		w.notice(tr("There are no user prompts to rewind to."))
		win.Destroy()
		return
	}
	list.SelectRow(list.RowAtIndex(0))
	win.Present()
	list.RowAtIndex(0).GrabFocus()
}
