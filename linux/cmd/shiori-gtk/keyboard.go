package main

/*
#cgo pkg-config: gtk4
#include <gtk/gtk.h>

// gotk4's CurrentEvent treats GdkEvent as a GObject. Keep the borrowed
// event in GTK for the lifetime of the key-pressed callback.
static gboolean filterPromptKey(guintptr view, guintptr controller) {
    GdkEvent *event = gtk_event_controller_get_current_event((GtkEventController *)controller);
    return gtk_text_view_im_context_filter_keypress((GtkTextView *)view, event);
}
*/
import "C"

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

const defaultBindings = `# One action per line. Use none to disable.
app.settings ctrl+,
app.newSession ctrl+n
app.newProject ctrl+shift+n
app.search ctrl+f
app.rename ctrl+shift+r
app.stop ctrl+.
app.archive ctrl+shift+delete
app.back alt+left
app.forward alt+right
app.previousPrompt alt+up
app.nextPrompt alt+down
app.refresh ctrl+r
app.quit ctrl+q

session_list.search /
session_list.newSession n
session_list.newProject shift+n
session_list.back b
session_list.forward f
session_list.nextUnread u
session_list.rename r
session_list.archive x
session_list.copy y
session_list.pin p
session_list.shortcuts ?
session_list.up up k
session_list.down down j
session_list.prompt i
session_list.open return
session_list.left h left
session_list.right l right
session_list.collapseAll shift+h
session_list.expandAll shift+l
session_list.messages tab
session_list.previousField shift+tab
session_list.topTwice g
session_list.bottom shift+g
session_list.halfUp ctrl+u
session_list.halfDown ctrl+d
search.clear esc
search.up up
search.down down
search.open return

session_view.search /
session_view.newSession n
session_view.newProject shift+n
session_view.back b
session_view.forward f
session_view.nextUnread u
session_view.rename r
session_view.archive x
session_view.copy y
session_view.pin p
session_view.shortcuts ?
session_view.up k
session_view.down j
session_view.halfUp ctrl+u
session_view.halfDown ctrl+d
session_view.previousPrompt shift+k
session_view.nextPrompt shift+j
session_view.topTwice g
session_view.bottom shift+g
session_view.prompt i tab
session_view.settings none
session_view.sessionList esc h shift+tab
session_view.rewind shift+r
activity.toggle space return

prompt_field.send return
prompt_field.newline shift+return
prompt_field.messages esc
prompt_field.previous up
prompt_field.next down
prompt_field.nextField tab
prompt_field.previousField shift+tab

completion.moveUp up
completion.moveDown down
completion.confirm return tab
completion.cancel esc
rewind.moveUp up
rewind.moveDown down
rewind.confirm return
rewind.cancel esc

options.nextField tab
options.previousField shift+tab
options.previous up
options.next down
options.open return space
picker.previous up
picker.next down
picker.select return
picker.cancel esc
picker.previousSession shift+tab
picker.nextSession tab

dialog.cancel esc
dialog.confirm return
dialog.refresh ctrl+r`

type keyStroke struct {
	key uint
	mod gdk.ModifierType
}

type keymap struct {
	scopes map[string]map[keyStroke]string
	labels map[string]string
}

// All windows belong to a single GTK application and share the saved keymap.
var bindings keymap

func (p preferences) keySource() string {
	if p.Keyboard == nil {
		return defaultBindings
	}
	return migrateKeymap(*p.Keyboard)
}

