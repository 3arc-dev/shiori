package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"
)

type composer struct {
	composePane, footer, attachments, suggestions, options *gtk.Box
	attachScroll                                           *gtk.ScrolledWindow
	addAttachment                                          *gtk.Button
	fileMenu                                               *gtk.MenuButton
	fileCount                                              *gtk.Label
	compactFiles                                           *gtk.Box
	compact                                                bool
	prompt                                                 *gtk.TextView
	send, stop, review, keep, agent, permission            *gtk.Button
	status, saveMark, agentLabel                           *gtk.Label
	quotaMenu                                              *gtk.MenuButton
	quotaDetails                                           *gtk.Box
	active                                                 *editor
	filling, preedit                                       bool
	historyIndex                                           int
	attached                                               []domain.Attachment
	timers                                                 map[*editor]glib.SourceHandle
	skills                                                 []domain.AvailableCommand
	skillKey                                               string
	candidates                                             []string
	highlight                                              int
	nextHint                                               *gtk.Label
	nextSuggestion                                         *promptSuggestion
	requestedTurns                                         map[string]string
}

// Let the input method consume candidate selection and confirmation.
func bindPromptKeys(view *gtk.TextView, preedit *bool, handle func(uint, gdk.ModifierType) bool) {
	view.ConnectPreeditChanged(func(text string) { *preedit = text != "" })
	keys := gtk.NewEventControllerKey()
	keys.SetPropagationPhase(gtk.PhaseCapture)
	keys.ConnectKeyPressed(func(k, _ uint, mod gdk.ModifierType) bool {
		return !*preedit && mod&(gdk.AltMask|gdk.ShiftMask) == 0 && handle(k, mod)
	})
	view.AddController(keys)
}

