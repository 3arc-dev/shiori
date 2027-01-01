package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type quotaRow struct {
	Tool, Window, Reset, Note string
	Remaining                 *float64
}

func (w *window) loadModels(refresh bool) {
	var models catalog
	w.rpc("models.list", params{"refresh": refresh}, &models, func(err error) {
		if err != nil {
			w.issues = errorText(err)
			if refresh {
				w.notice(errorText(err))
			}
			return
		}
		models.Agy = groupAgyModels(models.Agy)
		w.models = models
		if e := w.edits[""]; e != nil && w.refreshBlankEffort(e) && e == w.active {
			w.showEditor()
		}
		w.issues = ""
		if refresh {
			w.notice(tr("Provider model lists refreshed."))
		}
	})
}

var quotaTools = []string{"codex", "agy", "opencode", "grokbot"}
var quotaNames = map[string]string{"codex": "Codex", "agy": "Antigravity", "opencode": "OpenCode Go", "grokbot": "Grok Build"}

type quotaSnapshot struct {
	rows    []quotaRow
	updated time.Time
	issue   string
}

// A failed provider should leave the last valid reading for that provider
// intact. The core retains its corresponding limit until a successful check.
func (w *window) recordQuota(rows []quotaRow, only string, err error, now time.Time) {
	if w.quota == nil {
		w.quota = map[string]quotaSnapshot{}
	}
	for _, tool := range quotaTools {
		if only != "" && tool != only {
			continue
		}
		snapshot := w.quota[tool]
		var values []quotaRow
		for _, q := range rows {
			if q.Tool == tool {
				values = append(values, q)
			}
		}
		if err != nil {
			snapshot.issue = errorText(err)
		} else if slices.ContainsFunc(values, func(q quotaRow) bool { return q.Remaining != nil || q.Note == "disabled" }) {
			snapshot = quotaSnapshot{rows: values, updated: now}
		} else if len(values) > 0 && values[0].Note != "" {
			snapshot.issue = problemText(values[0].Note)
		} else {
			snapshot.issue = tr("No quota data available.")
		}
		w.quota[tool] = snapshot
	}
}

func (w *window) loadQuota(tool string) {
	if w.quotaLoading {
		return
	}
	w.quotaLoading = true
	if tool == "" {
		w.quotaAt = time.Now()
	}
	w.renderQuota()
	var result struct{ Rows []quotaRow }
	w.rpc("quota.get", params{"tool": tool}, &result, func(err error) {
		w.quotaLoading = false
		w.recordQuota(result.Rows, tool, err, time.Now())
		w.renderQuota()
	})
}

func quotaPercent(value float64) string {
	if value > 0 && value < 1 {
		return "<1%"
	}
	return fmt.Sprintf("%.1f%%", value)
}

func (q quotaRow) unavailable(now time.Time) string {
	switch {
	case q.Note == "disabled":
		return tr("Disabled")
	case strings.HasPrefix(q.Note, "stale,"):
		return tr("Stale")
	case q.Remaining == nil || *q.Remaining < 0 || *q.Remaining > 100:
		return tr("Unknown")
	}
	if q.Reset != "" {
		reset, err := time.Parse(time.RFC3339, q.Reset)
		if err != nil {
			return tr("Unknown")
		}
		if !reset.After(now) {
			return tr("Stale")
		}
	}
	return ""
}

func (q quotaRow) summary(now time.Time) string {
	if invalid := q.unavailable(now); invalid != "" {
		return invalid
	}
	if *q.Remaining == 0 {
		return tr("Exhausted")
	}
	if *q.Remaining <= 10 {
		return fmt.Sprintf(tr("Low  ·  %s"), quotaPercent(*q.Remaining))
	}
	return fmt.Sprintf(tr("%s left"), quotaPercent(*q.Remaining))
}

// Match the core's quota groups. The core makes the final decision on send.
func (w *window) modelQuotas(d domain.Draft) (string, []quotaRow) {
	tool, prefix, model := d.Provider, "", strings.ToLower(textValue(d.Model))
	switch tool {
	case "codex":
	case "cursor":
		tool = "grokbot"
	case "pi":
		if !strings.HasPrefix(model, "opencode-go/") {
			return "", nil
		}
		tool = "opencode"
	case "agy":
		switch {
		case strings.HasPrefix(model, "gemini-"):
			prefix = "gemini-"
		case strings.HasPrefix(model, "claude-"), strings.HasPrefix(model, "gpt-"):
			prefix = "3p-"
		default:
			return tool, nil
		}
	default:
		return "", nil
	}
	rows := w.quota[tool].rows
	if prefix == "" {
		return tool, rows
	}
	var matching []quotaRow
	for _, q := range rows {
		if strings.HasPrefix(q.Window, prefix) {
			matching = append(matching, q)
		}
	}
	return tool, matching
}

