package main

import (
	"errors"
	"strings"

	"github.com/3arc-dev/shiori/internal/socketclient"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/skip2/go-qrcode"
)

func (w *window) mobileSettings(win *gtk.Window, b *gtk.Box) {
	if w.core == nil || !w.core.Daemon() {
		b.Append(paragraph("Pairing and mobile notifications require the local daemon. Install the systemd user service with shiori daemon install and reopen Shiori.", "dim-label"))
		return
	}
	devices := column(6)
	b.Append(devices)
	status := paragraph("")
	var reload func()
	pair := func(method string) {
		if !devices.Sensitive() {
			return
		}
		devices.SetSensitive(false)
		var result struct{ URI string }
		w.rpc(method, nil, &result, func(err error) {
			devices.SetSensitive(true)
			if err != nil {
				status.SetText(err.Error())
				return
			}
			if !win.Visible() {
				return
			}
			if !strings.HasPrefix(result.URI, "shiori-pair://v1?") {
				status.SetText("Invalid pairing response.")
				return
			}
			png, err := qrcode.Encode(result.URI, qrcode.Medium, 320)
			if err != nil {
				status.SetText("Could not generate a pairing code.")
				return
			}
			texture, err := gdk.NewTextureFromBytes(glib.NewBytes(png))
			if err != nil {
				status.SetText("Could not render the pairing code.")
				return
			}
			sheet, body := dialog(win, "Pair an iPhone", 390, -1)
			body.Append(paragraph("Scan with Shiori on a trusted iPhone. The code is single-use and expires in three minutes. Keep it private."))
			code := gtk.NewPictureForPaintable(texture)
			code.SetSizeRequest(320, 320)
			body.Append(code)
			body.Append(button("Done", sheet.Close))
			var timer glib.SourceHandle
			timer = glib.TimeoutAdd(180000, func() {
				timer = 0
				if sheet.Visible() {
					sheet.Close()
				}
			})
			sheet.ConnectHide(func() {
				if timer != 0 {
					glib.SourceRemove(timer)
					timer = 0
				}
				if win.Visible() {
					reload()
				}
			})
			sheet.Present()
		})
	}
	reload = func() {
		var list []struct{ ID, Name, LastSeenAt string }
		w.rpc("remote.devices", nil, &list, func(err error) {
			clear(devices)
			var rpcErr *socketclient.RPCError
			if errors.As(err, &rpcErr) && rpcErr.Code == "remote_disabled" {
				devices.Append(button("Enable iPhone connections and pair…", func() {
					confirm(win, "Enable iPhone connections?", "Start the HTTPS gateway and save its configuration. Paired devices can view your sessions and perform remote actions.", "Enable and pair", func() { pair("remote.enableAndPair") })
				}))
				return
			}
			if err != nil {
				status.SetText(err.Error())
				return
			}
			if len(list) == 0 {
				devices.Append(label("No paired devices", "dim-label"))
			}
			for _, d := range list {
				description := d.ID
				if d.LastSeenAt != "" {
					description += "  ·  Last seen " + prettyTime(d.LastSeenAt)
				}
				devices.Append(row(6, column(2, line(d.Name, "heading"), line(description, "dim-label")), button("Revoke…", func() {
					confirm(win, "Revoke device?", "Disconnect "+d.Name+" and remove its access to this daemon.", "Revoke", func() {
						w.rpc("remote.revoke", params{"id": d.ID}, nil, func(err error) {
							if err != nil {
								status.SetText(err.Error())
								return
							}
							reload()
						})
					})
				})))
			}
			devices.Append(button("Pair iPhone…", func() { pair("remote.pair") }))
		})
	}
	reload()
	b.Append(status)
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label("Inherit project permissions remotely", "heading"))
	b.Append(paragraph("Enable only for projects where paired devices may use the provider’s inherited permissions.", "dim-label"))
	projects := column(5)
	b.Append(projects)
	var allowed map[string]bool
	w.rpc("remoteProjects.get", nil, &allowed, func(err error) {
		if err != nil {
			status.SetText(err.Error())
			return
		}
		for _, p := range w.projects {
			button := check(p.Name, allowed[p.ID])
			changing := false
			button.ConnectToggled(func() {
				if changing {
					return
				}
				next := button.Active()
				button.SetSensitive(false)
				w.rpc("remoteProjects.set", params{"projectId": p.ID, "allow": next}, nil, func(err error) {
					if err != nil {
						status.SetText(err.Error())
						changing = true
						button.SetActive(!next)
						changing = false
					}
					button.SetSensitive(true)
				})
			})
			projects.Append(button)
		}
		if len(w.projects) == 0 {
			projects.Append(label("No registered projects", "dim-label"))
		}
	})
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label("Mobile notifications", "heading"))
	var config struct {
		Enabled, IncludeProject bool
		Endpoint                string
	}
	w.rpc("mobileNotifications.get", nil, &config, func(err error) {
		if err != nil {
			status.SetText(err.Error())
			return
		}
		enable := check("Send notifications through ntfy", config.Enabled)
		include := check("Include the project name", config.IncludeProject)
		endpoint := field(config.Endpoint, "ntfy topic URL")
		endpoint.SetVisibility(false)
		b.Append(enable)
		b.Append(endpoint)
		b.Append(include)
		out := paragraph("Restart the daemon after saving to apply notification settings.", "dim-label")
		b.Append(out)
		b.Append(button("Save notification settings", func() {
			w.rpc("mobileNotifications.set", params{"endpoint": endpoint.Text(), "enabled": enable.Active(), "includeProject": include.Active()}, nil, func(err error) {
				if err != nil {
					out.SetText(err.Error())
					return
				}
				out.SetText("Saved. Restart the daemon to apply notification settings.")
			})
		}))
	})
}
