package main

import (
	"context"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type liveLocal struct{ MachineID, StateRoot string }

type liveDesktop struct {
	localStatus   liveLocal
	checkingLocal bool
	live          *livePanel
	liveStates    map[liveRef]*liveState
}

type livePanel struct {
	w                              *window
	ref                            liveRef
	state                          *liveState
	session                        liveSession
	cancel                         context.CancelFunc
	refreshing, discard            bool
	bound                          liveTarget
	pane, details, editor, actions *gtk.Box
	notice, agentLabel             *gtk.Label
	agent                          *gtk.Button
	options                        *gtk.Box
	models                         *catalog
	choice                         *domain.Draft
	loadingModels, previewing      bool
	seeded                         liveControl
	input                          *gtk.TextView
	detailScroll, inputScroll      *gtk.ScrolledWindow
	preedit                        bool
}

func (w *window) dropLive() {
	if p := w.live; p != nil {
		w.live = nil
		w.historyIndex = 0
		w.drawApprovals()
		if p.cancel != nil {
			p.cancel()
		}
		w.mainPane.Remove(p.pane)
	}
}

func (w *window) liveStateFor(ref liveRef) *liveState {
	if w.liveStates == nil {
		w.liveStates = make(map[liveRef]*liveState)
	}
	st := w.liveStates[ref]
	if st == nil {
		st = &liveState{text: make(map[liveTarget]string)}
		st.restore(w.localStatus.StateRoot, ref)
		w.liveStates[ref] = st
	} else if st.storageErr != nil && !st.busy {
		st.restore(w.localStatus.StateRoot, ref)
	}
	return st
}

func (w *window) showLive() {
	s := w.detail
	if s == nil || s.ID != w.sel || !s.ReadOnly || s.OwnerMachineID == "" || s.OwnerMachineID == w.localStatus.MachineID {
		w.dropLive()
		return
	}
	// A local handoff without draft metadata can also be read-only.
	if w.localStatus.MachineID == "" {
		if w.checkingLocal || w.core == nil {
			return
		}
		w.checkingLocal = true
		core := w.core
		var local liveLocal
		w.rpc("app.status", nil, &local, func(err error) {
			w.checkingLocal = false
			if core != w.core {
				w.showLive()
				return
			}
			if err != nil || local.MachineID == "" || !filepath.IsAbs(local.StateRoot) {
				if w.detail != nil && w.detail.ReadOnly {
					w.notice(daemonAdvice())
				}
				return
			}
			w.localStatus = local
			w.showLive()
		})
		return
	}
	ref := liveRef{s.OwnerMachineID, s.ID}
	if w.live != nil && w.live.ref == ref {
		return
	}
	w.dropLive()
	st := w.liveStateFor(ref)
	p := &livePanel{w: w, ref: ref, state: st}
	w.live = p
	p.notice = paragraph("", "small", "muted")
	p.details, p.editor, p.actions = column(6), column(4), row(2)
	p.detailScroll = approvalScroll(p.details, w.approvalHeight())
	p.agentLabel = line("")
	p.agent = button("", func() { p.focusOption(0) }, "flat", "strong")
	p.agent.SetChild(row(5, p.agentLabel, gtk.NewImageFromIconName("pan-down-symbolic")))
	p.agent.SetHExpand(true)
	p.options = row(4)
	p.options.SetHExpand(true)
	p.options.SetVisible(false)
	dock := column(3, p.editor, row(2, p.agent, p.options, p.actions))
	dock.AddCSSClass("composer")
	p.pane = column(1, p.detailScroll, dock, p.notice)
	margin(&p.pane.Widget, 4, 16)
	w.mainPane.Append(p.pane)
	p.render(tr("Checking connection…"))
	if w.core == nil || !w.core.Daemon() {
		p.unavailable()
		return
	}
	p.poll()
	glib.TimeoutAdd(2000, func() bool {
		if w.live != p {
			return false
		}
		p.poll()
		return true
	})
}

func daemonAdvice() string {
	return tr("Enable daemon.enabled in local/config.json, restart Shiori and check the local daemon.")
}

func (p *livePanel) unavailable() {
	online := p.session.Online
	p.session = liveSession{liveTarget: liveTarget{liveRef: p.ref, Name: p.session.Name, DeviceID: p.session.DeviceID}}
	if online {
		p.w.renderSidebar()
	}
	p.changed()
	p.render(daemonAdvice())
}

func (p *livePanel) poll() {
	if p.w.live != p || p.cancel != nil || p.state.busy || p.w.core == nil {
		return
	}
	core := p.w.core
	if !core.Daemon() {
		return
	}
	ctx, cancel := context.WithTimeout(p.w.ctx, 8*time.Second)
	p.cancel = cancel
	query := liveQuery{liveRef: p.ref, KnownTurnID: p.w.detail.last().ID}
	go func() {
		var s liveSession
		err := core.Call(ctx, "targets.live", query, &s)
		cancel()
		glib.IdleAdd(func() {
			p.cancel = nil
			if p.w.live != p || p.w.core != core {
				return
			}
			if p.discard {
				p.discard = false
				p.poll()
				return
			}
			if err != nil {
				p.unavailable()
				return
			}
			if s.liveRef != p.ref {
				s = liveSession{Problem: "mismatch"}
			}
			if query.KnownTurnID != p.w.detail.last().ID {
				p.poll()
				return
			}
			if !p.refreshing && reflect.DeepEqual(p.session, s) {
				return
			}
			p.refreshing = false
			if p.session.command("send") != s.command("send") || !s.canEditModel() || !sameAgent(p.session.agentDraft(), s.agentDraft()) {
				p.resetOptions()
			}
			statusChanged := p.session.Online != s.Online || p.session.Status != s.Status || !reflect.DeepEqual(p.session.QueuedCount, s.QueuedCount)
			if p.session.promptCommand() != s.promptCommand() {
				p.w.historyIndex = 0
			}
			p.session = s
			if statusChanged {
				p.w.renderSidebar()
			}
			p.changed()
			p.render("")
		})
	}()
}

func (p *livePanel) changed() {
	if !p.session.Online {
		p.resetOptions()
	}
	p.w.renderHeader()
	p.w.renderConversation()
}

func (s liveSession) agentDraft() domain.Draft {
	d := domain.Draft{Provider: s.Provider, Effort: effortValue(s.Effort), Fast: s.Fast}
	if s.Model != "" {
		d.Model = &s.Model
	}
	return d
}

func (p *livePanel) resetOptions() {
	p.models, p.choice = nil, nil
	p.options.SetVisible(false)
	p.agent.SetVisible(true)
}

func (p *livePanel) draft() domain.Draft {
	if p.choice != nil {
		return *p.choice
	}
	return p.session.agentDraft()
}

func (p *livePanel) focusOption(index int) {
	s := p.session
	if !s.canEditModel() || p.refreshing || p.state.locked() {
		if index < 0 {
			p.w.focusPrompt()
		} else {
			p.w.afterOptions()
		}
		return
	}
	if p.models != nil {
		p.w.modelOptions(index, p.draft(), p.models, p.options, p.agent, nil)
		return
	}
	if p.loadingModels {
		return
	}
	p.loadingModels = true
	p.render("")
	var result liveSession
	p.w.rpc("targets.live", liveQuery{liveRef: p.ref, KnownTurnID: p.w.detail.last().ID, IncludeModels: true}, &result, func(err error) {
		p.loadingModels = false
		if p.w.live != p {
			return
		}
		p.render("")
		if err != nil {
			p.w.notice(errorText(err))
			return
		}
		if result.Models == nil || !result.canEditModel() || result.command("send") != s.command("send") || p.session.command("send") != s.command("send") || !p.session.canEditModel() || p.refreshing || p.state.locked() {
			p.w.notice(liveProblem("changed"))
			return
		}
		p.models = result.Models
		p.models.Agy = groupAgyModels(p.models.Agy)
		p.focusOption(index)
	})
}

func (p *livePanel) render(note string) {
	s, st := p.session, p.state
	if p.loadingModels {
		note = tr("Checking connection…")
	}
	if p.w.historyIndex > 0 {
		note = tr("Prompt history  ·  Edit or send to use this prompt")
	}
	if st.busy {
		note = tr("Sending…")
	} else if st.storageErr != nil {
		note = tr("Cannot access the local operation record. Check local directory permissions.")
	} else if note == "" {
		note = st.message
	}
	if reason := liveProblem(s.Problem); reason != "" && reason != note {
		note = strings.TrimSpace(note + "\n" + reason)
	}
	p.notice.SetText(note)
	p.notice.SetVisible(note != "")
	clear(p.details)
	// Include pending operations and recovery actions, even on early returns.
	defer func() { p.detailScroll.SetVisible(p.details.FirstChild() != nil) }()
	clear(p.actions)
	p.bindInput()
	p.w.drawApprovals()
	enabled := !st.locked() && !p.refreshing
	p.editor.SetSensitive(enabled)
	p.actions.SetSensitive(enabled)
	p.agent.SetSensitive(enabled && s.canEditModel() && !p.loadingModels)
	p.options.SetSensitive(enabled)
	if st.storageErr != nil && !st.busy {
		p.details.Append(button(tr("Refresh"), func() {
			if p.w.live == p {
				p.w.liveStateFor(p.ref)
				p.render("")
			}
		}))
		return
	}
	if st.pending != nil && !st.busy {
		p.page().reviewPending(p.details, st, s.DeviceID, func() bool {
			return !p.refreshing && p.session.Online && p.session.liveRef == p.ref
		}, nil)
	}
	p.agentLabel.SetText(agentName(p.draft()))
	p.agent.SetVisible(!p.options.Visible() && s.Online)
	if s.Online {
		if s.QueuedCount != nil && *s.QueuedCount > 0 {
			p.actions.Append(label(tr("Queue")+" · "+strconv.FormatInt(*s.QueuedCount, 10), "muted"))
		}
		p.actions.Append(label(modeName(s.PermissionMode), "muted", "small"))
	}
	if s.RewindTurnID != "" {
		p.details.Append(paragraph(tr("Rewound to an earlier prompt."), "accent"))
		if c := s.command("undoRewind"); s.allows(c) {
			p.actions.Append(button(tr("Undo rewind"), func() {
				p.page().confirm(tr("Undo rewind?"), tr("Discard edits to the rewound prompt and restore the previous conversation and draft."), tr("Undo rewind"), func() { p.control(c) })
			}))
		}
	}
	if c := s.command("stop"); s.allows(c) {
		p.actions.Append(icon("media-playback-stop", shortcutText(tr("Stop current run"), "app.stop"), func() { p.control(c) }))
	}
	if p.input == nil {
		return
	}
	if c := s.promptCommand(); st.needsReview(c) {
		if !enabled {
			return
		}
		p.notice.SetText(strings.TrimSpace(note + "\n" + tr("The turn or execution settings changed. Review the latest prompt and permissions.")))
		p.notice.SetVisible(true)
		if s.RewindTurnID != "" {
			p.details.Append(paragraph(s.RewindPrompt))
			p.details.Append(button(tr("Use rewound prompt"), func() {
				if p.w.live == p && p.session.promptCommand() == c && !st.locked() && !p.refreshing {
					st.contexts[c.liveTarget] = c
					st.edit(c, s.RewindPrompt)
					p.render("")
				}
			}))
		}
		p.details.Append(button(tr("Use this text for the current turn and settings"), func() {
			if p.w.live == p && p.session.promptCommand() == c && !st.locked() && !p.refreshing {
				st.contexts[c.liveTarget] = c
				st.persistDrafts()
				p.render("")
			}
		}))
		return
	}

	for _, action := range []string{"send", "enqueue"} {
		if action == "send" && !s.CanSend || action == "enqueue" && (!s.CanEnqueue || s.TurnID == "" || s.RewindTurnID != "") {
			continue
		}
		c := s.command(action)
		send := button(liveAction(action), func() { p.submit(c) }, "suggested-action")
		send.SetSensitive(strings.TrimSpace(body(p.input)) != "")
		p.actions.Append(send)
	}
}

func (p *livePanel) resizeInput() {
	if p.w.compact {
		p.inputScroll.SetMaxContentHeight(56)
		if view := p.input; view.HasFocus() {
			glib.IdleAdd(func() {
				if p.w.live == p && p.input == view && view.HasFocus() {
					view.ScrollMarkOnscreen(view.Buffer().GetInsert())
				}
			})
		}
	} else {
		p.inputScroll.SetMaxContentHeight(76)
	}
}

// Recreate the text view when the pairing changes so undo and IME state
// cannot cross registrations. Ordinary polls leave the cursor alone.
func (p *livePanel) bindInput() {
	s := p.session
	target := s.liveTarget
	if !s.canCompose() {
		p.w.historyIndex = 0
		clear(p.editor)
		p.input, p.inputScroll = nil, nil
		p.preedit = false
		return
	}
	if s.RewindTurnID == "" {
		p.seeded = liveControl{}
	}
	if c := s.promptCommand(); s.RewindTurnID != "" && p.seeded != c && !p.state.locked() && !p.refreshing {
		p.seeded = c
		p.w.historyIndex = 0
		if p.state.text[target] == "" {
			p.state.edit(c, s.RewindPrompt)
		}
	}
	if p.input != nil && p.bound == target {
		if p.w.historyIndex > 0 {
			return
		}
		if text := p.state.text[target]; body(p.input) != text {
			p.previewing = true
			p.input.Buffer().SetText(text)
			p.previewing = false
		}
		return
	}
	clear(p.editor)
	p.w.historyIndex = 0
	view, scroll := composerInput(p.state.text[target], &p.preedit)
	p.inputScroll = scroll
	p.input, p.bound, p.preedit = view, target, false
	view.NotifyProperty("has-focus", func() {
		if view.HasFocus() {
			p.w.hideOptions()
		}
	})
	p.resizeInput()
	p.editor.Append(scroll)
	view.SetTooltipText(shortcutText(tr("Send"), "prompt_field.send") + "\n" + shortcutText(tr("New line"), "prompt_field.newline"))
	if p.w.focusWhenReady || p.w.sideFocus() < 0 && !p.w.chatScroll.HasFocus() && p.w.search.FocusChild() == nil {
		p.w.focusWhenReady = false
		view.GrabFocus()
	}
	view.Buffer().ConnectChanged(func() {
		if p.w.live == p && p.input == view && !p.state.busy && !p.previewing && body(view) != p.state.text[target] {
			history := p.w.historyIndex > 0
			p.w.historyIndex = 0
			c := p.session.promptCommand()
			wasStale := p.state.needsReview(c)
			wasBlank := strings.TrimSpace(p.state.text[target]) == ""
			p.state.edit(c, body(view))
			if history || wasBlank != (strings.TrimSpace(body(view)) == "") || p.state.storageErr != nil || wasStale && !p.state.needsReview(c) {
				p.render("")
			}
		}
	})
}

func (p *livePanel) submit(c liveControl) {
	if p.input == nil || p.preedit || p.bound != c.liveTarget || p.state.needsReview(c) {
		return
	}
	c.Prompt = body(p.input)
	if p.w.historyIndex > 0 {
		p.w.historyIndex = 0
		p.state.edit(c, c.Prompt)
	}
	if c.Action == "send" && p.choice != nil && !sameAgent(*p.choice, p.session.agentDraft()) {
		model, effort, fast := textValue(p.choice.Model), textValue(domain.StringValue(p.choice.Effort)), p.choice.Fast
		c.Model, c.Effort, c.Fast = &model, &effort, &fast
	}
	if strings.TrimSpace(c.Prompt) == "" {
		return
	}
	p.control(c)
}

func (p *livePanel) page() peerPage {
	return peerPage{w: p.w, win: p.w.win, live: func() bool { return p.w.live == p }}
}

func (a liveApproval) card() *gtk.Box {
	card := permissionCard(a.score())
	card.Append(paragraph(a.body()))
	return card
}

func (p *livePanel) approval(box *gtk.Box, a liveApproval, enabled bool) {
	card := a.card()
	box.Append(card)
	for _, o := range a.Options {
		if !a.permits(o) {
			continue
		}
		c := p.session.command("answer")
		c.RequestID, c.OptionID = a.RequestID, o.OptionID
		choice := o.label()
		choose := permissionButton(choice, func() {
			msg := c.description() + "\n" + a.description() + tr("\nAnswer: ") + choice
			p.page().confirm(tr("Send this answer?"), msg, tr("Send answer"), func() {
				for _, current := range p.session.Approvals {
					if reflect.DeepEqual(current, a) {
						p.control(c)
						return
					}
				}
				p.w.notice(liveProblem("changed"))
			})
		})
		choose.SetSensitive(enabled && p.session.allows(c))
		card.Append(choose)
	}
}

func (c liveControl) description() string {
	target := peerTarget{Name: c.Name, MachineID: c.MachineID, DeviceID: c.DeviceID}
	text := liveAction(c.Action) + "  ·  " + target.identity() + tr("\nSession ID: ") + c.ID + tr("\nTurn ID: ") + c.TurnID
	if c.TargetTurnID != "" {
		text += tr("\nRewind to turn: ") + c.TargetTurnID
	}
	if c.Model != nil && c.Effort != nil && c.Fast != nil {
		text += "\n" + agentName(domain.Draft{Provider: c.Provider, Model: c.Model, Effort: effortValue(*c.Effort), Fast: *c.Fast})
	}
	if c.Action == "answer" {
		text += tr("\nRequest ID: ") + c.RequestID + tr("\nOption ID: ") + c.OptionID
	}
	if c.Prompt != "" {
		text += "\n\n" + c.Prompt
	}
	return text
}

func (p peerPage) reviewPending(box *gtk.Box, st *liveState, device string, ready func() bool, refresh func()) {
	c := *st.pending
	root := p.w.localStatus.StateRoot
	msg := tr("Outcome unknown. Check this operation on the owner before trying again.") + "\n" + c.description()
	if device != "" && device != c.DeviceID {
		msg = tr("Pairing changed. Check the previous operation on the owner. Text stays with the old pairing.") + "\n" + msg
	}
	box.Append(paragraph(msg))
	check := button(tr("I checked the outcome…"), func() {
		p.confirm(tr("Clear this operation record?"), msg, tr("Clear record"), func() {
			if st.busy || st.pending == nil || !reflect.DeepEqual(*st.pending, c) || !ready() || root != p.w.localStatus.StateRoot {
				return
			}
			st.clearPending(root, c)
			st.message = ""
			if current := p.w.live; current != nil && current.state == st {
				current.reload()
			}
			if refresh != nil {
				refresh()
			}
		})
	})
	check.SetSensitive(ready())
	box.Append(check)
}

// A read started before a control must never re-enable its old turn.
func (p *livePanel) invalidatePoll() {
	if p.cancel != nil {
		p.discard = true
		p.cancel()
	}
}

func (p *livePanel) reload() {
	p.refreshing = true
	p.invalidatePoll()
	if p.w.core == nil || !p.w.core.Daemon() {
		p.unavailable()
		return
	}
	p.render(tr("Checking connection…"))
	p.poll()
}

func (p *livePanel) control(c liveControl) {
	st := p.state
	if p.w.live != p || p.refreshing || st.locked() || p.w.closing {
		return
	}
	if !p.session.allows(c) || c.liveRef != p.ref {
		p.w.notice(liveProblem("changed"))
		return
	}
	core := p.w.core
	if core == nil || !core.Daemon() {
		p.unavailable()
		return
	}
	p.w.issueLive(st, c, "targets.control", nil)
}

// Settings and the session view share the journal, including while either
// view is closed. Only the notification callback belongs to the dialog.
func (w *window) issueLive(st *liveState, c liveControl, method string, done func(liveResult)) {
	core, root := w.core, w.localStatus.StateRoot
	if st.locked() || core == nil || !core.Daemon() || w.closing || !filepath.IsAbs(root) || w.liveStates[c.liveRef] != st {
		w.notice(liveProblem("changed"))
		return
	}
	st.busy = true
	st.message = ""
	if current := w.live; current != nil && current.state == st {
		current.invalidatePoll()
		current.render("")
	}
	go func() {
		reply := c.issue(w.ctx, root, method, core.Call)
		// The application owns the result even if this panel was replaced.
		glib.IdleAdd(func() {
			if reply.saveErr != nil {
				st.busy = false
				st.restore(root, c.liveRef)
				st.message = tr("Operation not sent. Check write access to the local state directory.")
			} else {
				st.pending = &c
				st.finish(root, c, reply.Outcome, reply.rpcErr)
				switch {
				case reply.rpcErr != nil:
					st.message = liveProblem("unknown")
				case reply.Outcome == "rejected":
					st.message = tr("Operation rejected. ") + liveProblem(reply.Problem)
				case reply.Outcome != "accepted":
					st.message = liveProblem(reply.Problem)
				}
			}
			if current := w.live; current != nil && current.state == st {
				current.reload()
			}
			if done != nil {
				done(reply)
			}
		})
	}()
}
