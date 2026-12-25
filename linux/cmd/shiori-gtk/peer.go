package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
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
		b.Append(paragraph(tr("Remote connections and mobile notifications require the daemon. Finish active runs and quit Shiori. If the user service is not installed, run shiori daemon install. Set daemon.enabled to true in local/config.json under the same state directory, keeping your other settings. Reopen Shiori."), "dim-label"))
		return leave
	}
	var addFromURI *gtk.Button
	if !phone {
		addFromURI = p.targets(b)
		p.handoffWrites(b)
		b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	}
	p.receive(b, phone, addFromURI)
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
		done(errors.New(tr("Reconnect to the local daemon and reopen Settings.")))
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
	cancel := button(tr("Cancel"), win.Close)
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
type peerDevice struct {
	ID, Name, Scope, CreatedAt, LastSeenAt string
	Delivery                               *remote.HistoryDelivery
}

func deliveryText(d *remote.HistoryDelivery) string {
	if d == nil {
		return tr("No history delivery data available")
	}
	state := tr("No active history request")
	if d.Active > 0 {
		state = tr("Serving history")
	}
	return fmt.Sprintf(tr("This computer → device · %s\nLast history access %s\nSent %d batches · %d B · Interrupted requests %d · Failed requests %d"), state, localTimestamp(d.LastAccess.Format(time.RFC3339)), d.Batches, d.SentBytes, d.Interrupted, d.Failed)
}

func sameDeviceControls(a, b peerDevice) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Scope == b.Scope && a.CreatedAt == b.CreatedAt
}

func (d peerDevice) detail() string {
	detail := d.Name + tr("\nDevice ID: ") + d.ID + tr("\nAccess: ") + peerScopeName(d.Scope) + tr("  ·  Paired ") + localTimestamp(d.CreatedAt)
	if d.LastSeenAt != "" {
		detail += tr("  ·  Last seen ") + localTimestamp(d.LastSeenAt)
	}
	return detail
}

var peerScopes = []string{"read-only", "execute", "full"}

func peerScopeName(scope string) string {
	switch scope {
	case "read-only":
		return tr("read-only")
	case "execute":
		return tr("execute")
	case "full":
		return tr("full")
	}
	return scope
}

