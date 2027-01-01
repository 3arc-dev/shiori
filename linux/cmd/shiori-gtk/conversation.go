package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type turnView struct {
	turnFlags
	turn domain.Turn
	view *gtk.Box
}

type turnFlags struct {
	editable, canRewind, live, truncated, gap bool
}

type readingPosition struct {
	start, first int
	offset       float64
}

type conversation struct {
	liveLogs                                       map[string]logPosition
	diagrams                                       diagramRenderer
	chatPane, feed, past, turns, tail, jumpButtons *gtk.Box
	chatScroll                                     *gtk.ScrolledWindow
	visible                                        []turnView
	first                                          int
	expanded                                       map[string]bool
	positions                                      map[string]readingPosition
	historyFor                                     *session
	scrollTimer                                    glib.SourceHandle
	restoreGap                                     float64
	jumpAfterLoad                                  bool
	positioned                                     bool
	handingOff                                     map[string]bool
}

func (w *window) buildConversation() {
	w.handingOff = map[string]bool{}
	w.positions = map[string]readingPosition{}
	w.past = column(8)
	w.turns = column(28)
	w.tail = column(10)
	w.feed = column(16, w.past, w.turns, w.tail)
	margin(&w.feed.Widget, 14, 26)
	w.chatScroll = scroller(w.feed)
	w.chatScroll.SetFocusable(true)
	w.chatScroll.AddCSSClass("messages")
	w.chatScroll.VAdjustment().ConnectChanged(w.scheduleDiagram)
	w.chatScroll.VAdjustment().ConnectValueChanged(w.scheduleDiagram)
	w.chatScroll.VAdjustment().ConnectValueChanged(w.readVisibleReply)
	overlay := gtk.NewOverlay()
	overlay.SetChild(w.chatScroll)
	next := w.shortcutIcon("go-down", tr("Next prompt"), "app.nextPrompt", func() { w.jump(1) })
	adj := w.chatScroll.VAdjustment()
	updateNext := func() { next.SetSensitive(adj.Value()+adj.PageSize()+2 < adj.Upper()) }
	adj.ConnectChanged(updateNext)
	adj.ConnectValueChanged(updateNext)
	w.jumpButtons = row(3, w.shortcutIcon("go-up", tr("Previous prompt"), "app.previousPrompt", func() { w.jump(-1) }), next)
	w.jumpButtons.AddCSSClass("jump-buttons")
	w.jumpButtons.SetVAlign(gtk.AlignEnd)
	w.jumpButtons.SetHAlign(gtk.AlignEnd)
	margin(&w.jumpButtons.Widget, 6, 16)
	w.jumpButtons.SetVisible(false)
	overlay.AddOverlay(w.jumpButtons)
	w.buildApprovals(overlay)
	w.chatPane = column(0, overlay)
	w.chatPane.SetVExpand(true)
	w.resetChat()
}

func (w *window) resetChat() {
	if w.scrollTimer != 0 {
		glib.SourceRemove(w.scrollTimer)
		w.scrollTimer = 0
	}
	clear(w.past)
	clear(w.turns)
	clear(w.tail)
	w.visible = nil
	w.first = -1
	w.expanded = map[string]bool{}
	w.liveLogs = map[string]logPosition{}
	w.positioned = false
	w.historyFor = nil
	w.restoreGap, w.jumpAfterLoad = 0, false
	w.jumpButtons.SetVisible(false)
}

func (w *window) rememberPosition() {
	if w.detail == nil || !w.positioned {
		return
	}
	adj := w.chatScroll.VAdjustment()
	offset := adj.Value()
	if offset+adj.PageSize()+2 >= adj.Upper() {
		offset = -1
	}
	w.positions[w.sel] = readingPosition{w.detail.earlierCount(), w.first, offset}
}

func (w *window) readVisibleReply() {
	if !w.positioned || w.scrollTimer != 0 || !w.win.IsActive() || !w.unread[w.sel] || w.detail == nil {
		return
	}
	adj := w.chatScroll.VAdjustment()
	if adj.PageSize() <= 0 || adj.Value()+adj.PageSize()+2 < adj.Upper() {
		return
	}
	// A newer list entry can arrive before the corresponding detail.
	if w.detail.finishedCount() < w.seen[w.sel].FinishedTurnCount {
		return
	}
	delete(w.unread, w.sel)
	if w.app.DBusConnection() != nil {
		w.app.WithdrawNotification(w.sel)
	}
	w.renderSidebar()
}