func (w *window) currentQuota(d domain.Draft, now time.Time) (string, quotaRow) {
	tool, rows := w.modelQuotas(d)
	var chosen, fallback quotaRow
	for _, q := range rows {
		if reason := q.unavailable(now); reason != "" {
			if fallback.Tool == "" || reason == tr("Stale") {
				fallback = q
			}
			continue
		}
		if chosen.Remaining == nil || *q.Remaining < *chosen.Remaining {
			chosen = q
		}
	}
	if chosen.Remaining == nil {
		return tool, fallback
	}
	return tool, chosen
}

func (w *window) lowQuota(d domain.Draft) (float64, bool) {
	now := time.Now()
	_, q := w.currentQuota(d, now)
	if q.unavailable(now) != "" || *q.Remaining > 10 {
		return 0, false
	}
	return *q.Remaining, true
}

func namedField(name string, widget gtk.Widgetter) *gtk.Box {
	l := label(approvalMessage(name))
	l.SetWidthChars(15)
	return row(8, l, widget)
}

func check(text string, active bool) *gtk.CheckButton {
	b := gtk.NewCheckButtonWithLabel(text)
	b.SetActive(active)
	return b
}

var effortLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}

// Antigravity encodes reasoning in the model ID. Group only IDs reported by
// the CLI and keep the exact wire IDs, including separate fast variants.
func groupAgyModels(options []modelOption) []modelOption {
	var models []modelOption
	index := map[string]int{}
	for _, m := range options {
		if m.ID == "" {
			continue
		}
		id := strings.TrimSuffix(m.ID, "-fast")
		base, effort := m.ID, ""
		if dash := strings.LastIndexByte(id, '-'); dash > 0 && domain.ValidEffort(id[dash+1:]) {
			effort, base = id[dash+1:], id[:dash]+m.ID[len(id):]
		}
		i, found := index[base]
		if !found {
			i = len(models)
			index[base] = i
			models = append(models, modelOption{Label: base, variants: map[string]string{}})
		}
		family := &models[i]
		family.variants[effort] = m.ID
		if (!found || effort == "") && m.Label != "" && m.Label != m.ID {
			name := strings.TrimSuffix(m.Label, " (default)")
			if effort != "" {
				for _, suffix := range []string{" (" + effort + ")", " " + effort} {
					if strings.HasSuffix(strings.ToLower(name), suffix) {
						name = name[:len(name)-len(suffix)]
						break
					}
				}
			}
			family.Label = name
		}
		if strings.HasSuffix(m.Label, " (default)") {
			family.ID = m.ID
		}
	}
	for i := range models {
		family := &models[i]
		for _, level := range effortLevels {
			if family.variants[level] != "" {
				family.Efforts = append(family.Efforts, level)
			}
		}
		family.ID = cmp.Or(family.ID, family.variants[""], family.variants["high"], family.variants["medium"])
		if family.ID == "" {
			family.ID = family.variants[family.Efforts[0]]
		}
	}
	return models
}

func (models *catalog) modelSelection(d domain.Draft) (modelOption, string) {
	id := textValue(d.Model)
	for _, option := range models.options(d.Provider) {
		for effort, variant := range option.variants {
			if variant == id {
				return option, effort
			}
		}
		if option.ID == id {
			return option, textValue(domain.StringValue(d.Effort))
		}
	}
	// Claude lists aliases. Keep an existing version pin and use its
	// matching alias only for reasoning capabilities.
	if d.Provider == "claude" && id != "" {
		for _, alias := range models.Claude {
			if alias.ResolvedModel == id {
				alias.ID, alias.Label = id, id
				return alias, textValue(domain.StringValue(d.Effort))
			}
		}
	}
	return modelOption{ID: id}, textValue(domain.StringValue(d.Effort))
}

func (models *catalog) setEffort(d *domain.Draft, value string) {
	if d.Provider == "agy" {
		m, _ := models.modelSelection(*d)
		if id := m.variants[value]; id != "" {
			d.Model, d.Effort = &id, nil
		}
		return
	}
	d.Effort = effortValue(value)
}

