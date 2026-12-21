package main

import (
	"bytes"
	"context"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// WebKit runs in a separate process. Only a bounded PNG reaches GTK.
type diagramPNG []byte

func (p *diagramPNG) Write(b []byte) (int, error) {
	// 1600 × 2400 RGBA, plus PNG overhead.
	if len(b) > 16<<20-len(*p) {
		return 0, io.ErrShortBuffer
	}
	*p = append(*p, b...)
	return len(b), nil
}

func renderDiagram(ctx context.Context, source string) []byte {
	exe, err := os.Executable()
	if err != nil || len(source) > maxDiagramBytes {
		return nil
	}
	helper := filepath.Join(filepath.Dir(exe), "..", "share", "shiori", "Mermaid", "render_mermaid.py")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/python3", "-I", helper)
	cmd.WaitDelay = time.Second
	// Pass only the desktop session and locale, never provider credentials or
	// overrides that can disable WebKit's process sandbox.
	cmd.Env = []string{"PATH=/usr/bin:/bin", "GDK_SCALE=1", "GDK_DPI_SCALE=1"}
	for _, key := range []string{
		"HOME", "LANG", "LANGUAGE", "LC_ALL", "LC_CTYPE", "DISPLAY", "XAUTHORITY",
		"WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "XDG_DATA_DIRS", "DBUS_SESSION_BUS_ADDRESS", "GDK_BACKEND",
	} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Stdin = strings.NewReader(source)
	var data diagramPNG
	cmd.Stdout = &data
	if cmd.Run() != nil || !data.validSize() {
		return nil
	}
	return data
}

func (p diagramPNG) validSize() bool {
	cfg, err := png.DecodeConfig(bytes.NewReader(p))
	return err == nil && cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= 1600 && cfg.Height <= 2400
}

type diagramView struct {
	frame  *gtk.Overlay
	source string
	show   func(*gdk.Texture)
	cancel context.CancelFunc
}

type diagramResult struct {
	source  string
	picture *gdk.Texture
}

type diagramRenderer struct {
	pending   []*diagramView
	recent    []diagramResult
	active    *diagramView
	scheduled bool
}

// GTK maps children outside the viewport too. Check after layout and scroll
// restoration, render one visible diagram, then re-evaluate the current view.
func (w *window) scheduleDiagram() {
	d := &w.diagrams
	if d.scheduled || len(d.pending) == 0 {
		return
	}
	d.scheduled = true
	glib.TimeoutAdd(90, func() {
		d.scheduled = false
		height := w.chatScroll.VAdjustment().PageSize()
		visible := func(item *diagramView) bool {
			_, top, ok := item.frame.TranslateCoordinates(w.chatScroll, 0, 0)
			return ok && item.frame.Height() > 0 && top < height && top+float64(item.frame.Height()) > 0
		}
		if d.active != nil {
			// Scrolling a mapped widget out of view doesn't emit unmap.
			if !visible(d.active) {
				d.active.cancel()
			}
			return
		}
		for _, item := range d.pending {
			if visible(item) {
				w.startDiagram(item)
				return
			}
		}
	})
}

func (d *diagramRenderer) lookup(source string) (*gdk.Texture, bool) {
	for i, cached := range d.recent {
		if cached.source == source {
			copy(d.recent[i:], d.recent[i+1:])
			d.recent[len(d.recent)-1] = cached
			return cached.picture, true
		}
	}
	return nil, false
}

func (w *window) startDiagram(item *diagramView) {
	d := &w.diagrams
	if picture, ok := d.lookup(item.source); ok {
		item.show(picture)
		w.scheduleDiagram()
		return
	}
	d.active = item
	ctx, cancel := context.WithCancel(w.ctx)
	item.cancel = cancel
	go func() {
		data := renderDiagram(ctx, item.source)
		glib.IdleAdd(func() {
			defer cancel()
			d.active = nil
			item.cancel = nil
			if ctx.Err() == nil {
				var picture *gdk.Texture
				if data != nil {
					picture, _ = gdk.NewTextureFromBytes(glib.NewBytes(data))
				}
				// Starting a turn replaces older widgets when rewind availability changes.
				if len(d.recent) == 4 {
					d.recent = slices.Delete(d.recent, 0, 1)
				}
				d.recent = append(d.recent, diagramResult{item.source, picture})
				item.show(picture)
			}
			w.scheduleDiagram()
		})
	}()
}

func (w *window) diagram(source string) *gtk.Box {
	toggle := check(tr("Mermaid source"), true)
	toggle.SetSensitive(false)
	status := line(tr("Rendering diagram…"), "small", "muted")
	header := row(8, toggle, status, icon("edit-copy", tr("Copy source"), func() { copyText(source) }))
	// Source and image share a fixed slot. Loading cannot move the reading position.
	frame := gtk.NewOverlay()
	slot := column(0)
	slot.SetSizeRequest(-1, 240)
	frame.SetChild(slot)
	text, scroll := textArea(source, 0)
	text.SetMonospace(true)
	text.SetEditable(false)
	text.SetCursorVisible(false)
	scroll.SetVExpand(true)
	frame.AddOverlay(scroll)
	frame.SetClipOverlay(scroll, true)
	d := &w.diagrams
	item := &diagramView{frame: frame, source: source}
	remove := func() {
		d.pending = slices.DeleteFunc(d.pending, func(other *diagramView) bool { return other == item })
	}
	item.show = func(texture *gdk.Texture) {
		remove()
		item.show = nil
		if texture == nil {
			status.SetText(tr("Diagram unavailable. Showing source."))
			return
		}
		status.SetText(tr("Click the diagram to enlarge"))
		pic := gtk.NewPictureForPaintable(texture)
		pic.SetContentFit(gtk.ContentFitContain)
		pic.SetAlternativeText(tr("Mermaid diagram"))
		open := button("", func() { w.openDiagram(texture) }, "flat")
		open.SetTooltipText(tr("Enlarge diagram"))
		open.SetChild(pic)
		frame.AddOverlay(open)
		frame.SetClipOverlay(open, true)
		toggle.ConnectToggled(func() {
			scroll.SetVisible(toggle.Active())
			open.SetVisible(!toggle.Active())
		})
		toggle.SetSensitive(true)
		toggle.SetActive(false)
	}
	frame.ConnectMap(func() {
		if item.show != nil {
			d.pending = append(d.pending, item)
			w.scheduleDiagram()
		}
	})
	frame.ConnectUnmap(func() {
		remove()
		if item.cancel != nil {
			item.cancel()
		}
	})
	return column(5, header, frame)
}

func (w *window) openDiagram(texture *gdk.Texture) {
	win, b := dialog(w.win, tr("Mermaid diagram"), 960, 720)
	pic := gtk.NewPictureForPaintable(texture)
	pic.SetContentFit(gtk.ContentFitContain)
	scroll := scroller(pic)
	scroll.SetPolicy(gtk.PolicyAutomatic, gtk.PolicyAutomatic)
	zoom := 1.0
	resize := func(factor float64) {
		zoom = max(.5, min(4, factor))
		width := int(float64(scroll.Width()) * zoom)
		pic.SetSizeRequest(width, width*texture.Height()/texture.Width())
	}
	b.Append(row(6, icon("zoom-out", tr("Zoom out"), func() { resize(zoom - .5) }),
		button(tr("Fit width"), func() { resize(1) }), icon("zoom-in", tr("Zoom in"), func() { resize(zoom + .5) }), space(),
		button(tr("Copy image"), func() { gdk.DisplayGetDefault().Clipboard().SetTexture(texture) }),
		button(tr("Close"), win.Close)))
	b.Append(scroll)
	win.Present()
}
