package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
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
	Prefix, Language, FontFamily                    string
	FontSize                                        fontSize
}

type themePreferences struct {
	Light, Dark, Fixed string
	Custom             []theme
	Favorites, Recent  []string
}

type preferences struct {
	displayPreferences
	themePreferences
	Keyboard                      *string  `json:"keyboard,omitempty"`
	Pinned                        []string `json:"-"`
	ProjectPins, Collapsed        map[string]bool
	ExpandArchive                 bool
	Provider                      string
	LastModel                     string              `json:"lastModel,omitempty"`
	LastEffort                    string              `json:"lastEffort,omitempty"`
	LastFast                      bool                `json:"lastFast,omitempty"`
	RecentModels                  map[string][]string `json:"recentModels,omitempty"`
	HiddenProviders, HiddenQuotas map[string]bool
	Destinations                  map[string]peerDraft `json:"draftDestinations,omitempty"`
}

func loadPrefs() preferences {
	p := preferences{
		Provider:         "codex",
		themePreferences: themePreferences{Light: "dayfox", Dark: "nightfox"},
		displayPreferences: displayPreferences{
			Prefix: "b", FontSize: defaultFontSize,
			NotifyPermission: true, NotifyCompletion: true, NotifyDraft: true,
		},
	}
	if path, err := state.GTKPreferencesPath(); err == nil {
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
	return state.SaveGTKPreferences(p)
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
	t.Variant = "dark"
	if luminance(colors[0]) > luminance(colors[5]) {
		t.Variant = "light"
	}
	return t, nil
}

func luminance(hex string) float64 {
	rgb, _ := strconv.ParseUint(hex, 16, 24)
	linear := func(shift int) float64 {
		c := float64(rgb>>shift&255) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return .2126*linear(16) + .7152*linear(8) + .0722*linear(0)
}

func contrast(a, b string) float64 {
	x, y := luminance(a), luminance(b)
	return (max(x, y) + .05) / (min(x, y) + .05)
}

// Derive workspace colors without changing imported or catalog swatches.
func readable(foreground, background string) string {
	if contrast(foreground, background) >= 4.5 {
		return foreground
	}
	if contrast("000000", background) > contrast("ffffff", background) {
		return "000000"
	}
	return "ffffff"
}

func blend(a, b string, weight float64) string {
	x, _ := strconv.ParseUint(a, 16, 24)
	y, _ := strconv.ParseUint(b, 16, 24)
	var rgb uint64
	for _, shift := range []int{16, 8, 0} {
		part := (1-weight)*float64(x>>shift&255) + weight*float64(y>>shift&255)
		rgb |= uint64(math.Round(part)) << shift
	}
	return fmt.Sprintf("%06x", rgb)
}

func (p themePreferences) recentThemes() []string {
	ids := []string{p.Fixed}
	if p.Fixed == "" {
		ids = slices.Compact([]string{p.Light, p.Dark})
	}
	for _, id := range p.Recent {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids[:min(len(ids), 10)]
}

//go:embed style.css
var stylesheet string

// GTK 4.20 added interface color scheme and contrast. The bindings also
// support GTK 4.14, where only the application dark preference exists.
const (
	gtkDark         = 2
	gtkLight        = 3
	gtkMoreContrast = 2
)

func (w *window) applyStyle() {
	s := gtk.SettingsGetDefault()
	display := gdk.DisplayGetDefault()
	if w.css == nil {
		w.themes = readThemes()
		w.css = gtk.NewCSSProvider()
		gtk.StyleContextAddProviderForDisplay(display, w.css, gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
		// Observe the display, not changes made by this app to GtkSettings.
		display.ConnectSettingChanged(func(key string) {
			switch key {
			case "gtk-theme-name", "gtk-application-prefer-dark-theme", "gtk-interface-color-scheme", "gtk-interface-contrast":
				glib.IdleAdd(w.applyStyle)
			}
		})
	}
	scheme := "gtk-application-prefer-dark-theme"
	modern := gtk.GetMinorVersion() >= 20
	if modern {
		scheme = "gtk-interface-color-scheme"
	}
	if w.overrideAppearance {
		s.ResetProperty("gtk-theme-name")
		s.ResetProperty(scheme)
		w.overrideAppearance = false
	}
	name, _ := s.ObjectProperty("gtk-theme-name").(string)
	forced := os.Getenv("GTK_THEME")
	if forced != "" {
		name = forced
	}
	name = strings.ToLower(name)
	// Follow the rendered theme, including user CSS. Fall back to the
	// desktop preference for themes without a named background color.
	bg, found := w.win.StyleContext().LookupColor("theme_bg_color")
	_, variant, _ := strings.Cut(name, ":")
	switch {
	case forced != "" && (variant == "light" || variant == "dark"):
		w.desktopDark = variant == "dark"
	case found:
		w.desktopDark = .2126*bg.Red()+.7152*bg.Green()+.0722*bg.Blue() < .5
	default:
		w.desktopDark = strings.Contains(name, "dark") || name == "highcontrastinverse"
		if forced == "" && !w.desktopDark {
			w.desktopDark = darkPreference(s.ObjectProperty(scheme), s.ObjectProperty("gtk-application-prefer-dark-theme") == true)
		}
	}
	t := w.activeTheme(w.prefs.themePreferences)
	w.applyTheme(t)
	dark := t.Variant == "dark"
	highContrast := strings.Contains(name, "highcontrast") || strings.Contains(name, ":hc") || modern && s.ObjectProperty("gtk-interface-contrast") == gtkMoreContrast
	if forced == "" && w.desktopDark != dark {
		// Replace GTK's native theme instead of stacking two competing styles.
		// Explicit user CSS retains priority over application settings.
		w.overrideAppearance = true
		s.SetObjectProperty("gtk-theme-name", nativeTheme(highContrast, dark))
		if modern {
			value := gtkLight
			if dark {
				value = gtkDark
			}
			s.SetObjectProperty(scheme, value)
		} else {
			s.SetObjectProperty(scheme, dark)
		}
	}
}

func darkPreference(scheme any, legacy bool) bool {
	switch scheme {
	case gtkDark:
		return true
	case gtkLight:
		return false
	}
	return legacy
}

func nativeTheme(highContrast, dark bool) string {
	if highContrast {
		if dark {
			return "HighContrastInverse"
		}
		return "HighContrast"
	}
	if dark {
		return "Adwaita-dark"
	}
	return "Adwaita"
}

func (w *window) activeTheme(p themePreferences) theme {
	id := p.Fixed
	dark := w.desktopDark
	t := defaults[0]
	if dark {
		t = defaults[1]
	}
	if id == "" {
		id = p.Light
		if dark {
			id = p.Dark
		}
	}
	for _, v := range append(slices.Clip(w.themes), p.Custom...) {
		if v.ID == id && palettePattern.MatchString(v.Value) {
			t = v
			break
		}
	}
	return t
}

// Resolve colors against the surface that actually sits under each label.
// Alpha overlays can invalidate an otherwise readable Base16 color pair.
func workspaceColors(c []string) map[string]string {
	side := blend(c[0], c[1], .32)
	selection := blend(side, c[13], .18)
	wash := blend(c[0], c[13], .115)
	tool := blend(c[0], c[5], .035)
	request := blend(c[0], c[9], .055)
	danger := blend(c[0], "e34242", .13)
	edge := "e34242"
	if contrast(edge, c[0]) < 3 {
		edge = "720e16"
		if contrast(edge, c[0]) < 3 {
			edge = "ffcac9"
		}
	}
	secondary := blend(c[0], c[5], .69)
	return map[string]string{
		"bodyText": readable(c[5], c[0]), "subtle": readable(secondary, c[0]),
		"side": side, "sideText": readable(c[5], side), "sideMuted": readable(secondary, side),
		"sideAccent": readable(c[13], side), "sideAlert": readable(c[8], side),
		"selected": selection, "selectedText": readable(c[5], selection),
		"selectedAccent": readable(c[13], selection), "selectedAlert": readable(c[8], selection),
		"wash": wash, "washText": readable(c[5], wash), "washMuted": readable(secondary, wash), "washAccent": readable(c[13], wash),
		"tool": tool, "toolText": readable(c[5], tool), "toolMuted": readable(secondary, tool),
		"toolAccent": readable(c[13], tool), "toolAlert": readable(c[8], tool),
		"request": request, "requestText": readable(c[5], request),
		"danger": danger, "dangerText": readable(c[5], danger), "dangerEdge": edge,
		"accentText": readable(c[13], c[0]), "alertText": readable(c[8], c[0]),
		"actionText": readable(c[0], c[13]), "deleteText": readable(c[0], c[8]),
	}
}

func (w *window) applyTheme(t theme) {
	c := strings.Fields(t.Value)
	var defs strings.Builder
	for i, v := range c {
		fmt.Fprintf(&defs, "@define-color sh%x #%s;\n", i, v)
	}
	colors := workspaceColors(c)
	for name, color := range colors {
		fmt.Fprintf(&defs, "@define-color %s #%s;\n", name, color)
	}
	tags := w.prompt.Buffer().TagTable()
	tags.Lookup("marker").SetObjectProperty("foreground", "#"+colors["accentText"])
	tags.Lookup("muted").SetObjectProperty("foreground", "#"+colors["subtle"])
	tags.Lookup("link").SetObjectProperty("foreground", "#"+colors["accentText"])
	tags.Lookup("code").SetObjectProperty("foreground", "#"+colors["washText"])
	tags.Lookup("code").SetObjectProperty("background", "#"+colors["wash"])
	if family := w.prefs.FontFamily; family != "" {
		fmt.Fprintf(&defs, ".shiori .message, .shiori .session-title, .shiori .title, .shiori .composer textview, .shiori .composer textview text { font-family: %q; }\n", family)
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
