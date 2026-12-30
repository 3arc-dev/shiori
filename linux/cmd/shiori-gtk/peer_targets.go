package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type peerTarget struct{ Name, MachineID, DeviceID, Scope, MachineName, MachinePrefix string }

func (t peerTarget) displayName() string {
	if t.MachineName != "" {
		return t.MachineName
	}
	return t.Name
}

func (t peerTarget) label(targets []peerTarget) string {
	name := t.displayName()
	for _, other := range targets {
		if other.DeviceID != t.DeviceID && other.displayName() == name {
			if other.MachineID == t.MachineID {
				return name + " · " + t.Name
			}
			return name + " · " + t.MachineID
		}
	}
	return name
}

func (w *window) setMachineName(name string) {
	if w.machineName != name {
		w.machineName = name
		if w.ready {
			w.renderHeader()
		}
	}
}

func (w *window) setPeerTargets(targets []peerTarget) {
	w.peerRevision++
	if slices.Equal(w.peerTargets, targets) {
		return
	}
	w.peerTargets = targets
	if w.ready {
		w.renderHeader()
		w.showStatus()
		w.renderSidebar()
		if w.live != nil {
			w.live.render("")
		}
	}
}

func (w *window) refreshPeers() {
	core := w.core
	if core == nil || !core.Daemon() {
		return
	}
	w.peerRevision++
	revision := w.peerRevision
	var targets []peerTarget
	w.rpc("targets.list", nil, &targets, func(err error) {
		if w.core == core && revision == w.peerRevision && err == nil {
			w.setPeerTargets(targets)
		}
	})
	var status sharingStatus
	w.rpc("remote.sharing", params{"action": "status"}, &status, func(err error) {
		if w.core == core && err == nil {
			w.setMachineName(status.name())
		}
	})
}

func (t peerTarget) args() params {
	return params{"name": t.Name, "deviceId": t.DeviceID}
}

func (t peerTarget) identity() string {
	return t.displayName() + tr("\nMachine ID: ") + t.MachineID + tr("\nDevice ID: ") + t.DeviceID
}

type peerSync struct {
	Name, MachineID, DeviceID, LastSuccess, LastError string
	Enabled, Running                                  bool
	Imported                                          uint64
}

func peerSyncWarning() string {
	return tr("Pull copies all history from the other computer, including history owned by others. Copies cannot be recalled. For two-way sync, pair and enable sync on both computers.")
}

func (p peerPage) targets(b *gtk.Box) {
	list, status := column(12), peerMessage()
	var load func()
	controls := row(8, button(tr("Add Machine…"), func() { p.pairTarget(load) }, "suggested-action"),
		button(tr("Refresh"), func() { load() }))
	b.Append(controls)
	b.Append(status)
	actionError := peerMessage("error")
	b.Append(actionError)
	b.Append(list)
	b.Append(paragraph(tr("New machines sync history automatically. To start a session or hand one off, choose the machine in the session header."), "dim-label"))
	expanded := make(map[string]bool)
	var generation uint64
	if p.w.peerActions == nil {
		p.w.peerActions = make(map[string]string)
	}
	pending := p.w.peerActions
	load = func() {
		generation++
		current := generation
		page := peerPage{p.w, p.win, func() bool { return p.live() && generation == current }}
		controls.SetSensitive(false)
		var targets []peerTarget
		page.call("targets.list", nil, &targets, func(err error) {
			controls.SetSensitive(true)
			if err != nil {
				status.SetText(errorText(err))
				return
			}
			p.w.setPeerTargets(targets)
			if len(targets) == 0 {
				clear(list)
				status.SetText(tr("No registered computers."))
				return
			}
			status.SetText("")
			var states []peerSync
			page.call("sync.status", nil, &states, func(err error) {
				clear(list)
				if err != nil {
					status.SetText(tr("Sync status: ") + errorText(err))
				}
				running := len(pending) > 0
				for _, target := range targets {
					item := column(6)
					list.Append(item)
					progress := peerMessage("dim-label")
					device := target.DeviceID
					item.SetSensitive(pending[device] == "")
					if pending[device] == "sync.pull" {
						progress.SetText(tr("Pulling history…"))
					}
					change := func(method string, args params) {
						// A refresh or a return to this tab can replace a row
						// while its request is still running.
						if pending[device] != "" {
							return
						}
						pending[device] = method
						actionError.SetText("")
						if page.live() {
							item.SetSensitive(false)
							if method == "sync.pull" {
								progress.SetText(tr("Pulling history…"))
							}
						} else {
							load()
						}
						p.w.rpc(method, args, nil, func(err error) {
							delete(pending, device)
							if !p.live() {
								if err != nil {
									p.w.notice(target.label(targets) + "\n" + errorText(err))
								}
								p.w.refreshPeers()
								return
							}
							if err != nil {
								actionError.SetText(target.label(targets) + "\n" + errorText(err))
							}
							load()
						})
					}
					remove := button(tr("Remove…"), func() {
						p.confirm(tr("Remove computer?"), target.identity()+tr("\nRemove this local registration and stop syncing. This does not revoke access on the other computer or erase copied history."), tr("Remove"), func() {
							change("targets.remove", target.args())
						})
					})
					summary := line(target.label(targets), "heading")
					summary.SetTooltipText(target.identity())
					head := row(6, summary)
					options := column(6, paragraph(target.identity()), paragraph(tr("Access at pairing: ")+peerScopeName(target.Scope), "dim-label"),
						row(6, button(tr("Check connection…"), func() { p.checkTarget(target) }),
							button(tr("Saved handoffs…"), func() { p.savedHandoffs(target) })))
					item.Append(head)
					item.Append(progress)
					for _, state := range states {
						if state.matches(target) {
							running = running || state.Running
							if state.Running {
								progress.SetText(tr("Pulling history…"))
							}
							if state.LastError != "" {
								item.Append(paragraph(tr("Last failure: ")+problemText(state.LastError), "error"))
							}
							p.syncControls(head, options, target, state, change)
							break
						}
					}
					head.Append(remove)
					details := gtk.NewExpander(tr("Computer details"))
					details.SetChild(options)
					details.SetExpanded(expanded[target.DeviceID])
					details.NotifyProperty("expanded", func() { expanded[target.DeviceID] = details.Expanded() })
					item.Append(details)
				}
				if running {
					glib.TimeoutAdd(2000, func() bool {
						if !page.live() {
							return false
						}
						// Do not invalidate an open confirmation by replacing its row.
						if !p.win.IsActive() {
							return true
						}
						load()
						return false
					})
				}
			})
		})
	}
	load()
}

