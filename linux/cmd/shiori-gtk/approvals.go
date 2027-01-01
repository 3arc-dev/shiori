package main

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/macos/Prompts"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type approvalRules struct{ Patterns, ExactCommands []string }

type judgeResult struct {
	Revision      string
	Settings      state.JudgeSettings
	KeyConfigured bool
}

type approvalEditor struct {
	w                         *window
	win                       *gtk.Window
	panel                     *gtk.Box
	project                   string
	patterns, previous, exact []string
	saved, judge, confirmed   state.JudgeSettings
	configured                bool
	revision, initialProvider string
	status                    *gtk.Label
	setEdited                 func(bool)
	assistant                 bool
	other                     *approvalEditor
	openAssistant             func()
}

func (w *window) approvalSettings(win *gtk.Window, b *gtk.Box, assistant bool, other *approvalEditor) *approvalEditor {
	editor := &approvalEditor{w: w, win: win, panel: column(10), status: paragraph(""), assistant: assistant, other: other}
	if other != nil {
		other.other = editor
	}
	b.Append(editor.panel)
	b.Append(editor.status)
	load := func() {
		var judge judgeResult
		w.rpc("judgeSettings.get", nil, &judge, func(err error) {
			if err != nil {
				editor.status.SetText(errorText(err))
				return
			}
			editor.load(judge)
			editor.draw()
		})
	}
	if assistant {
		load()
		return editor
	}
	var rules approvalRules
	w.rpc("approvalSettings.get", nil, &rules, func(err error) {
		if err != nil {
			editor.status.SetText(errorText(err))
			return
		}
		editor.previous = append([]string{}, rules.Patterns...)
		editor.patterns = editor.previous
		editor.exact = append([]string{}, rules.ExactCommands...)
		load()
	})
	return editor
}

func (a *approvalEditor) load(result judgeResult) {
	a.revision = result.Revision
	a.initialProvider = ""
	a.saved = result.Settings
	a.confirmed = a.saved
	a.judge = result.Settings
	a.judge.Projects = maps.Clone(a.saved.Projects)
	if a.judge.Projects == nil {
		a.judge.Projects = map[string]state.JudgeProjectOverride{}
	}
	a.configured = result.KeyConfigured
}

func ruleLines(text string) []string {
	lines := []string{}
	for s := range strings.SplitSeq(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(s) != "" {
			lines = append(lines, s)
		}
	}
	return lines
}

func (a *approvalEditor) changed() {
	a.setEdited(!slices.Equal(a.previous, a.patterns) || len(judgeChanges(a.saved, a.judge, a.initialProvider)) > 0)
}

func (a *approvalEditor) draw() {
	b := a.panel
	clear(b)
	if a.assistant {
		a.drawAssistant()
		return
	}
	save, edited := saveControl(tr("Save rules and reviewer"), a.status)
	a.setEdited = edited
	ids := []string{""}
	names := map[string]string{"": tr("All projects")}
	for _, p := range a.w.projects {
		ids = append(ids, p.ID)
		names[p.ID] = p.Name
	}
	b.Append(namedField(tr("Edit rules for"), dropdown(ids, a.project, func(id string) string { return names[id] }, func(id string) {
		a.project = id
		glib.IdleAdd(a.draw)
	})))
	scope := a.project
	over := a.judge.Projects[scope]
	patterns := a.patterns
	if scope != "" {
		patterns = over.Patterns
	}
	syntax := gtk.NewExpander(tr("Rule syntax and examples"))
	syntax.SetChild(column(6, paragraph(tr("One rule per line. Start with shell, mcp or tool and a space. A regex must match the entire operation. Project rules extend the global list."), "dim-label"), paragraph("shell git status\nshell git diff --stat", "monospace")))
	b.Append(syntax)
	rules, area := textArea(strings.Join(patterns, "\n"), 124)
	rules.SetMonospace(true)
	area.SetHasFrame(true)
	b.Append(area)
	rules.Buffer().ConnectChanged(func() {
		lines := ruleLines(body(rules))
		if scope == "" {
			a.patterns = lines
		} else {
			v := a.judge.Projects[scope]
			v.Patterns = lines
			a.judge.Projects[scope] = v
		}
		a.changed()
	})
	b.Append(button(tr("Review the latest 100 approvals across sessions…"), func() { a.history(session{}, rules) }))
	if s := a.w.detail; s != nil && !s.ReadOnly {
		b.Append(button(fmt.Sprintf(tr("Review %s approval history and suggested rules…"), s.ref()), func() { a.history(*s, rules) }))
	}
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	if scope == "" {
		a.globalJudge()
	} else {
		a.projectJudge()
	}
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(paragraph(approvalTestHelp(scope), "dim-label"))
	command := field("", tr("Example command or tool operation"))
	command.ConnectChanged(a.changed)
	test := button(tr("Test"), func() {
		if strings.TrimSpace(command.Text()) != "" {
			a.apply(command.Text())
		}
	})
	b.Append(row(6, command, test))
	save.ConnectClicked(func() { a.apply("") })
	b.Append(save)
	a.changed()
}

func approvalTestHelp(project string) string {
	help := tr("Test uses the current rules and may contact the configured reviewer. The command is never executed.")
	if project == "" {
		help += "\n" + tr("Without a selected project, the directory scope is unknown and the test result is provisional.")
	}
	return help
}

// HTTP reviewers own Model and the endpoint. A session reviewer shares
// the assistant selection, including its effort, with prompt suggestions.
func assistantFields(j *state.JudgeSettings) (provider, model, effort *string) {
	if j.Preset == "session" {
		return &j.Provider, &j.Model, &j.Effort
	}
	return &j.AssistantProvider, &j.AssistantModel, &j.AssistantEffort
}

