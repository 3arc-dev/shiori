package main

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

func (w *window) projectDialog(p domain.Project) {
	if !w.ready {
		return
	}
	title, method := tr("New project"), "projects.add"
	if p.ID != "" {
		title, method = tr("Edit project"), "projects.update"
	}
	win, b := dialog(w.win, title, 540, -1)
	name := field(p.Name, tr("Project name"))
	path := field(p.Cwd, tr("Absolute working directory"))
	b.Append(namedField(tr("Name"), name))
	setPath := func(dir string) {
		path.SetText(dir)
		if name.Text() == "" {
			name.SetText(filepath.Base(dir))
		}
	}
	b.Append(namedField(tr("Directory"), row(6, path, icon("folder-open", tr("Choose a directory"), func() { chooseFile(win, true, setPath) }))))
	dirs := ""
	if p.AdditionalDirs != nil {
		dirs = strings.Join(*p.AdditionalDirs, "\n")
	}
	text, area := textArea(dirs, 95)
	area.SetHasFrame(true)
	b.Append(row(6, line(tr("Additional directories  ·  one per line"), "dim-label"), icon("list-add", tr("Add directory"), func() {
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
	save = button(tr("Save"), func() {
		p.Name = strings.TrimSpace(name.Text())
		p.Cwd = path.Text()
		if !filepath.IsAbs(p.Cwd) {
			errText.SetText(tr("Choose an absolute directory."))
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
				errText.SetText(errorText(err))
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
		footer.Append(button(tr("Remove…"), func() {
			confirm(win, tr("Remove project?"), tr("Keep the directory and all sessions. Remove the project from Shiori."), tr("Remove"), func() {
				win.Close()
				w.mutate("projects.remove", params{"id": p.ID}, nil)
			})
		}))
	}
	footer.Append(space())
	footer.Append(button(tr("Cancel"), win.Close))
	footer.Append(save)
	b.Append(footer)
	win.SetDefaultWidget(save)
	win.Present()
}

func (w *window) settings() { w.openSettings("Display") }

func (w *window) openSettings(sectionName string) {
	win, b := dialog(w.win, tr("Shiori Settings"), 800, 560)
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
		{"Auto-archive", w.archiveSettings},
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
		var page gtk.Widgetter = panel
		if s.name != "Display" {
			page = scroller(panel)
		}
		stack.AddTitled(page, s.name, tr(s.name))
		panels[s.name] = panel
	}
	show := func() {
		closePeer()
		name := stack.VisibleChildName()
		panel := panels[name]
		if panel == nil || panel.FirstChild() != nil {
			return
		}
		panel.Append(label(tr(name), "title-2"))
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

func (w *window) saveSettings(next preferences, result *gtk.Label) bool {
	if err := next.write(); err != nil {
		result.SetText(tr("Could not save desktop settings. ") + errorText(err))
		return false
	}
	w.prefs = next
	result.SetText(tr("Saved."))
	return true
}

func (w *window) displaySettings(win *gtk.Window, panel *gtk.Box) {
	draft := w.prefs.displayPreferences
	b := column(14)
	panel.Append(scroller(b))
	result := paragraph("")
	save := button(tr("Save"), func() {
		next := w.prefs
		next.displayPreferences = draft
		if !w.saveSettings(next, result) {
			return
		}
		w.applyStyle()
		w.renderHeader()
		if useJapanese(draft.Language, glib.GetLanguageNames()) != japanese {
			result.SetText(tr("Saved. Restart Shiori to apply the new language."))
		}
	}, "suggested-action")
	panel.Append(row(8, result, save))
	changed := func() { result.SetText(tr("Unsaved changes")) }

	b.Append(namedField(tr("Language"), dropdown([]string{"system", "ja", "en"}, draft.Language, func(v string) string {
		switch v {
		case "ja":
			return "日本語"
		case "en":
			return "English"
		default:
			return tr("System")
		}
	}, func(v string) {
		draft.Language = v
		changed()
	})))
	b.Append(paragraph(tr("Save and restart Shiori to change the display language.")))
	size := gtk.NewSpinButtonWithRange(minFontSize, maxFontSize, 1)
	size.SetValue(float64(draft.FontSize))
	size.ConnectValueChanged(func() {
		draft.FontSize = fontSize(size.ValueAsInt())
		changed()
	})
	b.Append(namedField(tr("Font size"), row(6, size, label("pt"), label(tr("Sample text"), "message"))))
	notifications := column(5, label(tr("Desktop notifications"), "heading"))
	addNotification := func(title string, enabled *bool) {
		c := check(title, *enabled)
		c.ConnectToggled(func() { *enabled = c.Active(); changed() })
		notifications.Append(c)
	}
	addNotification(tr("Notify when approval is required"), &draft.NotifyPermission)
	addNotification(tr("Notify when tasks complete or fail"), &draft.NotifyCompletion)
	addNotification(tr("Notify about new drafts"), &draft.NotifyDraft)
	b.Append(notifications)
	b.Append(namedField(tr("Session prefix"), dropdown(strings.Split("abcdefghijklmnopqrstuvwxyz", ""), draft.Prefix, func(x string) string { return "Ctrl+" + strings.ToUpper(x) }, func(x string) { draft.Prefix = x; changed() })))
	b.Append(paragraph(tr("After the prefix, press Space to search, N for a new session, Shift+N for a project, B or F for navigation, or U for the next unread session."), "dim-label"))
	b.Append(paragraph(tr("Ctrl+Q quits Shiori unless you choose it as the session prefix."), "dim-label"))
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label(tr("Color themes"), "heading"))
	themes := column(6)
	b.Append(themes)
	draw := func() {
		clear(themes)
		add := func(title string, dest *string, variant string) {
			names := map[string]string{"": tr("Follow desktop")}
			var ids []string
			if variant == "" {
				ids = append(ids, "")
			}
			for _, t := range append(slices.Clip(w.themes), draft.Custom...) {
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
				changed()
			})))
		}
		add(tr("Fixed theme"), &draft.Fixed, "")
		add(tr("Light"), &draft.Light, "light")
		add(tr("Dark"), &draft.Dark, "dark")
	}
	draw()
	status := paragraph("", "error")
	b.Append(row(8, button(tr("Load Base16 YAML…"), func() {
		chooseFile(win, false, func(path string) {
			name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			data, err := os.ReadFile(path)
			if err != nil {
				status.SetText(errorText(err))
				return
			}
			t, err := parseTheme(name, data)
			if err != nil {
				status.SetText(errorText(err))
				return
			}
			draft.Custom = slices.DeleteFunc(slices.Clone(draft.Custom), func(v theme) bool { return v.ID == t.ID })
			draft.Custom = append(draft.Custom, t)
			draft.Fixed = t.ID
			changed()
			draw()
			status.SetText("")
		})
	}), button(tr("Reset themes"), func() {
		draft.Fixed = ""
		draft.Light = "dayfox"
		draft.Dark = "nightfox"
		changed()
		draw()
	})))
	b.Append(status)
}

func archivePreferences(root string) (keep, hours int, err error) {
	data, err := os.ReadFile(filepath.Join(root, "local", "auto-archive.json"))
	if errors.Is(err, os.ErrNotExist) {
		return state.AutoArchiveKeep, int(state.AutoArchiveHours / time.Hour), nil
	}
	if err != nil {
		return 0, 0, err
	}
	var values map[string]int
	if !jsontext.Value(data).IsValid() || json.Unmarshal(data, &values) != nil || len(values) != 2 ||
		values["keep"] < 1 || values["keep"] > 1000 || values["hours"] < 1 || values["hours"] > 8760 {
		return 0, 0, errors.New(tr("Check local/auto-archive.json and reopen Settings."))
	}
	return values["keep"], values["hours"], nil
}

func saveArchivePreferences(root string, keep, hours int) error {
	if keep < 1 || keep > 1000 || hours < 1 || hours > 8760 {
		return errors.New(tr("Choose 1–1,000 sessions and 1–8,760 hours."))
	}
	store, err := state.Open(root)
	if err != nil {
		return err
	}
	return store.SaveAutoArchivePreferences(map[string]json.RawMessage{
		"keep": json.RawMessage(strconv.Itoa(keep)), "hours": json.RawMessage(strconv.Itoa(hours)),
	})
}

func (w *window) archiveSettings(_ *gtk.Window, b *gtk.Box) {
	root, err := state.DefaultRoot()
	if err != nil {
		b.Append(paragraph(errorText(err), "error"))
		return
	}
	count, age, err := archivePreferences(root)
	if err != nil {
		b.Append(paragraph(errorText(err), "error"))
		return
	}
	b.Append(paragraph(tr("Keep the newest eligible sessions in each working directory. Older sessions must also be inactive for the minimum time. Pinned, running, queued, archived and read-only sessions are excluded.")))
	keep := gtk.NewSpinButtonWithRange(1, 1000, 1)
	hours := gtk.NewSpinButtonWithRange(1, 8760, 1)
	keep.SetValue(float64(count))
	hours.SetValue(float64(age))
	b.Append(namedField(tr("Sessions to keep"), keep))
	b.Append(namedField(tr("Inactive hours"), hours))
	b.Append(paragraph(tr("Applies at the next startup or hourly check. Lower limits can archive existing sessions sooner. By default, eligible archives are permanently deleted after 30 days."), "dim-label"))
	status := paragraph("")
	changed := func() { status.SetText(tr("Unsaved changes")) }
	keep.ConnectValueChanged(changed)
	hours.ConnectValueChanged(changed)
	b.Append(row(8, status, button(tr("Save"), func() {
		k, h := keep.ValueAsInt(), hours.ValueAsInt()
		b.SetSensitive(false)
		status.SetText(tr("Saving…"))
		go func() {
			err := saveArchivePreferences(root, k, h)
			glib.IdleAdd(func() {
				b.SetSensitive(true)
				if err != nil {
					status.SetText(errorText(err))
				} else {
					status.SetText(tr("Saved."))
				}
			})
		}()
	}, "suggested-action")))
}

// Keep unknown providers and entries edited by another client since the form opened.
func providerPaths(root string) (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(root, "local", "provider-paths.json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var paths map[string]string
	if !jsontext.Value(data).IsValid() || json.Unmarshal(data, &paths) != nil || paths == nil {
		return nil, errors.New(tr("Check local/provider-paths.json and reopen Settings."))
	}
	return paths, nil
}

func saveProviderPaths(root string, edits map[string]string) error {
	paths, err := providerPaths(root)
	if err != nil {
		return err
	}
	for name, path := range edits {
		if path == "" {
			delete(paths, name)
			continue
		}
		if !filepath.IsAbs(path) || !provider.IsExecutable(path) {
			return fmt.Errorf(tr("%s needs an absolute path to an executable file."), providerName(name))
		}
		if name == "agy" && provider.IsAgyEditor(path) {
			return provider.ErrAgyEditor
		}
		paths[name] = path
	}
	return saveJSON(filepath.Join(root, "local", "provider-paths.json"), paths)
}

func (w *window) providerSettings(win *gtk.Window, b *gtk.Box) {
	b.Append(paragraph(tr("Choose the providers available for new sessions and handoffs. Existing sessions keep their provider."), "dim-label"))
	checks := map[string]*gtk.CheckButton{}
	info, details := map[string]*gtk.Label{}, map[string]*gtk.Label{}
	result := paragraph("")
	for _, p := range providers {
		c := check(providerName(p), !w.prefs.HiddenProviders[p])
		c.SetSensitive(!domain.ProviderDisabled(p))
		c.ConnectToggled(func() { result.SetText(tr("Unsaved changes")) })
		checks[p] = c
		info[p] = line(tr("Checking…"), "dim-label")
		details[p] = paragraph("", "monospace")
		exp := gtk.NewExpander(tr("Executable path"))
		exp.SetChild(details[p])
		b.Append(column(3, row(10, c, info[p]), exp))
	}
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
			result.SetText(tr("Select at least one provider."))
			return
		}
		next := w.prefs
		next.HiddenProviders = hidden
		w.saveSettings(next, result)
	}
	status := paragraph("")
	form := column(8)
	var refresh, savePaths *gtk.Button
	checkPaths := func() {
		refresh.SetSensitive(false)
		savePaths.SetSensitive(false)
		var report provider.DiagnosticReport
		w.rpc("providers.diagnostics", nil, &report, func(err error) {
			refresh.SetSensitive(true)
			savePaths.SetSensitive(true)
			if err != nil {
				status.SetText(errorText(err))
				return
			}
			status.SetText(report.PathsError)
			for _, d := range report.Providers {
				text := problemText(d.Error)
				if d.Available {
					text = d.Version
				}
				if domain.ProviderDisabled(d.Provider) {
					text = tr("Disabled by SHIORI_DISABLED_PROVIDERS")
				}
				if l := info[d.Provider]; l != nil {
					l.SetText(text)
					l.SetTooltipText(text)
					path := d.Path
					if d.ResolvedPath != "" && d.ResolvedPath != path {
						path += "\n→ " + d.ResolvedPath
					}
					details[d.Provider].SetText(path)
				}
			}
		})
	}
	refresh = button(tr("Check again"), checkPaths)
	b.Append(row(6, refresh, button(tr("Refresh models"), func() { w.loadModels(true) }), space(), button(tr("Save"), save, "suggested-action")))
	b.Append(result)
	if w.issues != "" {
		b.Append(paragraph(w.issues, "dim-label"))
	}
	b.Append(status)
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label(tr("Provider executables"), "heading"))
	b.Append(paragraph(tr("Use a trusted executable's absolute path without quotes or arguments. Saving runs --version. Clear a field to restore automatic lookup. Running processes keep their executable."), "dim-label"))
	b.Append(form)
	root, err := state.DefaultRoot()
	if err != nil {
		form.Append(paragraph(errorText(err), "error"))
		return
	}
	saved, err := providerPaths(root)
	if err != nil {
		form.Append(paragraph(errorText(err), "error"))
		return
	}
	entries := map[string]*gtk.Entry{}
	message := paragraph("")
	for _, p := range providers {
		e := field(saved[p], tr("Automatic"))
		e.ConnectChanged(func() { message.SetText(tr("Unsaved changes")) })
		entries[p] = e
		form.Append(namedField(providerName(p), row(5, e, icon("folder-open", tr("Choose executable"), func() {
			chooseFile(win, false, e.SetText)
		}))))
	}
	savePaths = button(tr("Save"), func() {
		edits := map[string]string{}
		for p, e := range entries {
			if e.Text() != saved[p] {
				edits[p] = e.Text()
			}
		}
		if err := saveProviderPaths(root, edits); err != nil {
			message.SetText(errorText(err))
			return
		}
		maps.Copy(saved, edits)
		message.SetText(tr("Saved."))
		checkPaths()
		w.loadModels(true)
	}, "suggested-action")
	form.Append(row(8, message, savePaths))
	checkPaths()
}

func (w *window) permissionSettings(win *gtk.Window, b *gtk.Box) {
	b.Append(paragraph(tr("Default permission modes for new sessions. Existing sessions keep their current permissions."), "dim-label"))
	var current struct{ Modes map[string]string }
	w.rpc("defaultPermissionModes.get", nil, &current, func(err error) {
		if err != nil {
			b.Append(paragraph(errorText(err), "error"))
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
		b.Append(row(6, status, button(tr("Save defaults"), func() {
			apply := func() {
				w.rpc("defaultPermissionModes.set", params{"modes": maps.Clone(modes)}, nil, func(err error) {
					if err != nil {
						status.SetText(errorText(err))
					} else {
						status.SetText(tr("Defaults saved."))
						current.Modes = maps.Clone(modes)
					}
				})
			}
			for provider, mode := range modes {
				if mode != current.Modes[provider] && domain.DangerousPermissionMode(mode) {
					confirm(win, tr("Allow unrestricted defaults?"), tr("These defaults can bypass sandbox restrictions or approvals for new sessions. Use them only in trusted workspaces."), tr("Save defaults"), apply)
					return
				}
			}
			apply()
		}, "suggested-action")))
	})
}

func (w *window) quotaSettings(_ *gtk.Window, b *gtk.Box) {
	b.Append(paragraph(tr("Hidden quotas are still refreshed and checked before sending. The last available values stay visible during a refresh."), "dim-label"))
	choices := row(8)
	hidden := maps.Clone(w.prefs.HiddenQuotas)
	status := paragraph("")
	for _, tool := range []string{"codex", "agy", "opencode", "grokbot"} {
		name := map[string]string{"codex": "Codex", "agy": "Antigravity", "opencode": "OpenCode Go", "grokbot": "Grok Build"}[tool]
		c := check(name, !w.prefs.HiddenQuotas[tool])
		c.ConnectToggled(func() {
			hidden[tool] = !c.Active()
			status.SetText(tr("Unsaved changes"))
		})
		choices.Append(c)
	}
	b.Append(choices)
	b.Append(row(8, status, button(tr("Save"), func() {
		next := w.prefs
		next.HiddenQuotas = maps.Clone(hidden)
		if w.saveSettings(next, status) {
			w.renderQuota()
		}
	}, "suggested-action")))
	w.quotaPanel = column(10)
	b.Append(w.quotaPanel)
	w.renderQuota()
	b.Append(button(tr("Refresh quotas"), func() { w.loadQuota(true) }))
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label(tr("OpenCode Go quota key"), "heading"))
	key := gtk.NewPasswordEntry()
	key.SetHExpand(true)
	result := paragraph(tr("Use the OpenCode CLI login or store an API key in local config."), "dim-label")
	update := func(value string) {
		w.rpc("opencodeGo.key.set", params{"apiKey": value}, nil, func(err error) {
			if err != nil {
				result.SetText(errorText(err))
				return
			}
			key.SetText("")
			result.SetText(tr("Quota key updated."))
		})
	}
	b.Append(result)
	b.Append(row(6, key, button(tr("Save key"), func() {
		if key.Text() != "" {
			update(key.Text())
		}
	}), button(tr("Clear"), func() { update("") })))
}

func (w *window) renderQuota() {
	panel := w.quotaPanel
	if panel == nil {
		return
	}
	clear(panel)
	if !w.quotaUpdated.IsZero() {
		panel.Append(label(tr("Updated ")+localTimestamp(w.quotaUpdated.Format(time.RFC3339)), "dim-label"))
	}
	if w.quotaLoading {
		panel.Append(label(tr("Refreshing…"), "dim-label"))
	} else if w.quotaError != "" {
		panel.Append(row(8, paragraph(w.quotaError, "error"), button(tr("Retry"), func() { w.loadQuota(true) })))
	}
	for _, q := range w.quota {
		if w.prefs.HiddenQuotas[q.Tool] {
			continue
		}
		value := problemText(q.Note)
		if q.Remaining != nil {
			value = fmt.Sprintf(tr("%s left"), quotaPercent(*q.Remaining))
			if q.Note != "" {
				value += "  ·  " + problemText(q.Note)
			}
		}
		panel.Append(row(12, line(q.Tool+"  ·  "+q.Window), paragraph(value, "heading")))
		if q.Remaining != nil {
			p := gtk.NewProgressBar()
			p.SetFraction(min(1, max(0, *q.Remaining/100)))
			panel.Append(p)
		}
		if reset, err := time.Parse(time.RFC3339, q.Reset); err == nil {
			panel.Append(label(tr("Resets ")+reset.Local().Format(tr("Jan 2, 15:04")), "dim-label"))
		}
	}
	if panel.FirstChild() == nil {
		panel.Append(label(tr("No visible quotas"), "dim-label"))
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
			b.Append(paragraph(errorText(err)))
			return
		}
		b.Append(paragraph(fmt.Sprintf(tr("Core %s\n%d sessions, %d on other machines\n\nState directory\n%s\n\nMachine ID\n%s"), report.Version, report.Sessions, report.OtherSessions, report.StateRoot, report.MachineID)))
	})
}
