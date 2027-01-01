package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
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

func (w *window) peerSettings(win *gtk.Window, b *gtk.Box) func() {
	active := true
	p := peerPage{w, win, func() bool { return active }}
	leave := func() { active = false; clear(b) }
	connected := w.core != nil && w.core.Daemon()
	if !connected {
		b.Append(paragraph(tr("Remote connections and mobile notifications require the daemon. Finish active runs and quit Shiori. If the user service is not installed, run shiori daemon install. Set daemon.enabled to true in local/config.json under the same state directory, keeping your other settings. Reopen Shiori."), "dim-label"))
	}
	stack := gtk.NewStack()
	stack.SetVhomogeneous(false)
	receive, targets, phone := column(12), column(12), column(12)
	stack.AddTitled(receive, "receive", tr("Share This Computer"))
	stack.AddTitled(targets, "targets", tr("Use Other Machines"))
	stack.AddTitled(phone, "phone", tr("iPhone Notifications"))
	tabs := gtk.NewStackSwitcher()
	tabs.SetStack(stack)
	b.Append(tabs)
	b.Append(stack)
	if !connected {
		tabs.SetSensitive(false)
		return leave
	}
	var visit uint64
	show := func() {
		visit++
		current := visit
		page := peerPage{w, win, func() bool { return active && current == visit }}
		clear(receive)
		clear(targets)
		switch stack.VisibleChildName() {
		case "receive":
			page.receive(receive)
		case "targets":
			page.targets(targets)
		case "phone":
			if phone.FirstChild() == nil {
				p.mobileNotifications(phone)
			}
		}
	}
	stack.NotifyProperty("visible-child-name", show)
	show()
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
	AllProjects                            bool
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
	return a.ID == b.ID && a.Name == b.Name && a.Scope == b.Scope && a.AllProjects == b.AllProjects && a.CreatedAt == b.CreatedAt
}

