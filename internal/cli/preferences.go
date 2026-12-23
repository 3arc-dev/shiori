package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"path/filepath"
	"runtime"

	"github.com/3arc-dev/shiori/internal/state"
)

// The manual backup includes local-only controls. Sync eligibility is a
// separate, closed list even when both operations validate the same values.
func portableMac(key string, raw json.RawMessage) bool {
	switch key {
	case "fontFamily":
		var font string
		if json.Unmarshal(raw, &font) != nil || (font != "" && font != "Menlo" && font != "Monaco" && font != "Helvetica Neue") {
			return false
		}
	case "uiLanguage", "fontSize", "sessionShortcutPrefix", "notifyPermission", "notifyCompletion", "notifyDraft", "hiddenQuotaTools", "themeMode", "dark", "light", "fixed":
	default:
		return false
	}
	return (backup{"macOS": {key: raw}}).valid()
}

var themeKeys = []string{"themeMode", "dark", "light", "fixed"}

func portableSnapshot(b backup) bool {
	if b == nil || !b.valid() {
		return false
	}
	for section, values := range b {
		switch section {
		case "autoArchive":
			if len(values) != 2 || values["keep"] == nil || values["hours"] == nil {
				return false
			}
		case "macOS":
			for k, v := range values {
				if !portableMac(k, v) {
					return false
				}
			}
			for _, k := range themeKeys {
				if (values[k] != nil) != (values["themeMode"] != nil) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// Keep unavailable or malformed local selections distinct from absent keys.
// A nil entry blocks replacement and is never included in a response.
func inspectMac(ctx context.Context, suite string) (preferences, error) {
	values, err := macDefaults(ctx, suite, "inspect", nil)
	if err != nil {
		return nil, err
	}
	if raw, ok := values["themePreferences"]; ok {
		delete(values, "themePreferences")
		var data string
		var theme preferences
		valid := json.Unmarshal(raw, &data) == nil && jsontext.Value(data).IsValid() && json.Unmarshal([]byte(data), &theme) == nil
		for _, k := range []string{"imports", "favorites", "recent"} {
			valid = valid && len(theme[k]) > 0 && theme[k][0] == '['
		}
		for _, k := range themeKeys {
			field := k
			if k == "themeMode" {
				field = "mode"
			}
			values[k] = theme[field]
			valid = valid && portableMac(k, values[k])
		}
		if !valid {
			for _, k := range themeKeys {
				values[k] = nil
			}
		}
	}
	for k, v := range values {
		if !portableMac(k, v) {
			values[k] = nil
		}
	}
	return values, nil
}

func readPortablePreferences(ctx context.Context, root string, archive bool, suite string) ([]byte, error) {
	b := backup{}
	if archive {
		a, err := readPreferences(filepath.Join(root, "local", "auto-archive.json"))
		if err != nil {
			return nil, err
		}
		if a != nil {
			b["autoArchive"] = a
		}
	}
	if runtime.GOOS == "darwin" {
		m, err := inspectMac(ctx, suite)
		if err != nil {
			return nil, err
		}
		for k, v := range m {
			if v == nil {
				delete(m, k)
			}
		}
		if len(m) > 0 {
			b["macOS"] = m
		}
	}
	if !portableSnapshot(b) {
		return nil, invalidBackup
	}
	return json.Marshal(b)
}

func applyPreferences(ctx context.Context, s *state.Store, data []byte, archive bool) error {
	return mirrorPreferences(ctx, s, data, archive, macDefaultsSuite)
}

func mirrorPreferences(ctx context.Context, s *state.Store, data []byte, archive bool, suite string) error {
	var b backup
	if !jsontext.Value(data).IsValid() || json.Unmarshal(data, &b) != nil || !portableSnapshot(b) {
		return invalidBackup
	}
	if mac := b["macOS"]; runtime.GOOS == "darwin" && mac != nil {
		local, err := inspectMac(ctx, suite)
		if err != nil {
			return err
		}
		for k, v := range mac {
			old, saved := local[k]
			if saved && (old == nil || bytes.Equal(old, v)) {
				delete(mac, k)
			}
		}
		if len(mac) > 0 {
			if _, err := runMacDefaults(ctx, suite, "mirror", mac, local); err != nil {
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if a := b["autoArchive"]; archive && a != nil {
		return s.MirrorAutoArchivePreferences(a)
	}
	return nil
}