func (w *window) jump(delta int) {
	adj := w.chatScroll.VAdjustment()
	y := adj.Value()
	for i := range w.visible {
		if delta < 0 {
			i = len(w.visible) - 1 - i
		}
		item := w.visible[i]
		if subsessionResult(item.turn.Prompt) {
			continue
		}
		_, top, ok := item.view.TranslateCoordinates(w.feed, 0, 0)
		if !ok {
			continue
		}
		if delta < 0 && top < y-4 || delta > 0 && (i > 0 || w.first > 0 || w.detail != nil && w.detail.earlierCount() > 0) && top > y+4 {
			adj.SetValue(top)
			return
		}
	}
	if delta > 0 {
		adj.SetValue(adj.Upper())
	} else if w.first > 0 || w.detail != nil && w.detail.earlierCount() > 0 {
		w.earlier(true)
	} else {
		adj.SetValue(0)
	}
}

// Only prepend the missing prefix. A live refresh may have changed the last
// reply or draft while the full read was in flight.
func prependHistory(current, full session) (session, int) {
	if !matchesSession(full, current.ID, current.Ref) || len(current.Turns) == 0 {
		return current, 0
	}
	n := slices.IndexFunc(full.Turns, func(t domain.Turn) bool { return t.ID == current.Turns[0].ID })
	if n <= 0 {
		return current, 0
	}
	current.Turns = slices.Concat(full.Turns[:n], current.Turns)
	current.FinishedTurnCount = 0
	return current, n
}

func (w *window) loadHistory(then func()) {
	s := w.detail
	if s == nil || w.historyFor != nil {
		return
	}
	w.historyFor = s
	var full session
	w.rpc("threads.get", params{"id": s.ID}, &full, func(err error) {
		if w.historyFor != s {
			return
		}
		w.historyFor = nil
		if err != nil {
			w.notice(errorText(err))
			return
		}
		if w.detail == nil || w.detail.ID != s.ID {
			return
		}
		merged, n := prependHistory(*w.detail, full)
		if n == 0 {
			return
		}
		w.epoch++
		w.detail = &merged
		w.first += n
		then()
	})
}

func (w *window) earlier(jump bool) {
	if w.first == 0 && w.detail != nil && w.detail.earlierCount() > 0 {
		w.loadHistory(func() { w.earlier(jump) })
		return
	}
	adj := w.chatScroll.VAdjustment()
	w.restoreGap, w.jumpAfterLoad = adj.Upper()-adj.Value(), jump
	w.first = max(0, w.first-16)
	w.renderConversation()
}

// Project the live suffix only for presentation. Keep the replica intact
// for pagination, sync and recovery after disconnects.
func (w *window) conversationSession() *session {
	s, p := w.detail, w.live
	if s == nil || p == nil || !s.ReadOnly || p.ref != (liveRef{s.OwnerMachineID, s.ID}) || !p.session.Online {
		return s
	}
	view := *s
	owner := p.session
	view.Provider, view.Status = owner.Provider, owner.Status
	turns, gap := owner.merge(s.Turns)
	view.Turns = turns
	view.FinishedTurnCount = view.loadedFinished()
	if len(turns) > 0 && len(s.Turns) > 0 && turns[0].ID == s.Turns[0].ID {
		view.FinishedTurnCount += s.earlierCount()
	}
	view.liveTurns = make(map[string]liveTurn, len(owner.Turns))
	for _, t := range owner.Turns {
		view.liveTurns[t.ID] = t
	}
	for _, t := range s.Turns {
		if t.Status != "running" {
			delete(view.liveTurns, t.ID)
		}
	}
	if gap >= 0 && gap < len(turns) {
		view.gapBefore = turns[gap].ID
	}
	return &view
}

