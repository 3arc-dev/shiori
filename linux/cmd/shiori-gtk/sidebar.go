package main

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

func (w *window) buildSidebar() {
	w.showAll = map[string]bool{}
	w.shortcutTips = map[*gtk.Button][2]string{}
	w.back = w.shortcutIcon("go-previous", tr("Previous session"), "app.back", func() { w.move(-1) })
	w.forward = w.shortcutIcon("go-next", tr("Next session"), "app.forward", func() { w.move(1) })
	top := row(0, label("Shiori", "brand"), space(), w.back, w.forward, w.shortcutIcon("mail-unread", tr("Next unread session"), "session_list.nextUnread", w.nextUnread))
	margin(&top.Widget, 8, 12)
	w.search = gtk.NewSearchEntry()
	w.search.SetPlaceholderText(tr("Search sessions"))
	w.search.Delegate().Cast().(*gtk.Text).ConnectPreeditChanged(func(text string) { w.preedit = text != "" })
	openResult := func() {
		if w.searchIndex < len(w.resultIDs) {
			w.open(w.resultIDs[w.searchIndex])
			w.focusPrompt()
		}
	}
	w.search.ConnectActivate(func() {
		if bindings.action("search", gdk.KEY_Return, 0) == "open" {
			openResult()
		}
	})
	w.search.SetHExpand(true)
	level := func(title, command, symbol string, expand bool) *gtk.Button {
		b := button(symbol, func() { w.sideLevel(expand) }, "flat", "strong")
		b.SetFocusOnClick(false)
		w.shortcutTips[b] = [2]string{title, command}
		return b
	}
	w.levels = row(0, level(tr("Collapse one level"), "session_list.collapseAll", "›‹", false),
		level(tr("Expand one level"), "session_list.expandAll", "‹›", true))
	w.search.ConnectChanged(func() {
		w.searchIndex = 0
		w.renderSidebar()
	})
	keys := gtk.NewEventControllerKey()
	keys.SetPropagationPhase(gtk.PhaseCapture)
	keys.ConnectKeyPressed(func(k, _ uint, mod gdk.ModifierType) bool {
		if w.preedit || stroke(k, mod) == stroke(gdk.KEY_Return, 0) && bindings.action("search", k, mod) == "open" {
			return false
		}
		command := bindings.action("search", k, mod)
		switch command {
		case "clear":
			w.cancelSearch()
			return true
		case "open":
			openResult()
			return true
		case "up", "down":
			if len(w.results) == 0 {
				return true
			}
		default:
			return false
		}
		w.results[w.searchIndex].RemoveCSSClass("match")
		delta := 1
		if command == "up" {
			delta = -1
		}
		w.searchIndex = (w.searchIndex + delta + len(w.results)) % len(w.results)
		target := w.results[w.searchIndex]
		target.AddCSSClass("match")
		w.scrollToRow(target)
		return true
	})
	w.search.AddController(keys)
	newSession := button(tr("New session"), func() { w.newDraft("") }, "new-session")
	newSession.SetHExpand(true)
	add := w.shortcutIcon("folder-new", tr("Create project"), "app.newProject", func() { w.projectDialog(domain.Project{}) })
	filter := column(10, row(2, w.search, w.levels), row(6, newSession, add))
	margin(&filter.Widget, 4, 12)
	w.sessionRows = column(2)
	margin(&w.sessionRows.Widget, 10, 8)
	w.sideScroll = scroller(w.sessionRows)
	w.connection = line(tr("Starting…"), "muted", "small")
	bottom := row(4, w.shortcutIcon("emblem-system", tr("Settings"), "app.settings", w.settings), w.connection,
		button(tr("AI quotas"), func() { w.openSettings("AI quotas") }, "flat", "small"),
		w.shortcutIcon("view-refresh", tr("Refresh"), "app.refresh", w.manualRefresh))
	bottom.AddCSSClass("sidebar-foot")
	w.sidebar = column(0, top, filter, w.sideScroll, bottom)
	w.sidebar.AddCSSClass("sidebar")
	w.sidebar.SetSizeRequest(216, -1)
	w.sidebar.SetHExpand(false)
}

