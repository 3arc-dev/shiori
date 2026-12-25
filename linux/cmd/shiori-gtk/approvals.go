package main

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type judgeResult struct {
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
	status                    *gtk.Label
}

func (w *window) approvalSettings(win *gtk.Window, b *gtk.Box) {
	editor := &approvalEditor{w: w, win: win, panel: column(10), status: paragraph("")}
	b.Append(editor.panel)
	b.Append(editor.status)
	var rules struct{ Patterns, ExactCommands []string }
	w.rpc("approvalSettings.get", nil, &rules, func(err error) {
		if err != nil {
			editor.status.SetText(errorText(err))
			return
		}
		editor.previous = append([]string{}, rules.Patterns...)
		editor.patterns = editor.previous
		editor.exact = append([]string{}, rules.ExactCommands...)
		var judge judgeResult
		w.rpc("judgeSettings.get", nil, &judge, func(err error) {
			if err != nil {
				editor.status.SetText(errorText(err))
				return
			}
			editor.load(judge)
			editor.draw()
		})
	})
}

func (a *approvalEditor) load(result judgeResult) {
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

func (a *approvalEditor) draw() {
	b := a.panel
	clear(b)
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
	b.Append(paragraph(tr("One rule per line. Start with shell, mcp or tool and a space. A regex must match the entire operation. Project rules extend the global list."), "dim-label"))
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
	})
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
	b.Append(paragraph(tr("Test uses the current rules and may contact the configured reviewer. The command is never executed."), "dim-label"))
	command := field("", tr("Example command or tool operation"))
	test := button(tr("Test"), func() {
		if strings.TrimSpace(command.Text()) != "" {
			a.apply(command.Text())
		}
	})
	b.Append(row(6, command, test))
	b.Append(button(tr("Save rules and reviewer"), func() { a.apply("") }, "suggested-action"))
}