func (w *window) buildComposer() {
	w.timers = make(map[*editor]glib.SourceHandle)
	var scroll *gtk.ScrolledWindow
	w.prompt, scroll = textArea("", 24)
	scroll.SetMaxContentHeight(76)
	scroll.SetPropagateNaturalHeight(true)
	w.prompt.SetTopMargin(2)
	w.prompt.SetBottomMargin(2)
	w.prompt.SetPixelsInsideWrap(3)
	w.prompt.SetPixelsBelowLines(3)
	w.stylePrompt()
	w.requestedTurns = make(map[string]string)
	w.nextHint = line("", "muted")
	w.nextHint.SetCanTarget(false)
	w.nextHint.SetVisible(false)
	margin(&w.nextHint.Widget, 0, 12)
	input := gtk.NewOverlay()
	input.SetChild(scroll)
	input.AddOverlay(w.nextHint)
	w.prompt.Buffer().ConnectChanged(func() {
		if w.filling || w.active == nil {
			return
		}
		e := w.active
		d := e.value
		d.Prompt = body(w.prompt)
		e.update(d)
		w.historyIndex = 0
		w.scheduleSave(e)
		w.showStatus()
		w.suggestSkills()
	})
	w.prompt.ConnectPasteClipboard(func() {
		w.prompt.StopEmission("paste-clipboard")
		w.paste()
	})

	w.suggestions = column(0)
	w.attachments = row(6)
	w.attachScroll = gtk.NewScrolledWindow()
	w.attachScroll.SetPolicy(gtk.PolicyAutomatic, gtk.PolicyNever)
	w.attachScroll.SetChild(w.attachments)
	w.attachScroll.SetVisible(false)
	w.addAttachment = icon("mail-attachment", tr("Attach images or text files"), w.attachFile)
	w.fileMenu = gtk.NewMenuButton()
	w.fileMenu.SetVisible(false)
	w.fileMenu.SetDirection(gtk.ArrowUp)
	w.fileCount = label("")
	w.fileMenu.SetChild(row(4, gtk.NewImageFromIconName("mail-attachment-symbolic"), w.fileCount))
	w.fileMenu.SetTooltipText(tr("Attachments"))
	w.compactFiles = column(4)
	files := gtk.NewPopover()
	previews := scroller(w.compactFiles)
	previews.SetPolicy(gtk.PolicyAutomatic, gtk.PolicyAutomatic)
	previews.SetMinContentWidth(220)
	previews.SetMaxContentHeight(210)
	previews.SetPropagateNaturalHeight(true)
	files.SetChild(column(4, previews, button(tr("Attach images or text files"), w.attachFile)))
	w.fileMenu.SetPopover(files)
	w.agentLabel = line("")
	w.agent = button("", w.configureAgent, "flat", "strong")
	w.agent.SetChild(row(5, w.agentLabel, gtk.NewImageFromIconName("pan-down-symbolic")))
	w.agent.SetHExpand(true)
	w.options = row(4)
	w.options.SetHExpand(true)
	w.options.SetVisible(false)
	w.prompt.NotifyProperty("has-focus", func() {
		if w.prompt.HasFocus() {
			w.hideOptions()
		}
	})
	w.permission = button("", w.choosePermission, "flat")
	w.send = button(tr("Send"), w.submit, "suggested-action")
	w.stop = w.shortcutIcon("media-playback-stop", tr("Stop current run"), "app.stop", w.stopCurrent)
	w.saveMark = label("", "small", "muted")
	w.quotaMenu = gtk.NewMenuButton()
	actions := row(2, w.addAttachment, w.fileMenu, icon("system-run", tr("Browse skills"), w.pickSkill), w.agent, w.options, w.saveMark, w.quotaMenu, w.permission, w.stop, w.send)
	dock := column(3, w.suggestions, w.attachScroll, input, actions)
	dock.AddCSSClass("composer")

	w.review = button(tr("Review"), w.reviewDraft, "flat")
	w.keep = button(tr("Keep draft"), func() {
		if w.active != nil {
			w.flush(w.active, true)
		}
	}, "flat")
	w.status = paragraph("", "small", "muted")
	w.quotaMenu.SetDirection(gtk.ArrowUp)
	w.quotaMenu.SetHasFrame(false)
	w.quotaMenu.SetTooltipText(tr("AI quotas"))
	pop := gtk.NewPopover()
	w.quotaDetails = column(6)
	w.quotaDetails.SetSizeRequest(320, -1)
	quotaScroll := scroller(w.quotaDetails)
	quotaScroll.SetMaxContentHeight(350)
	quotaScroll.SetPropagateNaturalHeight(true)
	pop.SetChild(quotaScroll)
	pop.ConnectShow(w.renderQuota)
	w.quotaMenu.SetPopover(pop)
	details := scroller(w.status)
	details.SetVExpand(false)
	details.SetMaxContentHeight(72)
	details.SetPropagateNaturalHeight(true)
	w.footer = row(6, details, w.review, w.keep)
	w.composePane = column(1, dock, w.footer)

	// A growing editor reduces the viewport without changing the turn list.
	// Follow the bottom only if it was visible before the resize.
	adj := w.chatScroll.VAdjustment()
	page := adj.PageSize()
	adj.ConnectChanged(func() {
		old := page
		page = adj.PageSize()
		if w.positioned && w.scrollTimer == 0 && page < old && adj.Value()+old+2 >= adj.Upper() {
			adj.SetValue(adj.Upper())
		}
	})
	// Resize the existing editor in place so the caret, undo stack and IME
	// preedit survive a move between tall and compact windows.
	w.win.NotifyProperty("default-height", func() {
		_, height := w.win.DefaultSize()
		compact := height > 0 && height < 680
		if compact == w.compact {
			return
		}
		w.compact = compact
		if compact {
			scroll.SetMaxContentHeight(56)
		} else {
			scroll.SetMaxContentHeight(76)
		}
		if w.approvalList != nil {
			w.approvalList.SetMaxContentHeight(w.approvalHeight())
		}
		if w.active != nil {
			w.showAttachments(w.active)
			w.drawSuggestions()
			if w.prompt.HasFocus() {
				glib.IdleAdd(func() { w.prompt.ScrollMarkOnscreen(w.prompt.Buffer().GetInsert()) })
			}
		}
		if w.live != nil && w.live.inputScroll != nil {
			w.live.resizeInput()
		}
		if s := w.detail; s != nil && len(s.QueuedMessages) > 0 {
			if compact {
				w.expanded["queue"] = slices.ContainsFunc(s.QueuedMessages, func(m domain.QueuedMessage) bool { return w.expanded["queue/"+m.ID] })
			}
			w.renderConversation()
		}
	})
	w.acceptFiles()
	margin(&w.composePane.Widget, 4, 16)
}