func changeReviewer(j *state.JudgeSettings, preset string) {
	if j.Preset == preset {
		return
	}
	if j.Preset == "session" {
		j.AssistantProvider, j.AssistantModel, j.AssistantEffort = j.Provider, j.Model, j.Effort
	}
	j.Preset = preset
	j.BaseURL = map[string]string{"opencodeGo": state.JudgeOpenCodeGoURL, "openRouter": state.JudgeOpenRouterURL}[preset]
	j.Provider, j.Model, j.Effort = "", "", ""
	if preset == "session" {
		j.Provider, j.Model, j.Effort = j.AssistantProvider, j.AssistantModel, j.AssistantEffort
		j.AssistantProvider, j.AssistantModel, j.AssistantEffort = "", "", ""
	}
}

func (a *approvalEditor) drawAssistant() {
	j, b := &a.judge, a.panel
	save, edited := saveControl(tr("Save"), a.status)
	a.setEdited = edited
	b.Append(paragraph(tr("Prompt suggestions and session-based auto-approval use this model. HTTP reviewers have separate settings."), "dim-label"))
	provider, model, effort := assistantFields(j)
	available := []string{}
	for _, p := range providers {
		if state.JudgeSessionProviderSupported(p) && (!domain.ProviderDisabled(p) || p == *provider) {
			available = append(available, p)
		}
	}
	if *provider == "" && len(available) > 0 && j.Preset == "session" {
		a.initialProvider = available[0]
		*provider = a.initialProvider
	}
	if *provider == "" {
		available = append([]string{""}, available...)
	}
	b.Append(namedField(tr("Provider"), dropdown(available, *provider, func(p string) string {
		if p == "" {
			return tr("Choose provider")
		}
		return providerName(p)
	}, func(p string) {
		*provider, *model, *effort = p, "", ""
		glib.IdleAdd(a.draw)
	})))
	if *provider != "" {
		draft := func() domain.Draft {
			return domain.Draft{Provider: *provider, Model: model, Effort: effortValue(*effort)}
		}
		setModel := func(m string) {
			*model = m
			*effort = textValue(domain.StringValue(a.w.models.modelEffort(draft())))
		}
		options, _ := a.w.models.modelChoices(draft(), tr("Choose model"))
		if len(options) > 1 {
			b.Append(namedField(tr("Models"), dropdown(a.w.modelMenu(*provider, options), *model, func(id string) string {
				if id == "" {
					return tr("Choose model")
				}
				return id
			}, func(m string) {
				setModel(m)
				glib.IdleAdd(a.draw)
			})))
		}
		entry := field(*model, tr("Model ID"))
		b.Append(namedField(tr("Model ID"), entry))
		effortRow := row(4)
		b.Append(effortRow)
		drawEffort := func() {
			clear(effortRow)
			efforts := a.w.models.effortChoices(draft())
			effortRow.SetVisible(len(efforts) > 1)
			if len(efforts) > 1 {
				effortRow.Append(namedField(tr("Effort"), dropdown(efforts, *effort, func(k string) string {
					if k == "" {
						return tr("Default")
					}
					return k
				}, func(v string) { *effort = v; a.changed() })))
			}
		}
		drawEffort()
		entry.ConnectChanged(func() {
			setModel(strings.TrimSpace(entry.Text()))
			drawEffort()
			a.changed()
		})
	}
	on := check(tr("Suggest the next prompt"), j.SuggestNext)
	on.ConnectToggled(func() { j.SuggestNext = on.Active(); a.changed() })
	b.Append(on)
	b.Append(paragraph(tr("Tab inserts a suggestion without sending it. Esc dismisses it. Individual sessions can override this default."), "dim-label"))
	save.ConnectClicked(func() { a.apply("") })
	b.Append(save)
	a.changed()
}

func (a *approvalEditor) globalJudge() {
	j, b := &a.judge, a.panel
	on := check(tr("Enable model review for unmatched operations"), j.Enabled)
	on.ConnectToggled(func() { j.Enabled = on.Active(); a.changed() })
	b.Append(on)
	presets := map[string]string{"session": tr("Session provider"), "opencodeGo": "OpenCode Go", "openRouter": "OpenRouter", "custom": tr("Custom HTTPS")}
	picker := dropdown([]string{"session", "opencodeGo", "openRouter", "custom"}, j.Preset, func(id string) string { return presets[id] }, func(p string) {
		changeReviewer(j, p)
		glib.IdleAdd(a.draw)
	})
	b.Append(namedField(tr("Reviewer"), picker))
	if j.Preset == "session" {
		summary := tr("Assistant Model")
		for _, value := range []string{providerName(j.Provider), j.Model, j.Effort} {
			if value != "" {
				summary += "  ·  " + value
			}
		}
		b.Append(button(summary, a.openAssistant))
	} else {
		url := field(j.BaseURL, "https://example.org/v1")
		url.SetEditable(j.Preset == "custom")
		url.ConnectChanged(func() { j.BaseURL = strings.TrimSpace(url.Text()); a.changed() })
		b.Append(namedField(tr("API base URL"), url))
		if j.Preset == a.saved.Preset && j.BaseURL == a.saved.BaseURL {
			a.keyControls()
		} else {
			b.Append(paragraph(tr("Save the destination before storing a credential."), "dim-label"))
		}
		model := field(j.Model, tr("Model ID"))
		b.Append(namedField(tr("Model ID"), model))
		model.ConnectChanged(func() { j.Model = strings.TrimSpace(model.Text()); a.changed() })
	}
	timeout := field(strconv.Itoa(j.TimeoutSeconds), tr("1 to 30"))
	timeout.ConnectChanged(func() { j.TimeoutSeconds, _ = strconv.Atoi(timeout.Text()); a.changed() })
	b.Append(namedField(tr("Timeout (s)"), timeout))
	a.thresholdControl()
	template := "http"
	info := tr("HTTP reviewers use fixed messages. Policy notes are omitted.")
	if j.Preset == "session" {
		template = "session"
		info = tr("Global notes come first, followed by project notes. The reviewer receives the operation separately.")
	}
	if data, err := prompts.Templates.ReadFile("Templates/" + template + "-" + approvalLanguage() + ".txt"); err == nil {
		disclosure := gtk.NewExpander(tr("Default prompt"))
		v, area := textArea(string(data), 160)
		v.SetEditable(false)
		v.SetCursorVisible(false)
		disclosure.SetChild(column(5, paragraph(info, "dim-label"), area))
		b.Append(disclosure)
	}
	a.notes(j.Prompt, j.Exclusions, func(text string) { j.Prompt = text }, func(lines []string) { j.Exclusions = lines })
}