func migrateKeymap(source string) string {
	lines := strings.Split(source, "\n")
	var prefix, spaceSearch, slashTaken, escTaken, rewindTaken bool
	search, sidebarSearch, list, rewind := -1, -1, -1, -1
	var shared []int
	for i, line := range lines {
		words := strings.Fields(line)
		if len(words) < 2 || strings.HasPrefix(words[0], "#") {
			continue
		}
		name, keys := words[0], strings.ToLower(strings.Join(words[1:], " "))
		scope, action, _ := strings.Cut(name, ".")
		switch scope {
		case "session":
			switch action {
			case "sidebar", "messages":
				lines[i] = ""
				continue
			case "search":
				search = i
				spaceSearch = keys == "space"
			case "shortcuts":
				if keys == "shift+/" {
					lines[i] = "session.shortcuts ?"
				}
			}
			shared = append(shared, i)
			slashTaken = slashTaken || slices.Contains(words[1:], "/")
		case "sidebar":
			name = "session_list." + action
			if action == "search" && keys == "/" {
				sidebarSearch = i
			}
		case "messages":
			if action == "sidebar" {
				action = "sessionList"
				if keys == "h shift+tab" {
					list = i
				}
			}
			name = "session_view." + action
			if action == "rewind" && keys == "esc" {
				rewind = i
			}
		case "prompt":
			name = "prompt_field." + action
		case "app":
			if action == "prefix" {
				prefix = true
				lines[i] = ""
			}
		}
		if name != words[0] {
			lines[i] = strings.Replace(line, words[0], name, 1)
		}
		if strings.HasPrefix(name, "session_view.") && i != rewind {
			for _, word := range words[1:] {
				escTaken = escTaken || strings.EqualFold(word, "esc")
				rewindTaken = rewindTaken || strings.EqualFold(word, "shift+r")
			}
		}
	}
	if search >= 0 {
		if sidebarSearch >= 0 {
			lines[sidebarSearch] = ""
		}
		if prefix && spaceSearch && !slashTaken {
			lines[search] = "session.search /"
		}
	}
	if rewind >= 0 && !rewindTaken {
		lines[rewind] = "session_view.rewind shift+r"
	}
	if list >= 0 && !escTaken && (rewind < 0 || !rewindTaken) {
		lines[list] = "session_view.sessionList esc h shift+tab"
	}

	// A local action overrides its inherited binding. Other local actions
	// mask only the individual strokes they use in this pane.
	if len(shared) > 0 {
		copies := make(map[int][]string)
		for _, scope := range []string{"session_list.", "session_view."} {
			local := map[string]bool{}
			taken := map[keyStroke]bool{}
			for _, line := range lines {
				words := strings.Fields(line)
				if len(words) < 2 || !strings.HasPrefix(words[0], scope) {
					continue
				}
				local[words[0]] = true
				for _, word := range words[1:] {
					if key, ok := parseStroke(word); ok {
						taken[key] = true
					}
				}
			}
			for _, i := range shared {
				words := strings.Fields(lines[i])
				name := scope + strings.TrimPrefix(words[0], "session.")
				if local[name] {
					continue
				}
				keys := slices.DeleteFunc(words[1:], func(word string) bool {
					key, ok := parseStroke(word)
					return ok && taken[key]
				})
				if len(keys) > 0 {
					copies[i] = append(copies[i], name+" "+strings.Join(keys, " "))
				}
			}
		}
		for _, i := range shared {
			lines[i] = strings.Join(copies[i], "\n")
		}
	}
	return strings.Join(lines, "\n")
}

func stroke(key uint, mods gdk.ModifierType) keyStroke {
	switch key {
	case gdk.KEY_question:
		key, mods = gdk.KEY_slash, mods|gdk.ShiftMask
	case gdk.KEY_ISO_Left_Tab:
		key, mods = gdk.KEY_Tab, mods|gdk.ShiftMask
	case gdk.KEY_KP_Enter:
		key = gdk.KEY_Return
	}
	return keyStroke{gdk.KeyvalToLower(key), mods & (gdk.ControlMask | gdk.ShiftMask | gdk.AltMask | gdk.SuperMask)}
}

func parseStroke(word string) (keyStroke, bool) {
	parts := strings.Split(strings.ToLower(word), "+")
	name := parts[len(parts)-1]
	key := map[string]uint{
		"return": gdk.KEY_Return, "tab": gdk.KEY_Tab, "esc": gdk.KEY_Escape, "space": gdk.KEY_space,
		"delete": gdk.KEY_Delete, "backspace": gdk.KEY_BackSpace, "up": gdk.KEY_Up, "down": gdk.KEY_Down,
		"left": gdk.KEY_Left, "right": gdk.KEY_Right, "home": gdk.KEY_Home, "end": gdk.KEY_End,
		"pageup": gdk.KEY_Page_Up, "pagedown": gdk.KEY_Page_Down, "plus": gdk.KEY_plus,
	}[name]
	if key == 0 {
		runes := []rune(name)
		if len(runes) != 1 {
			return keyStroke{}, false
		}
		key = gdk.UnicodeToKeyval(uint32(runes[0]))
	}
	var mods gdk.ModifierType
	for _, part := range parts[:len(parts)-1] {
		flag := map[string]gdk.ModifierType{"ctrl": gdk.ControlMask, "shift": gdk.ShiftMask, "alt": gdk.AltMask, "super": gdk.SuperMask}[part]
		if flag == 0 || mods&flag != 0 {
			return keyStroke{}, false
		}
		mods |= flag
	}
	return stroke(key, mods), true
}

