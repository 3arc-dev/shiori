package main

import (
	"context"
	"slices"
	"strings"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"
)

func box(direction gtk.Orientation, spacing int, children ...gtk.Widgetter) *gtk.Box {
	b := gtk.NewBox(direction, spacing)
	for _, c := range children {
		b.Append(c)
	}
	return b
}
func row(spacing int, children ...gtk.Widgetter) *gtk.Box {
	return box(gtk.OrientationHorizontal, spacing, children...)
}
func column(spacing int, children ...gtk.Widgetter) *gtk.Box {
	return box(gtk.OrientationVertical, spacing, children...)
}
func clear(b *gtk.Box) {
	for child := b.FirstChild(); child != nil; child = b.FirstChild() {
		b.Remove(child)
	}
}

func margin(w *gtk.Widget, v, h int) {
	w.SetMarginStart(h)
	w.SetMarginEnd(h)
	w.SetMarginTop(v)
	w.SetMarginBottom(v)
}

func space() *gtk.Box {
	b := row(0)
	b.SetHExpand(true)
	return b
}

func runningMark(align gtk.Align) *gtk.Widget {
	var mark *gtk.Widget
	if gtk.SettingsGetDefault().ObjectProperty("gtk-enable-animations") == true {
		spinner := gtk.NewSpinner()
		spinner.Start()
		mark = &spinner.Widget
	} else {
		symbol := label("↻", "strong")
		symbol.SetXAlign(0.5)
		mark = &symbol.Widget
	}
	mark.AddCSSClass("accent")
	mark.SetSizeRequest(16, 16)
	mark.SetVAlign(align)
	return mark
}

func label(text string, classes ...string) *gtk.Label {
	l := gtk.NewLabel(text)
	l.SetXAlign(0)
	for _, c := range classes {
		l.AddCSSClass(c)
	}
	return l
}
func line(text string, classes ...string) *gtk.Label {
	l := label(text, classes...)
	l.SetEllipsize(pango.EllipsizeEnd)
	l.SetSingleLineMode(true)
	l.SetHExpand(true)
	l.SetMaxWidthChars(1)
	return l
}
func paragraph(text string, classes ...string) *gtk.Label {
	l := label(text, classes...)
	l.SetWrap(true)
	l.SetWrapMode(pango.WrapWordChar)
	l.SetSelectable(true)
	l.SetHExpand(true)
	l.SetMaxWidthChars(64)
	return l
}

func button(text string, click func(), classes ...string) *gtk.Button {
	b := gtk.NewButtonWithLabel(text)
	b.SetVAlign(gtk.AlignCenter)
	for _, c := range classes {
		b.AddCSSClass(c)
	}
	b.ConnectClicked(click)
	return b
}
func icon(name, tip string, click func()) *gtk.Button {
	b := gtk.NewButtonFromIconName(name + "-symbolic")
	b.SetTooltipText(tip)
	b.SetHasFrame(false)
	b.SetVAlign(gtk.AlignCenter)
	b.ConnectClicked(click)
	return b
}

func scroller(child gtk.Widgetter) *gtk.ScrolledWindow {
	s := gtk.NewScrolledWindow()
	s.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	s.SetVExpand(true)
	s.SetHExpand(true)
	s.SetChild(child)
	return s
}

func field(value, placeholder string) *gtk.Entry {
	e := gtk.NewEntry()
	e.SetPlaceholderText(placeholder)
	e.SetText(value)
	e.SetHExpand(true)
	return e
}

func textArea(text string, height int) (*gtk.TextView, *gtk.ScrolledWindow) {
	v := gtk.NewTextView()
	v.SetWrapMode(gtk.WrapWordChar)
	v.SetAcceptsTab(false)
	v.SetLeftMargin(10)
	v.SetRightMargin(10)
	v.SetTopMargin(8)
	v.SetBottomMargin(8)
	v.Buffer().SetText(text)
	s := scroller(v)
	s.SetMinContentHeight(height)
	s.SetVExpand(false)
	s.AddCSSClass("text-area")
	return v, s
}
func body(v *gtk.TextView) string {
	b := v.Buffer()
	return b.Text(b.StartIter(), b.EndIter(), true)
}
func copyText(text string) { gdk.DisplayGetDefault().Clipboard().SetText(text) }