func (a *approvalEditor) notes(prompt string, exclusions []string, setPrompt func(string), setExclusions func([]string)) {
	b := a.panel
	b.Append(label(tr("Policy notes"), "heading"))
	v, area := textArea(prompt, 74)
	area.SetHasFrame(true)
	v.Buffer().ConnectChanged(func() { setPrompt(body(v)); a.changed() })
	b.Append(area)
	b.Append(label(tr("Exclusions  ·  one regular expression per line"), "heading"))
	ex, area := textArea(strings.Join(exclusions, "\n"), 74)
	area.SetHasFrame(true)
	ex.Buffer().ConnectChanged(func() { setExclusions(ruleLines(body(ex))); a.changed() })
	b.Append(area)
}

func (a *approvalEditor) thresholdControl() {
	id := a.project
	spin := gtk.NewSpinButtonWithRange(0, 100, 1)
	spin.SetValue(float64(a.judge.DangerThreshold))
	if id == "" {
		spin.ConnectValueChanged(func() {
			a.judge.DangerThreshold = spin.ValueAsInt()
			a.changed()
		})
	} else {
		override := a.judge.Projects[id].DangerThreshold
		if override != nil {
			spin.SetValue(float64(*override))
		}
		inherit := check(fmt.Sprintf(tr("Use global threshold (%d)"), a.judge.DangerThreshold), override == nil)
		spin.SetSensitive(override != nil)
		update := func() {
			project := a.judge.Projects[id]
			project.DangerThreshold = nil
			if !inherit.Active() {
				n := spin.ValueAsInt()
				project.DangerThreshold = &n
			}
			a.judge.Projects[id] = project
			a.changed()
		}
		spin.ConnectValueChanged(update)
		inherit.ConnectToggled(func() {
			spin.SetSensitive(!inherit.Active())
			if inherit.Active() {
				spin.SetValue(float64(a.judge.DangerThreshold))
			}
			update()
		})
		a.panel.Append(inherit)
	}
	a.panel.Append(namedField(tr("Auto-approve below"), spin))
	a.panel.Append(paragraph(tr("Danger ranges from 0 to 100. Scores at or above the threshold require manual approval."), "dim-label"))
}

func (a *approvalEditor) projectJudge() {
	b, id := a.panel, a.project
	v := a.judge.Projects[id]
	mode := "Use global"
	if v.Enabled != nil {
		mode = "Disabled"
		if *v.Enabled {
			mode = "Enabled"
		}
	}
	b.Append(namedField(tr("Model review"), dropdown([]string{"Use global", "Enabled", "Disabled"}, mode, tr, func(k string) {
		o := a.judge.Projects[id]
		o.Enabled = nil
		if k != "Use global" {
			enabled := k == "Enabled"
			o.Enabled = &enabled
		}
		a.judge.Projects[id] = o
		a.changed()
	})))
	a.thresholdControl()
	b.Append(paragraph(tr("Project notes follow global notes. Editing exclusions here replaces the global exclusions for this project."), "dim-label"))
	exclusions := a.judge.Exclusions
	if v.Exclusions != nil {
		exclusions = *v.Exclusions
	}
	a.notes(textValue(v.Prompt), exclusions, func(text string) {
		o := a.judge.Projects[id]
		o.Prompt = &text
		a.judge.Projects[id] = o
	}, func(lines []string) {
		o := a.judge.Projects[id]
		o.Exclusions = &lines
		a.judge.Projects[id] = o
	})
	b.Append(button(tr("Use global exclusions"), func() { o := a.judge.Projects[id]; o.Exclusions = nil; a.judge.Projects[id] = o; a.draw() }))
}

// Check every inherited destination, including existing overrides for projects
// outside the current view. A model change within a provider keeps consent.
func destinations(j state.JudgeSettings) (map[string]string, error) {
	result := map[string]string{}
	add := func(id string, s state.JudgeSettings) {
		if !s.Enabled {
			return
		}
		if s.Preset == "session" {
			result[id] = providerName(s.Provider)
		} else {
			result[id] = s.BaseURL
		}
	}
	if err := j.Validate(); err != nil {
		return nil, err
	}
	add("", j)
	for id := range j.Projects {
		s, err := j.Effective(id)
		if err != nil {
			return nil, err
		}
		add(id, s)
	}
	return result, nil
}

func needsConsent(prev, next state.JudgeSettings) ([]string, error) {
	now, err := destinations(next)
	if err != nil {
		return nil, err
	}
	old, err := destinations(prev)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for id, dest := range now {
		prior := old[id]
		if _, had := prev.Projects[id]; !had && id != "" {
			prior = old[""]
		}
		if prior != dest && !slices.Contains(names, dest) {
			names = append(names, dest)
		}
	}
	slices.Sort(names)
	return names, nil
}

