package main

import (
	"fmt"
	"path/filepath"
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
			w.notice(err.Error())
		} else if done != nil {
			done(result)
		}
		w.refresh()
	})
}

func (w *window) renderHeader() {
	clear(w.header)
	w.header.Append(icon("sidebar-show", "Toggle sidebar", func() { w.sidebar.SetVisible(!w.sidebar.Visible()) }))
	defer w.header.Append(w.shortcutMenu())
	s := w.detail
	if s == nil {
		title := "New session"
		if w.sel != "" {
			title = "Loading session…"
			if e := w.edits[w.sel]; e != nil && e.unavailable {
				title = "Session unavailable"
			}
		}
		w.header.Append(line(title, "title"))
		if e := w.edits[""]; e != nil && w.sel == "" {
			where := button("", w.chooseDirectory, "flat")
			l := line(filepath.Base(e.cwd), "muted")
			l.SetMaxWidthChars(24)
			where.SetChild(row(5, gtk.NewImageFromIconName("folder-symbolic"), l, gtk.NewImageFromIconName("pan-down-symbolic")))
			where.SetTooltipText(e.cwd)
			w.header.Append(where)
		}
		return
	}
	directory := s.Cwd
	if s.ReadOnly {
		directory = "Read only  ·  " + s.OwnerMachineID
	}
	title := column(2, line(s.name(), "title"), line(directory, "muted", "small"))
	title.SetTooltipText(s.name() + "\n" + directory)
	w.header.Append(title)
	ref := button(s.ref(), func() { copyText(s.ref()) }, "flat", "accent")
	ref.SetTooltipText("Copy session reference")
	w.header.Append(ref)
	if s.Running() {
		state := "Running"
		if s.Status == "waiting_permission" {
			state = "Approval required"
		}
		w.header.Append(label(state, "tag", "small"))
	}
	w.header.Append(menu("view-more-symbolic", "Session actions", w.sessionActions(*s)...))
}

func (w *window) saved(id string) bool {
	if e := w.edits[id]; e != nil && (e.dirty() || e.busy || e.problem != "" || e.sending != nil || e.awaiting) {
		w.notice("Wait for the draft to finish saving or review any unsaved changes.")
		return false
	}
	return true
}