func dropdown(options []string, current string, render func(string) string, change func(string)) *gtk.DropDown {
	display := slices.Clone(options)
	if render != nil {
		for i, o := range options {
			display[i] = render(o)
		}
	}
	d := gtk.NewDropDownFromStrings(display)
	if i := slices.Index(options, current); i >= 0 {
		d.SetSelected(uint(i))
	}
	d.SetEnableSearch(len(options) > 10)
	d.SetVAlign(gtk.AlignCenter)
	if change != nil {
		d.NotifyProperty("selected", func() {
			if i := d.Selected(); i < uint(len(options)) {
				change(options[i])
			}
		})
	}
	return d
}

// Menu items use ordinary GTK buttons so keyboard and pointer actions share
// the same callback. Pop down before replacing the originating view.
type action struct {
	label string
	run   func()
}

func menu(name, tooltip string, actions ...action) *gtk.MenuButton {
	m := gtk.NewMenuButton()
	m.SetHasFrame(false)
	m.SetVAlign(gtk.AlignCenter)
	if strings.HasSuffix(name, "-symbolic") {
		m.SetIconName(name)
	} else {
		m.SetLabel(name)
	}
	m.SetTooltipText(tooltip)
	m.SetPopover(actionMenu(actions))
	return m
}

func actionMenu(actions []action) *gtk.Popover {
	pop := gtk.NewPopover()
	content := column(1)
	for _, a := range actions {
		if a.label == "" {
			content.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
			continue
		}
		b := button("", func() { pop.Popdown(); a.run() }, "flat")
		b.SetChild(label(a.label))
		b.SetSensitive(a.run != nil)
		content.Append(b)
	}
	pop.SetChild(content)
	return pop
}

func dialog(parent *gtk.Window, title string, width, height int) (*gtk.Window, *gtk.Box) {
	w := gtk.NewWindow()
	w.AddCSSClass("shiori")
	w.SetTitle(title)
	w.SetTransientFor(parent)
	w.SetModal(true)
	w.SetDestroyWithParent(true)
	w.SetDefaultSize(width, height)
	b := column(12)
	margin(&b.Widget, 20, 22)
	w.SetChild(b)
	keys := gtk.NewEventControllerKey()
	keys.ConnectKeyPressed(func(k, _ uint, mod gdk.ModifierType) bool {
		switch bindings.action("dialog", k, mod) {
		case "confirm":
			if w.DefaultWidget() != nil {
				w.ActivateDefault()
				return true
			}
		case "cancel":
			w.Close()
			return true
		}
		return false
	})
	w.AddController(keys)
	return w, b
}

func confirm(parent *gtk.Window, title, message, accept string, run func()) {
	w, b := dialog(parent, title, 440, -1)
	b.Append(paragraph(message))
	cancel := button(tr("Cancel"), w.Close)
	yes := button(accept, func() { w.Close(); run() }, "destructive-action")
	b.Append(row(8, space(), cancel, yes))
	w.SetDefaultWidget(cancel)
	cancel.GrabFocus()
	w.Present()
}

func chooseFile(w *gtk.Window, folder bool, done func(string)) {
	f := gtk.NewFileDialog()
	cb := func(result gio.AsyncResulter) {
		var file *gio.File
		var err error
		if folder {
			file, err = f.SelectFolderFinish(result)
		} else {
			file, err = f.OpenFinish(result)
		}
		if err == nil && file != nil && file.Path() != "" {
			done(file.Path())
		}
	}
	if folder {
		f.SelectFolder(context.Background(), w, cb)
	} else {
		f.Open(context.Background(), w, cb)
	}
}