// Prepare a candidate for validation. It is only sent to the core once the
// user has confirmed all newly enabled destinations, including project overrides.
func candidateJudge(j state.JudgeSettings) state.JudgeSettings {
	j.Projects = maps.Clone(j.Projects)
	j.ConsentProvider = ""
	if j.Preset == "session" {
		active := j.Enabled
		for _, p := range j.Projects {
			if p.Enabled != nil && *p.Enabled && p.Preset == nil && (p.BaseURL == nil || *p.BaseURL == "") {
				active = true
			}
		}
		if active {
			j.ConsentProvider = j.Provider
		}
	}
	if j.Exclusions == nil {
		j.Exclusions = []string{}
	}
	return j
}

type approvalPreview struct {
	Allow                   bool
	Reason, Summary, Route  string
	Danger, DangerThreshold *int
}

func (p approvalPreview) text() string {
	decision := tr("Manual review")
	if p.Allow {
		decision = tr("Allow")
	}
	lines := []string{decision + "  ·  " + approvalLabel(p.Route)}
	if p.Route == "model" {
		if score := dangerScore(p.Danger, p.DangerThreshold); score != "" {
			lines = append(lines, score)
		}
	}
	for _, message := range []string{p.Summary, p.Reason} {
		if message != "" {
			lines = append(lines, approvalMessage(message))
		}
	}
	return strings.Join(lines, "\n")
}

// Consent for sending conversation text is separate from reviewing commands.
// Keep it when the default is off so an explicit session opt-in still works.
func suggestionConsent(prev state.JudgeSettings, next *state.JudgeSettings) string {
	provider, _, _ := assistantFields(next)
	if !next.SuggestNext && prev.SuggestConsentProvider == "" {
		return ""
	}
	next.SuggestConsentProvider = *provider
	if next.SuggestNext && !prev.SuggestNext || prev.SuggestConsentProvider != *provider {
		return *provider
	}
	return ""
}

func (a *approvalEditor) apply(command string) {
	j := candidateJudge(a.judge)
	var suggestTo string
	if command == "" {
		// A preview or failed save cannot authorize future suggestions.
		suggestTo = suggestionConsent(a.saved, &j)
	}
	if j.TimeoutSeconds < 1 || j.TimeoutSeconds > 30 {
		a.status.SetText(tr("Timeout must be 1–30 whole seconds."))
		return
	}
	dests, err := needsConsent(a.confirmed, j)
	if err != nil {
		a.status.SetText(errorText(err))
		return
	}
	run := func() {
		a.confirmed = j
		a.confirmed.Projects = maps.Clone(j.Projects)
		a.panel.SetSensitive(false)
		a.status.SetText(tr("Saving…"))
		if command != "" {
			a.status.SetText(tr("Working…"))
			args := params{"command": command, "projectID": a.project, "settings": params{"patterns": a.patterns}, "judge": j}
			var outcome approvalPreview
			a.w.rpc("autoApproval.test", args, &outcome, func(err error) {
				a.panel.SetSensitive(true)
				if err != nil {
					a.status.SetText(errorText(err))
					return
				}
				a.status.SetText(outcome.text())
			})
			return
		}
		a.save(judgeChanges(a.saved, j, a.initialProvider), a.revision, approvalRules{a.previous, a.exact}, a.patterns, true)
	}
	if suggestTo != "" {
		afterConsent := run
		run = func() {
			confirm(a.win, tr("Allow prompt suggestions?"), fmt.Sprintf(tr("Shiori may send up to three recent prompt and reply pairs to %s to suggest your next prompt. This also applies to sessions that explicitly enable suggestions when the default is off."), providerName(suggestTo)), tr("Allow suggestions"), afterConsent)
		}
	}
	if len(dests) > 0 {
		confirm(a.win, tr("Allow external model review?"), fmt.Sprintf(tr("Eligible commands, tool names, arguments and policy notes may be sent to %s. Model approval can lift sandbox restrictions. Use only for trusted projects."), strings.Join(dests, ", ")), tr("Allow review"), run)
	} else {
		run()
	}
}

func (a *approvalEditor) keyControls() {
	key := gtk.NewPasswordEntry()
	key.SetHExpand(true)
	msg := tr("No credential configured")
	if a.configured {
		msg = tr("Credential configured for this endpoint")
	}
	a.panel.Append(label(msg, "dim-label"))
	change := func(clear bool) {
		args := params{}
		method := "judgeKey.clear"
		if !clear {
			if key.Text() == "" || a.saved.BaseURL == "" || a.judge.BaseURL != a.saved.BaseURL {
				a.status.SetText(tr("Save the destination before adding a key."))
				return
			}
			method = "judgeKey.set"
			args = params{"key": key.Text(), "baseURL": a.saved.BaseURL, "preset": a.saved.Preset}
		}
		a.panel.SetSensitive(false)
		a.status.SetText(tr("Saving…"))
		var result judgeResult
		a.w.rpc(method, args, &result, func(err error) {
			a.panel.SetSensitive(true)
			if err != nil {
				a.status.SetText(errorText(err))
				return
			}
			key.SetText("")
			a.configured = result.KeyConfigured
			a.draw()
			a.status.SetText(tr("Credential updated."))
		})
	}
	set := button(tr("Set key"), func() { change(false) })
	set.SetSensitive(false)
	key.ConnectChanged(func() { set.SetSensitive(key.Text() != "") })
	a.panel.Append(row(6, key, set, button(tr("Clear"), func() { change(true) })))
}

