package main

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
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
	header, notice                 *gtk.Label
	input                          *gtk.TextView
	detailScroll, inputScroll      *gtk.ScrolledWindow
	preedit                        bool
}

func (w *window) dropLive() {
	if p := w.live; p != nil {
		w.live = nil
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
	p.header, p.notice = paragraph("", "heading"), paragraph("")
	p.details, p.editor, p.actions = column(6), column(4), row(6)
	scroll := scroller(p.details)
	p.detailScroll = scroll
	scroll.SetVExpand(false)
	scroll.SetMinContentHeight(80)
	scroll.SetMaxContentHeight(200)
	scroll.SetPropagateNaturalHeight(true)
	p.pane = column(4, gtk.NewSeparator(gtk.OrientationHorizontal), p.header, p.notice, scroll, p.editor, p.actions)
	margin(&p.pane.Widget, 6, 16)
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
	p.session = liveSession{liveTarget: liveTarget{liveRef: p.ref, Name: p.session.Name}}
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
	go func() {
		var s liveSession
		err := core.Call(ctx, "targets.live", p.ref, &s)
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
			if !p.refreshing && reflect.DeepEqual(p.session, s) {
				return
			}
			p.refreshing = false
			p.session = s
			p.render("")
		})
	}()
}

func (p *livePanel) render(note string) {
	s, st := p.session, p.state
	name := s.Name
	for _, t := range p.w.peerTargets {
		if t.MachineID == p.ref.MachineID && t.DeviceID == s.DeviceID {
			name = t.label(p.w.peerTargets)
			break
		}
	}
	if name == "" {
		name = p.ref.MachineID
	}
	connection := tr("Disconnected")
	if s.Online {
		connection = tr("Online")
	}
	scope, status, count := "—", "—", "—"
	if s.Scope != "" {
		scope = peerScopeName(s.Scope)
	}
	if s.Status != "" {
		status = statusText(s.Status)
	}
	if s.Online && s.QueuedCount != nil {
		count = strconv.FormatInt(*s.QueuedCount, 10)
	}
	header := fmt.Sprintf(tr("Live on %s  ·  %s  ·  Access: %s  ·  Status: %s  ·  Queued: %s"), name, connection, scope, status, count)
	if s.TurnID != "" {
		header += "\n" + providerName(s.Provider) + " · " + modeName(s.PermissionMode) + tr("\nTurn ID: ") + s.TurnID
	}
	p.header.SetText(header)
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
	enabled := !st.locked() && !p.refreshing
	p.editor.SetSensitive(enabled)
	p.actions.SetSensitive(enabled)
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
	if len(s.Approvals) > 0 && !s.CanAnswer && s.Scope != "full" {
		p.details.Append(paragraph(tr("Only devices with Full access can answer an active request. Refresh the connection after changing access.")))
	}
	if len(s.Approvals) > 0 {
		p.details.Append(label(liveApprovalHeading(s.Approvals), "heading"))
	}
	for _, a := range s.Approvals {
		p.approval(a, enabled)
	}
	for _, t := range s.updates(p.w.detail.Turns) {
		if t.Truncated {
			p.details.Append(paragraph(tr("This turn is shortened. Open it on the other computer for full details."), "heading"))
		}
		if t.Prompt != "" {
			p.details.Append(paragraph(t.Prompt, "muted"))
		}
		if t.Error != "" {
			p.details.Append(paragraph(t.Error, "error"))
		}
		if t.Output != "" {
			p.details.Append(paragraph(t.Output))
		} else if t.Prompt != "" {
			p.details.Append(paragraph(tr("No reply yet."), "dim-label"))
		}
	}
	if s.allows(s.command("stop")) {
		c := s.command("stop")
		p.actions.Append(button(tr("Stop current run"), func() { p.control(c) }))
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
		p.actions.Append(button(tr("Use this text for the current turn and settings"), func() {
			if p.w.live == p && p.session.promptCommand() == c && !st.busy && st.pending == nil {
				st.contexts[c.liveTarget] = c
				st.persistDrafts()
				p.render("")
			}
		}))
		return
	}
	p.actions.Append(space())
	for _, action := range []string{"send", "enqueue"} {
		if action == "send" && !s.CanSend || action == "enqueue" && (!s.CanEnqueue || s.TurnID == "") {
			continue
		}
		c := s.command(action)
		p.actions.Append(button(liveAction(action), func() { p.submit(c) }, "suggested-action"))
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
	if !s.canExecute() || (!s.CanSend && (!s.CanEnqueue || s.TurnID == "")) {
		clear(p.editor)
		p.input, p.inputScroll = nil, nil
		p.preedit = false
		return
	}
	if p.input != nil && p.bound == target {
		if text := p.state.text[target]; body(p.input) != text {
			p.input.Buffer().SetText(text)
		}
		return
	}
	clear(p.editor)
	view, scroll := textArea(p.state.text[target], 24)
	view.SetTopMargin(2)
	view.SetBottomMargin(2)
	p.inputScroll = scroll
	p.input, p.bound, p.preedit = view, target, false
	scroll.AddCSSClass("composer")
	p.resizeInput()
	scroll.SetPropagateNaturalHeight(true)
	p.editor.Append(scroll)
	view.SetTooltipText(tr("Text only  ·  Enter to send  ·  Shift+Enter for a new line"))
	view.Buffer().ConnectChanged(func() {
		if p.w.live == p && p.input == view && !p.state.busy && body(view) != p.state.text[target] {
			c := p.session.promptCommand()
			wasStale := p.state.needsReview(c)
			p.state.edit(c, body(view))
			if p.state.storageErr != nil || wasStale && !p.state.needsReview(c) {
				p.render("")
			}
		}
	})
	bindPromptKeys(view, &p.preedit, func(k uint, _ gdk.ModifierType) bool {
		if p.input != view || (k != gdk.KEY_Return && k != gdk.KEY_KP_Enter) {
			return false
		}
		p.submit(p.session.promptCommand())
		return true
	})
}

func (p *livePanel) submit(c liveControl) {
	if p.input == nil || p.preedit || p.bound != c.liveTarget || p.state.needsReview(c) {
		return
	}
	c.Prompt = body(p.input)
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

func (p *livePanel) approval(a liveApproval, enabled bool) {
	card := a.card()
	p.details.Append(card)
	for _, o := range a.Options {
		c := p.session.command("answer")
		c.RequestID, c.OptionID = a.RequestID, o.OptionID
		choice := o.label()
		choose := button(tr("Choose…"), func() {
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
		card.Append(row(6, paragraph(choice), choose))
	}
}

func (c liveControl) description() string {
	target := peerTarget{Name: c.Name, MachineID: c.MachineID, DeviceID: c.DeviceID}
	text := liveAction(c.Action) + "  ·  " + target.identity() + tr("\nSession ID: ") + c.ID + tr("\nTurn ID: ") + c.TurnID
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
			if st.busy || st.pending == nil || *st.pending != c || !ready() || root != p.w.localStatus.StateRoot {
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
