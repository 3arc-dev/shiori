package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

func (w *window) projectDialog(p domain.Project) {
	if !w.ready {
		return
	}
	title, method := "New project", "projects.add"
	if p.ID != "" {
		title, method = "Edit project", "projects.update"
	}
	win, b := dialog(w.win, title, 540, -1)
	name := field(p.Name, "Project name")
	path := field(p.Cwd, "Absolute working directory")
	b.Append(namedField("Name", name))
	setPath := func(dir string) {
		path.SetText(dir)
		if name.Text() == "" {
			name.SetText(filepath.Base(dir))
		}
	}
	b.Append(namedField("Directory", row(6, path, icon("folder-open", "Choose a directory", func() { chooseFile(win, true, setPath) }))))
	dirs := ""
	if p.AdditionalDirs != nil {
		dirs = strings.Join(*p.AdditionalDirs, "\n")
	}
	text, area := textArea(dirs, 95)
	area.SetHasFrame(true)
	b.Append(row(6, line("Additional directories  ·  one per line", "dim-label"), icon("list-add", "Add directory", func() {
		chooseFile(win, true, func(dir string) {
			content := body(text)
			if content != "" {
				content += "\n"
			}
			text.Buffer().SetText(content + dir)
		})
	})))
	b.Append(area)
	errText := paragraph("", "error")
	b.Append(errText)
	var save *gtk.Button
	save = button("Save", func() {
		p.Name = strings.TrimSpace(name.Text())
		p.Cwd = path.Text()
		if !filepath.IsAbs(p.Cwd) {
			errText.SetText("Choose an absolute directory.")
			return
		}
		dirs := []string{}
		for raw := range strings.SplitSeq(body(text), "\n") {
			if d := strings.TrimSpace(raw); d != "" {
				dirs = append(dirs, d)
			}
		}
		p.AdditionalDirs = &dirs
		save.SetSensitive(false)
		var result mutation
		w.rpc(method, p, &result, func(err error) {
			save.SetSensitive(true)
			if err != nil {
				errText.SetText(err.Error())
				return
			}
			win.Close()
			if p.ID == "" && w.sel == "" && w.active != nil && !w.active.busy && !w.active.dirty() {
				w.active.project, w.active.cwd = result.ID, p.Cwd
			}
			w.refresh()
		})
	}, "suggested-action")
	footer := row(6)
	if p.ID != "" {
		footer.Append(button("Remove…", func() {
			confirm(win, "Remove project?", "Keep the directory and all sessions. Remove the project from Shiori.", "Remove", func() {
				win.Close()
				w.mutate("projects.remove", params{"id": p.ID}, nil)
			})
		}))
	}
	footer.Append(space())
	footer.Append(button("Cancel", win.Close))
	footer.Append(save)
	b.Append(footer)
	win.SetDefaultWidget(save)
	win.Present()
}

func (w *window) settings() { w.openSettings("Display") }

func (w *window) openSettings(sectionName string) {
	win, b := dialog(w.win, "Shiori Settings", 800, 560)
	margin(&b.Widget, 0, 0)
	stack := gtk.NewStack()
	side := gtk.NewStackSidebar()
	side.SetStack(stack)
	side.SetSizeRequest(176, -1)
	b.Append(row(0, side, gtk.NewSeparator(gtk.OrientationVertical), stack))
	type section struct {
		name  string
		build func(*gtk.Window, *gtk.Box)
	}
	var leavePeer func()
	closePeer := func() {
		if leavePeer != nil {
			leavePeer()
			leavePeer = nil
		}
	}
	sections := []section{
		{"Display", w.displaySettings},
		{"Provider CLIs", w.providerSettings},
		{"AI quotas", w.quotaSettings},
		{"Permissions", w.permissionSettings},
		{"Auto-approval", w.approvalSettings},
		{"Computers", func(win *gtk.Window, panel *gtk.Box) { leavePeer = w.peerSettings(win, panel, false) }},
		{"iPhone", func(win *gtk.Window, panel *gtk.Box) { leavePeer = w.peerSettings(win, panel, true) }},
		{"About", w.about},
	}
	panels := map[string]*gtk.Box{}
	for _, s := range sections {
		panel := column(14)
		margin(&panel.Widget, 24, 24)
		stack.AddTitled(scroller(panel), s.name, s.name)
		panels[s.name] = panel
	}
	show := func() {
		closePeer()
		name := stack.VisibleChildName()
		panel := panels[name]
		if panel == nil || panel.FirstChild() != nil {
			return
		}
		panel.Append(label(name, "title-2"))
		for _, s := range sections {
			if name == s.name {
				s.build(win, panel)
			}
		}
	}
	stack.SetVisibleChildName(sectionName)
	stack.NotifyProperty("visible-child-name", show)
	win.ConnectHide(func() {
		closePeer()
		w.quotaPanel = nil
	})
	show()
	win.Present()
}

