package main

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// Settings pages and their dialogs own their callbacks. A later visit, even
// to the same computer, gets a new lifetime and no previous form state.
type peerPage struct {
	w    *window
	win  *gtk.Window
	live func() bool
}

func (w *window) peerSettings(win *gtk.Window, b *gtk.Box, phone bool) func() {
	active := true
	p := peerPage{w, win, func() bool { return active }}
	leave := func() { active = false; clear(b) }
	if w.core == nil || !w.core.Daemon() {
		b.Append(paragraph("Remote connections and mobile notifications require the local daemon. Install the systemd user service with shiori daemon install and reopen Shiori.", "dim-label"))
		return leave
	}
	if !phone {
		p.targets(b)
		p.handoffWrites(b)
		b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	}
	p.receive(b, phone)
	projects := column(8)
	b.Append(projects)
	p.projectAccess(projects)
	if phone {
		p.mobileNotifications(b)
	}
	return leave
}

func (p peerPage) call(method string, args params, out any, done func(error)) {
	if !p.live() {
		return
	}
	if p.w.core == nil || !p.w.core.Daemon() {
		done(errors.New("Reconnect to the local daemon and reopen Settings."))
		return
	}
	if args == nil {
		args = params{}
	}
	p.w.rpc(method, args, out, func(err error) {
		if p.live() {
			done(err)
		}
	})
}

func (p peerPage) sheet(title string) (peerPage, *gtk.Box) {
	win, outer := dialog(p.win, title, 580, 540)
	b := column(10)
	outer.Append(scroller(b))
	open := true
	win.ConnectHide(func() { open = false })
	return peerPage{p.w, win, func() bool { return open && p.live() && win.Visible() }}, b
}

// The message can contain long identifiers, prompts and multi-line commands.
func (p peerPage) confirm(title, message, accept string, run func()) {
	win, b := dialog(p.win, title, 500, 340)
	b.Append(scroller(paragraph(message)))
	cancel := button("Cancel", win.Close)
	b.Append(row(8, space(), cancel, button(accept, func() {
		win.Close()
		if p.live() {
			run()
		}
	}, "destructive-action")))
	win.SetDefaultWidget(cancel)
	cancel.GrabFocus()
	win.Present()
}

type peerPending struct{ ID, Name, ExpiresAt string }
type peerDevice struct{ ID, Name, Scope, CreatedAt, LastSeenAt string }

var peerScopes = []string{"read-only", "execute", "full"}

