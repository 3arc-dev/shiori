package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type peerTarget struct{ Name, MachineID, DeviceID, Scope string }

func (t peerTarget) args() params {
	return params{"name": t.Name, "deviceId": t.DeviceID}
}

func (t peerTarget) identity() string {
	return t.Name + tr("\nMachine ID: ") + t.MachineID + tr("\nDevice ID: ") + t.DeviceID
}

type peerSync struct {
	Name, MachineID, DeviceID, LastSuccess, LastError string
	Enabled, Running                                  bool
	Imported                                          uint64
}

func peerSyncWarning() string {
	return tr("Pull copies all history from the other computer, including history owned by others. Copies cannot be recalled. For two-way sync, pair and enable sync on both computers.")
}

func (p peerPage) targets(b *gtk.Box) *gtk.Button {
	b.Append(label(tr("Connect to other computers"), "heading"))
	b.Append(paragraph(peerSyncWarning(), "dim-label"))
	list := column(12)
	status := paragraph("")
	var load func()
	add := func() { p.pairTarget(load) }
	title := tr("Add from pairing URI…")
	receiveButton := button(title, add)
	controls := row(8, button(title, add), button(tr("Refresh"), func() { load() }))
	b.Append(controls)
	b.Append(status)
	b.Append(list)
	b.Append(paragraph(tr("If access was revoked, remove the registration and pair again. After repairing history with shiori doctor, refresh and pull again. Re-enable automatic sync if it stopped."), "dim-label"))
	var generation uint64
	load = func() {
		generation++
		current := generation
		page := peerPage{p.w, p.win, func() bool { return p.live() && generation == current }}
		controls.SetSensitive(false)
		receiveButton.SetSensitive(false)
		clear(list)
		status.SetText(tr("Loading computers…"))
		var targets []peerTarget
		page.call("targets.list", nil, &targets, func(err error) {
			controls.SetSensitive(true)
			receiveButton.SetSensitive(true)
			if err != nil {
				status.SetText(errorText(err))
				return
			}
			if len(targets) == 0 {
				status.SetText(tr("No registered computers."))
				return
			}
			status.SetText("")
			var states []peerSync
			page.call("sync.status", nil, &states, func(err error) {
				if err != nil {
					states = nil
					status.SetText(tr("Sync status: ") + errorText(err))
				}
				for _, target := range targets {
					item := column(6, paragraph(target.identity()), paragraph(tr("Access at pairing: ")+peerScopeName(target.Scope), "dim-label"))
					list.Append(item)
					problem := paragraph("", "error")
					item.Append(row(8, button(tr("Check connection…"), func() { p.checkTarget(target) }), button(tr("Remove…"), func() {
						page.confirm(tr("Remove computer?"), target.identity()+tr("\nRemove this local registration and stop syncing. This does not revoke access on the other computer or erase copied history."), tr("Remove"), func() {
							item.SetSensitive(false)
							page.call("targets.remove", target.args(), nil, func(err error) {
								if err != nil {
									item.SetSensitive(true)
									problem.SetText(errorText(err))
									return
								}
								load()
							})
						})
					})))
					item.Append(button(tr("Saved handoffs…"), func() { p.savedHandoffs(target) }))
					item.Append(problem)
					for _, state := range states {
						if state.Name == target.Name && state.DeviceID == target.DeviceID && state.MachineID == target.MachineID {
							page.syncControls(item, target, state, load)
							break
						}
					}
				}
			})
		})
	}
	load()
	return receiveButton
}

var peerAlias = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")