func (p peerPage) pairTarget(reload func()) {
	win, b := dialog(p.win, tr("Add Machine"), 460, -1)
	b.Append(paragraph(tr("Paste the URI from Add Device on the other machine and approve the request there within five minutes.")))
	b.Append(paragraph(peerSyncWarning(), "dim-label"))
	uri := field("", "shiori-pair://…")
	uri.SetVisibility(false)
	uri.SetActivatesDefault(true)
	win.ConnectHide(func() { uri.SetText("") })
	b.Append(namedField(tr("Pairing URI"), uri))
	status := peerMessage()
	b.Append(status)
	add := button(tr("Request pairing"), func() {
		if p.w.pairingComputer {
			status.SetText(tr("A pairing request is already pending. Finish it on the other computer first."))
			return
		}
		secret := strings.TrimSpace(uri.Text())
		if _, _, err := remote.ParseOffer(secret); err != nil {
			status.SetText(tr("Paste a valid Shiori pairing URI."))
			return
		}
		uri.SetText("")
		uri.SetSensitive(false)
		status.SetText(tr("Waiting for approval on the other computer. Closing this window does not cancel the request."))
		p.w.pairingComputer = true
		var target peerTarget
		done := func(err error) {
			p.w.pairingComputer = false
			p.w.refreshPeers()
			message := tr("Registered ") + target.identity()
			if err != nil {
				message = tr("Pairing failed or the result is unknown. Check both computers and revoke any unconfirmed registration before pairing again.\n")
				if !strings.Contains(err.Error(), secret) {
					message += errorText(err)
				}
			}
			if p.live() {
				reload()
			}
			if !p.live() || !win.Visible() {
				p.w.notice(message)
				return
			}
			if err != nil {
				uri.SetSensitive(true)
				status.SetText(message)
				return
			}
			win.Close()
		}
		// An empty alias requests the owner's stable registration and automatic sync.
		var sharing sharingStatus
		p.w.rpc("remote.sharing", params{"action": "status"}, &sharing, func(err error) {
			if err != nil {
				done(err)
				return
			}
			p.w.rpc("targets.pair", params{"name": "", "deviceName": sharing.name(), "uri": secret}, &target, done)
		})
	}, "suggested-action")
	add.SetSensitive(false)
	uri.ConnectChanged(func() { add.SetSensitive(strings.TrimSpace(uri.Text()) != "") })
	b.Append(row(6, space(), button(tr("Close"), win.Close), add))
	win.SetDefaultWidget(add)
	win.Present()
	uri.GrabFocus()
}

func (s peerSync) matches(t peerTarget) bool {
	return s.Name == t.Name && s.DeviceID == t.DeviceID && s.MachineID == t.MachineID
}

func (p peerPage) syncControls(head, b *gtk.Box, target peerTarget, state peerSync, change func(string, params)) {
	auto, toggle := tr("Off"), tr("Enable automatic sync…")
	if state.Enabled {
		auto, toggle = tr("On"), tr("Disable automatic sync")
	}
	last := tr("Never")
	if state.LastSuccess != "" {
		last = localTimestamp(state.LastSuccess)
	}
	count := tr("Batches imported last pull: %d")
	if state.Running {
		count = tr("Batches imported so far: %d")
	}
	summary := fmt.Sprintf(tr("Automatic sync: %s  ·  %s\nLast success: %s"), auto, fmt.Sprintf(count, state.Imported), last)
	b.Append(paragraph(summary, "dim-label"))
	actions := row(6)
	setAuto := func() {
		args := target.args()
		args["enabled"] = !state.Enabled
		change("sync.set", args)
	}
	actions.Append(button(toggle, func() {
		if state.Enabled {
			setAuto()
			return
		}
		p.confirm(tr("Enable automatic sync?"), target.identity()+"\n"+peerSyncWarning(), tr("Enable"), setAuto)
	}))
	pull := button(tr("Pull now…"), func() {
		p.confirm(tr("Pull history?"), target.identity()+"\n"+peerSyncWarning(), tr("Pull"), func() { change("sync.pull", target.args()) })
	})
	pull.SetSensitive(!state.Running)
	head.Append(pull)
	b.Append(actions)
}