type matchResult struct{ MatchedIDs, DeniedIDs []string }

// The displayed history can exceed the request limit. Split only when the
// transport rejects the size, and never return a partial preview.
func matchHistory(rpc func(string, any, any, func(error)), entries []params, patterns []string, done func(matchResult, error)) {
	var result matchResult
	rpc("autoApproval.matches", params{"entries": entries, "patterns": patterns}, &result, func(err error) {
		var problem *socketclient.RPCError
		if len(entries) < 2 || !errors.As(err, &problem) || problem.Code != "request_too_large" {
			done(result, err)
			return
		}
		mid := len(entries) / 2
		matchHistory(rpc, entries[:mid], patterns, func(first matchResult, err error) {
			if err != nil {
				done(matchResult{}, err)
				return
			}
			matchHistory(rpc, entries[mid:], patterns, func(last matchResult, err error) {
				if err != nil {
					done(matchResult{}, err)
					return
				}
				done(matchResult{append(first.MatchedIDs, last.MatchedIDs...), append(first.DeniedIDs, last.DeniedIDs...)}, nil)
			})
		})
	})
}

func (a *approvalEditor) history(s session, rules *gtk.TextView) {
	recent := s.ID == ""
	title := tr("Approval history  ·  ") + s.ref()
	if recent {
		title = tr("Recent approvals across sessions")
	}
	win, b := dialog(a.win, title, 680, 540)
	status := paragraph(tr("Loading…"), "dim-label")
	b.Append(status)
	list := column(10)
	b.Append(scroller(list))
	var history struct {
		Entries []struct {
			ID, Title, Source, Outcome, Reason, Summary, Execution, Model string
			ApprovalDanger, ApprovalDangerThreshold                       *int
			LatencyMS                                                     *int64
			Suggestions, Operations                                       []string
			RuleLines                                                     []int
		}
	}
	var matches matchResult
	// Match the snapshot that the user is reviewing, even when new requests arrive.
	var entries []params
	patterns := slices.Clone(a.patterns)
	project := a.project
	if !recent && s.Project != nil {
		project = s.Project.ID
	}
	patterns = append(patterns, a.judge.Projects[project].Patterns...)
	canAdd := recent || a.project == "" || s.Project != nil && s.Project.ID == a.project
	appendRules := func(suggestions []string) {
		target, area := dialog(win, tr("Review suggested rules"), 600, 330)
		targetName := tr("all projects")
		if a.project != "" {
			targetName = a.project
			for _, p := range a.w.projects {
				if p.ID == a.project {
					targetName = p.Name
				}
			}
		}
		area.Append(paragraph(fmt.Sprintf(tr("These regular expressions apply to %s. Review the variable arguments before adding them to your unsaved rules."), targetName)))
		view, editor := textArea(strings.Join(suggestions, "\n"), 145)
		view.SetMonospace(true)
		editor.SetHasFrame(true)
		area.Append(editor)
		feedback := paragraph("", "warning")
		area.Append(feedback)
		if recent {
			a.organizer(target, area, view, feedback, patterns)
		}
		area.Append(row(6, space(), button(tr("Cancel"), target.Close), button(tr("Check matches…"), func() {
			additions := ruleLines(body(view))
			if len(additions) == 0 {
				feedback.SetText(tr("Enter at least one rule."))
				return
			}
			area.SetSensitive(false)
			feedback.SetText(tr("Checking approval history…"))
			matchHistory(a.w.rpc, entries, mergeRules(patterns, additions), func(preview matchResult, err error) {
				if !target.Visible() {
					return
				}
				area.SetSensitive(true)
				if err != nil {
					feedback.SetText(errorText(err))
					return
				}
				feedback.SetText("")
				message := fmt.Sprintf(tr("With these rules, %d requests in this session match."), len(preview.MatchedIDs))
				if recent {
					message = fmt.Sprintf(tr("With these rules, %d displayed requests match."), len(preview.MatchedIDs))
				}
				if n := len(preview.DeniedIDs); n > 0 {
					message += fmt.Sprintf(tr("\n\nWarning: %d previously denied requests also match. Narrow the rules to avoid allowing them."), n)
				}
				confirm(target, tr("Add rules to draft?"), message, tr("Add to draft"), func() {
					next := mergeRules(ruleLines(body(rules)), additions)
					rules.Buffer().SetText(strings.Join(next, "\n"))
					target.Close()
					win.Close()
					a.status.SetText(tr("Review your rules and save to apply them."))
				})
			})
		}, "suggested-action")))
		target.Present()
	}
	render := func() {
		status.SetText(fmt.Sprintf(tr("%d approvals  ·  %d matches  ·  %d previously denied matches"), len(history.Entries), len(matches.MatchedIDs), len(matches.DeniedIDs)))
		selected := make(map[int]bool)
		review := button("", func() {
			var suggestions []string
			for i, item := range history.Entries {
				if selected[i] {
					suggestions = mergeRules(suggestions, item.Suggestions)
				}
			}
			appendRules(suggestions)
		})
		update := func() {
			review.SetLabel(fmt.Sprintf(tr("Review selected (%d)…"), len(selected)))
			review.SetSensitive(len(selected) > 0)
		}
		update()
		var all []string
		for i, item := range history.Entries {
			state := approvalLabel(item.Source) + "  ·  " + approvalLabel(item.Outcome)
			matched := slices.Contains(matches.MatchedIDs, item.ID)
			card := column(4, label(state, "heading"))
			if slices.Contains(matches.DeniedIDs, item.ID) {
				card.Append(paragraph(tr("Previously denied, now matches these rules"), "error"))
			} else if matched {
				card.Append(label(tr("Matches current rules"), "dim-label"))
			}
			if item.Source == "secret" {
				card.Append(label(tr("Sensitive operation  ·  arguments hidden")))
			} else {
				if score := dangerScore(item.ApprovalDanger, item.ApprovalDangerThreshold); score != "" {
					card.Append(paragraph(score, "strong"))
				}
				if audit := approvalAudit(item.Model, item.LatencyMS, item.Execution); audit != "" {
					card.Append(paragraph(audit, "dim-label"))
				}
				if item.Title != "" && !slices.Contains(item.Operations, item.Title) {
					card.Append(paragraph(approvalTitle(item.Title)))
				}
				if len(item.Operations) > 0 {
					text := approvalOperationsText(item.Operations)
					card.Append(paragraph(text, "monospace"))
					if raw := strings.Join(item.Operations, "\n"); raw != text {
						card.Append(button(tr("Copy rule input"), func() { copyText(raw) }, "flat"))
					}
				}
				if item.Summary != "" {
					card.Append(paragraph(approvalMessage(item.Summary)))
				}
				if item.Reason != "" {
					card.Append(paragraph(approvalMessage(item.Reason), "dim-label"))
				}
				if len(item.RuleLines) > 0 {
					card.Append(label(fmt.Sprintf(tr("Rule lines %v"), item.RuleLines), "dim-label"))
				}
				if canAdd && !matched && item.Outcome == "allowed" && item.Source == "manual" && len(item.Suggestions) > 0 {
					pick := check(tr("Select"), false)
					pick.ConnectToggled(func() {
						if pick.Active() {
							selected[i] = true
						} else {
							delete(selected, i)
						}
						update()
					})
					card.Append(row(8, pick, button(tr("Review suggestion…"), func() { appendRules(item.Suggestions) })))
					all = mergeRules(all, item.Suggestions)
				}
			}
			list.Append(card)
			list.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
		}
		if len(all) > 0 {
			b.Append(row(8, review, button(tr("Review all unmatched suggestions…"), func() { appendRules(all) })))
		}
	}
	a.w.rpc("autoApproval.history", params{"threadId": s.ID}, &history, func(err error) {
		if err != nil {
			status.SetText(errorText(err))
			return
		}
		if !recent {
			slices.Reverse(history.Entries)
		}
		entries = make([]params, 0, len(history.Entries))
		for _, item := range history.Entries {
			entries = append(entries, params{"id": item.ID, "operations": item.Operations, "outcome": item.Outcome})
		}
		matchHistory(a.w.rpc, entries, append([]string{}, patterns...), func(result matchResult, err error) {
			matches = result
			render()
			if err != nil {
				status.SetText(tr("Could not check the current rules. ") + errorText(err))
			}
		})
	})
	win.Present()
}

