package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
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
		w.models = models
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
func (w *window) currentQuota(d domain.Draft, now time.Time) (string, quotaRow) {
	tool, prefix, model := d.Provider, "", strings.ToLower(textValue(d.Model))
	switch tool {
	case "codex":
	case "cursor":
		tool = "grokbot"
	case "pi":
		if !strings.HasPrefix(model, "opencode-go/") {
			return "", quotaRow{}
		}
		tool = "opencode"
	case "agy":
		switch {
		case strings.HasPrefix(model, "gemini-"):
			prefix = "gemini-"
		case strings.HasPrefix(model, "claude-"), strings.HasPrefix(model, "gpt-"):
			prefix = "3p-"
		default:
			return tool, quotaRow{}
		}
	default:
		return "", quotaRow{}
	}
	var chosen, fallback quotaRow
	for _, q := range w.quota[tool].rows {
		if !strings.HasPrefix(q.Window, prefix) {
			continue
		}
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

func (w *window) modelChoices(d domain.Draft, defaultModel string) ([]string, map[string]string) {
	ids := []string{""}
	names := map[string]string{"": defaultModel}
	for _, m := range w.models.options(d.Provider) {
		if _, ok := names[m.ID]; ok {
			continue
		}
		ids = append(ids, m.ID)
		names[m.ID] = m.Label
		if m.Label == "" {
			names[m.ID] = m.ID
		}
	}
	if current := textValue(d.Model); !slices.Contains(ids, current) {
		ids = append(ids, current)
		names[current] = current
	}
	return ids, names
}

func (w *window) agentForm(d *domain.Draft, available []string, requireModel bool) *gtk.Box {
	form := column(10)
	options := column(10)
	draw := func() {
		clear(options)
		defaultModel, placeholder := tr("Provider default"), tr("Optional model ID")
		if requireModel {
			defaultModel, placeholder = tr("Choose a model"), tr("Required model ID")
		}
		ids, names := w.modelChoices(*d, defaultModel)
		ids = w.modelMenu(d.Provider, ids)
		custom := field(textValue(d.Model), placeholder)
		efforts := row(4)
		drawEffort := func() {
			clear(efforts)
			values := w.effortChoices(*d)
			key := textValue(domain.StringValue(d.Effort))
			efforts.SetVisible(len(values) > 1)
			efforts.Append(namedField(tr("Effort"), dropdown(values, key, func(v string) string {
				if v == "" {
					return tr("Default")
				}
				return v
			}, func(v string) { d.Effort = effortValue(v) })))
		}
		custom.ConnectChanged(func() {
			id := strings.TrimSpace(custom.Text())
			if id == textValue(d.Model) {
				return
			}
			d.Model = nil
			if id != "" {
				d.Model = &id
			}
			d.Effort = w.modelEffort(*d)
			drawEffort()
		})
		current := textValue(d.Model)
		modelList := dropdown(ids, current, func(id string) string {
			name := []rune(names[id])
			if len(name) > 42 {
				return string(name[:40]) + "…"
			}
			return string(name)
		}, custom.SetText)
		options.Append(namedField(tr("Model"), modelList))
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
	form.Append(namedField(tr("Provider"), dropdown(available, d.Provider, providerName, func(p string) {
		if d.Provider != p {
			d.Provider = p
			d.Model = nil
			d.Effort = nil
			d.Fast = false
			draw()
		}
	})))
	form.Append(options)
	draw()
	return form
}

func (w *window) configureAgent() {
	e := w.active
	if e == nil || e.running {
		return
	}
	d := e.value
	win, b := dialog(w.win, tr("Session model"), 510, -1)
	b.Append(w.agentForm(&d, w.enabledProviders(d.Provider), false))
	info := paragraph("", "error")
	b.Append(info)
	save := func() {
		if !domain.ValidModel(d.Model) {
			info.SetText(tr("Invalid model ID."))
			return
		}
		w.changeAgent(win, e, d, func() {
			w.flush(e, false)
			win.Close()
		})
	}
	b.Append(row(6, button(tr("Refresh models"), func() { win.Close(); w.loadModels(true) }), space(), button(tr("Cancel"), win.Close), button(tr("Apply"), save, "suggested-action")))
	win.Present()
}

func (w *window) changeAgent(parent *gtk.Window, e *editor, d domain.Draft, done func()) {
	apply := func() {
		if w.active != e || e.running || e.sending != nil || e.awaiting || w.sel != e.id {
			return
		}
		if e.value.Provider != d.Provider {
			e.mode = ""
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
		if p.RecentModels == nil {
			p.RecentModels = make(map[string][]string)
		}
		recent := slices.DeleteFunc(p.RecentModels[d.Provider], func(id string) bool { return id == model })
		p.RecentModels[d.Provider] = append([]string{model}, recent[:min(7, len(recent))]...)
	}
	w.savePrefs()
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
	d.Effort = w.modelEffort(d)
	if d.Effort == nil && domain.ValidEffort(p.LastEffort) && slices.Contains(w.effortChoices(d), p.LastEffort) {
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

func (w *window) modelEffort(d domain.Draft) []byte {
	for _, m := range w.models.options(d.Provider) {
		if m.ID == textValue(d.Model) && domain.ValidEffort(m.DefaultEffort) && slices.Contains(m.Efforts, m.DefaultEffort) {
			return effortValue(m.DefaultEffort)
		}
	}
	return nil
}

func (w *window) effortChoices(d domain.Draft) []string {
	values := []string{""}
	for _, m := range w.models.options(d.Provider) {
		if m.ID == textValue(d.Model) {
			for _, effort := range m.Efforts {
				if domain.ValidEffort(effort) {
					values = append(values, effort)
				}
			}
			break
		}
	}
	if len(values) == 1 && d.Provider != "agy" {
		values = append(values, "off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent")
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
	b.Append(paragraph(tr("These permissions apply to subsequent runs in this session."), "dim-label"))
	apply := func() {
		win.Close()
		if e != w.active || e.running {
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