func parseKeymap(source string) (keymap, error) {
	known := map[string]bool{}
	for line := range strings.SplitSeq(defaultBindings, "\n") {
		if action, _, ok := strings.Cut(line, " "); ok {
			known[action] = true
		}
	}
	m := keymap{map[string]map[keyStroke]string{}, map[string]string{}}
	for i, line := range strings.Split(migrateKeymap(source), "\n") {
		words := strings.Fields(line)
		if len(words) == 0 || strings.HasPrefix(words[0], "#") {
			continue
		}
		name := words[0]
		scope, action, _ := strings.Cut(name, ".")
		invalid := func(reason string) (keymap, error) {
			return keymap{}, fmt.Errorf(tr("Line %d (%s) — %s"), i+1, name, reason)
		}
		if !known[name] {
			return invalid(tr("Unknown action"))
		}
		if _, set := m.labels[name]; set {
			return invalid(tr("Repeated action"))
		}
		if len(words) < 2 {
			return invalid(tr("Missing key"))
		}
		if (scope == "app" || scope == "dialog") && len(words) > 2 {
			return invalid(tr("Use one key"))
		}
		m.labels[name] = ""
		if len(words) == 2 && words[1] == "none" {
			continue
		}
		if m.scopes[scope] == nil {
			m.scopes[scope] = map[keyStroke]string{}
		}
		for _, word := range words[1:] {
			key, ok := parseStroke(word)
			if !ok {
				return invalid(fmt.Sprintf(tr("Invalid key %s"), word))
			}
			if prior := m.scopes[scope][key]; prior != "" {
				return invalid(fmt.Sprintf(tr("%s is already assigned to %s"), word, scope+"."+prior))
			}
			m.scopes[scope][key] = action
		}
		m.labels[name] = strings.Join(words[1:], " / ")
	}
	return m, nil
}

func (m keymap) action(scope string, key uint, mod gdk.ModifierType) string {
	return m.scopes[scope][stroke(key, mod)]
}

func (m keymap) label(name string) string {
	return m.labels[name]
}

func shortcutText(title, name string) string {
	if key := bindings.label(name); key != "" {
		return title + "  ·  " + key
	}
	return title
}

func (w *window) keyboardSettings(_ *gtk.Window, panel *gtk.Box) {
	panel.Append(paragraph(tr("One action per line. Combine ctrl, alt, super or shift with a key. Separate alternatives with spaces. Use none to disable a binding. Configure session_list, session_view and prompt_field independently."), "dim-label"))
	editor, area := textArea(w.prefs.keySource(), 220)
	area.SetVExpand(true)
	area.SetHasFrame(true)
	editor.SetMonospace(true)
	editor.SetWrapMode(gtk.WrapNone)
	area.SetPolicy(gtk.PolicyAutomatic, gtk.PolicyAutomatic)
	panel.Append(area)
	result := paragraph("")
	save, edited := saveControl(tr("Save"), result)
	editor.Buffer().ConnectChanged(func() { edited(body(editor) != w.prefs.keySource()) })
	reset := button(tr("Restore defaults"), func() { editor.Buffer().SetText(defaultBindings) })
	save.ConnectClicked(func() {
		source := migrateKeymap(body(editor))
		keys, err := parseKeymap(source)
		if err != nil {
			result.SetText(errorText(err))
			return
		}
		next := w.prefs
		next.Keyboard = &source
		if w.saveSection(next, result, save) {
			if source != body(editor) {
				editor.Buffer().SetText(source)
			}
			bindings = keys
			w.topUntil = time.Time{}
			w.updateShortcutLabels()
			w.renderHeader()
		}
	})
	panel.Append(row(8, reset, result, save))
}

func (w *window) shortcutIcon(name, title, command string, run func()) *gtk.Button {
	b := icon(name, title, run)
	w.shortcutTips[b] = [2]string{title, command}
	return b
}

func (w *window) updateShortcutLabels() {
	for b, tip := range w.shortcutTips {
		b.SetTooltipText(shortcutText(tip[0], tip[1]))
	}
	w.prompt.SetTooltipText(strings.Join([]string{shortcutText(tr("Send"), "prompt_field.send"), shortcutText(tr("New line"), "prompt_field.newline"), tr("Type / for skills")}, "\n"))
}