func (a *approvalEditor) organizer(win *gtk.Window, area *gtk.Box, view *gtk.TextView, feedback *gtk.Label, existing []string) {
	reviewer := a.saved
	if a.project != "" {
		var err error
		reviewer, err = reviewer.Effective(a.project)
		if err != nil {
			return
		}
	}
	if !reviewer.Enabled || reviewer.Preset != "session" || reviewer.Provider == "" || reviewer.Provider != reviewer.ConsentProvider || reviewer.Model == "" || domain.ProviderDisabled(reviewer.Provider) {
		area.Append(paragraph(tr("Save an enabled session reviewer to organize suggested rules with AI."), "dim-label"))
		return
	}
	destination := providerName(reviewer.Provider) + " / " + reviewer.Model
	area.Append(paragraph(fmt.Sprintf(tr("Organizing sends eligible generated shell patterns to the saved reviewer %s. Review the changes and matches before adding rules."), destination), "dim-label"))
	diff := gtk.NewExpander(tr("Review changes"))
	diff.SetVisible(false)
	area.Append(diff)
	var original string
	restore := button(tr("Restore original"), func() {
		view.Buffer().SetText(original)
		diff.SetVisible(false)
		feedback.SetText("")
	})
	restore.SetVisible(false)
	organize := button(tr("Organize with AI"), func() {
		before := body(view)
		lines := ruleLines(before)
		if len(lines) < 2 {
			feedback.SetText(tr("Choose at least two suggested rules."))
			return
		}
		area.SetSensitive(false)
		feedback.SetText(tr("Working…"))
		var result struct{ Patterns []string }
		args := params{"provider": reviewer.Provider, "model": reviewer.Model, "projectID": a.project, "patterns": lines, "existing": existing}
		a.w.rpc("autoApproval.organize", args, &result, func(err error) {
			if !win.Visible() {
				return
			}
			area.SetSensitive(true)
			if err != nil {
				feedback.SetText(errorText(err))
				return
			}
			if len(result.Patterns) == 0 || slices.Equal(result.Patterns, lines) {
				feedback.SetText(tr("No eligible changes."))
				return
			}
			original = before
			after := strings.Join(result.Patterns, "\n")
			comparison := column(6, label(tr("Before"), "strong"), paragraph(before, "monospace"), label(tr("After"), "strong"), paragraph(after, "monospace"))
			diff.SetChild(approvalScroll(comparison, 160))
			diff.SetVisible(true)
			diff.SetExpanded(true)
			restore.SetVisible(true)
			view.Buffer().SetText(after)
			feedback.SetText(tr("Review the changes, then check matches. Nothing has been saved."))
		})
	})
	area.Append(row(6, organize, restore))
}

func mergeRules(current, additions []string) []string {
	next := slices.Clone(current)
	for _, rule := range additions {
		if !slices.Contains(next, rule) {
			next = append(next, rule)
		}
	}
	return next
}