func (a *approvalEditor) globalJudge() {
	j, b := &a.judge, a.panel
	on := check(tr("Enable model review for unmatched operations"), j.Enabled)
	on.ConnectToggled(func() { j.Enabled = on.Active() })
	b.Append(on)
	presets := map[string]string{"session": tr("Session provider"), "opencodeGo": "OpenCode Go", "openRouter": "OpenRouter", "custom": tr("Custom HTTPS")}
	picker := dropdown([]string{"session", "opencodeGo", "openRouter", "custom"}, j.Preset, func(id string) string { return presets[id] }, func(p string) {
		if j.Preset == p {
			return
		}
		j.Preset = p
		j.BaseURL = map[string]string{"opencodeGo": state.JudgeOpenCodeGoURL, "openRouter": state.JudgeOpenRouterURL}[p]
		j.Model = ""
		j.Effort = ""
		glib.IdleAdd(a.draw)
	})
	b.Append(namedField(tr("Reviewer"), picker))
	if j.Preset == "session" {
		available := []string{}
		for _, p := range providers {
			if state.JudgeSessionProviderSupported(p) && (!domain.ProviderDisabled(p) || p == j.Provider) {
				available = append(available, p)
			}
		}
		if len(available) > 0 {
			if j.Provider == "" {
				j.Provider = available[0]
			}
			b.Append(namedField(tr("Provider"), dropdown(available, j.Provider, providerName, func(p string) {
				j.Provider = p
				j.Model = ""
				j.Effort = ""
				glib.IdleAdd(a.draw)
			})))
			options := []string{""}
			for _, m := range a.w.models.options(j.Provider) {
				options = append(options, m.ID)
			}
			if j.Model != "" && !slices.Contains(options, j.Model) {
				options = append(options, j.Model)
			}
			if len(options) > 1 {
				b.Append(namedField(tr("Models"), dropdown(options, j.Model, func(id string) string {
					if id == "" {
						return tr("Choose model")
					}
					return id
				}, func(m string) {
					j.Model = m
					j.Effort = ""
					glib.IdleAdd(a.draw)
				})))
			}
		}
	} else {
		url := field(j.BaseURL, "https://example.org/v1")
		url.SetEditable(j.Preset == "custom")
		url.ConnectChanged(func() { j.BaseURL = strings.TrimSpace(url.Text()) })
		b.Append(namedField(tr("API base URL"), url))
		if j.Preset == a.saved.Preset && j.BaseURL == a.saved.BaseURL {
			a.keyControls()
		} else {
			b.Append(paragraph(tr("Save the destination before storing a credential."), "dim-label"))
		}
	}
	model := field(j.Model, tr("Model ID"))
	model.ConnectChanged(func() { j.Model = strings.TrimSpace(model.Text()) })
	b.Append(namedField(tr("Model ID"), model))
	if j.Preset == "session" {
		efforts := []string{"", "off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
		for _, option := range a.w.models.options(j.Provider) {
			if option.ID == j.Model && len(option.Efforts) > 0 {
				efforts = append([]string{""}, option.Efforts...)
			}
		}
		if !slices.Contains(efforts, j.Effort) {
			efforts = append(efforts, j.Effort)
		}
		b.Append(namedField(tr("Effort"), dropdown(efforts, j.Effort, func(k string) string {
			if k == "" {
				return tr("Default")
			}
			return k
		}, func(v string) { j.Effort = v })))
	}
	timeout := field(strconv.Itoa(j.TimeoutSeconds), tr("1 to 30"))
	conf := field(strconv.FormatFloat(j.MinConfidence, 'f', -1, 64), tr("0.90 to 1"))
	timeout.ConnectChanged(func() { j.TimeoutSeconds, _ = strconv.Atoi(timeout.Text()) })
	conf.ConnectChanged(func() { j.MinConfidence, _ = strconv.ParseFloat(conf.Text(), 64) })
	b.Append(namedField(tr("Timeout (s)"), timeout))
	b.Append(namedField(tr("Min confidence"), conf))
	a.notes(j.Prompt, j.Exclusions, func(text string) { j.Prompt = text }, func(lines []string) { j.Exclusions = lines })
}

func (a *approvalEditor) notes(prompt string, exclusions []string, setPrompt func(string), setExclusions func([]string)) {
	b := a.panel
	b.Append(label(tr("Policy notes"), "heading"))
	v, area := textArea(prompt, 74)
	area.SetHasFrame(true)
	v.Buffer().ConnectChanged(func() { setPrompt(body(v)) })
	b.Append(area)
	b.Append(label(tr("Exclusions  ·  one regular expression per line"), "heading"))
	ex, area := textArea(strings.Join(exclusions, "\n"), 74)
	area.SetHasFrame(true)
	ex.Buffer().ConnectChanged(func() { setExclusions(ruleLines(body(ex))) })
	b.Append(area)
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
	})))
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

func (a *approvalEditor) apply(command string) {
	j := candidateJudge(a.judge)
	dests, err := needsConsent(a.confirmed, j)
	if err != nil {
		a.status.SetText(errorText(err))
		return
	}
	// The RPC merges fields, so send explicit empty values to clear old settings.
	judge := params{"enabled": j.Enabled, "preset": j.Preset, "baseURL": j.BaseURL, "provider": j.Provider, "model": j.Model, "effort": j.Effort, "prompt": j.Prompt,
		"consentProvider": j.ConsentProvider, "timeoutSeconds": j.TimeoutSeconds, "minConfidence": j.MinConfidence, "projects": j.Projects, "exclusions": j.Exclusions}
	settings := params{"patterns": a.patterns, "previousPatterns": a.previous, "commands": []string{}, "exactCommands": []string{}, "mcp": []string{}}
	args := params{"settings": settings, "judge": judge}
	run := func() {
		a.confirmed = j
		a.panel.SetSensitive(false)
		a.status.SetText(tr("Working…"))
		if command != "" {
			args["command"] = command
			args["projectID"] = a.project
			var outcome struct {
				Allow           bool
				Reason, Summary string
				DurationMS      int
			}
			a.w.rpc("autoApproval.test", args, &outcome, func(err error) {
				a.panel.SetSensitive(true)
				if err != nil {
					a.status.SetText(errorText(err))
					return
				}
				decision := tr("Manual review")
				if outcome.Allow {
					decision = tr("Allow")
				}
				a.status.SetText(strings.TrimSpace(decision + "\n" + approvalMessage(outcome.Summary) + "\n" + approvalMessage(outcome.Reason)))
			})
			return
		}
		args["previousExactCommands"] = a.exact
		var result judgeResult
		a.w.rpc("autoApproval.set", args, &result, func(err error) {
			a.panel.SetSensitive(true)
			if err != nil {
				a.status.SetText(errorText(err))
				return
			}
			a.previous = a.patterns
			a.exact = []string{}
			a.load(result)
			a.draw()
			a.status.SetText(tr("Rules and review settings saved."))
		})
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
		key.SetText("")
		var result judgeResult
		a.w.rpc(method, args, &result, func(err error) {
			if err != nil {
				a.status.SetText(errorText(err))
				return
			}
			a.configured = result.KeyConfigured
			a.draw()
			a.status.SetText(tr("Credential updated."))
		})
	}
	a.panel.Append(row(6, key, button(tr("Set key"), func() { change(false) }), button(tr("Clear"), func() { change(true) })))
}

