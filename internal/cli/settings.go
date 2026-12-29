package cli

import (
	"encoding/json"
	"encoding/json/jsontext"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

type setting struct {
	Value json.RawMessage `json:"value"`
	Scope string          `json:"scope"`
}

// Only these leaves may be queried. Defaults also define the CLI value syntax.
func settingDefaults() backup {
	b := backup{
		"autoArchive":         {"keep": nil, "hours": nil},
		"daemon":              {"enabled": []byte("false")},
		"mobileNotifications": {"enabled": []byte("false"), "includeProject": []byte("false")},
	}
	switch runtime.GOOS {
	case "linux":
		b["linux"] = preferences{
			"Language": []byte(`"system"`), "FontSize": []byte("13"), "FontFamily": []byte(`""`),
			"NotifyCompletion": []byte("true"), "NotifyPermission": []byte("true"), "NotifyDraft": []byte("true"),
			"HiddenProviders": []byte("{}"), "HiddenQuotas": []byte("{}"), "Prefix": []byte(`"b"`),
			"Light": []byte(`"dayfox"`), "Dark": []byte(`"nightfox"`), "Fixed": []byte(`""`),
		}
	case "darwin":
		b["macOS"] = preferences{
			"uiLanguage": []byte(`"system"`), "fontSize": []byte("13"), "fontFamily": []byte(`""`),
			"notifyCompletion": []byte("true"), "notifyPermission": []byte("true"), "notifyDraft": []byte("true"),
			"hiddenProviders": []byte("[]"), "hiddenQuotaTools": []byte("[]"), "sessionShortcutPrefix": []byte(`"B"`),
			"themeMode": []byte(`"automatic"`), "light": []byte(`"dayfox"`), "dark": []byte(`"nightfox"`), "fixed": []byte(`"nightfox"`),
		}
	}
	return b
}

func (c *commandLine) settings(args []string) error {
	list := len(args) == 1 && args[0] == "list"
	set := len(args) == 3 && args[0] == "set"
	if !list && !set && !(len(args) == 2 && args[0] == "get") {
		return domain.Invalid("Usage: shiori settings list | get KEY | set KEY VALUE")
	}
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	defaults := settingDefaults()
	if !list {
		section, key, _ := strings.Cut(args[1], ".")
		def, ok := defaults[section][key]
		if !ok {
			return domain.Invalid("Unknown setting on this platform. Run shiori settings list.")
		}
		if set {
			if err := c.setSetting(root, section, key, def, args[2]); err != nil {
				return err
			}
		}
		defaults = backup{section: {key: def}}
	}
	result := map[string]setting{}
	for section, fields := range defaults {
		saved, err := c.readSettings(root, section)
		if err != nil {
			return err
		}
		for key, def := range fields {
			value, ok := saved[key]
			if !ok {
				value = def
			}
			scope := "machine"
			if section == "autoArchive" {
				scope = "sync-opt-in"
			} else if !(backup{section: {key: value}}).valid() {
				// Custom themes and unsupported values must never be printed as raw input.
				value = nil
			} else if section == "macOS" && portableMac(key, value) {
				scope = "sync-eligible"
			}
			result[section+"."+key] = setting{value, scope}
		}
	}
	return c.json(result)
}

func (c *commandLine) setSetting(root, section, key string, def json.RawMessage, input string) error {
	raw := json.RawMessage(strings.TrimSpace(input))
	if section == "autoArchive" {
		var n int
		if json.Unmarshal(raw, &n) != nil || n < 1 || n > 8760 || key == "keep" && n > 1000 {
			return domain.Invalid("Expected keep 1–1000 or hours 1–8760")
		}
		store, err := state.Open(root)
		if err != nil {
			return err
		}
		return store.SetAutoArchivePreference(key, n)
	}
	if def[0] == '"' {
		raw, _ = json.Marshal(input)
	}
	change := backup{section: {key: raw}}
	if !jsontext.Value(raw).IsValid() || !change.valid() {
		return domain.Invalid("Invalid setting value")
	}
	return c.applyPreferences(root, change, nil, nil)
}

func (c *commandLine) readSettings(root, section string) (preferences, error) {
	switch section {
	case "autoArchive":
		pair, err := state.AutoArchivePreferences(root)
		if err != nil {
			return nil, err
		}
		return preferences{"keep": []byte(strconv.Itoa(pair["keep"])), "hours": []byte(strconv.Itoa(pair["hours"]))}, nil
	case "linux":
		saved, err := readGTKPreferences()
		if raw, ok := saved["FontFamily"]; ok && !installedGTKFont(c.ctx, raw) {
			saved["FontFamily"] = nil
		}
		return saved, err
	case "macOS":
		return macDefaults(c.ctx, macDefaultsSuite, "settings", nil)
	default:
		config, err := readPreferences(filepath.Join(root, "local", "config.json"))
		if err != nil {
			return nil, err
		}
		var fields preferences
		if raw, ok := config[section]; ok && (json.Unmarshal(raw, &fields) != nil || fields == nil) {
			return nil, domain.Invalid("Invalid local settings section: " + section)
		}
		return fields, nil
	}
}