func (w *window) promptView() *gtk.TextView {
	if w.live != nil {
		return w.live.input
	}
	return w.prompt
}

func (w *window) focusPrompt() {
	w.hideOptions()
	if w.live != nil && w.live.input != nil {
		w.live.input.GrabFocus()
	} else if w.composePane.Visible() && w.composePane.IsSensitive() && w.active != nil {
		w.prompt.GrabFocus()
	} else if w.detail == nil {
		w.focusWhenReady = true
	} else {
		w.focusMessages()
	}
}

func (w *window) focusMessages() {
	w.hideOptions()
	w.focusWhenReady = false
	w.chatScroll.GrabFocus()
}

func (w *window) searchSessions() {
	w.searchReturn = ""
	if i := w.sideFocus(); i >= 0 {
		w.searchReturn = w.sideControls[i].key
	} else if w.chatScroll.HasFocus() {
		w.searchReturn = "messages"
	}
	w.hideOptions()
	w.sidebar.SetVisible(true)
	w.search.GrabFocus()
	w.search.SelectRegion(0, -1)
}

func (w *window) cancelSearch() {
	w.search.SetText("")
	switch w.searchReturn {
	case "messages":
		w.focusMessages()
	case "":
		w.focusPrompt()
	default:
		w.focusSidebar(w.searchReturn)
	}
	w.searchReturn = ""
}

func (w *window) runShortcut(action string) {
	switch action {
	case "sessionList":
		w.hideOptions()
		w.focusWhenReady = false
		w.focusSidebar("session:" + w.sel)
	case "messages":
		w.focusMessages()
	case "search":
		w.searchSessions()
	case "newSession":
		w.newDraft("")
	case "newProject":
		w.projectDialog(domain.Project{})
	case "back":
		w.move(-1)
	case "forward":
		w.move(1)
	case "nextUnread":
		w.nextUnread()
	case "previousPrompt":
		w.jump(-1)
	case "nextPrompt":
		w.jump(1)
	case "refresh":
		w.manualRefresh()
	case "settings":
		w.settings()
	case "quit":
		w.win.Close()
	case "stop":
		if p := w.live; p != nil {
			if c := p.session.command("stop"); p.session.allows(c) {
				p.control(c)
			}
		} else if w.composePane.Visible() && w.stop.Visible() && w.stop.IsSensitive() {
			w.stopCurrent()
		}
	case "rename":
		if w.detail != nil && !w.detail.ReadOnly {
			w.rename(*w.detail)
		}
	case "archive":
		if w.detail != nil && !w.detail.ReadOnly {
			w.archive(*w.detail, false)
		}
	}
}

func (w *window) shortcutTarget(sideIndex int) *session {
	if sideIndex < 0 {
		return w.detail
	}
	id, row := strings.CutPrefix(w.sideControls[sideIndex].key, "session:")
	if s, ok := w.seen[id]; row && ok {
		return &s
	}
	return nil
}

func (w *window) sessionShortcut(command string, sideIndex int) bool {
	switch command {
	case "":
		return false
	case "shortcuts":
		if w.shortcutButton == nil {
			return false
		}
		w.showShortcuts(sideIndex)
		return true
	case "rename", "archive", "copy", "pin":
		run := w.sessionAction(command, w.shortcutTarget(sideIndex))
		if run != nil {
			run()
		}
		return true
	}
	previous := w.sel
	w.runShortcut(command)
	if w.sel == previous {
		return true
	}
	switch command {
	case "back", "forward", "nextUnread":
		if sideIndex >= 0 {
			w.focusSidebar("session:" + w.sel)
		} else {
			w.focusMessages()
		}
	}
	return true
}

