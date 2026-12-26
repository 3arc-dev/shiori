package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/notify"
	"github.com/3arc-dev/shiori/internal/state"
)

type mobileNotificationsConfig struct {
	Enabled        bool   `json:"enabled"`
	Endpoint       string `json:"endpoint"`
	IncludeProject bool   `json:"includeProject"`
}

func readMobileNotificationsConfig(root string) (mobileNotificationsConfig, error) {
	var config struct {
		MobileNotifications mobileNotificationsConfig `json:"mobileNotifications"`
	}
	data, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return mobileNotificationsConfig{}, nil
	}
	if err != nil {
		return mobileNotificationsConfig{}, err
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return mobileNotificationsConfig{}, fmt.Errorf("mobile notification configuration: %w", err)
	}
	return config.MobileNotifications, nil
}

func (next mobileNotificationsConfig) validate() error {
	next.Endpoint = strings.TrimSpace(next.Endpoint)
	if len(next.Endpoint) > 2048 {
		return domain.Invalid("The ntfy endpoint URL is too long")
	}
	if next.Enabled && next.Endpoint == "" {
		return domain.Invalid("An ntfy endpoint URL is required")
	}
	if next.Endpoint != "" {
		u, err := url.Parse(next.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Fragment != "" {
			return domain.Invalid("The ntfy endpoint must be an HTTP or HTTPS URL")
		}
	}
	return nil
}

func saveMobileNotificationsConfig(store *state.Store, next mobileNotificationsConfig) (mobileNotificationsConfig, error) {
	next.Endpoint = strings.TrimSpace(next.Endpoint)
	if err := next.validate(); err != nil {
		return mobileNotificationsConfig{}, err
	}
	data, err := json.Marshal(next)
	if err != nil {
		return mobileNotificationsConfig{}, err
	}
	err = store.UpdateLocalConfig(func(config map[string]json.RawMessage) error {
		config["mobileNotifications"] = data
		return nil
	})
	return next, err
}

// startMobileNotifications is called only by daemon startup. The caller owns Close.
func startMobileNotifications(root string) (*notify.Dispatcher, bool, error) {
	c, err := readMobileNotificationsConfig(root)
	if err != nil {
		return nil, false, err
	}
	if !c.Enabled {
		return nil, false, nil
	}
	if c.Endpoint == "" {
		return nil, false, errors.New("mobile notifications: endpoint is required")
	}
	d, err := notify.New(notify.Config{Endpoint: c.Endpoint, CachePath: filepath.Join(root, "local", "remote", "notification-cache.json")})
	return d, c.IncludeProject, err
}