func (w *window) renderConversation() {
	s := w.conversationSession()
	e := w.edits[w.sel]
	adj := w.chatScroll.VAdjustment()
	bottom := !w.positioned || adj.Value()+adj.PageSize()+35 >= adj.Upper()
	pos, restore := w.positions[w.sel]
	restore = restore && !w.positioned
	clear(w.past)
	clear(w.tail)
	var turns []domain.Turn
	if s != nil {
		turns = s.Turns
	}
	missing := 0
	if s != nil {
		missing = s.earlierCount()
	}
	if restore && pos.start+pos.first >= missing && pos.start+pos.first < missing+len(turns) {
		w.first = pos.start + pos.first - missing
	} else if w.first < 0 || w.first >= len(turns) {
		w.first = max(0, len(turns)-16)
	}
	if w.first+missing > 0 {
		w.past.Append(button(fmt.Sprintf(tr("Show earlier turns  ·  %d"), w.first+missing), func() { w.earlier(false) }, "flat"))
	}
	if s != nil {
		w.relationships(*s)
	}
	w.jumpButtons.SetVisible(missing+len(turns) > 0)
	// Keep stable widgets for earlier turns, including selections and expanders.
	canRewind := w.canRewind()
	flags := func(t domain.Turn) turnFlags {
		owner, live := s.liveTurns[t.ID]
		return turnFlags{editable: s.writable(), canRewind: canRewind, live: live, truncated: owner.Truncated, gap: s.gapBefore != "" && s.gapBefore == t.ID}
	}
	i := 0
	for j := w.first; j < len(turns) && i < len(w.visible); j++ {
		v := w.visible[i]
		f := flags(turns[j])
		if !reflect.DeepEqual(v.turn, turns[j]) || v.turnFlags != f {
			break
		}
		i++
	}
	for _, v := range w.visible[i:] {
		if v.turn.Status == "running" {
			// Unparenting a selectable label releases the primary selection.
			for key, log := range w.liveLogs {
				log.from, log.to, _ = log.text.SelectionBounds()
				log.focused = log.text.HasFocus()
				w.liveLogs[key] = log
			}
		}
		w.turns.Remove(v.view)
	}
	w.visible = slices.Delete(w.visible, i, len(w.visible))
	for j := w.first + i; j < len(turns); j++ {
		v := turnView{turn: turns[j], turnFlags: flags(turns[j])}
		v.view = w.renderTurn(*s, j, v.turnFlags)
		w.turns.Append(v.view)
		w.visible = append(w.visible, v)
	}
	if len(w.liveLogs) > 0 && (len(turns) == 0 || turns[len(turns)-1].Status != "running") {
		w.liveLogs = map[string]logPosition{}
	}
	if e != nil && e.unavailable {
		w.feed.SetVAlign(gtk.AlignStart)
		w.tail.Append(paragraph(tr("This session is no longer available. Copy your unsaved draft before closing."), "warning"))
		if e.problem != "" {
			w.tail.Append(paragraph(problemText(e.problem)))
		}
		w.tail.Append(w.draftPreview(tr("Unsaved draft"), e.value))
	} else if len(turns) == 0 && (e == nil || e.sending == nil) {
		w.feed.SetVAlign(gtk.AlignCenter)
		w.welcome(s)
	} else {
		w.feed.SetVAlign(gtk.AlignStart)
	}
	if e != nil && e.sending != nil {
		w.tail.Append(w.question(tr("Sending…"), e.sending.draft.Prompt, e.sending.draft.Attachments, "", nil))
		bottom, restore = true, false
	}
	if s != nil {
		if s.Status == "needs_permission" && s.writable() && s.CrashRecovery == nil {
			w.tail.Append(paragraph(tr("The run ended without approval. Send another instruction to continue."), "warning"))
		}
		if s.RewindTurnID != "" && s.writable() {
			w.tail.Append(row(8, line(tr("Rewound to an earlier prompt."), "accent"), button(tr("Undo rewind"), w.undoRewind)))
		}
		if !s.ReadOnly && s.CrashRecovery != nil {
			w.recovery(*s)
		}
		if !s.ReadOnly && len(s.QueuedMessages) > 0 {
			w.queue(*s)
		}
		if s.liveTurns == nil && (s.ReadOnly || s.archived()) {
			msg := tr("Archived session")
			if s.ReadOnly {
				msg = tr("End of local history")
			}
			w.tail.Append(paragraph(msg, "muted"))
		}
	}
	if w.scrollTimer != 0 {
		glib.SourceRemove(w.scrollTimer)
	}
	w.scrollTimer = glib.TimeoutAdd(45, func() {
		switch {
		case w.restoreGap > 0:
			adj.SetValue(adj.Upper() - w.restoreGap)
		case restore && pos.offset >= 0:
			adj.SetValue(pos.offset)
		case bottom:
			adj.SetValue(adj.Upper())
		}
		w.positioned = true
		w.scrollTimer, w.restoreGap = 0, 0
		if w.jumpAfterLoad {
			w.jumpAfterLoad = false
			w.jump(-1)
		}
		w.readVisibleReply()
	})
}

