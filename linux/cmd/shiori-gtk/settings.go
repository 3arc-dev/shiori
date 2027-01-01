package main

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"html"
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
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"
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
	win.RemoveCSSClass("shiori")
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
	// Keep the two views of judgeSettings in sync without discarding unsaved edits.
	var previousEditor *approvalEditor
	sections := []section{
		{"Display", w.displaySettings},
		{"Color themes", w.themeSettings},
		{"Keyboard", w.keyboardSettings},
		{"Provider CLIs", w.providerSettings},
		{"Auto-archive", w.archiveSettings},
		{"AI quotas", w.quotaSettings},
		{"Permissions", w.permissionSettings},
		{"Assistant Model", func(win *gtk.Window, panel *gtk.Box) {
			previousEditor = w.approvalSettings(win, panel, true, previousEditor)
		}},
		{"Auto-approval", func(win *gtk.Window, panel *gtk.Box) {
			previousEditor = w.approvalSettings(win, panel, false, previousEditor)
			previousEditor.openAssistant = func() { stack.SetVisibleChildName("Assistant Model") }
		}},
		{"Device Sharing", func(win *gtk.Window, panel *gtk.Box) { leavePeer = w.peerSettings(win, panel) }},
		{"Updates", w.updateSettings},
		{"About", w.about},
	}
	panels := map[string]*gtk.Box{}
	for _, s := range sections {
		panel := column(14)
		margin(&panel.Widget, 24, 24)
		var page gtk.Widgetter = panel
		if s.name != "Display" && s.name != "Keyboard" && s.name != "Color themes" {
			page = scroller(panel)
		}
		stack.AddTitled(page, s.name, tr(s.name))
		panels[s.name] = panel
	}
	previewing := false
	show := func() {
		closePeer()
		if previewing {
			w.applyStyle()
		}
		previewing = stack.VisibleChildName() == "Color themes"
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
	keys := gtk.NewEventControllerKey()
	keys.ConnectKeyPressed(func(key, _ uint, mod gdk.ModifierType) bool {
		if bindings.action("dialog", key, mod) != "refresh" || stack.VisibleChildName() != "AI quotas" {
			return false
		}
		w.loadQuota("")
		return true
	})
	win.AddController(keys)
	stack.SetVisibleChildName(sectionName)
	stack.NotifyProperty("visible-child-name", show)
	win.ConnectHide(func() {
		closePeer()
		if previewing {
			w.applyStyle()
		}
		w.quotaPanel = nil
	})
	show()
	win.Present()
}

// Each section owns its save state, including edits reverted before saving.
func saveControl(title string, status *gtk.Label) (*gtk.Button, func(bool)) {
	save := gtk.NewButtonWithLabel(title)
	save.AddCSSClass("suggested-action")
	save.SetVAlign(gtk.AlignCenter)
	save.SetSensitive(false)
	return save, func(changed bool) {
		save.SetSensitive(changed)
		if changed {
			status.SetText(tr("Unsaved changes"))
		} else {
			status.SetText("")
		}
	}
}

func (w *window) saveSettings(next preferences, setStatus func(string)) bool {
	if err := next.write(); err != nil {
		setStatus(tr("Could not save desktop settings. ") + errorText(err))
		return false
	}
	w.prefs = next
	setStatus(tr("Saved."))
	return true
}

func (w *window) saveSection(next preferences, result *gtk.Label, save *gtk.Button) bool {
	if !w.saveSettings(next, result.SetText) {
		return false
	}
	save.SetSensitive(false)
	return true
}

