package state

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

// GTKPreferencesPath identifies the desktop preferences shared by GTK and manual backups.
func GTKPreferencesPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "shiori", "desktop.json"), nil
}

// SaveGTKPreferences atomically replaces the GTK settings outside session history.
func SaveGTKPreferences(value any) error {
	path, err := GTKPreferencesPath()
	if err != nil {
		return err
	}
	return writeJSON(path, value, false)
}

// UpdateLocalConfig rewrites machine-local settings without changing history.
func (s *Store) UpdateLocalConfig(update func(map[string]json.RawMessage) error) error {
	return s.withConfigLock(func() error {
		path := filepath.Join(s.root, "local", "config.json")
		config := map[string]json.RawMessage{}
		if err := readJSON(path, &config, false); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("Could not parse local/config.json: %w", err)
		}
		if config == nil {
			config = map[string]json.RawMessage{}
		}
		if err := update(config); err != nil {
			return err
		}
		data, err := json.MarshalIndent(config, "", "  ")
		if err != nil {
			return err
		}
		if err := s.advanceJudgeGeneration(); err != nil {
			return err
		}
		return writeFile(path, append(data, '\n'), false)
	})
}

// ReadDefaultPermissionModes reads per-provider default permission modes from
// local/config.json. Only valid non-dangerous non-inherit entries are returned.
func ReadDefaultPermissionModes(root string) (map[string]string, error) {
	modes := map[string]string{}
	data, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return modes, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Could not read the default permission mode settings: %w", err)
	}
	var config struct {
		DefaultPermissionModes map[string]string `json:"defaultPermissionModes"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("Could not parse the default permission mode settings in local/config.json: %w", err)
	}
	for provider, mode := range config.DefaultPermissionModes {
		if domain.ValidDefaultPermissionMode(provider, mode) && mode != domain.DefaultPermissionMode(provider) {
			modes[provider] = mode
		}
	}
	return modes, nil
}

// SaveDefaultPermissionModes validates and saves per-provider default
// permission modes to local/config.json. Empty or "inherit" clears an override.
func (s *Store) SaveDefaultPermissionModes(input map[string]string) (map[string]string, error) {
	normalized := map[string]string{}
	for provider, mode := range input {
		if !domain.ValidProvider(provider) {
			return nil, domain.Invalid(fmt.Sprintf("Unknown provider: %s", provider))
		}
		if mode == "" || mode == domain.DefaultPermissionMode(provider) {
			continue
		}
		if domain.DangerousPermissionMode(mode) {
			return nil, domain.Invalid(fmt.Sprintf("Cannot set unsafe permission mode %s as the default (%s)", provider, mode))
		}
		if !domain.ValidDefaultPermissionMode(provider, mode) {
			return nil, domain.Invalid(fmt.Sprintf("Invalid default permission mode for %s: %s", provider, mode))
		}
		normalized[provider] = mode
	}
	err := s.UpdateLocalConfig(func(config map[string]json.RawMessage) error {
		if len(normalized) == 0 {
			delete(config, "defaultPermissionModes")
			return nil
		}
		data, err := json.Marshal(normalized)
		if err != nil {
			return err
		}
		config["defaultPermissionModes"] = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return normalized, nil
}

func (tx *Tx) defaultPermissionMode(provider string) string {
	modes, err := ReadDefaultPermissionModes(tx.store.root)
	if err != nil {
		return domain.DefaultPermissionMode(provider)
	}
	if mode, ok := modes[provider]; ok && domain.ValidDefaultPermissionMode(provider, mode) {
		return mode
	}
	return domain.DefaultPermissionMode(provider)
}

// RemoteProjectInherit returns explicit opt-ins, without exposing other local settings.
func RemoteProjectInherit(root string) (map[string]bool, error) {
	return remoteProjectFlags(root, "remoteAllowInherit")
}
func RemoteProjectExecution(root string) (map[string]bool, error) {
	flags, err := remoteProjectFlags(root, "remoteAllowExecution")
	if err != nil {
		return nil, err
	}
	projects, err := (&Tx{store: &Store{root: root}}).Projects()
	if err != nil {
		return nil, err
	}
	result := map[string]bool{}
	for _, p := range projects {
		if flags[p.ID] {
			result[p.ID] = true
		}
	}
	return result, nil
}
func remoteProjectFlags(root, key string) (map[string]bool, error) {
	result := map[string]bool{}
	data, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	var config struct {
		RemoteProjects map[string]map[string]json.RawMessage `json:"remoteProjects"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, err
	}
	for id, project := range config.RemoteProjects {
		var allow bool
		if field, ok := project[key]; ok {
			if err := json.Unmarshal(field, &allow); err != nil {
				return nil, err
			}
		}
		if allow {
			result[id] = true
		}
	}
	return result, nil
}

