package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gdkpixbuf/v2"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"golang.org/x/sys/unix"
)

func attachmentEqual(a, b domain.Attachment) bool {
	return a.Text == b.Text && bytes.Equal(a.Image, b.Image)
}

func readAttachment(path string) (domain.Attachment, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return domain.Attachment{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return domain.Attachment{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 32<<20 {
		return domain.Attachment{}, errors.New(tr("Choose an image or text file up to 32 MiB"))
	}
	data, err := io.ReadAll(io.LimitReader(f, 32<<20+1))
	if err != nil {
		return domain.Attachment{}, err
	}
	return prepareAttachment(data)
}

func prepareAttachment(data []byte) (domain.Attachment, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		if len(data) > 0 && len(data) < 1<<20 && utf8.Valid(data) && !bytes.ContainsRune(data, 0) && strings.TrimSpace(string(data)) != "" {
			return domain.Attachment{Text: string(data)}, nil
		}
		return domain.Attachment{}, errors.New(tr("Select a JPEG, PNG, GIF or UTF-8 text file that fits in the 1 MiB request limit"))
	}
	if len(data) > 32<<20 || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 64_000_000/cfg.Height {
		return domain.Attachment{}, errors.New(tr("Image exceeds 32 MiB or 64 megapixels"))
	}
	size := min(max(cfg.Width, cfg.Height), 2048)
	stream := gio.NewMemoryInputStreamFromBytes(glib.NewBytes(data))
	pix, err := gdkpixbuf.NewPixbufFromStreamAtScale(context.Background(), stream, size, size, true)
	if err != nil {
		return domain.Attachment{}, err
	}
	pix = pix.ApplyEmbeddedOrientation()
	for {
		for _, quality := range []string{"88", "70", "55"} {
			jpg, err := pix.SaveToBufferv("jpeg", []string{"quality"}, []string{quality})
			if err != nil {
				return domain.Attachment{}, err
			}
			if len(jpg) <= 160<<10 {
				return domain.Attachment{Image: jpg}, nil
			}
		}
		if size < 128 {
			return domain.Attachment{}, errors.New(tr("Could not compress the image to 160 KiB"))
		}
		size = size * 3 / 4
		pix = pix.ScaleSimple(max(1, pix.Width()*3/4), max(1, pix.Height()*3/4), gdkpixbuf.InterpBilinear)
	}
}

func withAttachments(d domain.Draft, files []domain.Attachment) (domain.Draft, error) {
	d.Attachments = append(slices.Clip(d.Attachments), files...)
	if !domain.ValidAttachments(d.Attachments) {
		return domain.Draft{}, errors.New(tr("Use up to four images per prompt"))
	}
	// Reserve the same space as the Mac app for the envelope and settings.
	data, err := json.Marshal(d)
	if err != nil || len(data) >= socketapi.RequestLimit-8192 {
		return domain.Draft{}, errors.New(tr("The prompt and attachments exceed the local request budget. Shorten the text or attach fewer files"))
	}
	return d, nil
}

func (w *window) addAttachments(e *editor, files []domain.Attachment, err error) {
	if err != nil {
		w.notice(errorText(err))
		return
	}
	if e == nil || e != w.active || e.id != w.sel || !w.composePane.Visible() {
		w.notice(tr("Session changed. Attach the file again in the intended session."))
		return
	}
	d, err := withAttachments(e.value, files)
	if err != nil {
		w.notice(errorText(err))
		return
	}
	e.update(d)
	w.scheduleSave(e)
	w.showEditor()
	w.prompt.GrabFocus()
}

func (w *window) attachFile() {
	e := w.active
	picker := gtk.NewFileDialog()
	picker.SetTitle(tr("Attach images or text files"))
	picker.OpenMultiple(w.ctx, w.win, func(r gio.AsyncResulter) {
		items, err := picker.OpenMultipleFinish(r)
		if err != nil || items == nil {
			return
		}
		var files []*gio.File
		for i := range items.NItems() {
			file, ok := items.Item(i).CastType(gio.GTypeFile).(*gio.File)
			if !ok {
				w.notice(tr("Choose local files to attach."))
				return
			}
			files = append(files, file)
		}
		w.attachFiles(e, files)
	})
}

func (w *window) acceptFiles() {
	target := gtk.NewDropTarget(gdk.GTypeFileList, gdk.ActionCopy)
	target.SetPropagationPhase(gtk.PhaseCapture)
	target.ConnectDrop(func(v *coreglib.Value, _, _ float64) bool {
		list, ok := v.GoValue().(*gdk.FileList)
		if !ok || list == nil || w.active == nil {
			return false
		}
		w.attachFiles(w.active, list.Files())
		return true
	})
	w.composePane.AddController(target)
}

func (w *window) attachFiles(e *editor, files []*gio.File) {
	if len(files) == 0 || len(files) > 4 {
		w.notice(tr("Choose up to four files at a time."))
		return
	}
	var paths []string
	for _, f := range files {
		if path := f.Path(); path != "" {
			paths = append(paths, path)
		} else {
			w.notice(tr("Choose local files to attach."))
			return
		}
	}
	go func() {
		var additions []domain.Attachment
		for _, path := range paths {
			a, err := readAttachment(path)
			if err != nil {
				glib.IdleAdd(func() { w.notice(errorText(err)) })
				return
			}
			additions = append(additions, a)
		}
		glib.IdleAdd(func() { w.addAttachments(e, additions, nil) })
	}()
}

func (w *window) paste() {
	e := w.active
	if e == nil {
		return
	}
	clip := gdk.DisplayGetDefault().Clipboard()
	formats := clip.Formats()
	if formats.ContainMIMEType("image/png") || formats.ContainMIMEType("image/jpeg") {
		clip.ReadTextureAsync(w.ctx, func(r gio.AsyncResulter) {
			tex, err := clip.ReadTextureFinish(r)
			if err != nil {
				w.notice(errorText(err))
				return
			}
			buf := gdk.BaseTexture(tex).SaveToPNGBytes().Data()
			go func() {
				a, err := prepareAttachment(buf)
				glib.IdleAdd(func() { w.addAttachments(e, []domain.Attachment{a}, err) })
			}()
		})
		return
	}
	clip.ReadTextAsync(w.ctx, func(r gio.AsyncResulter) {
		text, err := clip.ReadTextFinish(r)
		if err != nil {
			w.notice(errorText(err))
			return
		}
		if w.active != e || w.sel != e.id || text == "" {
			return
		}
		if (utf8.RuneCountInString(text) > 1000 || strings.Count(text, "\n") >= 12) && strings.TrimSpace(text) != "" {
			w.addAttachments(e, []domain.Attachment{{Text: text}}, nil)
			return
		}
		b := w.prompt.Buffer()
		b.BeginUserAction()
		b.DeleteSelection(true, true)
		b.InsertAtCursor(text)
		b.EndUserAction()
	})
}

func (w *window) showAttachments(e *editor) {
	clear(w.attachments)
	clear(w.compactFiles)
	w.attached = e.value.Attachments
	hasFiles := len(w.attached) > 0
	w.attachScroll.SetVisible(hasFiles && !w.compact)
	w.addAttachment.SetVisible(!hasFiles || !w.compact)
	w.fileMenu.SetVisible(hasFiles && w.compact)
	w.fileCount.SetText(fmt.Sprint(len(w.attached)))
	list := w.attachments
	if w.compact {
		list = w.compactFiles
	}
	for i, a := range w.attached {
		remove := icon("window-close", tr("Remove attachment"), func() {
			if e != w.active || i >= len(e.value.Attachments) {
				return
			}
			d := e.value
			d.Attachments = slices.Delete(slices.Clone(d.Attachments), i, i+1)
			e.update(d)
			w.scheduleSave(e)
			w.showEditor()
		})
		item := row(2, w.attachmentButton(a), remove)
		item.AddCSSClass("attachment")
		list.Append(item)
	}
}

func (w *window) attachmentButton(a domain.Attachment) *gtk.Button {
	if a.Text != "" {
		name := fmt.Sprintf(tr("Text  ·  %d characters"), utf8.RuneCountInString(a.Text))
		if lines := strings.Count(a.Text, "\n") + 1; lines > 1 {
			name = fmt.Sprintf(tr("Text  ·  %d lines"), lines)
		}
		return button(name, func() {
			win, b := dialog(w.win, tr("Text attachment"), 680, 500)
			b.Append(scroller(paragraph(a.Text, "monospace")))
			b.Append(row(4, space(), button(tr("Copy"), func() { copyText(a.Text) }), button(tr("Close"), win.Close)))
			win.Present()
		}, "flat")
	}
	tex, err := gdk.NewTextureFromBytes(glib.NewBytes(a.Image))
	if err != nil {
		b := button(tr("Image unavailable"), func() {})
		b.SetSensitive(false)
		return b
	}
	thumb := gtk.NewPictureForPaintable(tex)
	thumb.SetSizeRequest(58, 40)
	thumb.SetContentFit(gtk.ContentFitContain)
	thumb.SetHExpand(false)
	btn := button("", func() {
		win, b := dialog(w.win, tr("Image attachment"), 780, 560)
		pic := gtk.NewPictureForPaintable(tex)
		pic.SetContentFit(gtk.ContentFitContain)
		pic.SetVExpand(true)
		b.Append(pic)
		b.Append(button(tr("Copy image"), func() { gdk.DisplayGetDefault().Clipboard().SetTexture(tex) }))
		win.Present()
	}, "flat")
	btn.SetChild(thumb)
	btn.SetTooltipText(tr("Preview image"))
	return btn
}