func (w *window) welcome(s *session) {
	title := tr("What would you like to work on?")
	if s != nil && s.Status == "draft" {
		title = tr("Continue your draft")
	}
	card := column(12, label("栞", "brand-mark", "accent"), paragraph(title, "hero"))
	card.SetHAlign(gtk.AlignCenter)
	if s == nil || s.writable() {
		card.Append(paragraph(tr("Write a prompt below or choose a starting point."), "muted"))
		shortcuts := column(8)
		add := func(key, title string, run func()) {
			b := button("", run, "flat")
			b.SetChild(row(12, label(key, "shortcut", "muted", "small"), label(title)))
			shortcuts.Append(b)
		}
		add("/", tr("Browse skills"), w.pickSkill)
		add(bindings.label("app.newProject"), tr("Add a project"), func() { w.projectDialog(domain.Project{}) })
		add(bindings.label("app.settings"), tr("Configure providers and appearance"), w.settings)
		card.Append(shortcuts)
	}
	w.tail.Append(card)
}

// The detail RPC takes only an ID, so ambiguous IDs cannot be opened safely.
func (w *window) canOpenHandoff(ref domain.ThreadRef) bool {
	if ref.MachineID == "" || ref.ThreadID == "" {
		return false
	}
	found := false
	for _, target := range w.sessions {
		if target.ID != ref.ThreadID {
			continue
		}
		if found || target.Ref == nil || *target.Ref != ref {
			return false
		}
		found = true
	}
	return found
}

func (w *window) sharedHandoffs(s session) []action {
	var links []action
	add := func(kind string, ref domain.ThreadRef) {
		item := action{label: kind + "  " + ref.MachineID + " / " + ref.ThreadID}
		if w.canOpenHandoff(ref) {
			item.run = func() {
				if w.canOpenHandoff(ref) {
					w.open(ref.ThreadID)
				}
			}
		} else {
			item.label += tr("  (unresolved)")
		}
		links = append(links, item)
	}
	if s.ParentHandoff != nil {
		add(tr("Handed off from"), s.ParentHandoff.Parent)
	}
	for _, link := range s.ChildHandoffs {
		add(tr("Handed off to"), link.Child)
	}
	return links
}

func (w *window) relationships(s session) {
	var links []action
	add := func(kind, id string) {
		if id == "" {
			return
		}
		name := "#:" + id
		if v, ok := w.seen[id]; ok {
			name = v.ref() + "  " + v.name()
		}
		runes := []rune(name)
		if len(runes) > 50 {
			name = string(runes[:49]) + "…"
		}
		links = append(links, action{kind + "  " + name, func() { w.follow(id) }})
	}
	add(tr("Forked from"), s.ForkFrom)
	add(tr("Parent"), s.SubagentFrom)
	add(tr("Handed off from"), s.HandoffFrom)
	for _, id := range s.HandoffTo {
		add(tr("Handed off to"), id)
	}
	links = append(links, w.sharedHandoffs(s)...)
	for _, child := range s.SubagentTo {
		add(tr("Subsession"), child.ThreadID)
	}
	for _, item := range w.sessions {
		if item.ForkFrom == s.ID {
			add(tr("Fork"), item.ID)
		}
	}
	if len(links) > 0 {
		w.past.Append(row(5, menu(fmt.Sprintf(tr("%d related sessions"), len(links)), tr("Related sessions"), links...), space()))
	}
}

func (w *window) follow(id string) {
	if target, err := resolve(w.sessions, id); err != nil {
		w.notice(errorText(err))
	} else {
		w.open(target)
	}
}

func (w *window) message(text string, remaining *int) gtk.Widgetter {
	return w.renderMarkdown(text, remaining, "")
}