func (w *window) sessionActions(s session) []action {
	id := s.ID
	args := params{"id": id}
	pin := "Pin session"
	pinned := slices.Contains(w.prefs.Pinned, id)
	if pinned {
		pin = "Unpin session"
	}
	actions := []action{
		{"Copy session reference", func() { copyText(s.ref()) }},
		{"Copy session link", func() { copyText("shiori://session/" + id) }},
	}
	if !s.archived() {
		actions = append(actions, action{pin, func() { w.pin(id, !pinned) }})
	}
	if s.ReadOnly {
		return actions
	}
	actions = append(actions, action{}, action{"Copy working directory", func() { copyText(s.Cwd) }})
	if s.ID == w.sel {
		actions = append(actions, action{"Approval history and rules…", func() { w.openSettings("Auto-approval") }})
	}
	if s.archived() {
		actions = append(actions, action{"Restore session", func() { w.mutate("threads.unarchive", args, nil) }})
	} else {
		actions = append(actions, action{"Rename…", func() { w.rename(s) }})
		if !s.Running() {
			if s.canHandoff() {
				actions = append(actions, action{"Hand off to another provider…", func() {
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
							w.notice(err.Error())
						} else if detail.ID != id || !detail.canHandoff() {
							w.notice("This session is no longer available for handoff.")
						} else if w.saved(id) {
							w.handoff(detail)
						}
					})
				}})
				actions = append(actions, action{"Cancel pending handoff…", func() {
					confirm(w.win, "Cancel pending handoff?", "Discard the pending handoff for this session.", "Cancel handoff", func() {
						w.mutate("threads.handoff", params{"id": id, "cancel": true}, nil)
					})
				}})
			}
			actions = append(actions, action{"Archive", func() {
				if w.saved(id) {
					archive := func() { w.mutate("threads.archive", args, nil) }
					if pinned {
						confirm(w.win, "Archive pinned session?", "Archiving this session also removes its pin.", "Archive", archive)
					} else {
						archive()
					}
				}
			}})
		}
	}
	if !s.Running() {
		actions = append(actions, action{"Delete…", func() {
			if !w.saved(id) {
				return
			}
			confirm(w.win, "Delete session?", "Permanently delete "+s.ref()+" “"+s.name()+"” and its pending messages?", "Delete", func() {
				w.mutate("threads.delete", args, func(_ mutation) {
					delete(w.edits, id)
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

func (w *window) rename(s session) {
	win, b := dialog(w.win, "Rename session", 440, -1)
	name := field(s.name(), "Title")
	apply := func() {
		if strings.TrimSpace(name.Text()) == "" {
			return
		}
		win.Close()
		w.mutate("threads.setTitle", params{"id": s.ID, "title": name.Text()}, nil)
	}
	name.ConnectActivate(apply)
	b.Append(name)
	b.Append(row(6, space(), button("Cancel", win.Close), button("Rename", apply, "suggested-action")))
	win.Present()
	name.SelectRegion(0, -1)
}

func (w *window) fork(turnID string) {
	id := w.sel
	w.mutate("threads.fork", params{"id": id, "turnId": turnID}, func(m mutation) {
		if w.sel == id {
			w.open(m.ID)
		}
	})
}

func (w *window) rewind(turnID string) {
	s := w.detail
	if s == nil || !w.saved(s.ID) {
		return
	}
	if !s.canRewind() {
		w.notice("Finish the current run, queue or rewind first.")
		return
	}
	generation := w.edits[s.ID].generation
	confirm(w.win, "Rewind session?", "Restore this prompt as a draft. Sending it replaces subsequent turns. Files in the working directory will remain unchanged.", "Rewind", func() {
		w.mutate("threads.rewind", params{"id": s.ID, "turnId": turnID, "lastTurnId": s.last().ID, "expectedDraftGeneration": generation}, nil)
	})
}

func (w *window) undoRewind() {
	s := w.detail
	if s == nil || !w.saved(s.ID) {
		return
	}
	generation := w.edits[s.ID].generation
	confirm(w.win, "Undo rewind?", "Discard edits to the rewound prompt and restore the previous conversation and draft.", "Undo rewind", func() {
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
		w.notice("Enable another provider in Settings first.")
		return
	}
	if w.handingOff[s.ID] {
		w.notice("A handoff is already in progress.")
		return
	}
	win, b := dialog(w.win, "Hand off session", 560, -1)
	b.Append(paragraph("Continue " + s.ref() + " in a child session. The next provider receives recent turns and your instruction, and runs in the same workspace."))
	d := domain.Draft{Provider: available[0]}
	b.Append(w.agentForm(&d, available, true))
	canMemo := s.Provider != "agy"
	kind, _, _ := domain.ResolveTurnError(s.last())
	memo := check("Run the current provider to prepare a handoff note", canMemo && kind != domain.ErrorKindUsageLimit)
	memo.SetVisible(canMemo)
	b.Append(memo)
	count := field("5", "Turns")
	b.Append(namedField("Recent turns", count))
	newChild := check("Start another child even if already handed off", false)
	newChild.SetVisible(len(s.HandoffTo) > 0)
	b.Append(newChild)
	prompt, area := textArea("", 90)
	instruction := paragraph("")
	updateInstruction := func() {
		if memo.Active() {
			instruction.SetText("Next instruction (required)")
		} else {
			instruction.SetText("Next instruction. If blank: " + handoffInstruction(s, "", false))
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
			errorLabel.SetText("Choose a model or enter a valid model ID and select 1 to 50 turns.")
			return
		}
		text := handoffInstruction(s, body(prompt), memo.Active())
		if text == "" {
			errorLabel.SetText("Enter the instruction for the receiving provider.")
			return
		}
		if remaining, ok := w.lowQuota(d); ok && remaining == 0 {
			errorLabel.SetText("The destination model has no remaining quota.")
			return
		}
		if remaining, ok := w.lowQuota(s.draft()); memo.Active() && ok && remaining == 0 {
			errorLabel.SetText("The current provider has no quota for a handoff note. Uncheck that option for a quick handoff.")
			return
		}
		if w.handingOff[s.ID] {
			return
		}
		args := params{"id": s.ID, "provider": d.Provider, "model": textValue(d.Model), "effort": textValue(domain.StringValue(d.Effort)), "fast": d.Fast,
			"noMemo": !memo.Active(), "turns": n, "newChild": newChild.Active(), "prompt": text}
		w.handingOff[s.ID] = true
		win.SetVisible(false)
		w.notice("Preparing a handoff for " + s.ref() + "…")
		var result mutation
		w.rpc("threads.handoff", args, &result, func(err error) {
			delete(w.handingOff, s.ID)
			w.notice("")
			if err != nil {
				if w.sel == s.ID && !w.closing {
					errorLabel.SetText(err.Error() + " Check the destination before trying again.")
					win.Present()
				} else {
					win.Close()
					w.notice(err.Error())
				}
				w.refresh()
				return
			}
			win.Close()
			if !domain.ValidID(result.ID) || result.DraftGeneration == 0 {
				w.notice("Check the child session before sending. No draft was acknowledged.")
				w.refresh()
				return
			}
			if result.MemoFailed {
				w.notice("The memo failed. Continuing with recent turns.")
			}
			w.mutate("threads.send", params{"id": result.ID, "draftGeneration": result.DraftGeneration}, nil)
			if w.sel == s.ID {
				w.open(result.ID)
			}
		})
		w.requestRefresh()
	}
	b.Append(row(6, space(), button("Cancel", win.Close), button("Hand off and send", start, "suggested-action")))
	win.Present()
}

func (w *window) canRewind() bool {
	s := w.detail
	return s != nil && s.canRewind()
}

func (w *window) pickRewind() {
	if !w.canRewind() || !w.saved(w.sel) {
		return
	}
	s := w.detail
	win, b := dialog(w.win, "Rewind to a prompt", 590, 420)
	b.Append(paragraph("Choose a prompt with ↑ or ↓. Press Enter to review the rewind or Escape to cancel.", "dim-label"))
	list := gtk.NewListBox()
	list.SetSelectionMode(gtk.SelectionSingle)
	list.SetActivateOnSingleClick(false)
	b.Append(scroller(list))
	ids := make([]string, 0, len(s.Turns))
	for _, t := range slices.Backward(s.Turns) {
		if subsessionResult(t.Prompt) {
			continue
		}
		title := strings.Join(strings.Fields(t.Prompt), " ")
		if title == "" {
			title = "Attachment"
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
		if w.sel == s.ID && w.detail != nil && w.detail.last().ID == s.last().ID {
			w.rewind(id)
		}
	}
	list.ConnectRowActivated(choose)
	b.Append(row(8, space(), button("Cancel", win.Close), button("Rewind…", func() { choose(list.SelectedRow()) }, "suggested-action")))
	if len(ids) == 0 {
		w.notice("There are no user prompts to rewind to.")
		win.Destroy()
		return
	}
	list.SelectRow(list.RowAtIndex(0))
	win.Present()
	list.RowAtIndex(0).GrabFocus()
}