func (w *window) shortcuts() {
	control := gtk.NewEventControllerKey()
	control.SetPropagationPhase(gtk.PhaseCapture)
	control.ConnectKeyPressed(func(key, _ uint, state gdk.ModifierType) bool {
		view := w.promptView()
		if w.live == nil && w.preedit || w.live != nil && w.live.preedit {
			return false
		}
		// Some input methods consume Return without reporting a preedit string.
		if view != nil && view.HasFocus() && (key == gdk.KEY_Return || key == gdk.KEY_KP_Enter) &&
			C.filterPromptKey(C.guintptr(view.Object.Native()), C.guintptr(control.Object.Native())) != 0 {
			return true
		}
		switch key {
		case gdk.KEY_Shift_L, gdk.KEY_Shift_R, gdk.KEY_Control_L, gdk.KEY_Control_R, gdk.KEY_Alt_L, gdk.KEY_Alt_R, gdk.KEY_Super_L, gdk.KEY_Super_R:
			return false
		}
		now := time.Now()
		top := now.Before(w.topUntil)
		w.topUntil = time.Time{}
		if w.prompt.HasFocus() && len(w.candidates) > 0 {
			switch bindings.action("completion", key, state) {
			case "confirm":
				w.completeSkill(w.candidates[w.highlight])
				return true
			case "moveUp", "moveDown":
				delta := 1
				if bindings.action("completion", key, state) == "moveUp" {
					delta = -1
				}
				w.highlight = (w.highlight + delta + len(w.candidates)) % len(w.candidates)
				w.drawSuggestions()
				return true
			case "cancel":
				w.hideSkills()
				return true
			}
		}
		if hint := w.nextSuggestion; hint != nil && hint.text != "" && w.prompt.HasFocus() &&
			stroke(key, state).mod == 0 && (key == gdk.KEY_Tab || key == gdk.KEY_Escape) && w.suggestionTurn() == hint.turnID {
			if C.filterPromptKey(C.guintptr(w.prompt.Object.Native()), C.guintptr(control.Object.Native())) != 0 {
				return true
			}
			w.dismissSuggestion()
			if key == gdk.KEY_Tab && w.suggestionTurn() == hint.turnID {
				w.prompt.Buffer().InsertAtCursor(hint.text)
			}
			return true
		}
		if command := bindings.action("app", key, state); command != "" {
			w.runShortcut(command)
			return true
		}
		if w.preview.Visible() && bindings.action("dialog", key, state) == "cancel" {
			w.hidePreview()
			w.focusPrompt()
			return true
		}
		if view != nil && view.HasFocus() && (w.live != nil || w.active != nil) && view.IsSensitive() {
			switch command := bindings.action("prompt_field", key, state); command {
			case "send":
				if p := w.live; p != nil {
					p.submit(p.session.promptCommand())
				} else {
					w.submit()
				}
			case "newline":
				promptNewline(view)
			case "previous", "next":
				return w.history(command == "previous")
			case "messages":
				w.focusMessages()
			case "nextField":
				w.focusOption(0)
			case "previousField":
				w.focusMessages()
			default:
				return false
			}
			return true
		}
		if w.chatScroll.HasFocus() {
			adj := w.chatScroll.VAdjustment()
			switch command := bindings.action("session_view", key, state); command {
			case "down":
				adj.SetValue(adj.Value() + max(18, adj.StepIncrement()))
			case "up":
				adj.SetValue(adj.Value() - max(18, adj.StepIncrement()))
			case "halfDown":
				adj.SetValue(adj.Value() + adj.PageSize()/2)
			case "halfUp":
				adj.SetValue(adj.Value() - adj.PageSize()/2)
			case "nextPrompt":
				w.jump(1)
			case "previousPrompt":
				w.jump(-1)
			case "topTwice":
				if top {
					adj.SetValue(0)
				} else {
					w.topUntil = now.Add(time.Second)
				}
			case "bottom":
				adj.SetValue(adj.Upper())
			case "prompt":
				if w.hasPrompt() {
					w.focusPrompt()
				} else if stroke(key, state).key == gdk.KEY_Tab && w.traverseSidebar() {
					w.runShortcut("sessionList")
				}
			case "sessionList":
				if stroke(key, state).key == gdk.KEY_Tab && !w.traverseSidebar() {
					w.focusOption(-1)
				} else {
					w.runShortcut("sessionList")
				}
			case "settings":
				w.focusOption(-1)
			case "rewind":
				w.pickRewind()
			default:
				return w.sessionShortcut(command, -1)
			}
			return true
		}
		if i := w.sideFocus(); i >= 0 {
			switch command := bindings.action("session_list", key, state); command {
			case "left", "right":
				w.sideDirection(i, command == "right")
				return true
			case "collapseAll", "expandAll":
				w.sideLevel(command == "expandAll")
				return true
			case "messages":
				w.focusMessages()
				return true
			case "previousField":
				if w.hasPrompt() {
					w.focusOption(-1)
				} else {
					w.focusMessages()
				}
				return true
			case "topTwice":
				if !top {
					w.topUntil = now.Add(time.Second)
					return true
				}
				i = 0
			case "bottom":
				i = len(w.sideControls) - 1
			case "halfUp", "halfDown":
				step := max(1, w.sideScroll.Height()/2/max(1, w.sideControls[i].button.Height()))
				if command == "halfUp" {
					step = -step
				}
				i = min(len(w.sideControls)-1, max(0, i+step))
			case "up":
				i = max(0, i-1)
			case "down":
				i = min(i+1, len(w.sideControls)-1)
			case "open":
				w.sideControls[i].run()
				return true
			case "prompt":
				if w.hasPrompt() {
					w.focusPrompt()
				}
				return true
			default:
				return w.sessionShortcut(command, i)
			}
			b := w.sideControls[i].button
			b.GrabFocus()
			w.scrollToRow(b)
			return true
		}
		return false
	})
	w.win.AddController(control)
}