func (models *catalog) modelChoices(d domain.Draft, defaultModel string) ([]string, map[string]string) {
	ids := []string{""}
	names := map[string]string{"": defaultModel}
	for _, m := range models.options(d.Provider) {
		if _, ok := names[m.ID]; ok {
			continue
		}
		ids = append(ids, m.ID)
		names[m.ID] = m.Label
		if m.Label == "" {
			names[m.ID] = m.ID
		}
	}
	if current, _ := models.modelSelection(d); !slices.Contains(ids, current.ID) {
		ids = append(ids, current.ID)
		names[current.ID] = current.ID
	}
	return ids, names
}

func quotaPeriod(window string) string {
	if rest, ok := strings.CutPrefix(window, "gemini-"); ok {
		return "Gemini · " + quotaPeriod(rest)
	}
	if rest, ok := strings.CutPrefix(window, "3p-"); ok {
		return "Claude / GPT · " + quotaPeriod(rest)
	}
	switch window {
	case "weekly":
		return tr("Weekly")
	case "monthly":
		return tr("Monthly")
	case "unknown":
		return tr("Unknown")
	}
	return window
}

func (q quotaRow) resetText(now time.Time) string {
	reset, err := time.Parse(time.RFC3339, q.Reset)
	if err != nil {
		return ""
	}
	when := reset.Local().Format(tr("Jan 2, 15:04"))
	if reset.After(now) {
		minutes := max(1, int(reset.Sub(now).Round(time.Minute)/time.Minute))
		when += fmt.Sprintf(tr("  ·  %dh %dm left"), minutes/60, minutes%60)
	}
	return when
}

type modelRow struct {
	provider, id, name string
	recent             bool
}

func (w *window) modelRows(d domain.Draft, available []string) []modelRow {
	var recent, other []modelRow
	for _, provider := range available {
		draft := domain.Draft{Provider: provider}
		if provider == d.Provider {
			draft = d
		}
		ids, names := w.models.modelChoices(draft, tr("Provider default"))
		for _, id := range w.modelMenu(provider, ids) {
			entry := modelRow{provider, id, names[id], id != "" && slices.Contains(w.prefs.RecentModels[provider], id)}
			if entry.recent {
				recent = append(recent, entry)
			} else {
				other = append(other, entry)
			}
		}
	}
	return append(recent, other...)
}