func (p peerPage) pairTarget(reload func()) {
	sheet, b := p.sheet(tr("Add computer"))
	b.Append(paragraph(tr("Create a pairing URI in Computers on the other computer. Paste it here and approve the request there within five minutes.")))
	host, _ := os.Hostname()
	alias := field("", tr("Local alias"))
	device := field(host, tr("Name shown to the other computer"))
	uri := field("", "shiori-pair://…")
	uri.SetVisibility(false)
	sheet.win.ConnectHide(func() { uri.SetText("") })
	form := column(8, namedField(tr("Computer"), alias), namedField(tr("This device"), device), namedField(tr("Pairing URI"), uri))
	b.Append(form)
	status := paragraph("")
	b.Append(status)
	form.Append(button(tr("Request pairing"), func() {
		if p.w.pairingComputer {
			status.SetText(tr("A pairing request is already pending. Finish it on the other computer first."))
			return
		}
		name, deviceName, secret := alias.Text(), device.Text(), uri.Text()
		if !peerAlias.MatchString(name) {
			status.SetText(tr("Use 1–64 ASCII letters, digits, dots, underscores or hyphens. Start with a letter or digit."))
			return
		}
		if !remote.ValidDeviceName(deviceName) {
			status.SetText(tr("Use a device name of 1–128 UTF-8 bytes without surrounding whitespace or control characters."))
			return
		}
		if !strings.HasPrefix(secret, "shiori-pair://v1?") {
			status.SetText(tr("Paste a valid Shiori pairing URI."))
			return
		}
		form.SetSensitive(false)
		uri.SetText("")
		status.SetText(tr("Waiting for approval on the other computer. Closing this window does not cancel the request."))
		var target peerTarget
		// A grant can be issued after this sheet closes. Keep the result,
		// including recovery instructions, visible to the requesting user.
		p.w.pairingComputer = true
		p.w.rpc("targets.pair", params{"name": name, "deviceName": deviceName, "uri": secret}, &target, func(err error) {
			p.w.pairingComputer = false
			message := tr("Registered ") + target.identity() + tr("\nAccess at pairing: ") + peerScopeName(target.Scope)
			if err != nil {
				message = tr("Pairing failed or the result is unknown. Check both computers and revoke any unconfirmed registration before pairing again.\n") + errorText(err)
			}
			if !sheet.live() {
				p.w.notice(name + "\n" + message)
				if p.live() {
					reload()
				}
				return
			}
			if err != nil {
				form.SetSensitive(true)
				status.SetText(message)
				return
			}
			reload()
			clear(b)
			b.Append(paragraph(message))
			b.Append(button(tr("Check connection…"), func() {
				sheet.win.Close()
				p.checkTarget(target)
			}))
			b.Append(button(tr("Done"), sheet.win.Close))
		})
	}, "suggested-action"))
	sheet.win.Present()
}

func (p peerPage) syncControls(b *gtk.Box, target peerTarget, state peerSync, reload func()) {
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
	if state.Running {
		summary += tr("\nSync in progress. Refresh to check progress.")
	}
	if state.LastError != "" {
		summary += tr("\nLast failure: ") + problemText(state.LastError)
	}
	b.Append(paragraph(summary, "dim-label"))
	actions := row(6)
	problem := paragraph("", "error")
	change := func(method string) {
		actions.SetSensitive(false)
		args := target.args()
		if method == "sync.set" {
			args["enabled"] = !state.Enabled
		} else {
			problem.SetText(tr("Pulling history…"))
		}
		p.call(method, args, nil, func(err error) {
			if err != nil {
				actions.SetSensitive(true)
				problem.SetText(errorText(err) + tr("\nRefresh to check sync status."))
				return
			}
			reload()
		})
	}
	actions.Append(button(toggle, func() {
		if state.Enabled {
			change("sync.set")
			return
		}
		p.confirm(tr("Enable automatic sync?"), target.identity()+"\n"+peerSyncWarning(), tr("Enable"), func() { change("sync.set") })
	}))
	pull := button(tr("Pull now…"), func() {
		p.confirm(tr("Pull history?"), target.identity()+"\n"+peerSyncWarning(), tr("Pull"), func() { change("sync.pull") })
	})
	pull.SetSensitive(!state.Running)
	actions.Append(pull)
	b.Append(actions)
	b.Append(problem)
}