func (w *window) displaySettings(win *gtk.Window, panel *gtk.Box) {
	draft := w.prefs.displayPreferences
	b := column(14)
	panel.Append(scroller(b))
	result := paragraph("")
	save, edited := saveControl(tr("Save"), result)
	save.ConnectClicked(func() {
		next := w.prefs
		next.displayPreferences = draft
		if !w.saveSection(next, result, save) {
			return
		}
		w.applyStyle()
		w.renderHeader()
		if useJapanese(draft.Language, glib.GetLanguageNames()) != japanese {
			result.SetText(tr("Saved. Restart Shiori to apply the new language."))
		}
	})
	panel.Append(row(8, result, save))
	changed := func() { edited(draft != w.prefs.displayPreferences) }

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
	fonts := []string{""}
	for _, family := range win.PangoContext().ListFamilies() {
		if f, ok := family.(*pango.FontFamily); ok {
			fonts = append(fonts, f.Name())
		}
	}
	if !slices.Contains(fonts, draft.FontFamily) {
		fonts = append(fonts, draft.FontFamily)
	}
	slices.Sort(fonts)
	sample := line("")
	previewFont := func() {
		family := ""
		if draft.FontFamily != "" {
			family = fmt.Sprintf(` font_family="%s"`, html.EscapeString(draft.FontFamily))
		}
		sample.SetMarkup(fmt.Sprintf(`<span size="%dpt"%s>%s</span>`, draft.FontSize, family, html.EscapeString(tr("Sample text"))))
	}
	previewFont()
	font := dropdown(fonts, draft.FontFamily, func(name string) string {
		if name == "" {
			return tr("System")
		}
		return name
	}, func(name string) { draft.FontFamily = name; previewFont(); changed() })
	b.Append(namedField(tr("Font"), font))
	size := gtk.NewSpinButtonWithRange(minFontSize, maxFontSize, 1)
	size.SetValue(float64(draft.FontSize))
	size.ConnectValueChanged(func() {
		draft.FontSize = fontSize(size.ValueAsInt())
		previewFont()
		changed()
	})
	b.Append(namedField(tr("Font size"), row(6, size, label("pt"), sample)))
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
	save, edited := saveControl(tr("Save"), status)
	changed := func() { edited(keep.ValueAsInt() != count || hours.ValueAsInt() != age) }
	keep.ConnectValueChanged(changed)
	hours.ConnectValueChanged(changed)
	save.ConnectClicked(func() {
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
					count, age = k, h
					save.SetSensitive(false)
					status.SetText(tr("Saved."))
				}
			})
		}()
	})
	b.Append(row(8, status, save))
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
	save, edited := saveControl(tr("Save"), result)
	for _, p := range providers {
		c := check(providerName(p), !w.prefs.HiddenProviders[p])
		c.SetSensitive(!domain.ProviderDisabled(p))
		c.ConnectToggled(func() {
			edited(slices.ContainsFunc(providers, func(id string) bool { return checks[id].Active() == w.prefs.HiddenProviders[id] }))
		})
		checks[p] = c
		info[p] = line(tr("Checking…"), "dim-label")
		details[p] = paragraph("", "monospace")
		exp := gtk.NewExpander(tr("Executable path"))
		exp.SetChild(details[p])
		b.Append(column(3, row(10, c, info[p]), exp))
	}
	save.ConnectClicked(func() {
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
		w.saveSection(next, result, save)
	})
	status := paragraph("")
	form := column(8)
	var refresh *gtk.Button
	checkPaths := func() {
		refresh.SetSensitive(false)
		var report provider.DiagnosticReport
		w.rpc("providers.diagnostics", nil, &report, func(err error) {
			refresh.SetSensitive(true)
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
	b.Append(row(6, refresh, button(tr("Refresh models"), func() { w.loadModels(true) }), space(), save))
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
	savePaths, pathsEdited := saveControl(tr("Save"), message)
	for _, p := range providers {
		e := field(saved[p], tr("Automatic"))
		e.ConnectChanged(func() {
			pathsEdited(slices.ContainsFunc(providers, func(id string) bool { return entries[id].Text() != saved[id] }))
		})
		entries[p] = e
		form.Append(namedField(providerName(p), row(5, e, icon("folder-open", tr("Choose executable"), func() {
			chooseFile(win, false, e.SetText)
		}))))
	}
	savePaths.ConnectClicked(func() {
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
		savePaths.SetSensitive(false)
		message.SetText(tr("Saved."))
		checkPaths()
		w.loadModels(true)
	})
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
		status := paragraph("")
		save, edited := saveControl(tr("Save defaults"), status)
		for _, p := range providers {
			value := modes[p]
			if value == "" {
				value = domain.DefaultPermissionMode(p)
			}
			b.Append(namedField(providerName(p), dropdown(permissionModes(p, true), value, modeName, func(m string) {
				if current.Modes[p] == "" && m == domain.DefaultPermissionMode(p) {
					delete(modes, p)
				} else {
					modes[p] = m
				}
				edited(!maps.Equal(modes, current.Modes))
			})))
		}
		save.ConnectClicked(func() {
			apply := func() {
				b.SetSensitive(false)
				status.SetText(tr("Saving…"))
				w.rpc("defaultPermissionModes.set", params{"modes": maps.Clone(modes)}, nil, func(err error) {
					b.SetSensitive(true)
					if err != nil {
						status.SetText(errorText(err))
					} else {
						save.SetSensitive(false)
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
		})
		b.Append(row(6, status, save))
	})
}

func (w *window) quotaSettings(_ *gtk.Window, b *gtk.Box) {
	b.Append(paragraph(tr("Hidden quotas are still refreshed and checked before sending. The last available values stay visible during a refresh."), "dim-label"))
	choices := row(8)
	hidden := maps.Clone(w.prefs.HiddenQuotas)
	status := paragraph("")
	save, edited := saveControl(tr("Save"), status)
	for _, tool := range quotaTools {
		name := quotaNames[tool]
		c := check(name, !w.prefs.HiddenQuotas[tool])
		c.ConnectToggled(func() {
			hidden[tool] = !c.Active()
			edited(slices.ContainsFunc(quotaTools, func(id string) bool { return hidden[id] != w.prefs.HiddenQuotas[id] }))
		})
		choices.Append(c)
	}
	b.Append(choices)
	save.ConnectClicked(func() {
		next := w.prefs
		next.HiddenQuotas = maps.Clone(hidden)
		if w.saveSection(next, status, save) {
			w.renderQuota()
		}
	})
	b.Append(row(8, status, save))
	w.quotaPanel = column(10)
	b.Append(w.quotaPanel)
	w.renderQuota()
	b.Append(button(tr("Refresh quotas"), func() { w.loadQuota("") }))
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label(tr("OpenCode Go quota key"), "heading"))
	key := gtk.NewPasswordEntry()
	key.SetHExpand(true)
	controls := row(6, key)
	result := paragraph(tr("Use the OpenCode CLI login or store an API key in local config."), "dim-label")
	update := func(value string) {
		controls.SetSensitive(false)
		result.SetText(tr("Saving…"))
		w.rpc("opencodeGo.key.set", params{"apiKey": value}, nil, func(err error) {
			controls.SetSensitive(true)
			if err != nil {
				result.SetText(errorText(err))
				return
			}
			key.SetText("")
			result.SetText(tr("Quota key updated."))
			w.loadQuota("opencode")
		})
	}
	b.Append(result)
	set := button(tr("Save key"), func() { update(key.Text()) })
	set.SetSensitive(false)
	key.ConnectChanged(func() { set.SetSensitive(key.Text() != "") })
	controls.Append(set)
	controls.Append(button(tr("Clear"), func() { update("") }))
	b.Append(controls)
}

func (w *window) renderQuota() {
	w.showStatus()
	if panel := w.quotaPanel; panel != nil {
		clear(panel)
		if w.quotaLoading {
			panel.Append(label(tr("Refreshing…"), "dim-label"))
		}
		for _, tool := range quotaTools {
			if !w.prefs.HiddenQuotas[tool] {
				w.quotaCard(panel, tool)
			}
		}
		if panel.FirstChild() == nil {
			panel.Append(label(tr("No visible quotas"), "dim-label"))
		}
	}
	if w.active != nil && w.quotaMenu != nil && w.quotaMenu.Popover().Visible() {
		clear(w.quotaDetails)
		tool, _ := w.currentQuota(w.active.value, time.Now())
		if tool != "" && !w.prefs.HiddenQuotas[tool] {
			w.quotaCard(w.quotaDetails, tool)
		}
	}
}

func (w *window) quotaCard(panel *gtk.Box, tool string) {
	snapshot := w.quota[tool]
	card := column(5)
	head := row(6, line(quotaNames[tool], "heading"))
	if !snapshot.updated.IsZero() {
		head.Append(label(tr("Updated ")+localTimestamp(snapshot.updated.Format(time.RFC3339)), "dim-label", "small"))
	}
	refresh := icon("view-refresh", tr("Refresh quotas"), func() { w.loadQuota(tool) })
	refresh.SetSensitive(!w.quotaLoading)
	head.Append(refresh)
	card.Append(head)
	if snapshot.issue != "" {
		retry := button(tr("Retry"), func() { w.loadQuota(tool) })
		retry.SetSensitive(!w.quotaLoading)
		card.Append(row(6, paragraph(snapshot.issue, "error"), retry))
	} else if len(snapshot.rows) == 0 {
		message := tr("Unknown")
		if w.quotaLoading {
			message = tr("Refreshing…")
		}
		card.Append(label(message, "dim-label"))
	}
	now := time.Now()
	for _, q := range snapshot.rows {
		value := label(q.summary(now), "heading")
		valid := q.unavailable(now) == ""
		if valid && *q.Remaining == 0 {
			value.AddCSSClass("error")
		} else if valid && *q.Remaining <= 10 {
			value.AddCSSClass("warning")
		}
		card.Append(row(8, line(quotaPeriod(q.Window)), value))
		if valid {
			p := gtk.NewProgressBar()
			p.SetFraction(*q.Remaining / 100)
			card.Append(p)
		}
		if q.Note != "" && q.Note != "disabled" {
			card.Append(paragraph(problemText(q.Note), "dim-label"))
		}
		if when := q.resetText(now); when != "" {
			card.Append(label(tr("Resets ")+when, "dim-label"))
		}
	}
	panel.Append(card)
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

func (w *window) themeSettings(win *gtk.Window, panel *gtk.Box) {
	draft := w.prefs.themePreferences
	draft.Favorites = slices.Clone(draft.Favorites)
	draft.Custom = slices.Clone(draft.Custom)
	slot := "fixed"
	if draft.Fixed == "" {
		slot = "light"
		if w.desktopDark {
			slot = "dark"
		}
	}
	selected := func() string {
		switch slot {
		case "light":
			return draft.Light
		case "dark":
			return draft.Dark
		}
		return draft.Fixed
	}
	status := paragraph("")
	sample := line("")
	save, edited := saveControl(tr("Save"), status)
	changed := func() {
		p := w.prefs.themePreferences
		edited(draft.Fixed != p.Fixed || draft.Light != p.Light || draft.Dark != p.Dark || !slices.Equal(draft.Favorites, p.Favorites) || !slices.Equal(draft.Custom, p.Custom))
	}
	warning := paragraph(tr("Low contrast. Body text adjusted for readability."), "dim-label")
	warning.SetVisible(false)
	query := field("", tr("Search themes"))
	variant, group := "", "all"
	list := gtk.NewListBox()
	list.SetSelectionMode(gtk.SelectionSingle)
	scroll := scroller(list)
	scroll.SetHasFrame(true)
	var themes []theme
	pick := func(t theme) {
		switch slot {
		case "light":
			draft.Fixed, draft.Light = "", t.ID
		case "dark":
			draft.Fixed, draft.Dark = "", t.ID
		default:
			draft.Fixed = t.ID
		}
		colors := strings.Fields(t.Value)
		warning.SetVisible(contrast(colors[5], colors[0]) < 4.5)
		sample.SetText(t.Name)
		w.applyTheme(t)
		changed()
	}
	selecting := false
	selectCurrent := func() {
		selecting = true
		defer func() { selecting = false }()
		i := slices.IndexFunc(themes, func(t theme) bool { return t.ID == selected() })
		if i >= 0 {
			list.SelectRow(list.RowAtIndex(i))
			sample.SetText(themes[i].Name)
			colors := strings.Fields(themes[i].Value)
			warning.SetVisible(contrast(colors[5], colors[0]) < 4.5)
			revealSelected(list, scroll)
		} else {
			list.UnselectAll()
		}
	}
	list.ConnectRowSelected(func(r *gtk.ListBoxRow) {
		if !selecting && r != nil && r.Index() >= 0 && r.Index() < len(themes) {
			pick(themes[r.Index()])
		}
	})
	filter := func(r *gtk.ListBoxRow) bool {
		if r.Index() < 0 || r.Index() >= len(themes) {
			return false
		}
		t := themes[r.Index()]
		return (variant == "" || variant == t.Variant) && (group != "favorites" || slices.Contains(draft.Favorites, t.ID)) &&
			strings.Contains(strings.ToLower(t.Name), strings.ToLower(query.Text()))
	}
	draw := func() {
		selecting = true
		for child := list.FirstChild(); child != nil; child = list.FirstChild() {
			list.Remove(child)
		}
		themes = nil
		catalog := slices.Concat(w.themes, draft.Custom)
		if group == "recent" {
			catalog = slices.DeleteFunc(catalog, func(t theme) bool { return !slices.Contains(draft.Recent, t.ID) })
			slices.SortFunc(catalog, func(a, b theme) int { return slices.Index(draft.Recent, a.ID) - slices.Index(draft.Recent, b.ID) })
		}
		for _, t := range catalog {
			if !palettePattern.MatchString(t.Value) {
				continue
			}
			themes = append(themes, t)
			var swatches strings.Builder
			for _, c := range strings.Fields(t.Value) {
				fmt.Fprintf(&swatches, `<span background="#%s">  </span>`, c)
			}
			colors := label("")
			colors.SetMarkup(swatches.String())
			star := gtk.NewToggleButton()
			star.SetTooltipText(tr("Favorite"))
			star.SetActive(slices.Contains(draft.Favorites, t.ID))
			showStar := func() {
				if star.Active() {
					star.SetIconName("starred-symbolic")
				} else {
					star.SetIconName("non-starred-symbolic")
				}
			}
			showStar()
			star.ConnectToggled(func() {
				showStar()
				draft.Favorites = slices.DeleteFunc(draft.Favorites, func(id string) bool { return id == t.ID })
				if star.Active() {
					draft.Favorites = append(draft.Favorites, t.ID)
				}
				changed()
				list.InvalidateFilter()
			})
			item := row(8, line(t.Name), colors, star)
			margin(&item.Widget, 3, 8)
			list.Append(item)
		}
		list.SetFilterFunc(filter)
		selectCurrent()
	}
	names := map[string]string{"fixed": tr("Fixed theme"), "light": tr("Light"), "dark": tr("Dark"), "": tr("All appearances"), "all": tr("All themes"), "favorites": tr("Favorites"), "recent": tr("Recent")}
	name := func(id string) string { return names[id] }
	slots := dropdown([]string{"fixed", "light", "dark"}, slot, name, func(v string) {
		last := selected()
		slot = v
		if slot == "fixed" {
			draft.Fixed = last
		} else {
			draft.Fixed = ""
		}
		selectCurrent()
		if r := list.SelectedRow(); r != nil {
			pick(themes[r.Index()])
		}
	})
	appearance := dropdown([]string{"", "light", "dark"}, variant, name, func(v string) { variant = v; list.InvalidateFilter() })
	show := dropdown([]string{"all", "favorites", "recent"}, group, name, func(v string) {
		redraw := group == "recent" || v == "recent"
		group = v
		if redraw {
			draw()
		} else {
			list.InvalidateFilter()
		}
	})
	query.ConnectChanged(list.InvalidateFilter)
	panel.Append(paragraph(tr("Select a fixed theme or edit the light and dark themes to follow your desktop. Preview with the arrow keys. Save to keep your choices."), "dim-label"))
	panel.Append(row(8, slots, sample))
	panel.Append(warning)
	panel.Append(row(6, query, appearance, show))
	panel.Append(scroll)
	draw()
	load := button(tr("Load Base16 YAML…"), func() {
		chooseFile(win, false, func(path string) {
			data, err := os.ReadFile(path)
			if err != nil {
				status.SetText(errorText(err))
				return
			}
			t, err := parseTheme(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), data)
			if err != nil {
				status.SetText(errorText(err))
				return
			}
			draft.Custom = slices.DeleteFunc(draft.Custom, func(v theme) bool { return v.ID == t.ID })
			draft.Custom = append(draft.Custom, t)
			query.SetText("")
			appearance.SetSelected(0)
			show.SetSelected(0)
			slots.SetSelected(0)
			pick(t)
			draw()
		})
	})
	reset := button(tr("Reset themes"), func() {
		draft.Fixed, draft.Light, draft.Dark = "", "dayfox", "nightfox"
		if w.desktopDark {
			slots.SetSelected(2)
		} else {
			slots.SetSelected(1)
		}
		selectCurrent()
		w.applyTheme(w.activeTheme(draft))
		changed()
	})
	save.ConnectClicked(func() {
		next := w.prefs
		draft.Recent = draft.recentThemes()
		next.themePreferences = draft
		next.Favorites = slices.Clone(draft.Favorites)
		next.Custom = slices.Clone(draft.Custom)
		if w.saveSection(next, status, save) {
			w.applyStyle()
			if group == "recent" {
				draw()
			}
		}
	})
	panel.Append(row(8, load, reset, space(), save))
	panel.Append(status)
}