func (w *window) blank(project string) *editor {
	cwd, _ := os.UserHomeDir()
	if project == "" {
		if s := w.detail; s != nil && !s.ReadOnly {
			cwd = s.Cwd
			if s.Project != nil {
				project = s.Project.ID
			}
		} else if len(w.projects) > 0 {
			project = w.projects[0].ID
		}
	}
	for _, p := range w.projects {
		if p.ID == project {
			cwd = p.Cwd
		}
	}
	d := w.newSessionModel()
	return &editor{project: project, cwd: cwd, value: d, saved: d}
}

func (s session) reusableDraft(cwd string) bool {
	return s.Cwd == cwd && s.Status == "draft" && !s.HasDraft && s.writable() &&
		s.ForkFrom == "" && s.HandoffFrom == "" && s.ParentHandoff == nil
}

func (w *window) newDraft(project string) {
	if !w.ready {
		return
	}
	defer w.focusPrompt()
	if prev := w.edits[""]; prev != nil && (prev.busy || prev.problem != "" || domain.HasPrompt(prev.value.Prompt, prev.value.Attachments)) {
		w.open("")
		w.notice(tr("Finish saving the current draft before creating another session."))
		return
	}
	e := w.blank(project)
	destination := w.nextDestination(project)
	// Reuse a reserved empty draft only within the same working directory.
	for _, s := range w.sessions {
		if s.reusableDraft(e.cwd) && w.destination(s.ID) == destination {
			if existing := w.edits[s.ID]; existing == nil || !existing.dirty() && !existing.busy && existing.problem == "" {
				w.open(s.ID)
				return
			}
		}
	}
	w.edits[""] = e
	w.blankDestination = destination
	w.open("")
}

func (w *window) chooseDirectory() {
	e := w.active
	if e == nil || e.id != "" || e.busy {
		return
	}
	win, b := dialog(w.win, tr("Working directory"), 480, -1)
	cwd := field(e.cwd, tr("Absolute path"))
	b.Append(row(6, cwd, icon("folder-open", tr("Browse"), func() { chooseFile(win, true, cwd.SetText) })))
	set := func(project, path string) {
		if e != w.active || e.id != "" || e.busy {
			win.Close()
			w.notice(tr("This draft already has a working directory."))
			return
		}
		if !filepath.IsAbs(path) {
			w.notice(tr("Select an absolute path."))
			return
		}
		e.cwd, e.project = path, project
		win.Close()
		w.renderHeader()
		w.showEditor()
	}
	if len(w.projects) > 0 {
		projects := column(4)
		for _, p := range w.projects {
			btn := button("", func() { set(p.ID, p.Cwd) }, "flat")
			btn.SetChild(column(1, line(p.Name, "heading"), line(p.Cwd, "dim-label")))
			projects.Append(btn)
		}
		s := scroller(projects)
		s.SetMaxContentHeight(300)
		s.SetPropagateNaturalHeight(true)
		b.Append(s)
	}
	b.Append(row(6, space(), button(tr("Cancel"), win.Close), button(tr("Use folder"), func() { set("", cwd.Text()) }, "suggested-action")))
	win.Present()
}