func (w *window) renderMarkdown(text string, remaining *int, dir string) gtk.Widgetter {
	parts := messageParts(text, remaining)
	if len(parts) == 1 && parts[0].markup != "" {
		return w.messageLabel(parts[0].markup, dir)
	}
	b := column(8)
	for _, part := range parts {
		switch {
		case part.diagram != "":
			b.Append(w.diagram(part.diagram))
		case part.code != "":
			b.Append(codeBlock(part))
		case part.table != nil:
			b.Append(w.messageGrid(part.table, dir))
		case part.rule:
			b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
		default:
			b.Append(w.messageLabel(part.markup, dir))
		}
	}
	return b
}

func codeBlock(part messagePart) *gtk.Box {
	title := part.language
	if title == "" {
		title = tr("Code")
	}
	header := row(6, line(title, "small", "muted"), icon("edit-copy", tr("Copy source"), func() { copyText(part.code) }))
	code, scroll := textArea(part.code, 0)
	code.SetEditable(false)
	code.SetCursorVisible(false)
	code.SetMonospace(true)
	code.SetWrapMode(gtk.WrapNone)
	scroll.SetPolicy(gtk.PolicyAutomatic, gtk.PolicyAutomatic)
	scroll.SetPropagateNaturalHeight(true)
	scroll.SetMaxContentHeight(420)
	box := column(4, header, scroll)
	box.AddCSSClass("activity")
	return box
}

func (w *window) messageGrid(t *messageTable, dir string) *gtk.ScrolledWindow {
	grid := gtk.NewGrid()
	grid.AddCSSClass("message-table")
	for y, cells := range t.rows {
		for x, markup := range cells {
			cell := w.messageLabel(markup, dir)
			cell.SetWidthChars(6)
			cell.SetMaxWidthChars(44)
			cell.SetXAlign(t.align[x])
			switch t.align[x] {
			case 0.5:
				cell.SetJustify(gtk.JustifyCenter)
			case 1:
				cell.SetJustify(gtk.JustifyRight)
			}
			if y == 0 {
				cell.AddCSSClass("table-header")
			} else if y%2 == 0 {
				cell.AddCSSClass("table-alternate")
			}
			grid.Attach(cell, x, y, 1, 1)
		}
	}
	grid.SetVAlign(gtk.AlignStart)
	scroll := gtk.NewScrolledWindow()
	scroll.SetPolicy(gtk.PolicyAutomatic, gtk.PolicyExternal)
	scroll.SetHExpand(true)
	scroll.SetChild(grid)
	// A scroller measures wrapped rows at their minimum width. Follow the
	// grid's actual height as the window and font change instead.
	size := gtk.NewWidgetPaintable(grid)
	fit := func() {
		if h := size.IntrinsicHeight(); h > 0 && h != scroll.MinContentHeight() {
			scroll.SetMinContentHeight(h)
		}
	}
	size.ConnectInvalidateSize(fit)
	scroll.ConnectMap(fit)
	return scroll
}

func (w *window) messageLabel(markup, dir string) *gtk.Label {
	l := paragraph("", "message")
	l.SetYAlign(0)
	l.SetMarkup(markup)
	l.ConnectActivateLink(func(uri string) bool {
		if target, ok := strings.CutPrefix(uri, "shiori-preview:"); ok {
			w.showPreview(target, dir)
			return true
		}
		if !messageLinkAllowed(uri) {
			return true
		}
		if scheme, _, _ := strings.Cut(uri, ":"); strings.EqualFold(scheme, "shiori") {
			if id, err := linkRef(uri); err == nil {
				w.follow(id)
			} else {
				w.notice(errorText(err))
			}
			return true
		}
		return false
	})
	return l
}

func subsessionResult(text string) bool {
	return strings.HasPrefix(text, "Shiori subsession result.") || strings.HasPrefix(text, "Shiori subagent result.")
}

func (w *window) question(author, text string, files []domain.Attachment, when string, remaining *int) *gtk.Box {
	if subsessionResult(text) {
		author = tr("Subsession result")
	}
	head := row(6, label(author, "strong"), line(prettyTime(when), "muted", "small"), icon("edit-copy", tr("Copy prompt"), func() { copyText(domain.PromptText(text, files)) }))
	b := column(4, head)
	b.AddCSSClass("question")
	if text != "" {
		if subsessionResult(text) {
			exp := gtk.NewExpander(tr("View result"))
			exp.SetChild(w.message(text, remaining))
			b.Append(exp)
		} else {
			b.Append(w.message(text, remaining))
		}
	}
	if len(files) > 0 {
		bar := row(6)
		for _, file := range files {
			bar.Append(w.attachmentButton(file))
		}
		area := gtk.NewScrolledWindow()
		area.SetPolicy(gtk.PolicyAutomatic, gtk.PolicyNever)
		area.SetChild(bar)
		b.Append(area)
	}
	return b
}