func (a *approvalEditor) history(s session, rules *gtk.TextView) {
	win, b := dialog(a.win, tr("Approval history  ·  ")+s.ref(), 680, 540)
	status := paragraph(tr("Loading…"), "dim-label")
	b.Append(status)
	list := column(10)
	b.Append(scroller(list))
	var history struct {
		Entries []struct {
			ID, Title, Source, Outcome, Reason, Summary, Execution, Model string
			Suggestions, Operations                                       []string
			RuleLines                                                     []int
		}
	}
	type matchResult struct{ MatchedIDs, DeniedIDs []string }
	var matches matchResult
	patterns := slices.Clone(a.patterns)
	if s.Project != nil {
		patterns = append(patterns, a.judge.Projects[s.Project.ID].Patterns...)
	}
	canAdd := a.project == "" || s.Project != nil && s.Project.ID == a.project
	appendRules := func(suggestions []string) {
		target, area := dialog(win, tr("Review suggested rules"), 600, 330)
		targetName := tr("all projects")
		if a.project != "" {
			targetName = s.projectName()
		}
		area.Append(paragraph(fmt.Sprintf(tr("These regular expressions apply to %s. Review the variable arguments before adding them to your unsaved rules."), targetName)))
		view, editor := textArea(strings.Join(suggestions, "\n"), 145)
		view.SetMonospace(true)
		editor.SetHasFrame(true)
		area.Append(editor)
		feedback := paragraph("", "warning")
		area.Append(feedback)
		area.Append(row(6, space(), button(tr("Cancel"), target.Close), button(tr("Check matches…"), func() {
			additions := ruleLines(body(view))
			if len(additions) == 0 {
				feedback.SetText(tr("Enter at least one rule."))
				return
			}
			area.SetSensitive(false)
			feedback.SetText(tr("Checking approval history…"))
			var preview matchResult
			a.w.rpc("autoApproval.matches", params{"threadId": s.ID, "patterns": mergeRules(patterns, additions)}, &preview, func(err error) {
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
		var all []string
		for _, item := range slices.Backward(history.Entries) {
			state := approvalLabel(item.Source) + "  ·  " + approvalLabel(item.Outcome)
			matched := slices.Contains(matches.MatchedIDs, item.ID)
			if matched {
				state += tr("  ·  Matches current rules")
			}
			card := column(4, label(state, "heading"))
			if item.Source == "secret" {
				card.Append(label(tr("Sensitive operation  ·  arguments hidden")))
			} else {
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
					card.Append(button(tr("Review suggestion…"), func() { appendRules(item.Suggestions) }))
					for _, r := range item.Suggestions {
						if !slices.Contains(all, r) {
							all = append(all, r)
						}
					}
				}
			}
			list.Append(card)
			list.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
		}
		if len(all) > 0 {
			b.Append(button(tr("Review all unmatched suggestions…"), func() { appendRules(all) }))
		}
	}
	a.w.rpc("autoApproval.history", params{"threadId": s.ID}, &history, func(err error) {
		if err != nil {
			status.SetText(errorText(err))
			return
		}
		a.w.rpc("autoApproval.matches", params{"threadId": s.ID, "patterns": append([]string{}, patterns...)}, &matches, func(err error) {
			render()
			if err != nil {
				status.SetText(tr("Could not check the current rules. ") + errorText(err))
			}
		})
	})
	win.Present()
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
