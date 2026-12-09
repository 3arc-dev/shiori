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
		if data, ok := config["autoApprove"]; ok {
			if err := json.Unmarshal(data, &settings); err != nil {
				return err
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
		config["autoApprove"] = data
		return nil
	})
}

// opencodeGoKeyConfigured は local/config.json の opencodeGo.apiKey が設定されているかだけを
// 返す。キーの値は UI へ返さない（webhookConfigured と同じ方針）。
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

// setOpencodeGoKey は local/config.json の opencodeGo.apiKey を書き換える。
// 空文字（空白のみを含む）を渡すと設定を削除し、OpenCode の流儀（opencode CLI の認証ファイル）に戻る。
// 既存の他セクション（webhook 等）はそのまま保つ。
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