func (w *window) showDraftBanner(s session) {
	w.bannerID = s.ID
	clear(w.draftBanner)
	w.draftBanner.SetVisible(s.ID != "")
	if s.ID == "" {
		return
	}
	w.draftBanner.Append(line(tr("New draft  ·  ") + s.name()))
	w.draftBanner.Append(button(tr("Open"), func() { w.open(s.ID) }, "flat"))
	w.draftBanner.Append(icon("window-close", tr("Dismiss new draft"), func() { w.showDraftBanner(session{}) }))
}

// The label also drives unread markers, even when desktop delivery is muted.
func (w *window) notification(s session) (string, bool) {
	prev, known := w.seen[s.ID]
	finished := known && s.FinishedTurnCount > prev.FinishedTurnCount
	switch {
	case s.Status == "waiting_permission" && prev.Status != s.Status:
		return tr("Approval required"), w.prefs.NotifyPermission
	case finished && !s.Running():
		// Route a finished turn that needs permission to the approval preference.
		if s.Status == "needs_permission" {
			return tr("Approval required"), w.prefs.NotifyPermission
		}
		if s.Status == "error" {
			return tr("Run failed"), w.prefs.NotifyCompletion
		}
		return tr("Reply ready"), w.prefs.NotifyCompletion
	case !known && s.Status == "draft" && s.ID != w.sel:
		return tr("New draft"), w.prefs.NotifyDraft
	}
	return "", false
}

func (w *window) trackChanges(list []session) {
	seen := make(map[string]session, len(list))
	for _, s := range list {
		seen[s.ID] = s
		if s.ID != w.sel {
			if e := w.edits[s.ID]; e != nil && !e.busy && e.sending == nil {
				e.awaiting = false
				e.running = s.Running()
				if !e.dirty() && e.problem == "" {
					delete(w.edits, s.ID)
				} else if e.problem == "" && !e.running && s.writable() {
					if s.Generation != e.generation {
						e.problem = tr("The draft changed elsewhere. Review it before saving.")
					} else {
						w.flush(e, false)
					}
				}
			}
		}
		if w.seen == nil || s.ReadOnly || s.archived() {
			continue
		}
		event, notify := w.notification(s)
		if event != "" && s.Status == "draft" && w.bannerID == "" && s.ID != w.pendingRef {
			w.showDraftBanner(s)
		}
		if event != "" {
			w.unread[s.ID] = true
			if notify && !w.win.IsActive() && w.app.DBusConnection() != nil {
				n := gio.NewNotification(event)
				n.SetBody("Shiori  ·  " + s.ref())
				n.SetDefaultAction("app.open-session::" + s.ID)
				w.app.SendNotification(s.ID, n)
			}
		}
	}
	if w.bannerID != "" {
		if s, found := seen[w.bannerID]; !found || s.archived() || s.Status != "draft" {
			w.showDraftBanner(session{})
		}
	}
	for id := range w.unread {
		if s, found := seen[id]; !found || s.archived() {
			delete(w.unread, id)
		}
	}
	for id := range w.positions {
		if _, found := seen[id]; !found {
			delete(w.positions, id)
		}
	}
	for id, e := range w.edits {
		_, found := seen[id]
		e.unavailable = id != "" && !found
	}
	w.seen = seen
}

// Group within one section. A missing, archived or filtered-out parent never
// hides a child, and even cyclic imported references must stay selectable.
type sidebarItem struct {
	*session
	depth  int
	pinned bool
}

type sideControl struct {
	key, group, parent, foldKey string
	hidden                      []sidebarItem
	depth                       int
	folded                      bool
	button                      *gtk.Button
	run                         func()
}

func (w *window) sideFocus() int {
	return slices.IndexFunc(w.sideControls, func(c sideControl) bool { return c.button.HasFocus() })
}

func (w *window) focusSidebar(key string) {
	w.sidebar.SetVisible(true)
	if len(w.sideControls) == 0 {
		w.search.GrabFocus()
		return
	}
	i := slices.IndexFunc(w.sideControls, func(c sideControl) bool { return c.key == key })
	if i < 0 {
		i = slices.IndexFunc(w.sideControls, func(c sideControl) bool { return c.button == w.selectedRow })
	}
	target := w.sideControls[max(i, 0)].button
	target.GrabFocus()
	if target.Height() == 0 {
		glib.TimeoutAdd(60, func() {
			if target.HasFocus() {
				w.scrollToRow(target)
			}
		})
	} else {
		w.scrollToRow(target)
	}
}