type promptSuggestion struct {
	turnID string
	text   string
}

func (e *editor) suggestionTurn(s *session) string {
	if e == nil || s == nil || e.id == "" || e.id != s.ID || !s.writable() || s.Running() ||
		s.QueuedCount != 0 || len(s.QueuedMessages) != 0 || e.unavailable || e.busy || e.running ||
		e.sending != nil || e.awaiting || e.taking || e.problem != "" || e.value.Prompt != "" ||
		len(e.value.Attachments) != 0 || e.dirty() || s.last().Status != "completed" {
		return ""
	}
	return s.last().ID
}

func (w *window) suggestionTurn() string {
	if !w.ready || w.closing || w.sel == "" || w.detail == nil || w.sel != w.detail.ID ||
		w.preedit || w.historyIndex != 0 || w.filling || !w.composePane.Visible() ||
		!w.prompt.IsSensitive() || !w.prompt.Editable() || w.prompt.Buffer().CharCount() != 0 {
		return ""
	}
	return w.active.suggestionTurn(w.detail)
}

func (w *window) dismissSuggestion() {
	w.nextSuggestion = nil
	w.nextHint.SetVisible(false)
}

func (w *window) refreshSuggestion() {
	turn := w.suggestionTurn()
	if turn == "" {
		w.dismissSuggestion()
		return
	}
	id := w.sel
	if w.nextSuggestion != nil && w.nextSuggestion.turnID != turn {
		w.dismissSuggestion()
	}
	if w.nextSuggestion != nil || w.requestedTurns[id] == turn || !w.win.IsActive() || w.core == nil {
		return
	}
	// The core resolves session overrides even when the global default is off.
	request := &promptSuggestion{turnID: turn}
	w.nextSuggestion = request
	var result struct{ Text string }
	w.rpc("threads.suggestNext", params{"id": id, "turnId": turn}, &result, func(err error) {
		if w.nextSuggestion != request {
			return
		}
		if w.sel != id || w.suggestionTurn() != turn {
			w.dismissSuggestion()
			return
		}
		// Keep the empty request until the composer changes or reconnects.
		// Periodic refreshes must not retry a failing provider.
		if err != nil {
			return
		}
		if text := strings.TrimSpace(result.Text); text != "" {
			w.requestedTurns[id] = turn
			request.text = text
			w.nextHint.SetText("Tab  ·  " + strings.Join(strings.Fields(text), " "))
			w.nextHint.SetVisible(true)
		}
	})
}

func (w *window) showEditor() {
	e := w.edits[w.sel]
	if e == nil || e.unavailable {
		w.dismissSuggestion()
		w.active = nil
		w.hideSkills()
		w.composePane.SetVisible(false)
		return
	}
	changed := e != w.active
	if changed || e.running || e.sending != nil {
		w.hideOptions()
	}
	if changed {
		w.hideSkills()
		w.historyIndex = 0
	}
	w.active = e
	w.composePane.SetVisible(w.detail == nil || w.detail.writable())
	if e.value.Prompt != "" {
		w.historyIndex = 0
	}
	if changed || (w.historyIndex == 0 && body(w.prompt) != e.value.Prompt) {
		w.fillPrompt(e.value.Prompt)
	}
	if changed || !slices.EqualFunc(w.attached, e.value.Attachments, attachmentEqual) {
		w.showAttachments(e)
	}
	d := e.value
	name := providerName(d.Provider)
	if d.Model != nil {
		name += "  ·  " + *d.Model
	}
	if effort := domain.StringValue(d.Effort); effort != nil {
		name += "  ·  " + *effort
	}
	if d.Fast {
		name += "  ·  " + tr("Fast")
	}
	w.agentLabel.SetText(name)
	w.agent.SetTooltipText(tr("Provider, model and effort\n") + name)
	mode := e.mode
	if w.detail != nil {
		mode = w.detail.PermissionMode
	}
	if dest := w.destination(e.id); dest.remote() {
		mode = dest.permission(d.Provider)
	}
	if mode == "" {
		w.permission.SetLabel(tr("Default permissions"))
	} else {
		w.permission.SetLabel(modeName(mode))
	}
	w.permission.SetTooltipText(tr("Session permissions"))
	w.agent.SetSensitive(!e.busy && !e.running && e.sending == nil && !e.awaiting)
	w.permission.SetSensitive(!e.running && !e.busy && e.sending == nil && !e.awaiting && (w.detail == nil || w.detail.Provider == d.Provider))
	w.showStatus()
	if w.composePane.Visible() && (w.focusWhenReady || changed && w.sideFocus() < 0 && !w.chatScroll.HasFocus() && w.search.FocusChild() == nil) {
		w.focusWhenReady = false
		w.prompt.GrabFocus()
	}
	w.refreshSkills()
}