func (p peerPage) receive(b *gtk.Box, phone bool) {
	b.Append(label("Access to this computer", "heading"))
	b.Append(paragraph("Read-only allows reading and copying history. Execute also allows running, queueing, stopping, archiving and previewing files in permitted projects, including sessions started elsewhere. Full also allows answering approval requests. Only approve devices you recognize.", "dim-label"))
	code, pending, devices := column(6), column(8), column(8)
	status, pollError := paragraph("", "error"), paragraph("", "error")
	controls := column(6)
	b.Append(column(4, controls, code, status, pending, pollError))
	b.Append(label("Paired devices", "heading"))
	b.Append(devices)

	var requests []peerPending
	var revision uint64
	var polling, changing bool
	var poll, loadDevices func()
	var deviceVersion uint64
	var expires time.Time
	hideCode := func() {
		expires = time.Time{}
		clear(code)
	}
	busy := func(value bool) {
		changing = value
		controls.SetSensitive(!value)
		pending.SetSensitive(!value)
		devices.SetSensitive(!value)
		if value {
			revision++
			status.SetText("")
		}
	}
	update := func(method string, args params) {
		if changing {
			return
		}
		busy(true)
		p.call(method, args, nil, func(err error) {
			busy(false)
			if err != nil {
				status.SetText(err.Error())
			}
			if method == "remote.decide" {
				requests = nil
				clear(pending)
				poll()
			}
			loadDevices()
		})
	}
	loadDevices = func() {
		devices.SetSensitive(false)
		var list []peerDevice
		deviceVersion++
		version := deviceVersion
		seq := revision
		p.call("remote.devices", nil, &list, func(err error) {
			if seq != revision || version != deviceVersion {
				return
			}
			devices.SetSensitive(true)
			clear(devices)
			if err != nil {
				devices.Append(paragraph(err.Error(), "error"))
				return
			}
			if len(list) == 0 {
				devices.Append(label("No paired devices", "dim-label"))
			}
			for _, d := range list {
				identity := d.Name + "\nDevice ID: " + d.ID
				detail := identity + "\nAccess: " + d.Scope + "  ·  Paired " + prettyTime(d.CreatedAt)
				if d.LastSeenAt != "" {
					detail += "  ·  Last seen " + prettyTime(d.LastSeenAt)
				}
				scope := d.Scope
				selectScope := dropdown(peerScopes, scope, nil, func(next string) { scope = next })
				save := button("Apply…", func() {
					next := scope
					if next == d.Scope {
						return
					}
					p.confirm("Change device access?", identity+"\nChange access from "+d.Scope+" to "+next+".", "Apply", func() {
						update("remote.scope", params{"id": d.ID, "scope": next})
					})
				})
				revoke := button("Revoke…", func() {
					p.confirm("Revoke device?", identity+"\nDisconnect this device and remove its access. Copies of history cannot be recalled.", "Revoke", func() {
						update("remote.revoke", params{"id": d.ID})
					})
				})
				devices.Append(column(4, paragraph(detail), row(6, selectScope, save, space(), revoke)))
			}
		})
	}

	poll = func() {
		if polling || changing {
			return
		}
		polling = true
		seq := revision
		var list []peerPending
		p.call("remote.pending", nil, &list, func(err error) {
			polling = false
			if seq != revision {
				return
			}
			if err != nil {
				pollError.SetText(err.Error())
				list = nil
			} else {
				pollError.SetText("")
			}
			if slices.Equal(requests, list) {
				return
			}
			requests = list
			clear(pending)
			if len(requests) == 0 {
				loadDevices()
				return
			}
			hideCode()
			pending.Append(label("Awaiting approval", "heading"))
			for _, req := range requests {
				identity := req.Name + "\nRequest ID: " + req.ID
				scope := "read-only"
				selector := dropdown(peerScopes, scope, nil, func(next string) { scope = next })
				approve := button("Approve…", func() {
					selected := scope
					p.confirm("Approve pairing?", identity+"\nGrant "+selected+" access to this computer?", "Approve", func() {
						if !slices.Contains(requests, req) {
							status.SetText("The pairing request changed or expired.")
							return
						}
						update("remote.decide", params{"id": req.ID, "approve": true, "scope": selected})
					})
				})
				deny := button("Deny", func() {
					update("remote.decide", params{"id": req.ID, "approve": false})
				})
				pending.Append(column(4, paragraph(identity+"\nExpires "+prettyTime(req.ExpiresAt)), row(6, selector, approve, deny)))
			}
		})
	}
	var issue func(string)
	issue = func(method string) {
		if changing {
			return
		}
		busy(true)
		hideCode()
		var result struct{ URI string }
		p.call(method, nil, &result, func(err error) {
			if err == nil {
				requests = nil
				clear(pending)
			}
			busy(false)
			loadDevices()
			poll()
			var rpcErr *socketclient.RPCError
			if method == "remote.pair" && errors.As(err, &rpcErr) && rpcErr.Code == "remote_disabled" {
				p.confirm("Enable remote connections?", "Start the HTTPS gateway on this computer’s Tailscale address and save the configuration. This replaces any previous pairing code.", "Enable and pair", func() { issue("remote.enableAndPair") })
				return
			}
			if err != nil {
				status.SetText(err.Error())
				return
			}
			if !strings.HasPrefix(result.URI, "shiori-pair://v1?") {
				status.SetText("Invalid pairing response.")
				return
			}
			expires = time.Now().Add(5 * time.Minute)
			code.Append(paragraph("Keep this single-use code private. It expires in five minutes."))
			if phone {
				code.Append(phoneCode(result.URI))
			} else {
				code.Append(paragraph("Paste this URI into Add computer on the other computer, then approve the request here."))
				code.Append(paragraph(result.URI))
			}
			code.Append(button("Hide code", hideCode))
		})
	}
	title := "Create pairing URI…"
	if phone {
		title = "Pair iPhone…"
	}
	controls.Append(button(title, func() {
		p.confirm("Create a pairing code?", "This replaces the current code and cancels any pending pairing request.", "Create code", func() { issue("remote.pair") })
	}))
	loadDevices()
	var tick func()
	tick = func() {
		if !p.live() {
			return
		}
		if !expires.IsZero() && !time.Now().Before(expires) {
			hideCode()
		}
		poll()
		glib.TimeoutAdd(2000, tick)
	}
	tick()
}

func (p peerPage) projectAccess(b *gtk.Box) {
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label("Project access", "heading"))
	b.Append(paragraph("Execution lets devices with Execute or Full start sessions. Inheritance separately permits the provider’s inherited permissions. It does not grant execution access.", "dim-label"))
	var projects []domain.Project
	p.call("projects.list", nil, &projects, func(err error) {
		if err != nil {
			b.Append(paragraph(err.Error(), "error"))
			return
		}
		if len(projects) == 0 {
			b.Append(label("No registered projects", "dim-label"))
			return
		}
		for _, policy := range []struct{ key, title string }{{"executionProjects", "Remote execution"}, {"remoteProjects", "Inherit project permissions remotely"}} {
			group := column(6, label(policy.title, "heading"))
			b.Append(group)
			var allowed map[string]bool
			p.call(policy.key+".get", nil, &allowed, func(err error) {
				if err != nil {
					group.Append(paragraph(err.Error(), "error"))
					return
				}
				for _, project := range projects {
					enabled := allowed[project.ID]
					info := project.Name + "\n" + project.Cwd
					result := paragraph("", "error")
					var toggle *gtk.Button
					render := func() {
						if enabled {
							toggle.SetLabel("Allowed · Disable")
						} else {
							toggle.SetLabel("Off · Allow…")
						}
					}
					toggle = button("", func() {
						next := !enabled
						save := func() {
							toggle.SetSensitive(false)
							p.call(policy.key+".set", params{"projectId": project.ID, "allow": next}, nil, func(err error) {
								toggle.SetSensitive(true)
								if err != nil {
									result.SetText(err.Error())
									return
								}
								result.SetText("")
								enabled = next
								render()
							})
						}
						if next {
							p.confirm("Allow project access?", policy.title+"\n"+info+"\nThis applies to all eligible paired devices.", "Allow", save)
						} else {
							save()
						}
					})
					render()
					group.Append(column(2, row(8, paragraph(info), toggle), result))
				}
			})
		}
	})
}