func (w *window) sideButton(key string, b *gtk.Button, run func(), group string) *sideControl {
	w.sideControls = append(w.sideControls, sideControl{key: key, button: b, run: run, group: group})
	b.AddCSSClass("side-control")
	return &w.sideControls[len(w.sideControls)-1]
}

func (w *window) sideDirection(i int, right bool) {
	c := w.sideControls[i]
	searching := strings.TrimSpace(w.search.Text()) != ""
	switch {
	case c.key == "group:"+c.group:
		if c.folded == right && !searching {
			c.run()
		}
	case c.foldKey != "" && c.folded == right:
		w.prefs.Collapsed[c.foldKey] = !right
		w.savePrefs()
		w.renderSidebar()
	case !right:
		// Match macOS: Left goes directly to the project heading, even from a child.
		if !searching {
			w.focusSidebar("group:" + c.group)
		}
	case strings.HasPrefix(c.key, "more:"):
		if !w.showAll[c.group] {
			c.run()
		}
	default:
		if c.key != "session:"+w.sel || w.detail == nil || searching {
			c.run()
		}
		w.focusMessages()
	}
}

// Expand the shallowest closed level, or fold the deepest open one.
func sidebarLevel(rows []sideControl, collapsed map[string]bool, expand bool, focus string) (string, int) {
	level := -1
	for _, c := range rows {
		if c.group == "archive" || c.foldKey == "" || c.folded != expand {
			continue
		}
		if level < 0 || expand && c.depth < level || !expand && c.depth > level {
			level = c.depth
		}
	}
	if level < 0 {
		return focus, level
	}
	for _, c := range rows {
		if c.group == "archive" {
			continue
		}
		if c.depth == level && c.foldKey != "" && c.folded == expand {
			collapsed[c.foldKey] = !expand
			// A single step reveals only the immediate children.
			if expand {
				for i, child := range c.hidden {
					if child.depth == level && i+1 < len(c.hidden) && c.hidden[i+1].depth > level {
						collapsed["children:"+child.ID] = true
					}
				}
			}
		}
		if !expand && focus == c.key && c.depth == level+1 {
			focus = c.parent
		}
	}
	return focus, level
}

func (w *window) sideLevel(expand bool) {
	if !w.levels.Sensitive() {
		return
	}
	focus := ""
	if i := w.sideFocus(); i >= 0 {
		focus = w.sideControls[i].key
	}
	focus, level := sidebarLevel(w.sideControls, w.prefs.Collapsed, expand, focus)
	if level < 0 {
		return
	}
	w.savePrefs()
	w.renderSidebar()
	if focus != "" {
		w.focusSidebar(focus)
	}
}

// Pins stay visible without using either of the two recent family slots.
func sidebarPreview(tree []sidebarItem, selected string, unread map[string]bool) []sidebarItem {
	var rows []sidebarItem
	recent := 0
	for i := 0; i < len(tree); {
		end := i + 1
		for end < len(tree) && tree[end].depth > 0 {
			end++
		}
		if !tree[i].pinned {
			recent++
		}
		if tree[i].pinned || recent <= 2 || slices.ContainsFunc(tree[i:end], func(s sidebarItem) bool {
			return s.ID == selected || unread[s.ID] || s.Status == "waiting_permission" || s.Status == "needs_permission" || s.CrashRecovery != nil
		}) {
			rows = append(rows, tree[i:end]...)
		}
		i = end
	}
	return rows
}