func (w *window) fillPrompt(text string) {
	b := w.prompt.Buffer()
	w.filling = true
	b.SetText(text)
	b.PlaceCursor(b.EndIter())
	w.filling = false
}

func (w *window) stylePrompt() {
	b := w.prompt.Buffer()
	tag := func(name string) *gtk.TextTag {
		t := gtk.NewTextTag(name)
		b.TagTable().Add(t)
		return t
	}
	tag("muted")
	tag("marker").SetObjectProperty("weight", 700)
	tag("bold").SetObjectProperty("weight", 700)
	tag("italic").SetObjectProperty("style", int(pango.StyleItalic))
	tag("strike").SetObjectProperty("strikethrough", true)
	tag("code").SetObjectProperty("family", "monospace")
	tag("link").SetObjectProperty("underline", int(pango.UnderlineSingle))
	for level := 1; level <= 6; level++ {
		h := tag("heading" + strconv.Itoa(level))
		h.SetObjectProperty("weight", 700)
		h.SetObjectProperty("scale", 1.4-0.07*float64(level-1))
	}
	// Coalesce paste, undo and programmatic replacements. Do not touch the
	// buffer while the input method owns an uncommitted composition.
	pending := false
	restyle := func() {
		if pending || w.preedit {
			return
		}
		pending = true
		glib.IdleAdd(func() {
			pending = false
			if w.preedit {
				return
			}
			source := body(w.prompt)
			b.RemoveAllTags(b.StartIter(), b.EndIter())
			// Goldmark positions are byte offsets. GTK counts characters,
			// including for pasted text with non-LF line delimiters.
			last, offset := 0, 0
			iter := func(pos int) *gtk.TextIter {
				if pos < last {
					offset -= utf8.RuneCountInString(source[pos:last])
				} else {
					offset += utf8.RuneCountInString(source[last:pos])
				}
				last = pos
				return b.IterAtOffset(offset)
			}
			promptStyles(source, func(name string, start, end int) {
				if start < end {
					b.ApplyTagByName(name, iter(start), iter(end))
				}
			})
		})
	}
	b.ConnectChanged(restyle)
	w.prompt.ConnectPreeditChanged(func(text string) {
		w.preedit = text != ""
		if w.preedit {
			w.dismissSuggestion()
		} else {
			restyle()
		}
	})
}

func (w *window) promptNewline() {
	b := w.prompt.Buffer()
	b.BeginUserAction()
	defer b.EndUserAction()
	if b.DeleteSelection(true, true) {
		b.InsertAtCursor("\n")
		return
	}
	at := b.IterAtMark(b.GetInsert())
	erase, insert := promptBreak(b.Text(b.StartIter(), at, true), at.EndsLine())
	if erase > 0 {
		b.Delete(b.IterAtOffset(at.Offset()-erase), at)
	} else {
		b.InsertAtCursor(insert)
	}
}

