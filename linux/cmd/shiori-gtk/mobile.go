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
	return column(6, paragraph(tr("Scan with Shiori on a trusted iPhone, then approve the request below.")), code)
}

func (p peerPage) mobileNotifications(b *gtk.Box) {
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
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
		form.Append(button(tr("Save notification settings"), func() {
			form.SetSensitive(false)
			p.call("mobileNotifications.set", params{"endpoint": endpoint.Text(), "enabled": enable.Active(), "includeProject": include.Active()}, nil, func(err error) {
				form.SetSensitive(true)
				if err != nil {
					out.SetText(errorText(err))
					return
				}
				out.SetText(tr("Saved. Restart the daemon to apply notification settings."))
			})
		}))
	})
}