func (w *window) displaySettings(win *gtk.Window, b *gtk.Box) {
	notifications := check("Notify me about approvals, replies, errors and drafts", w.prefs.Notify)
	notifications.ConnectToggled(func() { w.prefs.Notify = notifications.Active(); w.savePrefs() })
	b.Append(notifications)
	b.Append(namedField("Session prefix", dropdown(strings.Split("abcdefghijklmnopqrstuvwxyz", ""), w.prefs.Prefix, func(x string) string { return "Ctrl+" + strings.ToUpper(x) }, func(x string) { w.prefs.Prefix = x; w.savePrefs(); w.renderHeader() })))
	b.Append(paragraph("After the prefix, press Space to search, N for a new session, Shift+N for a project, B or F for navigation, or U for the next unread session.", "dim-label"))
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label("Color themes", "heading"))
	themes := column(6)
	b.Append(themes)
	draw := func() {
		clear(themes)
		add := func(title string, dest *string, variant string) {
			names := map[string]string{"": "Follow desktop"}
			var ids []string
			if variant == "" {
				ids = append(ids, "")
			}
			for _, t := range append(slices.Clip(w.themes), w.prefs.Custom...) {
				if variant != "" && t.Variant != "" && t.Variant != variant {
					continue
				}
				if _, ok := names[t.ID]; ok {
					continue
				}
				ids = append(ids, t.ID)
				names[t.ID] = t.Name
			}
			themes.Append(namedField(title, dropdown(ids, *dest, func(id string) string { return names[id] }, func(id string) {
				*dest = id
				w.applyStyle()
				w.savePrefs()
			})))
		}
		add("Fixed theme", &w.prefs.Fixed, "")
		add("Light", &w.prefs.Light, "light")
		add("Dark", &w.prefs.Dark, "dark")
	}
	draw()
	status := paragraph("", "error")
	b.Append(row(8, button("Load Base16 YAML…", func() {
		chooseFile(win, false, func(path string) {
			name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			data, err := os.ReadFile(path)
			if err != nil {
				status.SetText(err.Error())
				return
			}
			t, err := parseTheme(name, data)
			if err != nil {
				status.SetText(err.Error())
				return
			}
			w.prefs.Custom = slices.DeleteFunc(w.prefs.Custom, func(v theme) bool { return v.ID == t.ID })
			w.prefs.Custom = append(w.prefs.Custom, t)
			w.prefs.Fixed = t.ID
			w.applyStyle()
			w.savePrefs()
			draw()
			status.SetText("")
		})
	}), button("Reset themes", func() {
		w.prefs.Fixed = ""
		w.prefs.Light = "dayfox"
		w.prefs.Dark = "nightfox"
		w.savePrefs()
		w.applyStyle()
		draw()
	})))
	b.Append(status)
}

func (w *window) providerSettings(_ *gtk.Window, b *gtk.Box) {
	b.Append(paragraph("Choose the providers available for new sessions and handoffs. Existing sessions keep their provider.", "dim-label"))
	checks := map[string]*gtk.CheckButton{}
	info := map[string]*gtk.Label{}
	for _, p := range providers {
		disabled := domain.ProviderDisabled(p)
		c := check(providerName(p), !w.prefs.HiddenProviders[p])
		c.SetSensitive(!disabled)
		checks[p] = c
		status := line("Checking…", "dim-label")
		info[p] = status
		b.Append(column(3, c, status))
	}
	result := paragraph("")
	refresh := func() {
		var report provider.DiagnosticReport
		w.rpc("providers.diagnostics", nil, &report, func(err error) {
			if err != nil {
				result.SetText(err.Error())
				return
			}
			for _, d := range report.Providers {
				status := d.Error
				if d.Available {
					status = d.Version + "  ·  " + d.Path
				}
				if domain.ProviderDisabled(d.Provider) {
					status = "Disabled by SHIORI_DISABLED_PROVIDERS"
				}
				if l := info[d.Provider]; l != nil {
					l.SetText(status)
					l.SetTooltipText(status)
				}
			}
		})
	}
	refresh()
	save := func() {
		hidden := map[string]bool{}
		available := false
		for id, c := range checks {
			if !c.Active() {
				hidden[id] = true
			} else if !domain.ProviderDisabled(id) {
				available = true
			}
		}
		if !available {
			result.SetText("Select at least one provider.")
			return
		}
		w.prefs.HiddenProviders = hidden
		w.savePrefs()
		result.SetText("Provider selection saved.")
	}
	b.Append(row(6, button("Check again", refresh), button("Refresh models", func() { w.loadModels(true) }), space(), button("Save", save, "suggested-action")))
	b.Append(result)
	if w.issues != "" {
		b.Append(paragraph(w.issues, "dim-label"))
	}
}