func (w *window) exactRules(commands []string) {
	win, b := dialog(w.win, tr("Allow exact commands"), 540, 340)
	b.Append(paragraph(tr("Allow selected commands in all projects for future requests. This will not answer the current request.")))
	list := column(8)
	b.Append(scroller(list))
	status := paragraph("", "error")
	b.Append(status)
	var choices []*gtk.CheckButton
	add := button(tr("Add to allowlist"), func() {
		var selected []string
		for i, c := range choices {
			if c.Active() {
				selected = append(selected, commands[i])
			}
		}
		if len(selected) == 0 {
			return
		}
		b.SetSensitive(false)
		w.rpc("approvalSettings.addExactCommands", params{"commands": selected}, nil, func(err error) {
			if err != nil {
				b.SetSensitive(true)
				status.SetText(errorText(err))
				return
			}
			win.Close()
			w.notice(tr("Exact commands added. Review the current approval separately."))
		})
	}, "suggested-action")
	add.SetSensitive(false)
	for _, command := range commands {
		c := gtk.NewCheckButton()
		c.SetChild(paragraph(command, "monospace"))
		choices = append(choices, c)
		c.ConnectToggled(func() {
			add.SetSensitive(slices.ContainsFunc(choices, func(item *gtk.CheckButton) bool { return item.Active() }))
		})
		list.Append(c)
	}
	b.Append(row(8, space(), button(tr("Cancel"), win.Close), add))
	win.Present()
}

func judgeChanges(saved, edited state.JudgeSettings, initialProvider string) params {
	// Explicit zero values clear old settings. Include only editable changes,
	// never the reviewer evidence and credentials returned by a different API.
	patch := params{}
	add := func(name string, before, after any) {
		if !reflect.DeepEqual(before, after) {
			patch[name] = after
		}
	}
	add("enabled", saved.Enabled, edited.Enabled)
	add("preset", saved.Preset, edited.Preset)
	add("baseURL", saved.BaseURL, edited.BaseURL)
	add("model", saved.Model, edited.Model)
	add("effort", saved.Effort, edited.Effort)
	add("assistantProvider", saved.AssistantProvider, edited.AssistantProvider)
	add("assistantModel", saved.AssistantModel, edited.AssistantModel)
	add("assistantEffort", saved.AssistantEffort, edited.AssistantEffort)
	add("suggestNext", saved.SuggestNext, edited.SuggestNext)
	add("suggestConsentProvider", saved.SuggestConsentProvider, edited.SuggestConsentProvider)
	add("prompt", saved.Prompt, edited.Prompt)
	add("consentProvider", saved.ConsentProvider, edited.ConsentProvider)
	add("timeoutSeconds", saved.TimeoutSeconds, edited.TimeoutSeconds)
	add("dangerThreshold", saved.DangerThreshold, edited.DangerThreshold)
	if !slices.Equal(saved.Exclusions, edited.Exclusions) {
		patch["exclusions"] = append([]string{}, edited.Exclusions...)
	}
	if len(saved.Projects)+len(edited.Projects) > 0 {
		add("projects", saved.Projects, edited.Projects)
	}
	if initialProvider == "" || edited.Provider != initialProvider || saved.Model != edited.Model || saved.Effort != edited.Effort || saved.ConsentProvider != edited.ConsentProvider || saved.SuggestConsentProvider != edited.SuggestConsentProvider {
		add("provider", saved.Provider, edited.Provider)
	}
	return patch
}

func mergeRuleEdits(old, local, latest []string) []string {
	if slices.Equal(old, latest) {
		return local
	}
	out := []string{}
	for _, rule := range latest {
		if !slices.Contains(old, rule) || slices.Contains(local, rule) {
			out = append(out, rule)
		}
	}
	for _, rule := range local {
		if !slices.Contains(old, rule) && !slices.Contains(out, rule) {
			out = append(out, rule)
		}
	}
	return out
}

func rebaseJudgePatch(patch params, saved, latest state.JudgeSettings) (params, error) {
	// A previously confirmed change must not enable or send notes to a new destination.
	for _, j := range []state.JudgeSettings{saved, latest} {
		for id := range j.Projects {
			old, err := saved.Effective(id)
			current, currentErr := latest.Effective(id)
			if err != nil || currentErr != nil || old.Enabled != current.Enabled || old.BaseURL != current.BaseURL || old.Preset != current.Preset {
				return nil, errors.New(tr("Review destination changed. Reopen Settings and confirm the destination."))
			}
		}
	}
	if saved.Preset != latest.Preset || saved.BaseURL != latest.BaseURL || saved.Provider != latest.Provider || saved.Enabled != latest.Enabled ||
		saved.AssistantProvider != latest.AssistantProvider || saved.SuggestNext != latest.SuggestNext || saved.SuggestConsentProvider != latest.SuggestConsentProvider {
		return nil, errors.New(tr("Review destination changed. Reopen Settings and confirm the destination."))
	}
	next := maps.Clone(patch)
	if lines, ok := patch["exclusions"].([]string); ok {
		next["exclusions"] = mergeRuleEdits(saved.Exclusions, lines, latest.Exclusions)
	}
	if projects, ok := patch["projects"].(map[string]state.JudgeProjectOverride); ok {
		merged := maps.Clone(latest.Projects)
		if merged == nil {
			merged = map[string]state.JudgeProjectOverride{}
		}
		for id, edited := range projects {
			old, current := saved.Projects[id], merged[id]
			if reflect.DeepEqual(old, edited) {
				continue
			}
			if !slices.Equal(old.Patterns, edited.Patterns) {
				current.Patterns = mergeRuleEdits(old.Patterns, edited.Patterns, current.Patterns)
			}
			if !reflect.DeepEqual(old.Enabled, edited.Enabled) {
				current.Enabled = edited.Enabled
			}
			if !reflect.DeepEqual(old.DangerThreshold, edited.DangerThreshold) {
				current.DangerThreshold = edited.DangerThreshold
			}
			if !reflect.DeepEqual(old.Prompt, edited.Prompt) {
				current.Prompt = edited.Prompt
			}
			if !reflect.DeepEqual(old.Exclusions, edited.Exclusions) {
				switch {
				case reflect.DeepEqual(current.Exclusions, old.Exclusions), reflect.DeepEqual(current.Exclusions, edited.Exclusions):
					current.Exclusions = edited.Exclusions
				case old.Exclusions == nil || edited.Exclusions == nil || current.Exclusions == nil:
					return nil, errors.New(tr("Project exclusions changed. Reopen Settings and review the exclusions."))
				default:
					result := mergeRuleEdits(*old.Exclusions, *edited.Exclusions, *current.Exclusions)
					current.Exclusions = &result
				}
			}
			merged[id] = current
		}
		next["projects"] = merged
	}
	return next, nil
}