func (w *window) showStatus() {
	w.refreshSuggestion()
	e := w.active
	if e == nil {
		return
	}
	send := tr("Send")
	status, mark := "", ""
	if e.running {
		send = tr("Queue")
		status = tr("Running  ·  Next prompt will be queued")
	}
	if e.id == "" {
		status = tr("Type / for skills")
	} else if !e.running && e.generation != 0 {
		status, mark = tr("Draft saved"), "✓"
	}
	if e.dirty() {
		if e.running {
			status = tr("Draft held until the run ends")
		} else {
			status, mark = tr("Unsaved changes"), "●"
		}
	}
	if e.busy {
		status, mark = tr("Saving…"), "…"
	}
	if e.sending != nil || e.awaiting {
		status, mark = tr("Sending…"), "…"
	}
	if w.historyIndex > 0 {
		status, mark = tr("Prompt history  ·  Edit or send to use this prompt"), ""
	}
	now := time.Now()
	dest := w.destination(e.id)
	tool, q := w.currentQuota(e.value, now)
	w.quotaMenu.SetVisible(!dest.remote() && tool != "" && !w.prefs.HiddenQuotas[tool])
	if w.quotaMenu.Visible() {
		title := "?"
		if q.unavailable(now) == "" {
			title = quotaPercent(*q.Remaining)
		}
		badge := ""
		if w.quotaLoading {
			badge = "  ↻"
		} else if w.quota[tool].issue != "" || q.unavailable(now) == "" && *q.Remaining <= 10 {
			badge = "  ⚠"
		}
		description := tr("AI quotas") + "  ·  " + q.summary(now) + badge
		w.quotaMenu.SetTooltipText(description)
		w.quotaMenu.UpdateProperty([]gtk.AccessibleProperty{gtk.AccessiblePropertyLabel}, []coreglib.Value{*coreglib.NewValue(description)})
		title += badge
		w.quotaMenu.SetLabel(title)
	}
	blocked := !dest.remote() && q.unavailable(now) == "" && *q.Remaining == 0
	if blocked {
		status, mark = tr("Quota exhausted. Sending and queue processing are paused."), ""
	}
	if e.problem != "" {
		status, mark = problemText(e.problem), ""
	}
	w.saveMark.SetText(mark)
	w.saveMark.SetTooltipText(status)
	w.saveMark.UpdateProperty([]gtk.AccessibleProperty{gtk.AccessiblePropertyLabel}, []coreglib.Value{*coreglib.NewValue(status)})
	w.saveMark.SetVisible(mark != "")
	if mark != "" {
		status = ""
	}
	w.status.SetText(status)
	w.status.SetTooltipText(status)
	w.status.RemoveCSSClass("warning")
	if e.problem != "" || blocked {
		w.status.AddCSSClass("warning")
	}
	w.review.SetVisible(e.problem != "")
	w.keep.SetVisible(e.id == "" && e.problem == "")
	w.footer.SetVisible(w.review.Visible() || w.keep.Visible() || status != "")
	w.keep.SetSensitive(!e.busy && e.sending == nil)
	w.stop.SetVisible(e.running && w.detail != nil && (w.detail.CanStop == nil || *w.detail.CanStop))
	w.send.SetLabel(send)
	w.send.SetSensitive((!dest.remote() || w.canRunDraft(dest)) && !blocked && !e.taking && e.sending == nil && !e.awaiting && e.problem == "" && (w.historyIndex > 0 || domain.HasPrompt(e.value.Prompt, e.value.Attachments)))
}

func (w *window) stopCurrent() {
	if s := w.detail; s != nil && s.ID == w.sel && s.writable() && s.Running() && (s.CanStop == nil || *s.CanStop) {
		w.mutate("threads.stop", params{"id": s.ID, "turnId": s.last().ID}, nil)
	}
}

