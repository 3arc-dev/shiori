package main

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

func (w *window) refreshSkills() {
	e := w.active
	if e == nil || w.core == nil || !w.composePane.Visible() {
		return
	}
	provider := e.value.Provider
	var dirs []string
	if s := w.detail; s != nil {
		dirs = s.AdditionalDirs
	} else {
		for _, p := range w.projects {
			if p.ID == e.project && p.AdditionalDirs != nil {
				dirs = *p.AdditionalDirs
			}
		}
	}
	key := strings.Join(append([]string{provider, e.cwd}, dirs...), "\x00")
	if key == w.skillKey {
		return
	}
	w.skillKey = key
	w.skills = nil
	var list []domain.AvailableCommand
	w.rpc("skills.list", params{"provider": provider, "cwd": e.cwd, "additionalDirs": dirs}, &list, func(err error) {
		if key != w.skillKey {
			return
		}
		if err != nil {
			w.skillKey = ""
			return
		}
		w.skills = list
		w.suggestSkills()
	})
}

func (w *window) commands() []domain.AvailableCommand {
	var commands []domain.AvailableCommand
	if s := w.detail; s != nil && s.Provider == w.active.value.Provider {
		for _, c := range s.AvailableCommands {
			c.Name = "/" + strings.TrimLeft(c.Name, "/")
			commands = append(commands, c)
		}
	}
	for _, s := range w.skills {
		name := strings.TrimLeft(s.Name, "/$")
		if w.active.value.Provider == "pi" && !strings.HasPrefix(name, "skill:") {
			name = "skill:" + name
		}
		s.Name = "/" + name
		commands = append(commands, s)
	}
	slices.SortStableFunc(commands, func(a, b domain.AvailableCommand) int { return strings.Compare(a.Name, b.Name) })
	return slices.CompactFunc(commands, func(a, b domain.AvailableCommand) bool { return a.Name == b.Name })
}

func (w *window) skillToken() string {
	buf := w.prompt.Buffer()
	before := buf.Text(buf.StartIter(), buf.IterAtMark(buf.GetInsert()), true)
	return skillToken(before, w.active.value.Provider)
}

func skillToken(before, provider string) string {
	token := before
	if i := strings.LastIndexFunc(before, unicode.IsSpace); i >= 0 {
		_, size := utf8.DecodeRuneInString(before[i:])
		token = before[i+size:]
	}
	if (strings.HasPrefix(token, "/") || strings.HasPrefix(token, "$") && provider == "codex") && !strings.Contains(token[1:], "/") {
		return token
	}
	return ""
}
func (w *window) hideSkills() {
	w.candidates = nil
	w.highlight = 0
	clear(w.suggestions)
	w.suggestions.SetVisible(false)
}
func (w *window) suggestSkills() {
	w.hideSkills()
	if w.active == nil {
		return
	}
	token := w.skillToken()
	if token == "" {
		return
	}
	query := strings.ToLower(token[1:])
	for _, c := range w.commands() {
		if strings.Contains(strings.ToLower(c.Name), query) {
			w.candidates = append(w.candidates, c.Name)
			if len(w.candidates) == 4 {
				break
			}
		}
	}
	w.drawSuggestions()
}
func (w *window) drawSuggestions() {
	clear(w.suggestions)
	w.suggestions.SetVisible(len(w.candidates) > 0)
	for i, name := range w.candidates {
		if w.compact && i/2 != w.highlight/2 {
			continue
		}
		b := button("", func() { w.completeSkill(name) }, "flat")
		b.SetChild(line(name))
		b.SetFocusOnClick(false)
		if i == w.highlight {
			b.AddCSSClass("current")
		}
		w.suggestions.Append(b)
	}
}
func (w *window) completeSkill(name string) {
	b := w.prompt.Buffer()
	token := w.skillToken()
	b.BeginUserAction()
	if token != "" {
		end := b.IterAtMark(b.GetInsert())
		start := b.IterAtOffset(end.Offset() - utf8.RuneCountInString(token))
		b.Delete(start, end)
	}
	b.InsertAtCursor(name + " ")
	b.EndUserAction()
	w.hideSkills()
	w.prompt.GrabFocus()
}
func (w *window) pickSkill() {
	e := w.active
	if e == nil {
		return
	}
	w.skillKey = ""
	w.refreshSkills()
	win, b := dialog(w.win, tr("Skills and commands"), 500, 460)
	search := gtk.NewSearchEntry()
	search.SetPlaceholderText(tr("Search skills and commands"))
	list := column(4)
	b.Append(search)
	b.Append(scroller(list))
	render := func() {
		if e != w.active {
			win.Close()
			return
		}
		clear(list)
		q := strings.ToLower(search.Text())
		for _, c := range w.commands() {
			if !strings.Contains(strings.ToLower(c.Name+" "+c.Description), q) {
				continue
			}
			btn := button("", func() {
				win.Close()
				if e == w.active && e.id == w.sel {
					w.completeSkill(c.Name)
				}
			}, "flat")
			btn.SetChild(column(3, line(c.Name, "heading"), line(c.Description, "dim-label")))
			btn.SetTooltipText(c.Description)
			list.Append(btn)
		}
		if list.FirstChild() == nil {
			list.Append(paragraph(tr("No matching skills or commands in this workspace."), "dim-label"))
		}
	}
	search.ConnectSearchChanged(render)
	render()
	glib.TimeoutAdd(250, func() bool {
		if !win.Visible() {
			return false
		}
		if w.skills != nil {
			render()
			return false
		}
		return w.skillKey != ""
	})
	win.Present()
	search.GrabFocus()
}
