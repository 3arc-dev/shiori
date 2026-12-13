package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func updateApprovalSettings(store *state.Store, update func(*app.ApprovalSettings) error) error {
	return store.UpdateLocalConfig(func(config map[string]json.RawMessage) error {
		var settings app.ApprovalSettings
		fields := map[string]json.RawMessage{}
		if data, ok := config["autoApprove"]; ok {
			if err := json.Unmarshal(data, &settings); err != nil {
				return err
			}
			if err := json.Unmarshal(data, &fields); err != nil {
				return err
			}
			if fields == nil {
				fields = map[string]json.RawMessage{}
			}
		}
		if err := update(&settings); err != nil {
			return err
		}
		if err := settings.Validate(); err != nil {
			return domain.Invalid(err.Error())
		}
		data, err := json.Marshal(settings)
		if err != nil {
			return err
		}
		var updated map[string]json.RawMessage
		if err := json.Unmarshal(data, &updated); err != nil {
			return err
		}
		for key, value := range updated {
			fields[key] = value
		}
		config["autoApprove"], err = json.Marshal(fields)
		if err != nil {
			return err
		}
		return nil
	})
}

// opencodeGoKeyConfigured reports whether opencodeGo.apiKey is set in local/config.json.
// Like webhookConfigured, it keeps the value private from the UI.
func opencodeGoKeyConfigured(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if err != nil {
		return false
	}
	var config struct {
		OpenCodeGo struct {
			APIKey string `json:"apiKey"`
		} `json:"opencodeGo"`
	}
	if json.Unmarshal(data, &config) != nil {
		return false
	}
	return strings.TrimSpace(config.OpenCodeGo.APIKey) != ""
}

// setOpencodeGoKey updates opencodeGo.apiKey in local/config.json.
// An empty or whitespace-only key clears the setting and falls back to the OpenCode CLI auth file.
// It preserves other sections, including webhook settings.
func setOpencodeGoKey(store *state.Store, rawKey string) error {
	key := strings.TrimSpace(rawKey)
	return store.UpdateLocalConfig(func(config map[string]json.RawMessage) error {
		var section map[string]json.RawMessage
		_ = json.Unmarshal(config["opencodeGo"], &section)
		if key == "" {
			if section == nil {
				return nil
			}
			delete(section, "apiKey")
			if len(section) == 0 {
				delete(config, "opencodeGo")
				return nil
			}
		} else {
			if section == nil {
				section = map[string]json.RawMessage{}
			}
			value, err := json.Marshal(key)
			if err != nil {
				return err
			}
			section["apiKey"] = value
		}
		value, err := json.Marshal(section)
		config["opencodeGo"] = value
		return err
	})
}
