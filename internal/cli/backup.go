package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/macos"
)

type preferences = map[string]json.RawMessage
type backup map[string]preferences

var macDefaultsSuite = "dev.3arc.shiori"

var invalidBackup = domain.Invalid("Invalid configuration backup or local preferences")

func readPreferences(path string) (preferences, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var fields preferences
	if !jsontext.Value(data).IsValid() || json.Unmarshal(data, &fields) != nil || fields == nil {
		return nil, invalidBackup
	}
	return fields, nil
}

func selectPreferences(src preferences, keys ...string) preferences {
	dst := preferences{}
	for _, key := range keys {
		if value, ok := src[key]; ok {
			dst[key] = value
		}
	}
	return dst
}

func (c *commandLine) configBackup(args []string) error {
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	local := filepath.Join(root, "local")
	b := backup{}
	if len(args) > 0 {
		switch args[0] {
		case "assistant":
			return c.assistantSettings(args[1:])
		case "judge-key":
			return c.judgeKey(args[1:])
		case "test-approval":
			return c.testApproval(args[1:])
		}
	}
	show := slices.Equal(args, []string{"approvals"})
	include := slices.Equal(args, []string{"export", "--include-approvals"})
	if show || include || slices.Equal(args, []string{"export"}) {
		config, err := readPreferences(filepath.Join(local, "config.json"))
		if err != nil {
			return err
		}
		var approvalFields preferences
		if show || include {
			fields, configured, err := approvalBackup(config)
			if err != nil {
				return err
			}
			if show {
				return c.json(map[string]any{"autoApprove": fields, "keyConfigured": configured})
			}
			approvalFields = fields
		}
		for section, keys := range map[string][]string{"daemon": {"enabled"}, "mobileNotifications": {"enabled", "includeProject"}} {
			if raw, ok := config[section]; ok {
				var fields preferences
				if json.Unmarshal(raw, &fields) != nil || fields == nil {
					return invalidBackup
				}
				if selected := selectPreferences(fields, keys...); len(selected) > 0 {
					b[section] = selected
				}
			}
		}
		archive, err := readPreferences(filepath.Join(local, "auto-archive.json"))
		if err != nil {
			return err
		}
		if archive != nil {
			b["autoArchive"] = archive
		}
		if runtime.GOOS == "darwin" {
			mac, err := c.macPreferences(nil, false)
			if err != nil {
				return err
			}
			if len(mac) > 0 {
				b["macOS"] = mac
			}
		}
		if runtime.GOOS == "linux" {
			desktop, err := gtkPreferences(c.ctx, nil)
			if err != nil {
				return err
			}
			if len(desktop) > 0 {
				b["linux"] = desktop
			}
		}
		if !b.valid() {
			return invalidBackup
		}
		if include {
			b["autoApprove"] = approvalFields
		}
		return c.json(b)
	}
	usage := commandHelp("config")
	if len(args) == 0 || args[0] != "import" {
		return domain.Invalid(usage)
	}
	opts, err := parse(args[1:], "allow-review", "confirm confirm-approvals")
	if opts.help {
		_, err := io.WriteString(c.out, usage)
		return err
	}
	confirm := 0
	for _, arg := range args[1:] {
		if arg == "--" {
			break
		}
		if arg == "--confirm" {
			confirm++
		}
	}
	if err != nil || confirm != 1 || len(opts.args) > 1 {
		return domain.Invalid(usage)
	}
	reader := c.in
	if len(opts.args) == 1 && opts.args[0] != "-" {
		file, err := os.Open(opts.args[0])
		if err != nil {
			return err
		}
		defer file.Close()
		reader = file
	}
	if reader == nil {
		return invalidBackup
	}
	const defaultLimit = 64 << 10
	limit := defaultLimit
	if opts.flag("confirm-approvals") {
		limit = 1 << 20
	}
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit+1)))
	if err != nil {
		return err
	}
	if len(data) > limit || !jsontext.Value(data).IsValid() || json.Unmarshal(data, &b) != nil || b == nil {
		return invalidBackup
	}
	approvals, present := b["autoApprove"]
	delete(b, "autoApprove")
	if !b.valid() || present && len(approvals) == 0 || !present && len(data) > defaultLimit {
		return invalidBackup
	}
	if present && !opts.flag("confirm-approvals") {
		return domain.Invalid("Automatic approvals can lift sandbox restrictions. Inspect the rules and use --confirm-approvals only for trusted settings.")
	}
	return c.applyPreferences(root, b, approvals, opts.values["allow-review"])
}