func (d peerDevice) detail() string {
	detail := d.Name + tr("\nDevice ID: ") + d.ID + tr("\nAccess: ") + peerScopeName(d.Scope) + tr("  ·  Paired ") + localTimestamp(d.CreatedAt)
	if d.AllProjects {
		detail += tr("  ·  All projects")
	}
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

type sharingStatus struct {
	Enabled, HandoffWrites     bool
	MachineName, MachinePrefix string
}

func systemMachineName() string {
	host, _ := os.Hostname()
	var name strings.Builder
	for _, r := range strings.TrimSpace(host) {
		if !unicode.IsGraphic(r) && r != 0x200c && r != 0x200d {
			continue
		}
		if name.Len()+len(string(r)) > 128 {
			break
		}
		name.WriteRune(r)
	}
	if v := strings.TrimSpace(name.String()); v != "" {
		return v
	}
	return "Linux"
}

func (s sharingStatus) name() string {
	if s.MachineName != "" {
		return s.MachineName
	}
	return systemMachineName()
}

func identityProblem(name, prefix string, targets []peerTarget) string {
	if !remote.ValidDeviceName(strings.TrimSpace(name)) {
		return tr("Use a device name of 1–128 UTF-8 bytes without surrounding whitespace or control characters.")
	}
	if prefix == "" {
		prefix = domain.DefaultMachinePrefix(name)
	}
	if !domain.ValidMachinePrefix(prefix) {
		return tr("Enter one or two ASCII letters or digits for the machine prefix.")
	}
	for _, target := range targets {
		if strings.EqualFold(target.MachinePrefix, prefix) {
			return tr("This machine prefix is already in use.")
		}
	}
	return ""
}

func peerMessage(classes ...string) *gtk.Label {
	l := paragraph("", classes...)
	l.SetVisible(false)
	l.NotifyProperty("label", func() { l.SetVisible(l.Text() != "") })
	return l
}

func (p peerPage) receive(b *gtk.Box) {
	name, prefix := field("", ""), field("", "")
	enabled := gtk.NewSwitch()
	enabled.SetVAlign(gtk.AlignCenter)
	notice, status, pollError := paragraph(""), peerMessage("error"), peerMessage("error")
	save, edited := saveControl(tr("Save"), notice)
	pending, devices := column(8), column(8)
	identity := column(8, row(8, line(tr("Share This Computer"), "heading"), enabled),
		namedField(tr("Machine name"), name), namedField(tr("Machine prefix"), prefix), row(8, notice, save))
	shared := column(8, pending, label(tr("Paired devices"), "heading"), devices)
	b.Append(identity)
	b.Append(paragraph(tr("Sharing starts the HTTPS gateway on this computer. Turn it off to stop incoming connections without removing paired devices."), "dim-label"))
	b.Append(status)
	b.Append(pollError)
	b.Append(shared)
	advanced := gtk.NewExpander(tr("Project access and handoff settings"))
	writesLabel, writesToggle := label(""), gtk.NewButton()
	projects := column(8)
	advanced.SetChild(column(6, label(tr("Receive handoffs on this computer"), "heading"),
		paragraph(handoffWriteWarning(), "dim-label"), row(8, writesLabel, writesToggle), projects))
	advanced.ConnectActivate(func() {
		if projects.FirstChild() == nil {
			p.projectAccess(projects)
		}
	})
	b.Append(advanced)
	var sharing sharingStatus
	var loaded, changing, polling, filling bool
	var revision uint64
	var requests []peerPending
	var shown []peerDevice
	var details, deliveryLabels []*gtk.Label
	var offer *gtk.Window
	var issue *gtk.Button
	var refresh func()
	dirty := func() bool {
		return name.Text() != sharing.name() || prefix.Text() != sharing.MachinePrefix
	}
	render := func() {
		filling = true
		enabled.SetActive(sharing.Enabled)
		filling = false
		shared.SetVisible(sharing.Enabled)
		identity.SetSensitive(loaded)
		name.SetEditable(!changing)
		prefix.SetEditable(!changing)
		shared.SetSensitive(!changing && !p.w.changingHandoffWrites)
		advanced.SetSensitive(loaded && !changing && !p.w.changingHandoffWrites)
		if sharing.HandoffWrites {
			writesLabel.SetText(tr("Writes enabled"))
			writesToggle.SetLabel(tr("Disable"))
		} else {
			writesLabel.SetText(tr("Writes disabled"))
			writesToggle.SetLabel(tr("Enable…"))
		}
		prefix.SetPlaceholderText(domain.DefaultMachinePrefix(name.Text()))
		problem := identityProblem(name.Text(), prefix.Text(), p.w.peerTargets)
		enabled.SetSensitive(!changing && (sharing.Enabled || problem == ""))
		issue.SetSensitive(problem == "")
		edited(!changing && dirty() && problem == "")
		if problem != "" && loaded {
			notice.SetText(problem)
		} else if proposed := strings.ToLower(prefix.Text()); sharing.MachinePrefix != "" && dirty() {
			if proposed == "" {
				proposed = domain.DefaultMachinePrefix(name.Text())
			}
			if proposed != sharing.MachinePrefix {
				notice.SetText(tr("Changing the prefix can break old session references or make them point to another machine."))
			}
		}
	}
	apply := func(next sharingStatus, replace bool) {
		replace = replace || !loaded || !dirty()
		sharing, loaded = next, true
		p.w.setMachineName(next.name())
		if replace && dirty() {
			filling = true
			name.SetText(next.name())
			prefix.SetText(next.MachinePrefix)
			filling = false
		}
		render()
	}
	begin := func() bool {
		if !loaded || changing || !p.live() {
			return false
		}
		changing = true
		revision++
		status.SetText("")
		render()
		return true
	}
	finish := func(err error) {
		if !p.live() {
			if err != nil {
				p.w.notice(errorText(err))
			}
			return
		}
		changing = false
		if err != nil {
			status.SetText(errorText(err))
		}
		render()
		refresh()
	}
	// Both the advanced control and first full approval change the same setting.
	// Finish an approved operation even if the user has since switched tabs.
	changeWrites := func(on bool, done func(error)) {
		action := "disable"
		if on {
			action = "enable"
		}
		p.w.changingHandoffWrites = true
		var result struct{ Enabled bool }
		p.w.rpc("remote.handoffWrites", params{"action": action, "allReadersUpdated": on}, &result, func(err error) {
			p.w.changingHandoffWrites = false
			if err == nil {
				sharing.HandoffWrites = result.Enabled
			}
			done(err)
		})
	}
	writesToggle.ConnectClicked(func() {
		if sharing.HandoffWrites {
			if begin() {
				changeWrites(false, finish)
			}
			return
		}
		p.confirm(tr("Is Shiori up to date on all your devices?"), handoffWriteWarning(), tr("All devices updated — enable handoffs"), func() {
			if begin() {
				changeWrites(true, finish)
			}
		})
	})
	changeIdentity := func(action string, done func()) {
		if !begin() {
			return
		}
		args := params{"action": action}
		if action != "disable" {
			args["machineName"] = strings.TrimSpace(name.Text())
			args["machinePrefix"] = prefix.Text()
		}
		var next sharingStatus
		p.call("remote.sharing", args, &next, func(err error) {
			if err == nil {
				apply(next, action != "disable")
				if done != nil {
					done()
					return
				}
			}
			finish(err)
		})
	}
	saveIdentity := func() {
		if save.Sensitive() {
			changeIdentity("rename", nil)
		}
	}
	save.ConnectClicked(saveIdentity)
	name.ConnectActivate(saveIdentity)
	prefix.ConnectActivate(saveIdentity)
	for _, entry := range []*gtk.Entry{name, prefix} {
		entry.ConnectChanged(func() {
			if !filling {
				render()
			}
		})
	}
	enabled.ConnectStateSet(func(on bool) bool {
		if filling || on == sharing.Enabled {
			return false
		}
		if on {
			changeIdentity("enable", nil)
		} else {
			changeIdentity("disable", nil)
		}
		return true
	})
	update := func(method string, args params) {
		if begin() {
			p.call(method, args, nil, finish)
		}
	}
	showDevices := func(list []peerDevice) {
		// Preserve an unapplied scope selection while only timestamps or counters change.
		if devices.FirstChild() != nil && slices.EqualFunc(shown, list, sameDeviceControls) {
			for i, d := range list {
				details[i].SetText(d.detail())
				deliveryLabels[i].SetText(deliveryText(d.Delivery))
			}
			return
		}
		clear(devices)
		details = nil
		deliveryLabels = nil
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
	}
	showPending := func(list []peerPending) {
		if slices.Equal(requests, list) {
			return
		}
		requests = list
		clear(pending)
		if len(list) == 0 {
			return
		}
		if offer != nil {
			offer.Close()
		}
		pending.Append(label(tr("Awaiting approval"), "heading"))
		for _, req := range requests {
			identity := req.Name + tr("\nRequest ID: ") + req.ID
			full := tr("Allow this device to read and copy all history and to run, queue, stop, archive, preview files, answer approvals and accept handoffs in all current and future projects, including sessions started elsewhere. Provider settings may allow unrestricted access. Revoking access cannot erase copies.")
			approve := func(scope string, all bool) {
				writes := all && !sharing.HandoffWrites
				message := identity + fmt.Sprintf(tr("\nGrant %s access to this computer?"), peerScopeName(scope))
				if all {
					message = identity + "\n\n" + full
				}
				if writes {
					message += "\n\n" + handoffWriteWarning()
				}
				p.confirm(tr("Approve pairing?"), message, tr("Approve"), func() {
					if !slices.Contains(requests, req) {
						status.SetText(tr("The pairing request changed or expired."))
						return
					}
					if !begin() {
						return
					}
					core := p.w.core
					decide := func(err error) {
						if err != nil {
							finish(err)
							return
						}
						if core == nil || !core.Daemon() || core != p.w.core {
							finish(errors.New(tr("Reconnect to the local daemon and reopen Settings.")))
							return
						}
						p.w.rpc("remote.decide", params{"id": req.ID, "approve": true, "scope": scope, "allProjects": all}, nil, finish)
					}
					if writes {
						changeWrites(true, decide)
					} else {
						decide(nil)
					}
				})
			}
			deny := button(tr("Deny"), func() {
				update("remote.decide", params{"id": req.ID, "approve": false})
			})
			allow := button(tr("Allow…"), func() { approve("full", true) }, "suggested-action")
			limited := gtk.NewExpander(tr("Limit access"))
			scope := "read-only"
			selector := dropdown(peerScopes, scope, peerScopeName, func(next string) { scope = next })
			limited.SetChild(column(4, paragraph(tr("Read-only allows reading and copying history. Execute also allows running, queueing, stopping, archiving and previewing files in permitted projects, including sessions started elsewhere. Full also allows answering approval requests. Only approve devices you recognize."), "dim-label"),
				row(6, selector, button(tr("Approve…"), func() { approve(scope, false) }))))
			pending.Append(column(6, paragraph(identity+tr("\nExpires ")+localTimestamp(req.ExpiresAt)), paragraph(full),
				row(6, space(), deny, allow), limited))
		}
	}
	refresh = func() {
		if polling || changing || !p.live() {
			return
		}
		polling = true
		seq := revision
		failed := func(err error) bool {
			if seq != revision {
				polling = false
				return true
			}
			if err != nil {
				polling = false
				pollError.SetText(errorText(err))
				return true
			}
			return false
		}
		var next sharingStatus
		p.call("remote.sharing", params{"action": "status"}, &next, func(err error) {
			if failed(err) {
				return
			}
			apply(next, false)
			if !next.Enabled {
				if offer != nil {
					offer.Close()
				}
				showPending(nil)
				pollError.SetText("")
				polling = false
				return
			}
			var list []peerPending
			p.call("remote.pending", nil, &list, func(err error) {
				if failed(err) {
					return
				}
				showPending(list)
				var registered []peerDevice
				p.call("remote.devices", nil, &registered, func(err error) {
					if !failed(err) {
						showDevices(registered)
						polling = false
						pollError.SetText("")
					}
				})
			})
		})
	}
	var issueCode func(string)
	issueCode = func(token string) {
		// Wall time includes time suspended on Linux.
		deadline := time.Now().UTC().Add(5 * time.Minute)
		var result struct{ URI, ReplacementToken string }
		// A closed page must still invalidate a code issued while it was closing.
		p.w.rpc("remote.pair", params{"replacementToken": token}, &result, func(err error) {
			if p.live() {
				finish(err)
			}
			if err != nil {
				return
			}
			if result.ReplacementToken != "" {
				if p.live() {
					p.confirm(tr("Create a pairing code?"), tr("This replaces the current code and cancels any pending pairing request."), tr("Create code"), func() {
						if begin() {
							issueCode(result.ReplacementToken)
						}
					})
				}
				return
			}
			_, code, err := remote.ParseOffer(result.URI)
			if err != nil {
				if p.live() {
					status.SetText(tr("Invalid pairing response."))
				}
				return
			}
			cancel := func() {
				p.w.rpc("remote.sharing", params{"action": "cancel", "code": code}, nil, func(err error) {
					if p.live() && err != nil {
						status.SetText(errorText(err))
					}
				})
			}
			if !p.live() || !time.Now().Before(deadline) {
				cancel()
				return
			}
			win, content := dialog(p.win, tr("Add Device"), 420, -1)
			offer = win
			win.ConnectHide(func() {
				offer = nil
				cancel()
			})
			content.Append(phoneCode(result.URI))
			content.Append(paragraph(tr("Scan with Shiori on iPhone or copy the URI to the other machine. Keep this single-use code private.")))
			content.Append(label(tr("Expires ")+deadline.Local().Format("15:04:05"), "dim-label"))
			content.Append(row(6, space(), button(tr("Cancel"), win.Close), button(tr("Copy URI"), func() {
				if time.Now().Before(deadline) {
					copyText(result.URI)
				} else {
					win.Close()
				}
			}, "suggested-action")))
			win.Present()
			glib.TimeoutAdd(1000, func() bool {
				if offer != win {
					return false
				}
				if !p.live() || !time.Now().Before(deadline) {
					win.Close()
					return false
				}
				return true
			})
		})
	}
	issue = button(tr("Add Device…"), func() {
		if dirty() {
			changeIdentity("rename", func() { issueCode("check") })
		} else if begin() {
			issueCode("check")
		}
	}, "suggested-action")
	shared.Append(row(6, issue, space()))
	render()
	refresh()
	glib.TimeoutAdd(3000, func() bool {
		refresh()
		return p.live()
	})
}

func (p peerPage) projectAccess(b *gtk.Box) {
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label(tr("Project access"), "heading"))
	b.Append(paragraph(tr("Execution lets devices with Execute or Full start sessions. Remote runs can inherit this computer’s provider permissions, which may include unrestricted access."), "dim-label"))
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
		title := tr("Remote execution")
		group := column(6, label(title, "heading"))
		b.Append(group)
		var allowed map[string]bool
		p.call("executionProjects.get", nil, &allowed, func(err error) {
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
						p.call("executionProjects.set", params{"projectId": project.ID, "allow": next}, nil, func(err error) {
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
						p.confirm(tr("Allow project access?"), title+"\n"+info+tr("\nThis applies to all eligible paired devices. Remote runs can inherit this computer’s provider permissions, which may include unrestricted access."), tr("Allow"), save)
					} else {
						save()
					}
				})
				render()
				group.Append(column(2, row(8, paragraph(info), toggle), result))
			}
		})
	})
}