func (p peerPage) receive(b *gtk.Box, phone bool, addFromURI *gtk.Button) {
	b.Append(label(tr("Access to this computer"), "heading"))
	b.Append(paragraph(tr("Read-only allows reading and copying history. Execute also allows running, queueing, stopping, archiving and previewing files in permitted projects, including sessions started elsewhere. Full also allows answering approval requests. Only approve devices you recognize."), "dim-label"))
	code, pending, devices := column(6), column(8), column(8)
	status, pollError := paragraph("", "error"), paragraph("", "error")
	controls := column(6)
	b.Append(column(4, controls, code, status, pending, pollError))
	b.Append(label(tr("Paired devices"), "heading"))
	b.Append(paragraph(tr("History flows one way from this computer to the device that pulls it. For two-way sync, pair and enable sync on both computers. Counts since daemon startup include retries and partial bytes. Total unknown. Import unconfirmed."), "dim-label"))
	b.Append(devices)
	var shown []peerDevice
	var details, deliveryLabels []*gtk.Label
	var refreshing bool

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
				status.SetText(errorText(err))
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
		refreshing = true
		var list []peerDevice
		deviceVersion++
		version := deviceVersion
		seq := revision
		p.call("remote.devices", nil, &list, func(err error) {
			if version != deviceVersion {
				return
			}
			refreshing = false
			if seq != revision {
				return
			}
			// Preserve an unapplied scope selection while only timestamps or counters change.
			if err == nil && shown != nil && slices.EqualFunc(shown, list, sameDeviceControls) {
				for i, d := range list {
					details[i].SetText(d.detail())
					deliveryLabels[i].SetText(deliveryText(d.Delivery))
				}
				return
			}
			clear(devices)
			shown = nil
			details = nil
			deliveryLabels = nil
			if err != nil {
				devices.Append(paragraph(errorText(err), "error"))
				return
			}
			shown = list
			if len(list) == 0 {
				devices.Append(label(tr("No paired devices"), "dim-label"))
			}
			for _, d := range list {
				identity := d.Name + tr("\nDevice ID: ") + d.ID
				scope := d.Scope
				selectScope := dropdown(peerScopes, scope, peerScopeName, func(next string) { scope = next })
				save := button(tr("Apply…"), func() {
					next := scope
					if next == d.Scope {
						return
					}
					p.confirm(tr("Change device access?"), identity+fmt.Sprintf(tr("\nChange access from %s to %s."), peerScopeName(d.Scope), peerScopeName(next)), tr("Apply"), func() {
						if !slices.ContainsFunc(shown, func(current peerDevice) bool { return sameDeviceControls(current, d) }) {
							return
						}
						update("remote.scope", params{"id": d.ID, "scope": next})
					})
				})
				revoke := button(tr("Revoke…"), func() {
					p.confirm(tr("Revoke device?"), identity+tr("\nDisconnect this device and remove its access. Copies of history cannot be recalled."), tr("Revoke"), func() {
						update("remote.revoke", params{"id": d.ID})
					})
				})
				info, delivery := paragraph(d.detail()), paragraph(deliveryText(d.Delivery), "dim-label")
				details = append(details, info)
				deliveryLabels = append(deliveryLabels, delivery)
				devices.Append(column(4, info, delivery, row(6, selectScope, save, space(), revoke)))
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
				pollError.SetText(errorText(err))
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
			pending.Append(label(tr("Awaiting approval"), "heading"))
			for _, req := range requests {
				identity := req.Name + tr("\nRequest ID: ") + req.ID
				scope := "read-only"
				selector := dropdown(peerScopes, scope, peerScopeName, func(next string) { scope = next })
				approve := button(tr("Approve…"), func() {
					selected := scope
					p.confirm(tr("Approve pairing?"), identity+fmt.Sprintf(tr("\nGrant %s access to this computer?"), peerScopeName(selected)), tr("Approve"), func() {
						if !slices.Contains(requests, req) {
							status.SetText(tr("The pairing request changed or expired."))
							return
						}
						update("remote.decide", params{"id": req.ID, "approve": true, "scope": selected})
					})
				})
				deny := button(tr("Deny"), func() {
					update("remote.decide", params{"id": req.ID, "approve": false})
				})
				pending.Append(column(4, paragraph(identity+tr("\nExpires ")+localTimestamp(req.ExpiresAt)), row(6, selector, approve, deny)))
			}
		})
	}
	var issue func(string, string)
	issue = func(method, token string) {
		if changing {
			return
		}
		busy(true)
		// Use wall time so suspend counts toward the lifetime on Linux.
		deadline := time.Now().UTC().Add(5 * time.Minute)
		var result struct{ URI, ReplacementToken string }
		p.call(method, params{"replacementToken": token}, &result, func(err error) {
			if err == nil && result.ReplacementToken == "" {
				hideCode()
				requests = nil
				clear(pending)
			}
			busy(false)
			loadDevices()
			poll()
			if err == nil && result.ReplacementToken != "" {
				p.confirm(tr("Create a pairing code?"), tr("This replaces the current code and cancels any pending pairing request."), tr("Create code"), func() {
					// The daemon can invalidate the code even if its reply is lost.
					hideCode()
					issue("remote.pair", result.ReplacementToken)
				})
				return
			}
			var rpcErr *socketclient.RPCError
			if method == "remote.pair" && errors.As(err, &rpcErr) && rpcErr.Code == "remote_disabled" {
				p.confirm(tr("Enable remote connections?"), tr("Start the HTTPS gateway on this computer’s Tailscale address and save the configuration."), tr("Enable and pair"), func() { issue("remote.enableAndPair", "check") })
				return
			}
			if err != nil {
				status.SetText(errorText(err))
				return
			}
			if !strings.HasPrefix(result.URI, "shiori-pair://v1?") {
				status.SetText(tr("Invalid pairing response."))
				return
			}
			expires = deadline
			code.Append(paragraph(tr("Keep this single-use code private. It expires in five minutes.")))
			if phone {
				code.Append(phoneCode(result.URI))
			} else {
				code.Append(paragraph(tr("On the other computer, choose Add from pairing URI and paste this URI. Then approve the request here.")))
				code.Append(paragraph(result.URI))
				code.Append(button(tr("Copy URI"), func() {
					if !time.Now().Before(expires) {
						hideCode()
						return
					}
					copyText(result.URI)
				}))
			}
			code.Append(button(tr("Hide code"), hideCode))
		})
	}
	title := tr("Create pairing URI…")
	if phone {
		title = tr("Pair iPhone…")
	}
	controls.Append(button(title, func() {
		issue("remote.pair", "check")
	}))
	if addFromURI != nil {
		controls.Append(addFromURI)
	}
	var tick func()
	tick = func() {
		if !p.live() {
			return
		}
		if !expires.IsZero() && !time.Now().Before(expires) {
			hideCode()
		}
		poll()
		if !changing && !refreshing {
			loadDevices()
		}
		glib.TimeoutAdd(2000, tick)
	}
	tick()
}

func (p peerPage) projectAccess(b *gtk.Box) {
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label(tr("Project access"), "heading"))
	b.Append(paragraph(tr("Execution lets devices with Execute or Full start sessions. Inheritance separately permits the provider’s inherited permissions. It does not grant execution access."), "dim-label"))
	var projects []domain.Project
	p.call("projects.list", nil, &projects, func(err error) {
		if err != nil {
			b.Append(paragraph(errorText(err), "error"))
			return
		}
		if len(projects) == 0 {
			b.Append(label(tr("No registered projects"), "dim-label"))
			return
		}
		for _, policy := range []struct{ key, title string }{{"executionProjects", tr("Remote execution")}, {"remoteProjects", tr("Inherit project permissions remotely")}} {
			group := column(6, label(policy.title, "heading"))
			b.Append(group)
			var allowed map[string]bool
			p.call(policy.key+".get", nil, &allowed, func(err error) {
				if err != nil {
					group.Append(paragraph(errorText(err), "error"))
					return
				}
				for _, project := range projects {
					enabled := allowed[project.ID]
					info := project.Name + "\n" + project.Cwd
					result := paragraph("", "error")
					var toggle *gtk.Button
					render := func() {
						if enabled {
							toggle.SetLabel(tr("Allowed · Disable"))
						} else {
							toggle.SetLabel(tr("Off · Allow…"))
						}
					}
					toggle = button("", func() {
						next := !enabled
						save := func() {
							toggle.SetSensitive(false)
							p.call(policy.key+".set", params{"projectId": project.ID, "allow": next}, nil, func(err error) {
								toggle.SetSensitive(true)
								if err != nil {
									result.SetText(errorText(err))
									return
								}
								result.SetText("")
								enabled = next
								render()
							})
						}
						if next {
							p.confirm(tr("Allow project access?"), policy.title+"\n"+info+tr("\nThis applies to all eligible paired devices."), tr("Allow"), save)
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