func hiddenCounts(items []sidebarItem, unread map[string]bool) string {
	var waiting, ended, active, unseen int
	for _, s := range items {
		switch {
		case s.ReadOnly:
		case s.Status == "waiting_permission":
			waiting++
		case s.Status == "needs_permission":
			ended++
		case s.Status == "running":
			active++
		}
		if unread[s.ID] {
			unseen++
		}
	}
	text := fmt.Sprint(len(items))
	if waiting > 0 {
		text += fmt.Sprintf("  !%d", waiting)
	}
	if ended > 0 {
		text += fmt.Sprintf("  ⊘%d", ended)
	}
	if active > 0 {
		text += fmt.Sprintf("  ↻%d", active)
	}
	if unseen > 0 {
		text += fmt.Sprintf("  ●%d", unseen)
	}
	return text
}

// Only use owner status for display. Mutations still see a read-only replica.
func (w *window) statusSession(s session) session {
	status := s
	if p := w.live; p != nil && p.session.Online && s.ReadOnly && p.ref == (liveRef{s.OwnerMachineID, s.ID}) {
		status.ReadOnly = false
		status.Status = p.session.Status
		status.CrashRecovery = nil
		if n := len(p.session.Turns); n > 0 {
			status.Turns = nil
			status.LastTurnStatus = p.session.Turns[n-1].Status
		}
		if p.session.QueuedCount != nil {
			status.QueuedCount = int(*p.session.QueuedCount)
		}
	}
	return status
}

func (s session) displayStatus() (symbol, state, color string, showSpinner bool) {
	switch {
	case s.ReadOnly:
		return "○", tr("Read only here"), "muted", false
	case s.CrashRecovery != nil && s.CrashRecovery.Reason == "approval_outcome_unknown":
		return "⚠", tr("Approval outcome unknown"), "warning", false
	case s.CrashRecovery != nil && !s.Running():
		return "↻", tr("Interrupted run"), "warning", false
	case s.Status == "waiting_permission":
		return "!", tr("Approval required"), "warning", false
	case s.Status == "needs_permission":
		return "⊘", tr("Ended without approval"), "warning", false
	case s.Status == "running":
		return "↻", tr("Running"), "accent", true
	case s.Status == "error":
		return "×", tr("Run failed"), "warning", false
	case s.Status == "stopped":
		return "■", tr("Stopped"), "muted", false
	case s.Status == "draft":
		return "✎", tr("Draft"), "muted", false
	case s.Status == "idle" && cmp.Or(s.last().Status, s.LastTurnStatus) == "completed":
		return "✓", tr("Completed"), "muted", false
	}
	return "○", tr("Idle"), "muted", false
}

func sessionQuery(q string, sessions []session) string {
	q = strings.TrimSpace(q)
	if len(q) == 36 && slices.ContainsFunc(sessions, func(s session) bool { return strings.EqualFold(s.ID, q) }) {
		return "#:" + q
	}
	return q
}

func (s session) sidebarGroup() string {
	switch {
	case s.archived():
		return "archive"
	case s.Project != nil:
		return "project:" + s.Project.ID
	case s.ReadOnly:
		return "remote"
	case s.Cwd != "":
		return "cwd:" + s.Cwd
	default:
		return "other"
	}
}

func (s session) sidebarParent() string { return cmp.Or(s.ForkFrom, s.SubagentFrom) }

func sessionTree(list []session, pins []string) []sidebarItem {
	children := make(map[string][]*session)
	byID := make(map[string]*session, len(list))
	for i := range list {
		s := &list[i]
		byID[s.ID] = s
		parent := s.sidebarParent()
		children[parent] = append(children[parent], s)
	}
	rows := make([]sidebarItem, 0, len(list))
	var visit func(*session, int, bool)
	visit = func(s *session, depth int, pinned bool) {
		if byID[s.ID] == nil {
			return
		}
		delete(byID, s.ID)
		rows = append(rows, sidebarItem{s, depth, pinned})
		// Match the parent's recorded subsession order, then any remaining forks.
		for _, link := range s.SubagentTo {
			if child := byID[link.ThreadID]; child != nil && child.SubagentFrom == s.ID && child.ForkFrom == "" {
				visit(child, depth+1, false)
			}
		}
		for _, child := range children[s.ID] {
			visit(child, depth+1, false)
		}
	}
	// Emit whole families in saved pin order within this group, then leave
	// the remaining roots in their original recency order.
	root := func(s *session, pinned bool) {
		if byID[s.sidebarParent()] == nil {
			visit(s, 0, pinned)
		}
	}
	for _, id := range pins {
		if s := byID[id]; s != nil && !s.archived() {
			root(s, true)
		}
	}
	for i := range list {
		root(&list[i], false)
	}
	for i := range list {
		visit(&list[i], 0, false)
	}
	return rows
}