func (w *window) sessionAction(command string, s *session) func() {
	if s == nil {
		return nil
	}
	switch command {
	case "rename":
		if s.writable() {
			return func() { w.rename(*s) }
		}
	case "archive":
		if s.writable() && !s.Running() {
			return func() { w.archive(*s, true) }
		}
	case "copy":
		return func() { copyText(s.ref()) }
	case "pin":
		pinned := slices.Contains(w.prefs.Pinned, s.ID)
		if w.canTogglePin(*s, pinned) {
			return func() { w.pin(s.ID, !pinned) }
		}
	}
	return nil
}

func (w *window) showShortcuts(sideIndex int) {
	target := w.shortcutTarget(sideIndex)
	scope := "session_view."
	if sideIndex >= 0 {
		scope = "session_list."
	}
	sessionEntry := func(title, command string) action {
		return action{shortcutText(title, scope+command), w.sessionAction(command, target)}
	}
	pin := tr("Pin session")
	if target != nil && slices.Contains(w.prefs.Pinned, target.ID) {
		pin = tr("Unpin session")
	}
	entry := func(title, key string, enabled bool) action {
		_, name, _ := strings.Cut(key, ".")
		item := action{label: shortcutText(title, key)}
		if enabled {
			item.run = func() { w.runShortcut(name) }
		}
		return item
	}
	prompts := w.detail != nil && len(w.conversationSession().Turns) > 0
	var rewind func()
	if w.canRewind() {
		rewind = w.pickRewind
	}
	focus := entry(tr("Focus session list"), "session_view.sessionList", true)
	rewindTitle := shortcutText(tr("Rewind…"), "session_view.rewind")
	if sideIndex >= 0 {
		focus = action{shortcutText(tr("Focus messages"), "session_list.messages"), w.focusMessages}
		rewindTitle = tr("Rewind…")
	}
	pop := actionMenu([]action{
		focus,
		action{shortcutText(tr("Focus prompt"), scope+"prompt"), w.focusPrompt},
		entry(tr("Search"), scope+"search", true),
		entry(tr("New session"), scope+"newSession", w.ready),
		entry(tr("New project"), scope+"newProject", w.ready),
		entry(tr("Back"), scope+"back", w.visits.target(-1, w.sessions) >= 0),
		entry(tr("Forward"), scope+"forward", w.visits.target(1, w.sessions) >= 0),
		entry(tr("Next unread"), scope+"nextUnread", len(w.unread) > 0),
		{}, sessionEntry(tr("Rename…"), "rename"), sessionEntry(tr("Archive"), "archive"),
		sessionEntry(tr("Copy session reference"), "copy"), sessionEntry(pin, "pin"),
		{}, entry(tr("Previous prompt"), "app.previousPrompt", prompts), entry(tr("Next prompt"), "app.nextPrompt", prompts),
		action{rewindTitle, rewind},
		{}, entry(tr("Settings"), "app.settings", true),
	})
	pop.SetParent(w.shortcutButton)
	pop.ConnectClosed(func() { pop.Unparent() })
	pop.Popup()
}

// Keep the normal composer compact. Expand the three fields in place while
// tabbing through them. The full editor still accepts custom model IDs.
func (w *window) hideOptions() {
	if p := w.live; p != nil {
		p.options.SetVisible(false)
		p.agent.SetVisible(p.session.Online)
	}
	w.options.SetVisible(false)
	w.agent.SetVisible(true)
}

