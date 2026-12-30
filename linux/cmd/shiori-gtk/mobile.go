package main

import (
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/skip2/go-qrcode"
)

func phoneCode(uri string) gtk.Widgetter {
	png, err := qrcode.Encode(uri, qrcode.Medium, 320)
	if err != nil {
		return paragraph(tr("Could not generate a pairing code."), "error")
	}
	texture, err := gdk.NewTextureFromBytes(glib.NewBytes(png))
	if err != nil {
		return paragraph(tr("Could not render the pairing code."), "error")
	}
	code := gtk.NewPictureForPaintable(texture)
	code.SetSizeRequest(320, 320)
	code.SetHAlign(gtk.AlignCenter)
	return code
}

func (p peerPage) mobileNotifications(b *gtk.Box) {
	b.Append(label(tr("Mobile notifications"), "heading"))
	var config struct {
		Enabled, IncludeProject bool
		Endpoint                string
	}
	p.call("mobileNotifications.get", nil, &config, func(err error) {
		if err != nil {
			b.Append(paragraph(errorText(err), "error"))
			return
		}
		enable := check(tr("Send notifications through ntfy"), config.Enabled)
		include := check(tr("Include the project name"), config.IncludeProject)
		endpoint := field(config.Endpoint, tr("ntfy topic URL"))
		endpoint.SetVisibility(false)
		form := column(6, enable, endpoint, include)
		b.Append(form)
		out := paragraph(tr("Restart the daemon after saving to apply notification settings."), "dim-label")
		b.Append(out)
		result := paragraph("")
		save, edited := saveControl(tr("Save"), result)
		changed := func() {
			edited(enable.Active() != config.Enabled || endpoint.Text() != config.Endpoint || include.Active() != config.IncludeProject)
		}
		enable.ConnectToggled(changed)
		include.ConnectToggled(changed)
		endpoint.ConnectChanged(changed)
		form.Append(row(6, result, save))
		save.ConnectClicked(func() {
			form.SetSensitive(false)
			p.call("mobileNotifications.set", params{"endpoint": endpoint.Text(), "enabled": enable.Active(), "includeProject": include.Active()}, &config, func(err error) {
				form.SetSensitive(true)
				if err != nil {
					result.SetText(errorText(err))
					return
				}
				endpoint.SetText(config.Endpoint)
				changed()
				result.SetText(tr("Saved."))
			})
		})
	})
}
