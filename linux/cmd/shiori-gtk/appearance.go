package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

const (
	minFontSize     = 11
	defaultFontSize = 13
	maxFontSize     = 20
)

type fontSize int

// A bad font size must not discard the other desktop settings.
func (s *fontSize) UnmarshalJSON(data []byte) error {
	var n int
	if err := json.Unmarshal(data, &n); err != nil || n < minFontSize || n > maxFontSize {
		n = defaultFontSize
	}
	*s = fontSize(n)
	return nil
}

type displayPreferences struct {
	NotifyPermission, NotifyCompletion, NotifyDraft bool
	Prefix, Light, Dark, Fixed, Language            string
	FontSize                                        fontSize
	Custom                                          []theme
}

type preferences struct {
	displayPreferences
	Keyboard                      *string  `json:"keyboard,omitempty"`
	Pinned                        []string `json:"-"`
	ProjectPins, Collapsed        map[string]bool
	ExpandArchive                 bool
	Provider                      string
	HiddenProviders, HiddenQuotas map[string]bool
}

func preferencesPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "shiori", "desktop.json"), nil
}

func loadPrefs() preferences {
	p := preferences{
		Provider: "codex",
		displayPreferences: displayPreferences{
			Prefix: "b", Light: "dayfox", Dark: "nightfox", FontSize: defaultFontSize,
			NotifyPermission: true, NotifyCompletion: true, NotifyDraft: true,
		},
	}
	if path, err := preferencesPath(); err == nil {
		if data, err := os.ReadFile(path); err == nil {
			// Read the old all-or-nothing setting, but never write it back.
			saved := struct {
				preferences
				Notify *bool
			}{preferences: p}
			if json.Unmarshal(data, &saved) == nil {
				p = saved.preferences
				if saved.Notify != nil {
					p.NotifyPermission, p.NotifyCompletion, p.NotifyDraft = *saved.Notify, *saved.Notify, *saved.Notify
				}
			}
		}
	}
	if p.Language != "en" && p.Language != "ja" {
		p.Language = "system"
	}
	if p.ProjectPins == nil {
		p.ProjectPins = map[string]bool{}
	}
	if p.Collapsed == nil {
		p.Collapsed = map[string]bool{}
	}
	if p.HiddenProviders == nil {
		p.HiddenProviders = map[string]bool{}
	}
	if p.HiddenQuotas == nil {
		p.HiddenQuotas = map[string]bool{}
	}
	return p
}

func (w *window) savePrefs() {
	if err := w.prefs.write(); err != nil {
		w.notice(tr("Could not save desktop settings. ") + errorText(err))
	}
}

func (p preferences) write() error {
	path, err := preferencesPath()
	if err != nil {
		return err
	}
	return saveJSON(path, p)
}

func saveJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return saveFile(path, append(data, '\n'))
}

func saveFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "desktop-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func approvalLanguage() string {
	if japanese {
		return "japanese"
	}
	return "english"
}

func writeApprovalLanguage() error {
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	return saveFile(filepath.Join(root, "local", "approval-language"), []byte(approvalLanguage()))
}

func (w *window) enabledProviders(current string) []string {
	var enabled []string
	for _, p := range providers {
		if p == current || (!w.prefs.HiddenProviders[p] && !domain.ProviderDisabled(p)) {
			enabled = append(enabled, p)
		}
	}
	return enabled
}

type theme struct {
	ID, Name, Variant, Value string
}

// Fallback palettes are from the bundled Tinted Theming catalog.
var defaults = []theme{
	{"dayfox", "Dayfox", "light", "f6f2ee dbd1dd d3c7bb 534c45 824d5b 3d2b5a 643f61 f4ece6 a5222f 955f61 ac5402 396847 287980 2848a9 6e33ce a440b5"},
	{"nightfox", "Nightfox", "dark", "192330 212e3f 29394f 575860 71839b cdcecf aeafb0 e4e4e5 c94f6d f4a261 dbc074 81b29a 63cdcf 719cd6 9d79d6 d67ad2"},
}

var palettePattern = regexp.MustCompile(`^([a-fA-F0-9]{6} ){15}[a-fA-F0-9]{6}$`)