func (w *window) traverseSidebar() bool {
	return bindings.action("session_list", gdk.KEY_Tab, 0) == "messages" && bindings.action("session_list", gdk.KEY_Tab, gdk.ShiftMask) == "previousField" &&
		len(w.sideControls) > 0 && w.sidebar.Visible() && !w.preview.Visible()
}

func (w *window) hasPrompt() bool {
	return w.live != nil && w.live.input != nil || w.active != nil && w.composePane.Visible() && w.composePane.IsSensitive()
}

func (w *window) afterOptions() {
	if w.traverseSidebar() {
		w.runShortcut("sessionList")
	} else {
		w.focusMessages()
	}
}

func (w *window) focusOption(index int) {
	if w.live != nil {
		w.live.focusOption(index)
		return
	}
	e := w.active
	if e == nil || !w.composePane.Visible() || e.running || e.sending != nil || e.awaiting || !w.composePane.IsSensitive() {
		if index < 0 {
			w.focusPrompt()
		} else {
			w.afterOptions()
		}
		return
	}
	w.modelOptions(index, e.value, &w.models, w.options, w.agent, e)
}

func (w *window) modelOptions(index int, d domain.Draft, models *catalog, options *gtk.Box, agent *gtk.Button, e *editor) {
	var providerIDs []string
	var original *domain.Draft
	p := w.live
	if e != nil {
		providerIDs = w.enabledProviders(d.Provider)
		original = e.beginModelChoice()
	}
	model, effort := models.modelSelection(d)
	modelIDs, names := models.modelChoices(d, tr("Provider default"))
	type choice struct {
		title, value string
		values       []string
		label        func(string) string
	}
	choices := []choice{
		{tr("Provider"), d.Provider, providerIDs, providerName},
		{tr("Model"), model.ID, modelIDs, func(id string) string { return names[id] }},
		{tr("Effort"), effort, models.effortChoices(d), func(id string) string {
			if id == "" {
				return tr("Default")
			}
			return id
		}},
	}
	if d.Provider == "codex" {
		choices = append(choices, choice{tr("Fast mode"), fmt.Sprint(d.Fast), []string{"false", "true"}, func(v string) string {
			if v == "true" {
				return tr("Fast")
			}
			return tr("Default")
		}})
	}
	clear(options)
	agent.SetVisible(false)
	options.SetVisible(true)

	var buttons []*gtk.Button
	for field, c := range choices {
		if len(c.values) < 2 {
			continue
		}
		i := len(buttons)
		current := slices.Index(c.values, c.value)
		selectValue := func(selected int) {
			if selected < 0 || selected >= len(c.values) || selected == current && (field != 2 || e == nil || sameAgent(d, e.value)) || !options.Visible() {
				return
			}
			value := c.values[selected]
			next := d
			switch field {
			case 0:
				next.Provider, next.Model, next.Effort, next.Fast = value, nil, nil, false
			case 1:
				next.Model = nil
				if value != "" {
					next.Model = &value
				}
				next.Effort = models.modelEffort(next)
			case 2:
				models.setEffort(&next, value)
			case 3:
				next.Fast = value == "true"
			}
			if e == nil {
				if w.live == p && p.models == models && p.session.canEditModel() && !p.state.locked() && !p.refreshing {
					p.choice = &next
					p.agentLabel.SetText(agentName(next))
					p.focusOption(i)
				}
				return
			}
			w.changeAgent(w.win, e, original, next, func() { w.focusOption(i) })
		}
		nextField := func(delta int) {
			switch {
			case i+delta < 0:
				w.focusPrompt()
			case i+delta >= len(buttons):
				w.afterOptions()
			default:
				buttons[i+delta].GrabFocus()
			}
		}
		open := func() {
			ids := c.values
			if field == 1 && e != nil {
				ids = w.modelMenu(d.Provider, ids)
			}
			w.optionPicker(c.title, ids, c.label, slices.Index(ids, c.value), func(n int) {
				selectValue(slices.Index(c.values, ids[n]))
			}, nextField)
		}
		b := button("", open, "flat")
		b.SetChild(line(c.label(c.value)))
		b.SetTooltipText(c.title + "  ·  " + c.label(c.value))
		b.SetHExpand(true)
		keys := gtk.NewEventControllerKey()
		keys.SetPropagationPhase(gtk.PhaseCapture)
		keys.ConnectKeyPressed(func(k, _ uint, mod gdk.ModifierType) bool {
			switch bindings.action("options", k, mod) {
			case "nextField":
				nextField(1)
			case "previousField":
				nextField(-1)
			case "previous":
				selectValue(current - 1)
			case "next":
				selectValue(current + 1)
			case "open":
				open()
			default:
				if bindings.action("dialog", k, mod) == "cancel" {
					w.focusPrompt()
					return true
				}
				return false
			}
			return true
		})
		b.AddController(keys)
		options.Append(b)
		buttons = append(buttons, b)
	}
	if len(buttons) == 0 {
		if index < 0 {
			w.focusPrompt()
		} else {
			w.afterOptions()
		}
		return
	}
	if index < 0 {
		index = len(buttons) - 1
	}
	buttons[min(index, len(buttons)-1)].GrabFocus()
}

