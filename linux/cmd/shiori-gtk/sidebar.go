package main

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

func (w *window) buildSidebar() {
	w.showAll = map[string]bool{}
	w.back = icon("go-previous", tr("Previous session  ·  Alt+Left"), func() { w.move(-1) })
	w.forward = icon("go-next", tr("Next session  ·  Alt+Right"), func() { w.move(1) })
	top := row(0, label("Shiori", "brand"), space(), w.back, w.forward, icon("mail-unread", tr("Next unread session"), w.nextUnread))
	margin(&top.Widget, 8, 12)
	w.search = gtk.NewSearchEntry()
	w.search.SetPlaceholderText(tr("Search sessions"))
	w.search.ConnectChanged(func() { w.searchIndex = 0; w.renderSidebar() })
	w.search.ConnectActivate(func() {
		if w.searchIndex < len(w.resultIDs) {
			w.open(w.resultIDs[w.searchIndex])
		}
	})
	keys := gtk.NewEventControllerKey()
	keys.SetPropagationPhase(gtk.PhaseCapture)
	keys.ConnectKeyPressed(func(k, _ uint, mod gdk.ModifierType) bool {
		if strings.TrimSpace(w.search.Text()) == "" || len(w.results) == 0 || k != gdk.KEY_Down && k != gdk.KEY_Up {
			return false
		}
		w.results[w.searchIndex].RemoveCSSClass("match")
		delta := 1
		if k == gdk.KEY_Up {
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
	add := icon("folder-new", tr("Create project  ·  Ctrl+Shift+N"), func() { w.projectDialog(domain.Project{}) })
	filter := column(10, w.search, row(6, newSession, add))
	margin(&filter.Widget, 4, 12)
	w.sessionRows = column(2)
	margin(&w.sessionRows.Widget, 10, 8)
	w.sideScroll = scroller(w.sessionRows)
	w.connection = line(tr("Starting…"), "muted", "small")
	bottom := row(4, icon("emblem-system", tr("Settings  ·  Ctrl+,"), w.settings), w.connection, icon("view-refresh", tr("Refresh  ·  Ctrl+R"), w.manualRefresh))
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
	depth int
}

type sideControl struct {
	key    string
	button *gtk.Button
	run    func()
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
	w.scrollToRow(target)
}

func (w *window) sideButton(key string, b *gtk.Button, run func()) {
	w.sideControls = append(w.sideControls, sideControl{key, b, run})
	b.AddCSSClass("side-control")
}

// Keep the two newest families and any family that contains the selection,
// an unread reply or a decision. Nested rows never count as extra families.
func sidebarPreview(tree []sidebarItem, selected string, unread map[string]bool) []sidebarItem {
	var rows []sidebarItem
	for i, family := 0, 0; i < len(tree); family++ {
		end := i + 1
		for end < len(tree) && tree[end].depth > 0 {
			end++
		}
		if family < 2 || slices.ContainsFunc(tree[i:end], func(s sidebarItem) bool {
			return s.ID == selected || unread[s.ID] || s.Status == "waiting_permission" || s.Status == "needs_permission" || s.CrashRecovery != nil
		}) {
			rows = append(rows, tree[i:end]...)
		}
		i = end
	}
	return rows
}

func hiddenCounts(items []sidebarItem, unread map[string]bool) string {
	var waiting, active, unseen int
	for _, s := range items {
		switch s.Status {
		case "waiting_permission":
			waiting++
		case "running":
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
	if active > 0 {
		text += fmt.Sprintf("  ↻%d", active)
	}
	if unseen > 0 {
		text += fmt.Sprintf("  ●%d", unseen)
	}
	return text
}

func (s session) displayStatus() (string, string, string) {
	switch {
	case s.CrashRecovery != nil && s.CrashRecovery.Reason == "approval_outcome_unknown":
		return "⚠", tr("Approval outcome unknown"), "warning"
	case s.CrashRecovery != nil && !s.Running():
		return "↻", tr("Interrupted run"), "warning"
	case s.Status == "waiting_permission":
		return "!", tr("Approval required"), "warning"
	case s.Status == "needs_permission":
		return "⊘", tr("Ended without approval"), "warning"
	case s.Status == "running":
		return "↻", tr("Running"), "accent"
	case s.Status == "error":
		return "×", tr("Run failed"), "warning"
	case s.Status == "stopped":
		return "■", tr("Stopped"), "muted"
	case s.Status == "draft":
		return "✎", tr("Draft"), "muted"
	case s.Status == "idle" && cmp.Or(s.last().Status, s.LastTurnStatus) == "completed":
		return "✓", tr("Completed"), "muted"
	}
	return "○", tr("Idle"), "muted"
}

func sessionQuery(q string, sessions []session) string {
	q = strings.TrimSpace(q)
	if len(q) == 36 && slices.ContainsFunc(sessions, func(s session) bool { return strings.EqualFold(s.ID, q) }) {
		return "#:" + q
	}
	return q
}

func sessionTree(list []session) []sidebarItem {
	children := make(map[string][]*session)
	byID := make(map[string]*session, len(list))
	for i := range list {
		s := &list[i]
		byID[s.ID] = s
		parent := cmp.Or(s.ForkFrom, s.SubagentFrom)
		children[parent] = append(children[parent], s)
	}
	rows := make([]sidebarItem, 0, len(list))
	var visit func(*session, int)
	visit = func(s *session, depth int) {
		if byID[s.ID] == nil {
			return
		}
		delete(byID, s.ID)
		rows = append(rows, sidebarItem{s, depth})
		// Match the parent's recorded subsession order, then any remaining forks.
		for _, link := range s.SubagentTo {
			if child := byID[link.ThreadID]; child != nil && child.SubagentFrom == s.ID && child.ForkFrom == "" {
				visit(child, depth+1)
			}
		}
		for _, child := range children[s.ID] {
			visit(child, depth+1)
		}
	}
	for i := range list {
		s := &list[i]
		parent := cmp.Or(s.ForkFrom, s.SubagentFrom)
		if byID[parent] == nil {
			visit(s, 0)
		}
	}
	for i := range list {
		visit(&list[i], 0)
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
		key := "other"
		switch {
		case s.archived():
			key = "archive"
		case slices.Contains(w.prefs.Pinned, s.ID):
			key = "pinned"
		case s.Project != nil:
			key = "project:" + s.Project.ID
		case s.ReadOnly:
			key = "remote"
		case s.Cwd != "":
			key = "cwd:" + s.Cwd
			if len(groups[key]) == 0 {
				others = append(others, key)
			}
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
		tree := sessionTree(ss)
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
		w.sideButton("group:"+key, title, toggle)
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
			w.sideButton("session:"+s.ID, b, open)
			b.SetHExpand(true)
			if s.ID == w.sel {
				b.AddCSSClass("current")
				w.selectedRow = b
			}
			outer := row(0)
			outer.SetMarginStart(min(item.depth, 4) * 14)
			if q == "" && len(children) > 0 {
				arrow := "pan-down"
				if collapsed {
					arrow = "pan-end"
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
			symbol, state, color := s.displayStatus()
			dot := label("●", "small", "accent")
			dot.SetOpacity(0)
			if w.unread[s.ID] {
				dot.SetOpacity(1)
			}
			head := row(5, dot)
			if s.Status == "running" && gtk.SettingsGetDefault().ObjectProperty("gtk-enable-animations") == true {
				spinner := gtk.NewSpinner()
				spinner.Start()
				spinner.SetSizeRequest(16, 16)
				head.Append(spinner)
			} else {
				mark := label(symbol, color, "strong")
				mark.SetXAlign(0.5)
				mark.SetSizeRequest(16, -1)
				head.Append(mark)
			}
			head.Append(line(s.name(), "session-title"))
			if s.ReadOnly {
				head.Append(gtk.NewImageFromIconName("changes-prevent-symbolic"))
			}
			if s.HasDraft && s.Status != "draft" {
				head.Append(label("✎", "muted", "small"))
			}
			if s.QueuedCount > 0 {
				head.Append(label(fmt.Sprintf("+%d", s.QueuedCount), "small", "muted"))
			}
			if collapsed && len(children) > 0 {
				head.Append(label(hiddenCounts(children, w.unread), "small", "muted"))
			} else {
				head.Append(label(prettyTime(s.UpdatedAt), "small", "muted"))
			}
			b.SetChild(head)
			info := providerName(s.Provider) + "  ·  " + state
			if s.ForkFrom != "" {
				info += tr("  ·  Fork")
			} else if s.SubagentFrom != "" {
				info += tr("  ·  Subsession")
			}
			if s.ReadOnly {
				info += tr("  ·  Read only")
			}
			b.SetTooltipText(s.ref() + "  " + s.name() + "\n" + info + "\n" + s.Cwd)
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
			w.sideButton("more:"+key, more, toggle)
			w.sessionRows.Append(more)
		}
	}
	group("pinned", tr("Pinned"), nil)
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
			id := cmp.Or(ancestor.ForkFrom, ancestor.SubagentFrom)
			if id == "" {
				break
			}
			delete(w.prefs.Collapsed, "children:"+id)
			ancestor = w.seen[id]
		}
		if s.archived() {
			w.prefs.ExpandArchive = true
		}
		if s.Project != nil {
			delete(w.prefs.Collapsed, "project:"+s.Project.ID)
		}
		for _, k := range []string{"cwd:" + s.Cwd, "other", "remote", "pinned"} {
			if k == "pinned" && !slices.Contains(w.prefs.Pinned, s.ID) || k == "other" && s.Cwd != "" || k == "remote" && !s.ReadOnly {
				continue
			}
			delete(w.prefs.Collapsed, k)
		}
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
	if _, y, ok := b.TranslateCoordinates(w.sessionRows, 0, 0); ok {
		w.sideScroll.VAdjustment().ClampPage(y, y+float64(b.Height())+16)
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

func (w *window) shortcuts() {
	control := gtk.NewEventControllerKey()
	control.SetPropagationPhase(gtk.PhaseCapture)
	search := func() { w.sidebar.SetVisible(true); w.search.GrabFocus() }
	control.ConnectKeyPressed(func(key, _ uint, state gdk.ModifierType) bool {
		ctrl, shift, alt := state&gdk.ControlMask != 0, state&gdk.ShiftMask != 0, state&gdk.AltMask != 0
		if w.preedit {
			return false
		}
		if key != gdk.KEY_Escape {
			w.escapeUntil = time.Time{}
		}
		if time.Now().Before(w.prefixUntil) {
			switch key {
			case gdk.KEY_Shift_L, gdk.KEY_Shift_R, gdk.KEY_Control_L, gdk.KEY_Control_R, gdk.KEY_Alt_L, gdk.KEY_Alt_R:
				return false
			}
			w.prefixUntil = time.Time{}
			switch key {
			case ' ':
				search()
			case 'n':
				w.newDraft("")
			case 'N':
				w.projectDialog(domain.Project{})
			case 'b':
				w.move(-1)
			case 'f':
				w.move(1)
			case 'u':
				w.nextUnread()
			}
			return true
		}
		switch {
		case ctrl && !shift && !alt && strings.EqualFold(string(rune(key)), w.prefs.Prefix):
			w.prefixUntil = time.Now().Add(1500 * time.Millisecond)
		case ctrl && key == 'f':
			search()
		case ctrl && shift && key == 'N':
			w.projectDialog(domain.Project{})
		case ctrl && key == 'n':
			w.newDraft("")
		case ctrl && key == 'r':
			w.manualRefresh()
		case ctrl && key == ',':
			w.settings()
		case ctrl && key == 'q':
			w.win.Close()
		case alt && key == gdk.KEY_Left:
			w.move(-1)
		case alt && key == gdk.KEY_Right:
			w.move(1)
		case alt && key == gdk.KEY_Up:
			w.jump(-1)
		case alt && key == gdk.KEY_Down:
			w.jump(1)
		case key == gdk.KEY_Escape:
			switch {
			case len(w.candidates) > 0:
				w.hideSkills()
			case w.preview.Visible():
				w.hidePreview()
				w.prompt.GrabFocus()
			case w.prompt.HasFocus() && w.canRewind():
				if time.Now().Before(w.escapeUntil) {
					w.escapeUntil = time.Time{}
					w.pickRewind()
				} else {
					w.escapeUntil = time.Now().Add(650 * time.Millisecond)
				}
			default:
				w.search.SetText("")
				w.prompt.GrabFocus()
			}
		default:
			return false
		}
		return true
	})
	w.win.AddController(control)
}

func (w *window) shortcutMenu() *gtk.MenuButton {
	prefix := "Ctrl+" + strings.ToUpper(w.prefs.Prefix) + ", "
	entry := func(title, key string, enabled bool, run func()) action {
		if !enabled {
			run = nil
		}
		return action{title + "    " + key, run}
	}
	return menu("input-keyboard-symbolic", tr("Keyboard shortcuts"),
		entry(tr("Search"), prefix+"Space", true, func() { w.sidebar.SetVisible(true); w.search.GrabFocus() }),
		entry(tr("New session"), prefix+"N", w.ready, func() { w.newDraft("") }),
		entry(tr("New project"), prefix+"Shift+N", w.ready, func() { w.projectDialog(domain.Project{}) }),
		entry(tr("Back"), prefix+"B", w.visits.target(-1, w.sessions) >= 0, func() { w.move(-1) }),
		entry(tr("Forward"), prefix+"F", w.visits.target(1, w.sessions) >= 0, func() { w.move(1) }),
		entry(tr("Next unread"), prefix+"U", len(w.unread) > 0, w.nextUnread),
		action{},
		entry(tr("Previous prompt"), "Alt+↑", w.detail != nil && len(w.detail.Turns) > 0, func() { w.jump(-1) }),
		entry(tr("Next prompt"), "Alt+↓", w.detail != nil && len(w.detail.Turns) > 0, func() { w.jump(1) }),
		entry(tr("Rewind…"), "Esc Esc", w.canRewind(), w.pickRewind),
		action{},
		entry(tr("Settings"), "Ctrl+,", true, w.settings))
}