func (c *commandLine) applyPreferences(root string, b backup, approvals preferences, allowed []string) error {
	var err error
	mac := b["macOS"]
	if mac != nil && runtime.GOOS != "darwin" {
		return domain.Invalid("macOS preferences require macOS")
	}
	if mac != nil {
		if _, err := c.macPreferences(mac, false); err != nil {
			return err
		}
	}
	var desktop preferences
	if values := b["linux"]; values != nil {
		if runtime.GOOS != "linux" {
			return domain.Invalid("Linux preferences require Linux")
		}
		desktop, err = gtkPreferences(c.ctx, values)
		if err != nil {
			return err
		}
	}
	archive := b["autoArchive"]
	delete(b, "autoArchive")
	delete(b, "macOS")
	delete(b, "linux")
	if len(b) > 0 || approvals != nil || archive != nil {
		store, err := state.Open(root)
		if err != nil {
			return err
		}
		if len(b) > 0 || approvals != nil {
			update := judgeUpdate{allowed: allowed}
			err = update.save(store, func(config preferences) error {
				if approvals != nil {
					if err := update.importApprovals(config, approvals); err != nil {
						return err
					}
				}
				for section, values := range b {
					fields := preferences{}
					if raw, ok := config[section]; ok && (json.Unmarshal(raw, &fields) != nil || fields == nil) {
						return domain.Invalid("Invalid local settings section: " + section)
					}
					maps.Copy(fields, values)
					if section == "mobileNotifications" {
						// Only the two flags are editable. Always allow disabling
						// notifications, even if the stored destination is broken.
						var mobile mobileNotificationsConfig
						if raw, ok := fields["enabled"]; ok && json.Unmarshal(raw, &mobile.Enabled) != nil {
							return domain.Invalid("Invalid local mobile notification switch")
						}
						if mobile.Enabled {
							if raw, ok := fields["includeProject"]; ok && json.Unmarshal(raw, &mobile.IncludeProject) != nil {
								return domain.Invalid("Invalid local mobile notification project switch")
							}
							if raw, ok := fields["endpoint"]; ok && json.Unmarshal(raw, &mobile.Endpoint) != nil {
								return domain.Invalid("Invalid local mobile notification destination")
							}
							if err := mobile.normalizeAndValidate(); err != nil {
								return err
							}
							fields["endpoint"], _ = json.Marshal(mobile.Endpoint)
						}
					}
					merged, err := json.Marshal(fields)
					if err != nil {
						return err
					}
					config[section] = merged
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		if archive != nil {
			if err := store.SaveAutoArchivePreferences(archive); err != nil {
				return err
			}
		}
	}
	if desktop != nil {
		return state.SaveGTKPreferences(desktop)
	}
	if mac != nil {
		_, err = c.macPreferences(mac, true)
	}
	return err
}

func (b backup) valid() bool {
	for section, fields := range b {
		if len(fields) == 0 || (section == "autoArchive" && len(fields) != 2) {
			return false
		}
		for key, raw := range fields {
			var v any
			if json.Unmarshal(raw, &v) != nil {
				return false
			}
			switch section + "." + key {
			case "daemon.enabled", "mobileNotifications.enabled", "mobileNotifications.includeProject", "macOS.notifyCompletion", "macOS.notifyDraft", "macOS.notifyPermission",
				"linux.NotifyCompletion", "linux.NotifyDraft", "linux.NotifyPermission":
				if _, ok := v.(bool); !ok {
					return false
				}
			case "autoArchive.keep", "autoArchive.hours", "macOS.fontSize", "linux.FontSize":
				var n int
				if json.Unmarshal(raw, &n) != nil || n < 1 || n > 8760 || key == "keep" && n > 1000 || strings.EqualFold(key, "fontSize") && (n < 11 || n > 20) {
					return false
				}
			case "linux.Language":
				if v != "system" && v != "en" && v != "ja" {
					return false
				}
			case "linux.Prefix":
				s, _ := v.(string)
				if len(s) != 1 || s[0] < 'a' || s[0] > 'z' {
					return false
				}
			case "macOS.uiLanguage":
				if v != "system" && v != "english" && v != "japanese" {
					return false
				}
			case "macOS.sessionShortcutPrefix":
				s, _ := v.(string)
				if len(s) != 1 || s[0] < 'A' || s[0] > 'Z' {
					return false
				}
			case "macOS.themeMode":
				if v != "automatic" && v != "fixed" {
					return false
				}
			case "macOS.dark", "macOS.light", "macOS.fixed", "linux.Light", "linux.Dark", "linux.Fixed":
				if key == "Fixed" && v == "" {
					continue // Follow desktop appearance.
				}
				id, _ := v.(string)
				if !macos.BuiltInTheme(id) {
					return false
				}
			case "macOS.fontFamily", "linux.FontFamily":
				if name, ok := v.(string); !ok || len(name) > 256 {
					return false
				}
			case "macOS.hiddenProviders", "macOS.hiddenQuotaTools", "linux.HiddenProviders", "linux.HiddenQuotas":
				providers := strings.EqualFold(key, "hiddenProviders")
				allowed := []string{"codex", "opencode", "agy", "grokbot"}
				if providers {
					allowed = []string{"codex", "pi", "agy", "claude", "cursor"}
				}
				var names []string
				if section == "linux" {
					flags, ok := v.(map[string]any)
					if !ok {
						return false
					}
					for id, value := range flags {
						flag, ok := value.(bool)
						if !ok || !slices.Contains(allowed, id) {
							return false
						}
						if flag {
							names = append(names, id)
						}
					}
				} else if json.Unmarshal(raw, &names) != nil || names == nil {
					return false
				}
				if providers && len(names) >= len(allowed) {
					return false
				}
				for i, name := range names {
					if !slices.Contains(allowed, name) || slices.Contains(names[:i], name) {
						return false
					}
				}
			default:
				return false
			}
		}
	}
	return true
}

// GTK stores model IDs, user-supplied palettes, keyboard text and project
// state alongside its display preferences. Only export reviewed fields.
func readGTKPreferences() (preferences, error) {
	path, err := state.GTKPreferencesPath()
	if err != nil {
		return nil, err
	}
	saved, err := readPreferences(path)
	if err != nil {
		return nil, err
	}
	// Older GTK releases used one setting that overrides the three switches.
	if raw := saved["Notify"]; string(raw) == "true" || string(raw) == "false" {
		for _, k := range []string{"NotifyCompletion", "NotifyPermission", "NotifyDraft"} {
			saved[k] = raw
		}
		delete(saved, "Notify")
	}
	return saved, nil
}

func gtkPreferences(ctx context.Context, changes preferences) (preferences, error) {
	saved, err := readGTKPreferences()
	if err != nil {
		return nil, err
	}
	if changes == nil {
		out := selectPreferences(saved, "Language", "FontSize", "FontFamily", "Light", "Dark", "Fixed", "NotifyCompletion", "NotifyPermission", "NotifyDraft", "HiddenProviders", "HiddenQuotas", "Prefix")
		for k, v := range out {
			if !(backup{"linux": {k: v}}).valid() {
				delete(out, k)
			}
		}
		if !installedGTKFont(ctx, out["FontFamily"]) {
			delete(out, "FontFamily")
		}
		return out, nil
	}
	if !installedGTKFont(ctx, changes["FontFamily"]) {
		return nil, domain.Invalid("The selected font is not installed")
	}
	if saved == nil {
		saved = preferences{}
	}
	maps.Copy(saved, changes)
	return saved, nil
}

func installedGTKFont(ctx context.Context, raw json.RawMessage) bool {
	var family string
	if raw == nil {
		return true
	}
	if json.Unmarshal(raw, &family) != nil {
		return false
	}
	// Fontconfig lists aliases together. Pango also exposes generic families.
	if slices.Contains([]string{"", "Sans", "Serif", "Monospace", "System-ui"}, family) {
		return true
	}
	data, err := exec.CommandContext(ctx, "fc-list", "--format=%{family}\n").Output()
	return err == nil && slices.Contains(strings.FieldsFunc(string(data), func(r rune) bool { return r == ',' || r == '\n' }), family)
}

// Use the app's defaults suite. Never copy the entire domain into a backup.
func (c *commandLine) macPreferences(values preferences, write bool) (preferences, error) {
	mode := "check"
	if write {
		mode = "write"
	}
	result, err := macDefaults(c.ctx, macDefaultsSuite, mode, values)
	for k, v := range result {
		if !(backup{"macOS": {k: v}}).valid() {
			delete(result, k)
		}
	}
	return result, err
}

func macDefaults(ctx context.Context, suite, mode string, values preferences) (preferences, error) {
	return runMacDefaults(ctx, suite, mode, values, nil)
}

func runMacDefaults(ctx context.Context, suite, mode string, values, expected preferences) (preferences, error) {
	const script = `
ObjC.import("AppKit")
function run(argv) {
    const defaults = $.NSUserDefaults.alloc.initWithSuiteName(argv[1])
    const data = $.NSFileHandle.fileHandleWithStandardInput.readDataToEndOfFile
    const request = JSON.parse(ObjC.unwrap($.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding)))
    const mirror = argv[0] === "mirror"
    const input = request.values
    const result = {}
    const domain = defaults.persistentDomainForName(argv[1])
    const inspect = argv[0] === "inspect"
    const settings = argv[0] === "settings"
    if (!input && domain.isNil()) return "{}"
    const pref = k => k === "hiddenProviders" || k === "hiddenQuotaTools" ? "shiori." + k : k
    if (!input) {
        for (const k of ["fontFamily","fontSize","uiLanguage","sessionShortcutPrefix","notifyCompletion","notifyDraft","notifyPermission","hiddenProviders","hiddenQuotaTools"]) {
            if (inspect && k === "hiddenProviders") continue
            const value = domain.objectForKey(pref(k))
            if ((inspect || settings) && !value.isNil()) result[k] = null
            if (!value.isNil() && (value.isKindOfClass($.NSString) || value.isKindOfClass($.NSNumber) || value.isKindOfClass($.NSArray))) {
                result[k] = ObjC.deepUnwrap(value)
            }
        }
    }
    // A local edit may have changed the selection since the inspection process exited.
    if (mirror && "fontFamily" in input) {
        const current = domain.isNil() ? null : domain.objectForKey("fontFamily")
        const unchanged = current && !current.isNil()
            ? current.isKindOfClass($.NSString) && ObjC.unwrap(current) === request.expected.fontFamily
            : !("fontFamily" in request.expected)
        if (!unchanged) delete input.fontFamily
    }
    const font = (input || result).fontFamily
    if (typeof font === "string" && font && !$.NSFontManager.sharedFontManager.availableFontFamilies.containsObject(font)) {
        if (mirror) delete input.fontFamily
        else if (input) return "unknown-font"
        else if (inspect || settings) result.fontFamily = null
        else delete result.fontFamily
    }
    const keys = ["mode","dark","light","fixed"]
    const raw = domain.isNil() ? null : domain.objectForKey("themePreferences")
    const saved = raw && !raw.isNil()
    if (input ? keys.some(k => (k === "mode" ? "themeMode" : k) in input) : saved) {
        if (settings) for (const k of ["themeMode","dark","light","fixed"]) result[k] = null
        let theme = {mode:"automatic",dark:"nightfox",light:"dayfox",fixed:"nightfox",imports:[],favorites:[],recent:[]}
        if (saved) {
            try {
                if (!raw.isKindOfClass($.NSData)) throw Error()
                const text = ObjC.unwrap($.NSString.alloc.initWithDataEncoding(raw, $.NSUTF8StringEncoding))
                if (inspect) {
                    result.themePreferences = typeof text === "string" ? text : null
                    return JSON.stringify(result)
                }
                theme = JSON.parse(text)
                if (!theme || typeof theme !== "object" || Array.isArray(theme)) throw Error()
            } catch (e) {
                if (!mirror) {
                    if (input) throw e
                    if (inspect) result.themePreferences = null
                    return JSON.stringify(result)
                }
                theme = null
            }
        }
        const changed = mirror && (saved
            ? !("themeMode" in request.expected) || !theme
                || ["imports","favorites","recent"].some(k => !Array.isArray(theme[k]))
                || keys.some(k => theme[k] !== request.expected[k === "mode" ? "themeMode" : k])
            : "themeMode" in request.expected)
        for (const k of keys) {
            const key = k === "mode" ? "themeMode" : k
            if (!input) {
                if (typeof theme[k] === "string") result[key] = theme[k]
            } else if (key in input) {
                if (!changed) theme[k] = input[key]
                delete input[key]
            }
        }
        if (input && !changed) input.themePreferences = $(JSON.stringify(theme)).dataUsingEncoding($.NSUTF8StringEncoding)
    }
    if (input && (argv[0] === "write" || mirror)) {
        for (const k of Object.keys(input)) defaults.setObjectForKey(k === "themePreferences" ? input[k] : $(input[k]), pref(k))
        if (!defaults.synchronize) throw Error("Cannot save preferences")
    }
    return JSON.stringify(result)
}`
	data, err := json.Marshal(map[string]preferences{"values": values, "expected": expected})
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", script, mode, suite)
	cmd.Stdin = bytes.NewReader(data)
	output, err := cmd.Output()
	if err != nil {
		return nil, domain.Invalid("Cannot access macOS preferences.")
	}
	if strings.TrimSpace(string(output)) == "unknown-font" {
		return nil, domain.Invalid("The selected font is not installed")
	}
	var result preferences
	err = json.Unmarshal(output, &result)
	return result, err
}