func (w *window) renderTurn(s session, i int, flags turnFlags) *gtk.Box {
	t := s.Turns[i]
	// Streaming replaces the entire turn on every change.
	remaining := 4
	if t.Status == "running" {
		remaining = 0
	}
	b := column(10)
	if flags.gap {
		b.Append(paragraph(tr("Some turns are missing. Sync history on this computer."), "warning"))
	}
	if flags.truncated {
		b.Append(paragraph(tr("This turn is shortened. Open it on the other computer for full details."), "muted"))
	}
	b.Append(w.question(tr("You"), t.Prompt, t.Attachments, t.SentAt, &remaining))
	response := domain.TurnText(t)
	id := t.ID
	header := row(6, label(providerName(s.Provider), "strong", "accent"), line(usageText(t), "muted", "small"))
	if response != "" {
		header.Append(icon("edit-copy", tr("Copy reply"), func() { copyText(response) }))
	}
	var controls []action
	if s.writable() && t.Status == "completed" && strings.TrimSpace(response) != "" {
		controls = append(controls, action{tr("Fork from this reply"), func() { w.fork(s, id) }})
	}
	if flags.canRewind && !subsessionResult(t.Prompt) {
		controls = append(controls, action{tr("Rewind to this prompt…"), func() { w.rewind(id) }})
	}
	if len(controls) > 0 {
		header.Append(menu("view-more-symbolic", tr("Turn actions"), controls...))
	}
	b.Append(header)
	synced := s.ReadOnly && !flags.live
	running := !synced && t.Status == "running"
	if !running {
		w.activity(b, t, synced)
	}
	var chunk strings.Builder
	flush := func() {
		if strings.TrimSpace(chunk.String()) != "" {
			b.Append(w.message(chunk.String(), &remaining))
		}
		chunk.Reset()
	}
	for _, event := range t.Events {
		switch event["type"] {
		case "text":
			chunk.WriteString(str(event, "text"))
		case "raw":
			if event["subtype"] == "steer" {
				flush()
				var files []domain.Attachment
				if json.Unmarshal([]byte(str(event, "attachments")), &files) != nil || !domain.ValidAttachments(files) {
					files = nil
				}
				b.Append(w.question(tr("Added to run"), str(event, "prompt", "line"), files, str(event, "sentAt"), &remaining))
			}
		}
	}
	flush()
	// Keep the current activity visible when following a streaming reply.
	if running {
		w.activity(b, t, synced)
	}
	kind, message, reset := domain.ResolveTurnError(t)
	if message != "" || t.Status == "error" {
		if message == "" {
			message = string(kind)
		}
		message = problemText(message)
		if reset != "" {
			message += tr("\nResets ") + localTimestamp(reset)
		}
		b.Append(paragraph(message, "warning"))
		if s.writable() && i == len(s.Turns)-1 && slices.ContainsFunc(t.Events, func(e domain.Event) bool {
			return e["type"] == "error" && e["subtype"] == domain.ComputerUseApprovalTimeout
		}) {
			b.Append(button(tr("Retry computer use"), func() { w.mutate("threads.retryComputerUse", params{"id": w.sel, "turnId": id}, nil) }))
		}
	} else if t.Status == "stopped" {
		b.Append(label(tr("Stopped"), "muted"))
	}
	if s.ForkTurnID == t.ID && s.ForkFrom != "" {
		b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
		b.Append(label(tr("Forked conversation  ·  New messages start here"), "small", "accent"))
	}
	return b
}

func str(e domain.Event, keys ...string) string {
	for _, k := range keys {
		if v, ok := e[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func usageText(t domain.Turn) string {
	for _, e := range slices.Backward(t.Events) {
		if e["type"] == "usage" && e["used"] != nil {
			if e["size"] != nil {
				return fmt.Sprintf(tr("%v / %v tokens"), e["used"], e["size"])
			}
			return fmt.Sprintf(tr("%v tokens"), e["used"])
		}
	}
	return ""
}