func (w *window) renderSidebar() {
	focus := ""
	if i := w.sideFocus(); i >= 0 {
		focus = w.sideControls[i].key
	}
	w.sideControls, w.results, w.resultIDs = nil, nil, nil
	w.selectedRow = nil
	clear(w.sessionRows)
	w.sidebarOrder = nil
	w.back.SetSensitive(w.visits.target(-1, w.sessions) >= 0)
	w.forward.SetSensitive(w.visits.target(1, w.sessions) >= 0)
	for id, e := range w.edits {
		if e.unavailable && (e.dirty() || e.problem != "") {
			recoverDraft := button("", func() { w.open(id) }, "flat")
			recoverDraft.SetChild(line(tr("Recover draft  ·  #:")+id, "warning"))
			w.sessionRows.Append(recoverDraft)
		}
	}
	q := sessionQuery(w.search.Text(), w.sessions)
	groups := map[string][]session{}
	var others []string
	for _, s := range w.sessions {
		if !s.matches(q) {
			continue
		}
		key := s.sidebarGroup()
		if strings.HasPrefix(key, "cwd:") && len(groups[key]) == 0 {
			others = append(others, key)
		}
		groups[key] = append(groups[key], s)
	}
	group := func(key, name string, p *domain.Project) {
		ss := groups[key]
		if len(ss) == 0 && (p == nil || q != "") {
			return
		}
		fold := w.prefs.Collapsed[key] && q == ""
		if key == "archive" && !w.prefs.ExpandArchive && q == "" {
			fold = true
		}
		arrow := "pan-down"
		if fold {
			arrow = "pan-end"
		}
		tree := sessionTree(ss, w.prefs.Pinned)
		toggle := func() {
			if q != "" {
				return
			}
			if key == "archive" {
				w.prefs.ExpandArchive = fold
			} else {
				w.prefs.Collapsed[key] = !fold
			}
			w.savePrefs()
			w.renderSidebar()
		}
		title := button("", toggle, "flat", "group-title")
		if q == "" {
			header := w.sideButton("group:"+key, title, toggle, key)
			header.foldKey, header.folded = key, fold
			if fold {
				header.hidden = tree
			}
		}
		count := fmt.Sprint(len(tree))
		if fold {
			count = hiddenCounts(tree, w.unread)
		}
		title.SetChild(row(5, gtk.NewImageFromIconName(arrow+"-symbolic"), line(name), label(count, "small", "muted")))
		title.SetHExpand(true)
		title.SetTooltipText(name)
		head := row(0, title)
		head.SetMarginTop(8)
		if p != nil {
			pin := "☆"
			if w.prefs.ProjectPins[p.ID] {
				pin = "★"
			}
			btn := button(pin, func() {
				if w.prefs.ProjectPins[p.ID] {
					delete(w.prefs.ProjectPins, p.ID)
				} else {
					w.prefs.ProjectPins[p.ID] = true
				}
				w.savePrefs()
				w.renderSidebar()
			}, "flat")
			btn.SetTooltipText(tr("Pin or unpin project"))
			head.Append(btn)
			head.Append(icon("document-edit", tr("Edit project"), func() { w.projectDialog(*p) }))
			head.Append(icon("list-add", fmt.Sprintf(tr("New session in %s"), p.Name), func() { w.newDraft(p.ID) }))
		}
		w.sessionRows.Append(head)
		for _, item := range tree {
			if !item.archived() || q != "" || !fold {
				w.sidebarOrder = append(w.sidebarOrder, item.ID)
			}
		}
		if fold {
			return
		}
		hidden := 0
		if q == "" && (p != nil || strings.HasPrefix(key, "cwd:")) {
			preview := sidebarPreview(tree, w.sel, w.unread)
			hidden = len(tree) - len(preview)
			if !w.showAll[key] {
				tree = preview
			}
		}
		for i := 0; i < len(tree); {
			item := tree[i]
			s := *item.session
			i++
			var children []sidebarItem
			if i < len(tree) && tree[i].depth > item.depth {
				end := i + 1
				for end < len(tree) && tree[end].depth > item.depth {
					end++
				}
				children = tree[i:end]
			}
			childKey := "children:" + s.ID
			collapsed := q == "" && w.prefs.Collapsed[childKey]
			open := func() { w.open(s.ID) }
			b := button("", open, "flat", "session")
			control := w.sideButton("session:"+s.ID, b, open, key)
			control.depth, control.parent = item.depth+1, "group:"+key
			if item.depth > 0 {
				control.parent = "session:" + s.sidebarParent()
			}
			b.SetHExpand(true)
			if s.ID == w.sel {
				b.AddCSSClass("current")
				w.selectedRow = b
			}
			outer := row(0)
			outer.SetMarginStart(min(item.depth, 4) * 14)
			if q == "" && len(children) > 0 {
				control.foldKey, control.folded = childKey, collapsed
				arrow := "pan-down"
				if collapsed {
					arrow = "pan-end"
					control.hidden = children
					i += len(children)
				}
				toggle := icon(arrow, tr("Expand or collapse child sessions"), func() {
					w.prefs.Collapsed[childKey] = !collapsed
					w.savePrefs()
					w.renderSidebar()
				})
				toggle.AddCSSClass("disclosure")
				outer.Append(toggle)
			} else {
				b.SetMarginStart(22)
			}
			status := w.statusSession(s)
			symbol, state, color, showSpinner := status.displayStatus()
			dot := label("●", "small", "accent")
			dot.SetOpacity(0)
			if w.unread[s.ID] {
				dot.SetOpacity(1)
			}
			head := row(5, dot)
			if showSpinner {
				head.Append(runningMark(gtk.AlignCenter))
			} else {
				mark := label(symbol, color, "strong")
				mark.SetXAlign(0.5)
				mark.SetSizeRequest(16, -1)
				head.Append(mark)
			}
			title := line(s.name(), "session-title")
			if w.unread[s.ID] || w.sel == s.ID {
				title.AddCSSClass("strong")
			}
			head.Append(title)
			if item.pinned {
				pin := gtk.NewImageFromIconName("view-pin-symbolic")
				pin.AddCSSClass("accent")
				pin.SetTooltipText(tr("Pinned"))
				head.Append(pin)
			}
			if s.HasDraft && s.Status != "draft" {
				head.Append(label("✎", "muted", "small"))
			}
			if status.QueuedCount > 0 {
				head.Append(label(fmt.Sprintf("+%d", status.QueuedCount), "small", "muted"))
			}
			if collapsed && len(children) > 0 {
				head.Append(label(hiddenCounts(children, w.unread), "small", "muted"))
			} else if w.showRefs {
				if s.ShortID != "" && len(s.ShortID) <= 8 {
					ref := label(s.ref(), "monospace", "small", "muted")
					head.Append(ref)
				}
				if !s.Running() && (w.showTimes || s.ShortID == "") {
					head.Append(label(prettyTime(s.UpdatedAt), "small", "muted"))
				}
			}
			b.SetChild(head)
			info := providerName(s.Provider) + "  ·  " + state
			if s.ForkFrom != "" {
				info += tr("  ·  Fork")
			} else if s.SubagentFrom != "" {
				info += tr("  ·  Subsession")
			}
			if s.OwnerDisplayName != "" {
				info = s.OwnerDisplayName + "  ·  " + info
			}
			b.SetTooltipText(s.ref() + "  " + s.name() + "\n" + info + "  ·  " + localTimestamp(s.UpdatedAt) + "\n" + s.Cwd)
			w.sessionMenu(b, s)
			w.results = append(w.results, b)
			w.resultIDs = append(w.resultIDs, s.ID)
			outer.Append(b)
			w.sessionRows.Append(outer)
		}
		if hidden > 0 {
			text := fmt.Sprintf(tr("Show %d more"), hidden)
			if w.showAll[key] {
				text = tr("Show fewer")
			}
			toggle := func() {
				w.showAll[key] = !w.showAll[key]
				w.renderSidebar()
			}
			more := button(text, toggle, "flat", "small")
			// Keep the viewport at the clicked preview. Keyboard activation
			// instead follows the disclosure to the end of the expanded list.
			more.SetFocusOnClick(false)
			control := w.sideButton("more:"+key, more, func() {
				toggle()
				glib.TimeoutAdd(60, func() {
					if i := w.sideFocus(); i >= 0 && w.sideControls[i].key == "more:"+key {
						w.scrollToRow(w.sideControls[i].button)
					}
				})
			}, key)
			control.depth, control.parent = 1, "group:"+key
			w.sessionRows.Append(more)
		}
	}
	for _, pinned := range []bool{true, false} {
		for _, p := range w.projects {
			if w.prefs.ProjectPins[p.ID] == pinned {
				group("project:"+p.ID, p.Name, &p)
			}
		}
	}
	for _, key := range others {
		group(key, filepath.Base(groups[key][0].Cwd), nil)
	}
	group("other", tr("Other"), nil)
	group("remote", tr("Other machines"), nil)
	w.levels.SetSensitive(q == "" && len(w.sideControls) > 0)
	group("archive", tr("Archive"), nil)
	if w.searchIndex >= len(w.results) {
		w.searchIndex = 0
	}
	if q != "" && len(w.results) > 0 {
		w.results[w.searchIndex].AddCSSClass("match")
	}
	if focus != "" {
		w.focusSidebar(focus)
	}
	if len(w.sidebarOrder) == 0 {
		text := tr("No matching sessions")
		if q == "" {
			text = tr("No active sessions")
		}
		msg := label(text, "muted")
		margin(&msg.Widget, 12, 10)
		w.sessionRows.Append(msg)
	}
}