func (w *window) permissionSettings(win *gtk.Window, b *gtk.Box) {
	b.Append(paragraph("Default permission modes for new sessions. Existing sessions keep their current permissions.", "dim-label"))
	var current struct{ Modes map[string]string }
	w.rpc("defaultPermissionModes.get", nil, &current, func(err error) {
		if err != nil {
			b.Append(paragraph(err.Error(), "error"))
			return
		}
		modes := maps.Clone(current.Modes)
		if modes == nil {
			modes = map[string]string{}
		}
		for _, p := range providers {
			value := modes[p]
			if value == "" {
				value = domain.DefaultPermissionMode(p)
			}
			b.Append(namedField(providerName(p), dropdown(permissionModes(p, true), value, modeName, func(m string) { modes[p] = m })))
		}
		status := paragraph("")
		b.Append(row(6, status, button("Save defaults", func() {
			apply := func() {
				w.rpc("defaultPermissionModes.set", params{"modes": maps.Clone(modes)}, nil, func(err error) {
					if err != nil {
						status.SetText(err.Error())
					} else {
						status.SetText("Defaults saved.")
						current.Modes = maps.Clone(modes)
					}
				})
			}
			for provider, mode := range modes {
				if mode != current.Modes[provider] && domain.DangerousPermissionMode(mode) {
					confirm(win, "Allow unrestricted defaults?", "These defaults can bypass sandbox restrictions or approvals for new sessions. Use them only in trusted workspaces.", "Save defaults", apply)
					return
				}
			}
			apply()
		}, "suggested-action")))
	})
}

func (w *window) quotaSettings(_ *gtk.Window, b *gtk.Box) {
	b.Append(paragraph("Hidden quotas are still refreshed and checked before sending. The last available values stay visible during a refresh.", "dim-label"))
	choices := row(8)
	for _, tool := range []string{"codex", "agy", "opencode", "grokbot"} {
		name := map[string]string{"codex": "Codex", "agy": "Antigravity", "opencode": "OpenCode Go", "grokbot": "Grok Build"}[tool]
		c := check(name, !w.prefs.HiddenQuotas[tool])
		c.ConnectToggled(func() { w.prefs.HiddenQuotas[tool] = !c.Active(); w.savePrefs(); w.renderQuota() })
		choices.Append(c)
	}
	b.Append(choices)
	w.quotaPanel = column(10)
	b.Append(w.quotaPanel)
	w.renderQuota()
	b.Append(button("Refresh quotas", func() { w.loadQuota(true); w.renderQuota() }))
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label("OpenCode Go quota key", "heading"))
	key := gtk.NewPasswordEntry()
	key.SetHExpand(true)
	result := paragraph("Use the OpenCode CLI login or store an API key in local config.", "dim-label")
	update := func(value string) {
		w.rpc("opencodeGo.key.set", params{"apiKey": value}, nil, func(err error) {
			if err != nil {
				result.SetText(err.Error())
				return
			}
			key.SetText("")
			result.SetText("Quota key updated.")
		})
	}
	b.Append(result)
	b.Append(row(6, key, button("Save", func() {
		if key.Text() != "" {
			update(key.Text())
		}
	}), button("Clear", func() { update("") })))
}

func (w *window) renderQuota() {
	panel := w.quotaPanel
	if panel == nil {
		return
	}
	clear(panel)
	if w.quotaLoading {
		panel.Append(label("Refreshing…", "dim-label"))
	} else if w.quotaError != "" {
		panel.Append(paragraph(w.quotaError, "error"))
	}
	for _, q := range w.quota {
		if w.prefs.HiddenQuotas[q.Tool] {
			continue
		}
		value := q.Note
		if q.Remaining != nil {
			value = fmt.Sprintf("%.1f%% left", *q.Remaining)
		}
		panel.Append(row(12, line(q.Tool+"  ·  "+q.Window), label(value, "heading")))
		if q.Remaining != nil {
			p := gtk.NewProgressBar()
			p.SetFraction(min(1, max(0, *q.Remaining/100)))
			panel.Append(p)
		}
		if reset, err := time.Parse(time.RFC3339, q.Reset); err == nil {
			panel.Append(label("Resets "+reset.Local().Format("Jan 2, 15:04"), "dim-label"))
		}
	}
	if panel.FirstChild() == nil {
		panel.Append(label("No visible quotas", "dim-label"))
	}
}

func (w *window) about(_ *gtk.Window, b *gtk.Box) {
	b.Append(label("Shiori for Linux", "heading"))
	var report struct {
		Version, StateRoot, MachineID string
		Sessions, OtherSessions       int
	}
	w.rpc("app.status", nil, &report, func(err error) {
		if err != nil {
			b.Append(paragraph(err.Error()))
			return
		}
		b.Append(paragraph(fmt.Sprintf("Core %s\n%d sessions, %d on other machines\n\nState directory\n%s\n\nMachine ID\n%s", report.Version, report.Sessions, report.OtherSessions, report.StateRoot, report.MachineID)))
	})
}