func (m modelRow) matches(query string) bool {
	text := strings.ToLower(strings.Join([]string{m.provider, providerName(m.provider), m.id, m.name}, " "))
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

func (w *window) modelBrowser(d *domain.Draft, available []string, draw func()) (*gtk.Box, func()) {
	query := field("", tr("Search providers and models"))
	list := gtk.NewListBox()
	list.AddCSSClass("model-list")
	list.SetSelectionMode(gtk.SelectionNone)
	list.SetPlaceholder(label(tr("No matching models"), "dim-label"))
	scroll := scroller(list)
	scroll.SetMinContentHeight(125)
	rows := w.modelRows(*d, available)
	var quotas, marks []*gtk.Label
	current, _ := w.models.modelSelection(*d)
	var selected *gtk.ListBoxRow
	for _, m := range rows {
		name := m.name
		if m.recent {
			name = "★  " + name
		}
		title := line(name, "strong")
		title.SetTooltipText(m.id)
		usage := label("", "small", "muted")
		quotas = append(quotas, usage)
		r := gtk.NewListBoxRow()
		mark := label("✓", "strong")
		marks = append(marks, mark)
		content := row(8, mark, column(2, title, label(providerName(m.provider), "small")), usage)
		margin(&content.Widget, 5, 8)
		r.SetChild(content)
		list.Append(r)
		if m.provider == d.Provider && m.id == current.ID {
			selected = r
		}
	}
	if selected != nil {
		// GTK starts ticks when the list maps. Wait for the first allocation.
		list.AddTickCallback(func(gtk.Widgetter, gdk.FrameClocker) bool {
			if query.Text() != "" {
				return false
			}
			adj := scroll.VAdjustment()
			if adj.PageSize() == 0 || selected.Height() == 0 {
				return true
			}
			if _, y, ok := selected.TranslateCoordinates(list, 0, 0); ok {
				adj.ClampPage(y, y+float64(selected.Height()))
			}
			return false
		})
	}
	list.SetFilterFunc(func(r *gtk.ListBoxRow) bool { return rows[r.Index()].matches(query.Text()) })
	query.ConnectChanged(list.InvalidateFilter)
	choose := func(r *gtk.ListBoxRow) {
		m := rows[r.Index()]
		current, _ := w.models.modelSelection(*d)
		if d.Provider == m.provider && current.ID == m.id {
			return
		}
		if d.Provider != m.provider {
			d.Fast = false
		}
		d.Provider, d.Model = m.provider, nil
		if m.id != "" {
			d.Model = &m.id
		}
		d.Effort = w.models.modelEffort(*d)
		draw()
	}
	list.ConnectRowActivated(choose)
	query.ConnectActivate(func() {
		for i, m := range rows {
			if m.matches(query.Text()) {
				choose(list.RowAtIndex(i))
				return
			}
		}
	})
	refresh := func() bool {
		now := time.Now()
		for i, m := range rows {
			var lines []string
			tool, readings := w.modelQuotas(domain.Draft{Provider: m.provider, Model: &m.id})
			if !w.prefs.HiddenQuotas[tool] && !w.destination(w.sel).remote() {
				for _, q := range readings {
					if q.unavailable(now) != "" {
						continue
					}
					text := quotaPeriod(q.Window) + "  " + quotaPercent(*q.Remaining)
					if reset := q.resetText(now); reset != "" {
						text += "  ↻ " + reset
					}
					lines = append(lines, text)
				}
			}
			quotas[i].SetText(strings.Join(lines, "\n"))
			quotas[i].SetVisible(len(lines) > 0)
		}
		return true
	}
	var timer glib.SourceHandle
	list.ConnectMap(func() {
		refresh()
		if timer == 0 {
			timer = glib.TimeoutAdd(60000, refresh)
		}
	})
	list.ConnectUnmap(func() {
		if timer != 0 {
			glib.SourceRemove(timer)
			timer = 0
		}
	})
	update := func() {
		current, _ := w.models.modelSelection(*d)
		for i, m := range rows {
			if m.provider == d.Provider && m.id == current.ID {
				marks[i].SetOpacity(1)
			} else {
				marks[i].SetOpacity(0)
			}
		}
	}
	return column(6, query, scroll), update
}

func (w *window) agentForm(d *domain.Draft, available []string, requireModel bool) *gtk.Box {
	form := column(10)
	options := column(10)
	var update func()
	draw := func() {
		clear(options)
		defaultModel, placeholder := tr("Provider default"), tr("Optional model ID")
		if requireModel {
			defaultModel, placeholder = tr("Choose a model"), tr("Required model ID")
		}

		custom := field(textValue(d.Model), placeholder)
		syncingModel := false
		efforts := row(4)
		drawEffort := func() {
			clear(efforts)
			if update != nil {
				update()
			}
			values := w.models.effortChoices(*d)
			_, key := w.models.modelSelection(*d)
			efforts.SetVisible(len(values) > 1)
			if len(values) < 2 {
				return
			}
			efforts.Append(namedField(tr("Effort"), dropdown(values, key, func(v string) string {
				if v == "" {
					return tr("Default")
				}
				return v
			}, func(v string) {
				w.models.setEffort(d, v)
				if d.Provider == "agy" {
					syncingModel = true
					custom.SetText(textValue(d.Model))
					syncingModel = false
				}
			})))
		}
		custom.ConnectChanged(func() {
			id := strings.TrimSpace(custom.Text())
			if syncingModel || id == textValue(d.Model) {
				return
			}
			d.Model = nil
			if id != "" {
				d.Model = &id
			}
			d.Effort = w.models.modelEffort(*d)
			drawEffort()
		})
		if requireModel {
			ids, names := w.models.modelChoices(*d, defaultModel)
			ids = w.modelMenu(d.Provider, ids)
			current, _ := w.models.modelSelection(*d)
			modelList := dropdown(ids, current.ID, func(id string) string {
				name := []rune(names[id])
				if len(name) > 42 {
					return string(name[:40]) + "…"
				}
				return string(name)
			}, custom.SetText)
			options.Append(namedField(tr("Model"), modelList))
		} else {
			options.Append(label(providerName(d.Provider), "strong"))
		}
		options.Append(namedField(tr("Model ID"), custom))
		options.Append(efforts)
		drawEffort()
		if d.Provider == "codex" {
			fast := check(tr("Fast mode"), d.Fast)
			fast.ConnectToggled(func() { d.Fast = fast.Active() })
			options.Append(fast)
		}
		if issue := w.models.Errors[d.Provider]; issue != "" || len(w.models.options(d.Provider)) == 0 {
			options.Append(paragraph(tr("No model list available. You can enter a model ID manually."), "dim-label"))
		}
	}
	if requireModel {
		form.Append(namedField(tr("Provider"), dropdown(available, d.Provider, providerName, func(p string) {
			if d.Provider != p {
				d.Provider = p
				d.Model = nil
				d.Effort = nil
				d.Fast = false
				draw()
			}
		})))
	} else {
		var browser *gtk.Box
		browser, update = w.modelBrowser(d, available, draw)
		form.Append(browser)
		form.SetVExpand(true)
	}
	form.Append(options)
	draw()
	return form
}

func (w *window) configureAgent() {
	e := w.active
	if e == nil || e.running {
		return
	}
	original := e.beginModelChoice()
	d := e.value
	win, b := dialog(w.win, tr("Session model"), 620, 520)
	b.Append(w.agentForm(&d, w.enabledProviders(d.Provider), false))
	info := paragraph("", "error")
	b.Append(info)
	save := func() {
		if !domain.ValidModel(d.Model) {
			info.SetText(tr("Invalid model ID."))
			return
		}
		w.changeAgent(win, e, original, d, func() {
			w.flush(e, false)
			win.Close()
		})
	}
	b.Append(row(6, button(tr("Refresh models"), func() { win.Close(); w.loadModels(true) }), space(), button(tr("Cancel"), win.Close), button(tr("Apply"), save, "suggested-action")))
	win.Present()
}

func (w *window) changeAgent(parent *gtk.Window, e *editor, original *domain.Draft, d domain.Draft, done func()) {
	apply := func() {
		if w.active != e || e.running || e.sending != nil || e.awaiting || w.sel != e.id {
			return
		}
		if !sameAgent(e.value, *original) {
			w.notice(tr("The model changed elsewhere. Reopen the model picker."))
			if parent != w.win {
				parent.Close()
			}
			return
		}
		e.modelChosen = true
		if e.value.Provider != d.Provider {
			e.mode = ""
			if dest := w.destination(e.id); dest.remote() {
				dest.Mode = ""
				w.setDestination(e.id, dest)
			}
		}
		d.Prompt, d.Attachments = e.value.Prompt, e.value.Attachments
		e.update(d)
		w.rememberModel(d)
		w.showEditor()
		w.scheduleSave(e)
		done()
	}
	if e.value.Provider != d.Provider && w.detail != nil && len(w.detail.Turns) > 0 {
		confirm(parent, tr("Switch provider?"), tr("The new provider will receive recent conversation context and start a new provider session. This resets provider permissions."), tr("Switch provider"), apply)
	} else {
		apply()
	}
}

// Only model choices belong in desktop settings. Keep prompts, attachments
// and session-specific permissions in the session.
func (w *window) rememberModel(d domain.Draft) {
	p := &w.prefs
	model, effort := textValue(d.Model), textValue(domain.StringValue(d.Effort))
	fast := d.Provider == "codex" && d.Fast
	if !domain.ValidProvider(d.Provider) || domain.ProviderDisabled(d.Provider) || !domain.ValidModel(d.Model) {
		return
	}
	if p.Provider == d.Provider && p.LastModel == model && p.LastEffort == effort && p.LastFast == fast {
		return
	}
	p.Provider, p.LastModel, p.LastEffort, p.LastFast = d.Provider, model, effort, fast
	if model != "" {
		chosen, _ := w.models.modelSelection(d)
		model = chosen.ID
		if p.RecentModels == nil {
			p.RecentModels = make(map[string][]string)
		}
		recent := slices.DeleteFunc(p.RecentModels[d.Provider], func(id string) bool { return id == model })
		p.RecentModels[d.Provider] = append([]string{model}, recent[:min(7, len(recent))]...)
	}
	w.savePrefs()
}

// Keep the picker's starting selection separate from its uncommitted input.
// Only local catalog defaults can advance this baseline during a choice.
func (e *editor) beginModelChoice() *domain.Draft {
	d := e.value
	e.modelBaseline = &domain.Draft{Provider: d.Provider, Model: d.Model, Effort: d.Effort, Fast: d.Fast}
	return e.modelBaseline
}

// A blank editor may be created before the first model catalog arrives.
func (w *window) refreshBlankEffort(e *editor) bool {
	if e.id != "" || e.modelChosen || e.sending != nil {
		return false
	}
	d := w.newSessionModel()
	if d.Provider != e.value.Provider || textValue(d.Model) != textValue(e.value.Model) || slices.Equal(d.Effort, e.value.Effort) {
		return false
	}
	if e.modelBaseline != nil && sameAgent(e.value, *e.modelBaseline) {
		e.modelBaseline.Effort = d.Effort
	}
	e.value.Effort, e.saved.Effort = d.Effort, d.Effort
	return true
}

func (w *window) newSessionModel() domain.Draft {
	p := w.prefs
	if list := w.enabledProviders(""); !slices.Contains(list, p.Provider) && len(list) > 0 {
		return domain.Draft{Provider: list[0]}
	}
	d := domain.Draft{Provider: p.Provider}
	if id := p.LastModel; id != "" {
		if !domain.ValidModel(&id) {
			return d
		}
		d.Model = &id
	}
	d.Fast = d.Provider == "codex" && p.LastFast
	d.Effort = w.models.modelEffort(d)
	if d.Provider != "agy" && d.Effort == nil && domain.ValidEffort(p.LastEffort) && slices.Contains(w.models.effortChoices(d), p.LastEffort) {
		d.Effort = effortValue(p.LastEffort)
	}
	return d
}

// Promote recent choices only in a picker. Up/down navigation needs a
// stable order even as each keystroke changes the selected model.
func (w *window) modelMenu(provider string, models []string) []string {
	recent := w.prefs.RecentModels[provider]
	if len(recent) == 0 {
		return models
	}
	models = slices.Clone(models)
	rank := func(id string) int {
		if i := slices.Index(recent, id); i >= 0 {
			return i
		}
		return len(recent)
	}
	slices.SortStableFunc(models[1:], func(a, b string) int { return rank(a) - rank(b) })
	return models
}

func (models *catalog) modelEffort(d domain.Draft) []byte {
	m, _ := models.modelSelection(d)
	if domain.ValidEffort(m.DefaultEffort) && slices.Contains(m.Efforts, m.DefaultEffort) {
		return effortValue(m.DefaultEffort)
	}
	return nil
}

func (models *catalog) effortChoices(d domain.Draft) []string {
	m, _ := models.modelSelection(d)
	if d.Provider == "agy" && m.variants[""] == "" {
		return m.Efforts
	}
	values := []string{""}
	for _, effort := range m.Efforts {
		if domain.ValidEffort(effort) {
			values = append(values, effort)
		}
	}
	if d.Provider != "agy" && m.Efforts == nil && m.Label == "" {
		values = append(values, effortLevels...)
	}
	if key := textValue(domain.StringValue(d.Effort)); !slices.Contains(values, key) {
		values = append(values, key)
	}
	return values
}

func (w *window) choosePermission() {
	e := w.active
	if e == nil || e.running || e.busy {
		return
	}
	win, b := dialog(w.win, tr("Session permissions"), 460, -1)
	modes := permissionModes(e.value.Provider, false)
	mode := e.mode
	if w.detail != nil {
		mode = w.detail.PermissionMode
	}
	dest := w.destination(e.id)
	if dest.remote() {
		modes = peerModes[e.value.Provider]
		mode = dest.permission(e.value.Provider)
	}
	if mode == "" {
		modes = append([]string{""}, modes...)
	} else if !slices.Contains(modes, mode) {
		modes = append(modes, mode)
	}
	b.Append(namedField(providerName(e.value.Provider), dropdown(modes, mode, func(k string) string {
		if k == "" {
			return tr("Provider default")
		}
		return modeName(k)
	}, func(k string) { mode = k })))
	if dest.remote() {
		b.Append(paragraph(tr("The project must allow remote execution. Inherit uses the provider settings on the other computer."), "dim-label"))
	} else {
		b.Append(paragraph(tr("These permissions apply to subsequent runs in this session."), "dim-label"))
	}
	apply := func() {
		win.Close()
		if e != w.active || e.running || w.destination(e.id) != dest {
			return
		}
		if dest.remote() {
			dest.Mode = mode
			w.setDestination(e.id, dest)
			w.showEditor()
			return
		}
		if e.id == "" {
			e.mode = mode
			w.showEditor()
			return
		}
		if mode != "" {
			w.mutate("threads.setPermissionMode", params{"id": e.id, "permissionMode": mode}, nil)
		}
	}
	b.Append(row(6, space(), button(tr("Cancel"), win.Close), button(tr("Apply"), func() {
		if domain.DangerousPermissionMode(mode) {
			confirm(win, tr("Allow unrestricted execution?"), fmt.Sprintf(tr("%s can bypass approvals or sandbox restrictions. Only continue in a trusted workspace."), providerName(e.value.Provider)), tr("Allow"), apply)
		} else {
			apply()
		}
	}, "suggested-action")))
	win.Present()
}