func approvalWrite(patch params, revision string, baseline approvalRules, patterns []string) (string, params) {
	args := params{}
	rulesChanged := !slices.Equal(baseline.Patterns, patterns)
	if rulesChanged {
		args["settings"] = params{"patterns": append([]string{}, patterns...), "previousPatterns": append([]string{}, baseline.Patterns...), "commands": []string{}, "exactCommands": []string{}, "mcp": []string{}}
		args["previousExactCommands"] = append([]string{}, baseline.ExactCommands...)
	}
	if len(patch) == 0 {
		if rulesChanged {
			return "approvalSettings.set", args
		}
		return "", nil
	}
	if revision != "" {
		args["expectedRevision"] = revision
	}
	if !rulesChanged {
		args["settings"] = patch
		return "judgeSettings.set", args
	}
	args["judge"] = patch
	return "autoApproval.set", args
}

func (a *approvalEditor) saveError(err error) {
	a.panel.SetSensitive(true)
	a.status.SetText(errorText(err))
}

func (a *approvalEditor) save(patch params, revision string, baseline approvalRules, patterns []string, retry bool) {
	if len(patch) > 0 && revision == "" {
		a.saveError(errors.New(tr("Update the local daemon before saving reviewer settings.")))
		return
	}
	method, args := approvalWrite(patch, revision, baseline, patterns)
	if method == "" {
		if !retry {
			// Another client already applied the edit. Use its unified rules
			// as the new baseline so a subsequent save cannot undo its changes.
			a.previous, a.patterns, a.exact = baseline.Patterns, baseline.Patterns, baseline.ExactCommands
			a.draw()
		}
		a.panel.SetSensitive(true)
		a.status.SetText(tr("Saved."))
		return
	}
	var result judgeResult
	a.w.rpc(method, args, &result, func(err error) {
		if err != nil {
			var rpc *socketclient.RPCError
			if retry && errors.As(err, &rpc) && (rpc.Code == "conflict" || rpc.Message == "Approval rules have changed. Reopen settings" || rpc.Message == "Exact-match rules have changed. Reopen settings") {
				a.reloadForSave(patch, baseline, patterns)
				return
			}
			a.saveError(err)
			return
		}
		if method != "judgeSettings.set" {
			a.previous, a.patterns, a.exact = patterns, patterns, []string{}
		}
		if method != "approvalSettings.set" {
			if other := a.other; other != nil && other.revision == revision && other.panel.Sensitive() {
				other.syncSettings(result)
			}
			a.load(result)
			if a.assistant {
				a.w.dismissSuggestion()
				a.w.requestedTurns = make(map[string]string)
			}
		}
		a.panel.SetSensitive(true)
		a.draw()
		if a.assistant {
			a.status.SetText(tr("Saved."))
		} else {
			a.status.SetText(tr("Rules and review settings saved."))
		}
	})
}

// The other panel saved against our revision. Preserve edits on this page
// while moving the assistant selection to the fields used by the new preset.
func (a *approvalEditor) syncSettings(result judgeResult) {
	draft := a.judge
	edited := len(judgeChanges(a.saved, draft, a.initialProvider)) > 0
	a.load(result)
	if !edited {
		a.draw()
		return
	}
	source := &draft
	if !a.assistant {
		a.judge = draft
		source = &result.Settings
	}
	p, m, e := assistantFields(source)
	provider, model, effort := assistantFields(&a.judge)
	*provider, *model, *effort = *p, *m, *e
	a.judge.SuggestNext = source.SuggestNext
	a.judge.SuggestConsentProvider = source.SuggestConsentProvider
	a.draw()
}

func (a *approvalEditor) reloadForSave(patch params, baseline approvalRules, patterns []string) {
	reapply := func(rules approvalRules) {
		merged := mergeRuleEdits(baseline.Patterns, patterns, rules.Patterns)
		if len(patch) == 0 {
			a.save(nil, "", rules, merged, false)
			return
		}
		var current judgeResult
		a.w.rpc("judgeSettings.get", nil, &current, func(err error) {
			if err != nil {
				a.saveError(err)
				return
			}
			next, err := rebaseJudgePatch(patch, a.saved, current.Settings)
			if err != nil {
				a.saveError(err)
				return
			}
			a.save(next, current.Revision, rules, merged, false)
		})
	}
	if slices.Equal(baseline.Patterns, patterns) {
		reapply(baseline)
		return
	}
	var latest approvalRules
	a.w.rpc("approvalSettings.get", nil, &latest, func(err error) {
		if err != nil {
			a.saveError(err)
			return
		}
		reapply(latest)
	})
}