func (w *window) submit() {
	e := w.active
	if e == nil || !w.ready || w.sel != e.id || !w.composePane.Visible() || !w.send.Sensitive() {
		return
	}
	if w.historyIndex > 0 {
		d := e.value
		d.Prompt = body(w.prompt)
		e.update(d)
	}
	if d := w.destination(e.id); d.remote() {
		target, ok := d.target(w.peerTargets)
		if !ok || !w.canRunDraft(d) {
			return
		}
		payload := e.value
		mode := d.permission(payload.Provider)
		win, b := dialog(w.win, tr("Start a remote session?"), 530, 420)
		b.Append(paragraph(target.identity() + tr("\nWorking directory: ") + d.Cwd + tr("\nProject ID: ") + d.ProjectID))
		b.Append(paragraph(w.agentLabel.Text() + tr("\nPermissions: ") + modeName(mode)))
		b.Append(scroller(w.draftPreview(tr("Prompt"), payload)))
		cancel := button(tr("Cancel"), win.Close)
		b.Append(row(6, space(), cancel, button(tr("Run"), func() {
			win.Close()
			if w.active != e || w.sel != e.id || w.destination(e.id) != d || !w.canRunDraft(d) || e.running || !sameDraft(e.value, payload) {
				w.notice(tr("The draft or destination changed. Review it before sending."))
				return
			}
			w.submitEditor(e, &peerRun{target, d.ProjectID, mode})
		}, "suggested-action")))
		win.SetDefaultWidget(cancel)
		win.Present()
		return
	}
	w.submitEditor(e, nil)
}

func (w *window) submitEditor(e *editor, remote *peerRun) {
	if !e.submit() {
		return
	}
	e.sending.remote = remote
	if !e.sending.queue && remote == nil {
		w.rememberModel(e.sending.draft)
	}
	w.historyIndex = 0
	w.hideSkills()
	w.showEditor()
	w.prompt.GrabFocus()
	w.renderConversation()
	w.flush(e, false)
}

func (w *window) stopTimer(e *editor) {
	if id, ok := w.timers[e]; ok {
		glib.SourceRemove(id)
		delete(w.timers, e)
	}
}
func (w *window) scheduleSave(e *editor) {
	w.stopTimer(e)
	if e.busy || e.running || e.problem != "" || e.awaiting || !e.dirty() {
		return
	}
	w.timers[e] = glib.TimeoutAdd(400, func() {
		delete(w.timers, e)
		if w.edits[e.id] == e {
			w.flush(e, false)
		}
	})
}

func (w *window) flush(e *editor, keep bool) {
	w.stopTimer(e)
	if w.core == nil || w.edits[e.id] != e || e.unavailable || e.id != "" && !w.seen[e.id].writable() {
		if e.sending != nil && !e.busy {
			e.failed(errors.New(tr("The session is no longer available for sending")))
		}
		return
	}
	r := e.next(keep)
	if r == nil {
		return
	}
	if w.active == e {
		w.showStatus()
	}
	var result mutation
	var peer *peerRun
	if r.method == "targets.run" {
		peer = e.sending.remote
		d := w.destination(e.id)
		if target, ok := d.target(w.peerTargets); !ok || target.Name != peer.target.Name || target.DeviceID != peer.target.DeviceID ||
			target.MachineID != peer.target.MachineID || d.ProjectID != peer.project {
			e.busy = false
			e.failed(errors.New(tr("The draft or destination changed. Review it before sending.")))
			if w.active == e {
				w.showEditor()
			}
			return
		}
	}
	w.rpc(r.method, r.args, &result, func(err error) {
		wasNew := e.id == ""
		e.complete(r, result, err)
		w.epoch++
		if wasNew && e.id != "" {
			delete(w.edits, "")
			w.edits[e.id] = e
			w.setDestination(e.id, w.blankDestination)
			w.blankDestination = peerDraft{}
			if w.sel == "" {
				w.sel = e.id
				w.visits.record(e.id)
			}
		}
		if result.StartError != "" {
			w.notice(tr("Message queued. Could not start the run. ") + problemText(result.StartError))
		}
		if peer != nil && e.problem == "" {
			w.rememberModel(r.draft)
			w.flush(e, false)
			w.openPeerSession(peer.target, result.ID, e)
		} else if e.sending != nil || w.closing {
			w.flush(e, false)
		} else if e.dirty() {
			w.scheduleSave(e)
		}
		if e.id == w.sel {
			w.showEditor()
			if e.problem != "" || e.awaiting {
				w.renderConversation()
			}
		} else if e.problem != "" {
			w.notice(tr("A draft needs review. ") + problemText(e.problem))
		}
		w.requestRefresh()
	})
}

