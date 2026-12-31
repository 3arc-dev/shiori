package main

import (
	"path/filepath"
	"slices"

	"github.com/3arc-dev/shiori/internal/state"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// The local draft owns its destination. A removed registration must never turn
// an unsent prompt into a local run or a run on a newly paired device.
type peerDraft struct {
	MachineID, DeviceID, ProjectID, Cwd, SourceID, Mode string
}

func (d peerDraft) remote() bool { return d.MachineID != "" }

func (d peerDraft) target(targets []peerTarget) (peerTarget, bool) {
	for _, t := range targets {
		if d.remote() && d.MachineID == t.MachineID && d.DeviceID == t.DeviceID {
			return t, true
		}
	}
	return peerTarget{}, false
}

func (d peerDraft) permission(provider string) string {
	if state.ExplicitRemoteMode(provider, d.Mode) {
		return d.Mode
	}
	return "inherit"
}

func (d peerDraft) checked(c peerCheck) peerDraft {
	for _, session := range c.Sessions {
		if session.ID == d.SourceID && session.Cwd != "" {
			d.Cwd = session.Cwd
			break
		}
	}
	d.SourceID = ""
	// Infer only the initial project. Losing access never changes a saved
	// choice, even if another project now uses the same directory.
	project := slices.IndexFunc(c.Projects, func(p peerProject) bool {
		if d.ProjectID != "" {
			return p.ID == d.ProjectID
		}
		return p.Cwd == d.Cwd || len(c.Projects) == 1
	})
	if project >= 0 {
		d.ProjectID, d.Cwd = c.Projects[project].ID, c.Projects[project].Cwd
	}
	return d
}

func (s session) canChooseMachine() bool {
	return s.Status == "draft" && s.writable() && s.finishedCount() == 0 && s.ForkFrom == "" && s.RewindTurnID == ""
}

func (w *window) destination(id string) peerDraft {
	if id == "" {
		return w.blankDestination
	}
	return w.prefs.Destinations[id]
}

func (w *window) setDestination(id string, d peerDraft) {
	if id == "" {
		w.blankDestination = d
		return
	}
	if w.prefs.Destinations[id] == d {
		return
	}
	if d.remote() {
		if w.prefs.Destinations == nil {
			w.prefs.Destinations = make(map[string]peerDraft)
		}
		w.prefs.Destinations[id] = d
	} else {
		delete(w.prefs.Destinations, id)
	}
	w.savePrefs()
}

func (w *window) nextDestination(project string) peerDraft {
	if project == "" {
		if s := w.detail; s != nil && s.ReadOnly {
			for _, target := range w.peerTargets {
				if target.MachineID == s.OwnerMachineID {
					return peerDraft{MachineID: target.MachineID, DeviceID: target.DeviceID, SourceID: s.ID}
				}
			}
		}
		return w.destination(w.sel)
	}
	return peerDraft{}
}

type peerLocation struct {
	target  peerTarget
	check   *peerCheck
	problem string
}

func (c peerCheck) canRun() bool { return c.Scope == "execute" || c.Scope == "full" }

func (w *window) canRunDraft(d peerDraft) bool {
	target, ok := d.target(w.peerTargets)
	l := w.location
	return ok && l != nil && l.target.DeviceID == target.DeviceID && l.target.MachineID == target.MachineID &&
		l.check != nil && l.check.MachineID == target.MachineID && l.check.canRun() &&
		slices.ContainsFunc(l.check.Projects, func(p peerProject) bool { return p.ID != "" && p.ID == d.ProjectID && p.Cwd == d.Cwd })
}

func (w *window) checkLocation(target peerTarget) *peerLocation {
	if l := w.location; l != nil && l.target.MachineID == target.MachineID && l.target.DeviceID == target.DeviceID {
		return l
	}
	l := &peerLocation{target: target}
	w.location = l
	var result peerCheck
	w.rpc("targets.check", target.args(), &result, func(err error) {
		if w.location != l {
			return
		}
		switch {
		case err != nil:
			l.problem = errorText(err)
		case result.MachineID != target.MachineID:
			l.problem = tr("The computer identity changed. Refresh the registration list.")
		default:
			l.check = &result
			if d := w.destination(w.sel); d.MachineID == target.MachineID && d.DeviceID == target.DeviceID {
				w.setDestination(w.sel, d.checked(result))
			}
		}
		w.renderHeader()
		w.showStatus()
	})
	return l
}

func (w *window) choosePeerProject(e *editor, location *peerLocation, project peerProject) bool {
	if e == nil || w.edits[w.sel] != e || w.location != location || e.sending != nil ||
		w.detail != nil && !w.detail.canChooseMachine() {
		return false
	}
	// Permissions can change without rebuilding the project menu.
	d := w.destination(e.id)
	if d.MachineID != location.target.MachineID || d.DeviceID != location.target.DeviceID {
		return false
	}
	d.ProjectID, d.Cwd = project.ID, project.Cwd
	w.setDestination(e.id, d)
	return true
}

func locationMenu(title, iconName string, actions []action) *gtk.MenuButton {
	m := menu(iconName, title, actions...)
	text := line(title)
	text.SetMaxWidthChars(20)
	text.SetHExpand(false)
	m.SetChild(row(4, gtk.NewImageFromIconName(iconName), text, gtk.NewImageFromIconName("pan-down-symbolic")))
	return m
}

func (w *window) sessionLocation(s *session) *gtk.Box {
	b := row(5)
	e := w.edits[w.sel]
	editable := e != nil && (s == nil || s.canChooseMachine())
	d := w.destination(w.sel)
	name, cwd := w.machineName, ""
	if name == "" {
		name = systemMachineName()
	}
	if s != nil {
		cwd = s.Cwd
	} else if e != nil {
		cwd = e.cwd
	}
	var actions []action
	choose := func(next peerDraft) {
		if e == nil || w.edits[w.sel] != e || e.sending != nil || e.awaiting || e.running {
			return
		}
		w.location = nil
		w.setDestination(e.id, next)
		w.renderHeader()
		w.showEditor()
		w.focusPrompt()
	}
	if editable && (len(w.peerTargets) > 0 || d.remote()) {
		actions = append(actions, action{name, func() { choose(peerDraft{}) }})
		for _, t := range w.peerTargets {
			actions = append(actions, action{t.label(w.peerTargets), func() {
				choose(peerDraft{MachineID: t.MachineID, DeviceID: t.DeviceID, Cwd: e.cwd})
			}})
		}
	} else if s != nil {
		actions = w.peerHandoffActions(*s)
	}
	var location *peerLocation
	if d.remote() {
		if target, ok := d.target(w.peerTargets); ok {
			name = target.label(w.peerTargets)
			location = w.checkLocation(target)
		} else {
			name = tr("Machine unavailable")
		}
	} else if s != nil && s.ReadOnly {
		name = w.seen[s.ID].OwnerDisplayName
		if name == "" {
			name = s.OwnerMachineID
		}
		for _, target := range w.peerTargets {
			if target.MachineID == s.OwnerMachineID && (w.live == nil || target.DeviceID == w.live.session.DeviceID) {
				name = target.label(w.peerTargets)
				location = w.checkLocation(target)
				break
			}
		}
		if location != nil && location.check != nil {
			for _, session := range location.check.Sessions {
				if session.ID == s.ID && session.Cwd != "" {
					cwd = session.Cwd
					break
				}
			}
		}
	}
	if p := w.live; p != nil && s != nil && s.ReadOnly {
		owner := p.session
		connection := tr("Disconnected")
		if owner.Online {
			connection = tr("Online")
		}
		l := line(name+"  ·  "+connection, "small")
		l.SetMaxWidthChars(32)
		l.SetHExpand(false)
		detail := button("", func() {
			if location != nil {
				p.page().checkTarget(location.target)
				return
			}
			p.w.notice(name + tr("\nMachine ID: ") + p.ref.MachineID + "\n" + liveProblem(owner.Problem))
		}, "flat")
		detail.SetChild(l)
		detail.SetTooltipText(tr("Computer details") + "  ·  " + peerScopeName(owner.Scope))
		b.Append(detail)
	} else if len(actions) > 0 {
		m := locationMenu(name, "computer-symbolic", actions)
		m.SetSensitive(e == nil || e.sending == nil && !e.awaiting)
		b.Append(m)
	} else if w.machineName != "" || s != nil && s.ReadOnly {
		l := line(name, "muted", "small")
		l.SetMaxWidthChars(20)
		l.SetHExpand(false)
		l.SetTooltipText(name)
		b.Append(l)
	}
	switch {
	case d.remote():
		switch {
		case location == nil:
			b.Append(line(tr("The computer identity changed. Refresh the registration list."), "warning"))
		case location.problem != "":
			b.Append(line(location.problem, "warning"))
		case location.check == nil:
			b.Append(line(tr("Checking connection…"), "muted"))
		case !location.check.canRun():
			b.Append(line(tr("Execute or Full access is required to run a session."), "warning"))
		case len(location.check.Projects) == 0:
			b.Append(line(tr("No projects available."), "muted"))
		default:
			title := tr("Select a project")
			var choices []action
			for _, project := range location.check.Projects {
				if d.ProjectID == project.ID {
					title = project.Cwd
					if project.Branch != "" {
						title += " · " + project.Branch
					}
				}
				choices = append(choices, action{project.Name + " · " + project.Cwd, func() {
					if w.choosePeerProject(e, location, project) {
						w.renderHeader()
						w.showStatus()
					}
				}})
			}
			m := locationMenu(title, "folder-symbolic", choices)
			m.SetSensitive(editable && e.sending == nil)
			b.Append(m)
		}
		if location != nil && (location.problem != "" || location.check != nil) {
			b.Append(icon("view-refresh", tr("Refresh"), func() {
				w.location = nil
				w.renderHeader()
				w.showStatus()
			}))
		}
	case s == nil:
		where := button("", w.chooseDirectory, "flat")
		l := line(filepath.Base(cwd), "muted")
		l.SetMaxWidthChars(24)
		where.SetChild(row(5, gtk.NewImageFromIconName("folder-symbolic"), l, gtk.NewImageFromIconName("pan-down-symbolic")))
		where.SetTooltipText(cwd)
		b.Append(where)
	default:
		l := line(cwd, "muted", "small")
		l.SetTooltipText(cwd)
		b.Append(l)
	}
	return b
}
