package main

import (
	"bytes"
	"fmt"
	"image"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type fileLink struct {
	path        string
	first, last int
}

var fragmentLines = regexp.MustCompile(`(?i)^L([1-9][0-9]*)(?:C[0-9]+)?(?:-L?([1-9][0-9]*)(?:C[0-9]+)?)?$`)
var suffixLines = regexp.MustCompile(`:([1-9][0-9]*)(?::[0-9]+)?$`)

// File links are always handled in-app. The core checks project membership,
// file type, size and each path component before returning any bytes.
func parseFileLink(raw string) (fileLink, bool) {
	var lines []string
	if !strings.Contains(raw, "#") {
		if lines = suffixLines.FindStringSubmatch(raw); lines != nil {
			raw = strings.TrimSuffix(raw, lines[0])
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host != "" || u.User != nil || u.Opaque != "" || u.ForceQuery || u.RawQuery != "" ||
		(u.Scheme != "" && (u.Scheme != "file" || !filepath.IsAbs(u.Path))) {
		return fileLink{}, false
	}
	path := u.Path
	if u.Fragment != "" {
		lines = fragmentLines.FindStringSubmatch(u.Fragment)
		if lines == nil {
			return fileLink{}, false
		}
	}
	if path == "" || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\:") ||
		strings.IndexFunc(path, unicode.IsControl) >= 0 || filepath.Ext(path) == "" ||
		strings.Contains("/"+path+"/", "/../") || strings.HasPrefix(strings.ToLower(filepath.Base(path)), ".env") {
		return fileLink{}, false
	}
	result := fileLink{path: path}
	if len(lines) > 1 {
		result.first, err = strconv.Atoi(lines[1])
		if err != nil {
			return fileLink{}, false
		}
		result.last = result.first
		if len(lines) > 2 && lines[2] != "" {
			result.last, err = strconv.Atoi(lines[2])
			if err != nil || result.last < result.first {
				return fileLink{}, false
			}
		}
	}
	return result, true
}

func (w *window) hidePreview() {
	w.previewEpoch++
	w.preview.SetVisible(false)
	clear(w.preview)
}

func (w *window) showPreview(escaped, dir string) {
	raw, err := url.PathUnescape(escaped)
	link, ok := parseFileLink(raw)
	if err != nil || !ok || w.detail == nil || w.detail.ReadOnly || w.detail.ID != w.sel {
		w.notice(tr("File previews require a local session in a registered project."))
		return
	}
	// Relative links inside a document resolve beside that document. The
	// core performs the same project and file checks on every navigation.
	if dir != "" && !filepath.IsAbs(link.path) {
		link.path = filepath.Join(dir, link.path)
	}
	w.hidePreview()
	epoch := w.previewEpoch
	head := line(filepath.Base(link.path), "strong")
	head.SetTooltipText(link.path)
	w.preview.Append(row(6, head, icon("edit-copy", tr("Copy file path"), func() { copyText(link.path) }), icon("window-close", tr("Close preview"), w.hidePreview)))
	status := line(tr("Loading…"), "muted", "small")
	w.preview.Append(status)
	w.preview.SetVisible(true)
	var result struct {
		Path, Kind string
		Data       []byte
	}
	w.rpc("threads.previewFile", params{"id": w.sel, "path": link.path}, &result, func(err error) {
		if epoch != w.previewEpoch {
			return
		}
		if err != nil {
			status.SetText(tr("Preview unavailable"))
			w.preview.Append(paragraph(errorText(err)))
			return
		}
		status.SetText(result.Path)
		status.SetTooltipText(result.Path)
		if result.Kind == "image" {
			cfg, _, err := image.DecodeConfig(bytes.NewReader(result.Data))
			if err != nil || cfg.Height <= 0 || cfg.Width <= 0 || cfg.Width > 64_000_000/cfg.Height {
				w.preview.Append(paragraph(tr("Preview requires a JPEG, GIF or PNG up to 64 megapixels.")))
				return
			}
			texture, err := gdk.NewTextureFromBytes(glib.NewBytes(result.Data))
			if err != nil {
				w.preview.Append(paragraph(tr("Could not display the image.")))
				return
			}
			pic := gtk.NewPictureForPaintable(texture)
			pic.SetContentFit(gtk.ContentFitContain)
			pic.SetVExpand(true)
			w.preview.Append(pic)
			return
		}
		text, scroll := textArea(string(result.Data), 100)
		text.SetEditable(false)
		text.SetMonospace(true)
		text.SetCursorVisible(false)
		scroll.SetVExpand(true)
		switch strings.ToLower(filepath.Ext(result.Path)) {
		case ".md", ".markdown":
			source := check(tr("Show source"), link.first != 0)
			view := scroller(w.renderMarkdown(string(result.Data), nil, filepath.Dir(result.Path)))
			toggle := func() {
				view.SetVisible(!source.Active())
				scroll.SetVisible(source.Active())
			}
			source.ConnectToggled(toggle)
			toggle()
			w.preview.Append(source)
			w.preview.Append(view)
		}
		w.preview.Append(scroll)
		buf := text.Buffer()
		if link.first == 0 {
			return
		}
		if link.first > buf.LineCount() {
			status.SetText(fmt.Sprintf(tr("Line %d not found  ·  %d lines"), link.first, buf.LineCount()))
			return
		}
		start, _ := buf.IterAtLine(link.first - 1)
		end := buf.EndIter()
		if link.last < buf.LineCount() {
			end, _ = buf.IterAtLine(link.last)
		}
		buf.SelectRange(start, end)
		text.ScrollToMark(buf.GetInsert(), 0, true, 0, 0.25)
	})
}