func (w *window) draftPreview(title string, d domain.Draft) *gtk.Box {
	text := domain.PromptText(d.Prompt, d.Attachments)
	head := row(4, line(title, "heading"))
	if text != "" {
		head.Append(icon("edit-copy", tr("Copy draft text"), func() { copyText(text) }))
	}
	b := column(4, head)
	if text != "" {
		b.Append(paragraph(text))
	}
	for _, file := range d.Attachments {
		if len(file.Image) != 0 {
			b.Append(w.attachmentButton(file))
		}
	}
	return b
}

func (w *window) reviewDraft() {
	e := w.active
	if e == nil || e.busy {
		return
	}
	var fresh session
	show := func(err error) {
		if err != nil {
			w.notice(errorText(err))
			return
		}
		if w.active != e {
			return
		}
		win, b := dialog(w.win, tr("Review draft"), 550, 420)
		b.Append(paragraph(problemText(e.problem) + tr("\nCheck the conversation and queue before sending again.")))
		if e.remoteID != "" {
			b.Append(button(tr("Open session"), func() {
				win.Close()
				w.openPeerSession(e.remoteTarget, e.remoteID, nil)
			}))
		}
		if e.id != "" {
			b.Append(scroller(w.draftPreview(tr("Saved draft"), fresh.draft())))
		}
		b.Append(scroller(w.draftPreview(tr("Your edits"), e.value)))
		apply := func(local bool) {
			e.review(fresh, local)
			if local {
				w.flush(e, false)
			}
			win.Close()
			w.showEditor()
			w.refresh()
		}
		b.Append(row(8, button(tr("Cancel"), win.Close), space(), button(tr("Discard edits"), func() { apply(false) }), button(tr("Keep my edits"), func() { apply(true) }, "suggested-action")))
		win.Present()
	}
	if e.id == "" {
		show(nil)
	} else {
		w.rpc("threads.get", params{"id": e.id}, &fresh, show)
	}
}

func (w *window) history(up bool) bool {
	e := w.active
	if w.detail == nil || e == nil || (e.value.Prompt != "" && w.historyIndex == 0) {
		return false
	}
	b := w.prompt.Buffer()
	if b.HasSelection() {
		return false
	}
	cursor := w.prompt.IterLocation(b.IterAtMark(b.GetInsert()))
	if up && cursor.Y() > w.prompt.IterLocation(b.StartIter()).Y() || !up && cursor.Y() < w.prompt.IterLocation(b.EndIter()).Y() {
		return false
	}
	history := []string{""}
	for _, turn := range slices.Backward(w.detail.Turns) {
		if strings.TrimSpace(turn.Prompt) != "" && !subsessionResult(turn.Prompt) {
			history = append(history, turn.Prompt)
		}
	}
	if up && w.historyIndex+1 >= len(history) && w.detail.earlierCount() > 0 {
		index := w.historyIndex
		w.loadHistory(func() {
			if w.prompt.HasFocus() && w.historyIndex == index {
				w.history(true)
			}
		})
		return true
	}
	if len(history) < 2 {
		return false
	}
	i := w.historyIndex
	if up {
		i++
	} else {
		i--
	}
	if i < 0 || i >= len(history) {
		return false
	}
	w.historyIndex = i
	// Browsing history is a preview. Only an edit or explicit submit adopts it.
	w.fillPrompt(history[i])
	w.showStatus()
	return true
}