func (w *window) showSelection() {
	for _, s := range w.sessions {
		if s.ID != w.sel {
			continue
		}
		// Reveal the full ancestor chain, including nested subsessions.
		ancestor := s
		for range len(w.sessions) {
			id := ancestor.sidebarParent()
			if id == "" {
				break
			}
			delete(w.prefs.Collapsed, "children:"+id)
			ancestor = w.seen[id]
		}
		if s.archived() {
			w.prefs.ExpandArchive = true
		}
		delete(w.prefs.Collapsed, s.sidebarGroup())
		break
	}
	w.renderSidebar()
	glib.TimeoutAdd(60, func() {
		if b := w.selectedRow; b != nil {
			w.scrollToRow(b)
		}
	})
}

func (w *window) scrollToRow(b *gtk.Button) {
	if b.Height() == 0 {
		return
	}
	if _, y, ok := b.TranslateCoordinates(w.sessionRows, 0, 0); ok {
		// SetValue also stops a focus animation targeting the old layout.
		// ClampPage alone can be undone by the next animation frame.
		adj := w.sideScroll.VAdjustment()
		bottom := y + float64(b.Height()) + 16
		adj.SetValue(min(y, max(adj.Value(), bottom-adj.PageSize())))
	}
}

func (w *window) sessionMenu(b *gtk.Button, s session) {
	click := gtk.NewGestureClick()
	click.SetButton(3)
	click.ConnectPressed(func(_ int, x, y float64) {
		pop := actionMenu(w.sessionActions(s))
		pop.SetParent(b)
		rect := gdk.NewRectangle(int(x), int(y), 1, 1)
		pop.SetPointingTo(&rect)
		pop.ConnectClosed(func() { pop.Unparent() })
		pop.Popup()
	})
	b.AddController(click)
}

func (w *window) move(delta int) {
	if target := w.visits.target(delta, w.sessions); target >= 0 {
		w.visits.index = target
		w.choose(w.visits.ids[target])
	}
}

func (w *window) nextUnread() {
	start := slices.Index(w.sidebarOrder, w.sel)
	for i := 1; i <= len(w.sidebarOrder); i++ {
		id := w.sidebarOrder[(start+i)%len(w.sidebarOrder)]
		if w.unread[id] && !w.seen[id].archived() {
			w.open(id)
			return
		}
	}
	w.notice(tr("No unread sessions in this view."))
}