func readThemes() []theme {
	exe, _ := os.Executable()
	path := filepath.Join(filepath.Dir(exe), "..", "share", "shiori", "Base16", "catalog.json")
	data, err := os.ReadFile(path)
	var themes []theme
	if err == nil && json.Unmarshal(data, &themes) == nil && len(themes) > 0 {
		return themes
	}
	return slices.Clone(defaults)
}

func parseTheme(name string, data []byte) (theme, error) {
	var colors [16]string
	entry := regexp.MustCompile(`(?i)^\s*base0([0-9a-f]):\s*["']?#?([0-9a-f]{6})["']?\s*(?:#.*)?$`)
	for line := range strings.SplitSeq(string(data), "\n") {
		if m := entry.FindStringSubmatch(line); m != nil {
			colors[strings.Index("0123456789abcdef", strings.ToLower(m[1]))] = m[2]
		}
	}
	t := theme{ID: "custom/" + name, Name: name, Value: strings.Join(colors[:], " ")}
	if !palettePattern.MatchString(t.Value) {
		return theme{}, errors.New(tr("Expected six-digit RGB values for base00 through base0F"))
	}
	return t, nil
}

//go:embed style.css
var stylesheet string

func (w *window) applyStyle() {
	s := gtk.SettingsGetDefault()
	if w.css == nil {
		w.themes = readThemes()
		w.css = gtk.NewCSSProvider()
		gtk.StyleContextAddProviderForDisplay(gdk.DisplayGetDefault(), w.css, gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
		s.NotifyProperty("gtk-application-prefer-dark-theme", w.applyStyle)
		s.NotifyProperty("gtk-theme-name", w.applyStyle)
	}
	id := w.prefs.Fixed
	name, _ := s.ObjectProperty("gtk-theme-name").(string)
	dark := s.ObjectProperty("gtk-application-prefer-dark-theme") == true || strings.Contains(strings.ToLower(name), "dark")
	t := defaults[0]
	if dark {
		t = defaults[1]
	}
	if id == "" {
		id = w.prefs.Light
		if dark {
			id = w.prefs.Dark
		}
	}
	for _, v := range append(slices.Clip(w.themes), w.prefs.Custom...) {
		if v.ID == id && palettePattern.MatchString(v.Value) {
			t = v
			break
		}
	}
	var defs strings.Builder
	for i, v := range strings.Fields(t.Value) {
		fmt.Fprintf(&defs, "@define-color sh%x #%s;\n", i, v)
	}
	// Keep the toolbar controls at their native size, including in narrow panes.
	fmt.Fprintf(&defs, `
.shiori .message, .shiori textview, .shiori textview text { font-size: %dpt; }
.shiori .session-title, .shiori .session-header .title { font-size: %.2fpt; }
.shiori .monospace, .shiori .preview textview, .shiori .preview textview text,
.shiori .session .small, .shiori .question .small { font-size: %.2fpt; }
`, w.prefs.FontSize, float64(w.prefs.FontSize)*12/defaultFontSize, float64(w.prefs.FontSize)*11/defaultFontSize)
	w.css.LoadFromString(defs.String() + stylesheet)
}

// The core's startup archive pass reads this same file on both desktops.
// Keep its ordering when pinning or unpinning a single session.
func sessionPins() (string, []string, error) {
	root, err := state.DefaultRoot()
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(root, "local", "pinned-threads.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, nil, nil
	}
	if err != nil {
		return path, nil, err
	}
	var ids []string
	err = json.Unmarshal(data, &ids)
	return path, ids, err
}

func setPinned(id string, pin bool) ([]string, error) {
	path, ids, err := sessionPins()
	if err != nil {
		return nil, err
	}
	i := slices.Index(ids, id)
	if pin && i < 0 {
		ids = append(ids, id)
	} else if !pin && i >= 0 {
		ids = slices.Delete(ids, i, i+1)
	} else {
		return ids, nil
	}
	return ids, saveJSON(path, ids)
}

func (w *window) pin(id string, pin bool) {
	ids, err := setPinned(id, pin)
	if err != nil {
		w.notice(tr("Could not update pinned sessions. ") + errorText(err))
		return
	}
	w.prefs.Pinned = ids
	w.epoch++
	w.renderSidebar()
	w.renderHeader()
}
