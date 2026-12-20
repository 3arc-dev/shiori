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
	return t.Name + "\nMachine ID: " + t.MachineID + "\nDevice ID: " + t.DeviceID
}

type peerSync struct {
	Name, MachineID, DeviceID, LastSuccess, LastError string
	Enabled, Running                                  bool
	Imported                                          uint64
}

const peerSyncWarning = "Pull copies all history from the other computer, including history owned by others. Copies cannot be recalled. For two-way sync, pair and enable sync on both computers."

func (p peerPage) targets(b *gtk.Box) {
	b.Append(label("Connect to other computers", "heading"))
	b.Append(paragraph(peerSyncWarning, "dim-label"))
	list := column(12)
	status := paragraph("")
	var load func()
	controls := row(8, button("Add computer…", func() { p.pairTarget(load) }), button("Refresh", func() { load() }))
	b.Append(controls)
	b.Append(status)
	b.Append(list)
	b.Append(paragraph("If access was revoked, remove the registration and pair again. After repairing history with shiori doctor, refresh and pull again. Re-enable automatic sync if it stopped.", "dim-label"))
	var generation uint64
	load = func() {
		generation++
		current := generation
		page := peerPage{p.w, p.win, func() bool { return p.live() && generation == current }}
		controls.SetSensitive(false)
		clear(list)
		status.SetText("Loading computers…")
		var targets []peerTarget
		page.call("targets.list", nil, &targets, func(err error) {
			controls.SetSensitive(true)
			if err != nil {
				status.SetText(err.Error())
				return
			}
			if len(targets) == 0 {
				status.SetText("No registered computers.")
				return
			}
			status.SetText("")
			var states []peerSync
			page.call("sync.status", nil, &states, func(err error) {
				if err != nil {
					states = nil
					status.SetText("Sync status: " + err.Error())
				}
				for _, target := range targets {
					item := column(6, paragraph(target.identity()), paragraph("Access at pairing: "+target.Scope, "dim-label"))
					list.Append(item)
					problem := paragraph("", "error")
					item.Append(row(8, button("Check connection…", func() { p.checkTarget(target) }), button("Remove…", func() {
						page.confirm("Remove computer?", target.identity()+"\nRemove this local registration and stop syncing. This does not revoke access on the other computer or erase copied history.", "Remove", func() {
							item.SetSensitive(false)
							page.call("targets.remove", target.args(), nil, func(err error) {
								if err != nil {
									item.SetSensitive(true)
									problem.SetText(err.Error())
									return
								}
								load()
							})
						})
					})))
					item.Append(button("Saved handoffs…", func() { p.savedHandoffs(target) }))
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
}

var peerAlias = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")

func (p peerPage) pairTarget(reload func()) {
	sheet, b := p.sheet("Add computer")
	b.Append(paragraph("Create a pairing URI in Computers on the other computer. Paste it here and approve the request there within five minutes."))
	host, _ := os.Hostname()
	alias := field("", "Local alias")
	device := field(host, "Name shown to the other computer")
	uri := field("", "shiori-pair://…")
	uri.SetVisibility(false)
	sheet.win.ConnectHide(func() { uri.SetText("") })
	form := column(8, namedField("Computer", alias), namedField("This device", device), namedField("Pairing URI", uri))
	b.Append(form)
	status := paragraph("")
	b.Append(status)
	form.Append(button("Request pairing", func() {
		if p.w.pairingComputer {
			status.SetText("A pairing request is already pending. Finish it on the other computer first.")
			return
		}
		name, deviceName, secret := alias.Text(), device.Text(), uri.Text()
		if !peerAlias.MatchString(name) {
			status.SetText("Use 1–64 ASCII letters, digits, dots, underscores or hyphens. Start with a letter or digit.")
			return
		}
		if !remote.ValidDeviceName(deviceName) {
			status.SetText("Use a device name of 1–128 UTF-8 bytes without surrounding whitespace or control characters.")
			return
		}
		if !strings.HasPrefix(secret, "shiori-pair://v1?") {
			status.SetText("Paste a valid Shiori pairing URI.")
			return
		}
		form.SetSensitive(false)
		uri.SetText("")
		status.SetText("Waiting for approval on the other computer. Closing this window does not cancel the request.")
		var target peerTarget
		// A grant can be issued after this sheet closes. Keep the result,
		// including recovery instructions, visible to the requesting user.
		p.w.pairingComputer = true
		p.w.rpc("targets.pair", params{"name": name, "deviceName": deviceName, "uri": secret}, &target, func(err error) {
			p.w.pairingComputer = false
			message := "Registered " + target.identity() + "\nAccess at pairing: " + target.Scope
			if err != nil {
				message = "Pairing failed or the result is unknown. Check both computers and revoke any unconfirmed registration before pairing again.\n" + err.Error()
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
			b.Append(button("Check connection…", func() {
				sheet.win.Close()
				p.checkTarget(target)
			}))
			b.Append(button("Done", sheet.win.Close))
		})
	}, "suggested-action"))
	sheet.win.Present()
}

func (p peerPage) syncControls(b *gtk.Box, target peerTarget, state peerSync, reload func()) {
	auto, toggle := "Off", "Enable automatic sync…"
	if state.Enabled {
		auto, toggle = "On", "Disable automatic sync"
	}
	last := state.LastSuccess
	if last == "" {
		last = "Never"
	}
	summary := fmt.Sprintf("Automatic sync: %s  ·  Imported: %d\nLast success: %s", auto, state.Imported, last)
	if state.Running {
		summary += "\nSync in progress. Refresh to check progress."
	}
	if state.LastError != "" {
		summary += "\nLast failure: " + state.LastError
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
			problem.SetText("Pulling history…")
		}
		p.call(method, args, nil, func(err error) {
			if err != nil {
				actions.SetSensitive(true)
				problem.SetText(err.Error() + "\nRefresh to check sync status.")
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
		p.confirm("Enable automatic sync?", target.identity()+"\n"+peerSyncWarning, "Enable", func() { change("sync.set") })
	}))
	pull := button("Pull now…", func() {
		p.confirm("Pull history?", target.identity()+"\n"+peerSyncWarning, "Pull", func() { change("sync.pull") })
	})
	pull.SetSensitive(!state.Running)
	actions.Append(pull)
	b.Append(actions)
	b.Append(problem)
}