func (s *Store) SetRemoteProjectInherit(id string, allow bool) error {
	return s.setRemoteProjectFlag(id, "remoteAllowInherit", allow)
}
func (s *Store) SetRemoteProjectExecution(id string, allow bool) error {
	return s.setRemoteProjectFlag(id, "remoteAllowExecution", allow)
}
func (s *Store) setRemoteProjectFlag(id, key string, allow bool) error {
	return s.UpdateLocalConfig(func(config map[string]json.RawMessage) error {
		projects, err := s.readProjectsUnlocked()
		if err != nil {
			return err
		}
		found := false
		for _, p := range projects {
			if p.ID == id {
				found = true
				break
			}
		}
		if !found {
			return domain.NotFound("Registered project not found")
		}
		entries := map[string]json.RawMessage{}
		if raw, ok := config["remoteProjects"]; ok {
			if err := json.Unmarshal(raw, &entries); err != nil {
				return err
			}
			if entries == nil {
				entries = map[string]json.RawMessage{}
			}
		}
		fields := map[string]json.RawMessage{}
		if raw, ok := entries[id]; ok {
			if err := json.Unmarshal(raw, &fields); err != nil {
				return err
			}
			if fields == nil {
				fields = map[string]json.RawMessage{}
			}
		}
		fields[key], _ = json.Marshal(allow)
		entries[id], err = json.Marshal(fields)
		if err != nil {
			return err
		}
		config["remoteProjects"], err = json.Marshal(entries)
		return err
	})
}

// SaveAutoArchivePreferences replaces the local preferences atomically.
func (s *Store) SaveAutoArchivePreferences(fields map[string]json.RawMessage) error {
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return s.withConfigLock(func() error { return writeFile(filepath.Join(s.root, "local", "auto-archive.json"), data, false) })
}

// AutoArchivePreferences returns the effective pair, refusing extended or invalid files.
func AutoArchivePreferences(root string) (map[string]int, error) {
	data, err := os.ReadFile(filepath.Join(root, "local", "auto-archive.json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]int{"keep": AutoArchiveKeep, "hours": int(AutoArchiveHours / time.Hour)}, nil
	}
	if err != nil {
		return nil, err
	}
	var saved map[string]int
	if !jsontext.Value(data).IsValid() || json.Unmarshal(data, &saved) != nil || !validArchivePair(saved) {
		return nil, domain.Invalid("Invalid local auto-archive settings")
	}
	return saved, nil
}

// SetAutoArchivePreference keeps the other threshold under the same config lock.
func (s *Store) SetAutoArchivePreference(key string, value int) error {
	return s.withConfigLock(func() error {
		pair, err := AutoArchivePreferences(s.root)
		if err != nil {
			return err
		}
		pair[key] = value
		if !validArchivePair(pair) {
			return domain.Invalid("Invalid auto-archive setting")
		}
		return writeJSON(filepath.Join(s.root, "local", "auto-archive.json"), pair, false)
	})
}

func validArchivePair(pair map[string]int) bool {
	return len(pair) == 2 && pair["keep"] >= 1 && pair["keep"] <= 1000 && pair["hours"] >= 1 && pair["hours"] <= 8760
}

// MirrorAutoArchivePreferences preserves invalid or extended local files.
// The caller has validated both incoming fields before touching any store.
func (s *Store) MirrorAutoArchivePreferences(fields map[string]json.RawMessage) error {
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return s.withConfigLock(func() error {
		path := filepath.Join(s.root, "local", "auto-archive.json")
		old, err := os.ReadFile(path)
		if err == nil {
			var saved map[string]int
			if !jsontext.Value(old).IsValid() || json.Unmarshal(old, &saved) != nil || !validArchivePair(saved) {
				return domain.Invalid("Cannot replace local auto-archive settings")
			}
			normalized, _ := json.Marshal(saved)
			if string(normalized) == string(data) {
				return nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return writeFile(path, data, false)
	})
}