func (w *window) optionPicker(title string, ids []string, labelFor func(string) string, current int, selectValue, nextField func(int)) {
	win, b := dialog(w.win, title, 480, 410)
	query := field("", tr("Search"))
	list := gtk.NewListBox()
	list.SetSelectionMode(gtk.SelectionSingle)
	scroll := scroller(list)
	b.Append(query)
	b.Append(scroll)
	var visible []int
	draw := func() {
		for child := list.FirstChild(); child != nil; child = list.FirstChild() {
			list.Remove(child)
		}
		visible = nil
		tokens := strings.Fields(strings.ToLower(query.Text()))
		for i, id := range ids {
			title := labelFor(id)
			text := strings.ToLower(id + " " + title)
			if slices.ContainsFunc(tokens, func(s string) bool { return !strings.Contains(text, s) }) {
				continue
			}
			visible = append(visible, i)
			l := line(title)
			l.SetTooltipText(id)
			margin(&l.Widget, 8, 12)
			list.Append(l)
		}
		if len(visible) > 0 {
			list.SelectRow(list.RowAtIndex(max(0, slices.Index(visible, current))))
			revealSelected(list, scroll)
		}
	}
	choose := func(r *gtk.ListBoxRow) {
		if r == nil || r.Index() < 0 || r.Index() >= len(visible) {
			return
		}
		index := visible[r.Index()]
		win.Close()
		selectValue(index)
	}
	list.ConnectRowActivated(choose)
	query.ConnectChanged(draw)
	draw()
	bindPicker(win, "picker", query, list, scroll, choose, nextField)
	win.Present()
	query.GrabFocus()
}

// Wait for GTK to lay out a newly populated list before locating the row.
func revealSelected(list *gtk.ListBox, scroll *gtk.ScrolledWindow) {
	glib.IdleAdd(func() {
		if r := list.SelectedRow(); r != nil {
			if _, y, ok := r.TranslateCoordinates(list, 0, 0); ok {
				scroll.VAdjustment().ClampPage(y, y+float64(r.Height()))
			}
		}
	})
}

func bindPicker(win *gtk.Window, scope string, query *gtk.Entry, list *gtk.ListBox, scroll *gtk.ScrolledWindow, choose func(*gtk.ListBoxRow), nextField func(int)) {
	preedit := false
	if query != nil {
		query.Delegate().Cast().(*gtk.Text).ConnectPreeditChanged(func(text string) { preedit = text != "" })
		query.ConnectActivate(func() {
			if bindings.action(scope, gdk.KEY_Return, 0) == "select" {
				choose(list.SelectedRow())
			}
		})
	}
	keys := gtk.NewEventControllerKey()
	keys.SetPropagationPhase(gtk.PhaseCapture)
	keys.ConnectKeyPressed(func(k, _ uint, mod gdk.ModifierType) bool {
		if preedit || query != nil && stroke(k, mod) == stroke(gdk.KEY_Return, 0) && bindings.action(scope, k, mod) == "select" {
			return false
		}
		selected := list.SelectedRow()
		switch command := bindings.action(scope, k, mod); command {
		case "previous", "next", "moveUp", "moveDown":
			if selected == nil {
				return true
			}
			delta := 1
			if command == "previous" || command == "moveUp" {
				delta = -1
			}
			if target := list.RowAtIndex(selected.Index() + delta); target != nil {
				list.SelectRow(target)
				revealSelected(list, scroll)
			}
		case "cancel":
			win.Close()
		case "select", "confirm":
			choose(selected)
		case "previousSession":
			win.Close()
			nextField(-1)
		case "nextSession":
			win.Close()
			nextField(1)
		default:
			return false
		}
		return true
	})
	win.AddController(keys)
}
