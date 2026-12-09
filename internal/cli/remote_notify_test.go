package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestMobileNotificationsExplicitConfig(t *testing.T) {
	root := t.TempDir()
	d, _, err := startMobileNotifications(root)
	if err != nil || d != nil {
		t.Fatalf("default: dispatcher=%v err=%v", d, err)
	}
	if err := os.MkdirAll(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "local", "config.json")
	for _, tc := range []struct {
		config                string
		enabled, project, bad bool
	}{
		{`{"mobileNotifications":{"endpoint":"https://example.invalid/topic"}}`, false, false, false},
		{`{"mobileNotifications":{"enabled":true}}`, false, false, true},
		{`{"mobileNotifications":{"enabled":true,"endpoint":"https://example.invalid/topic","includeProject":true}}`, true, true, false},
	} {
		if err := os.WriteFile(path, []byte(tc.config), 0600); err != nil {
			t.Fatal(err)
		}
		d, project, err := startMobileNotifications(root)
		if (err != nil) != tc.bad || (d != nil) != tc.enabled || project != tc.project {
			t.Fatalf("config %s: dispatcher=%v project=%v err=%v", tc.config, d, project, err)
		}
		if d != nil {
			d.Close()
		}
	}
}

func TestSaveMobileNotificationsPreservesOtherKeysAndLocalOnly(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(store.Root(), "local"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	initial := `{"remote":{"enabled":true,"bind":"192.0.2.1:4318"},"opencodeGo":{"apiKey":"keep-me"}}`
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := saveMobileNotificationsConfig(store, mobileNotificationsConfig{Enabled: true, Endpoint: "ftp://bad.example/topic"}); err == nil {
		t.Fatal("expected invalid scheme error")
	}

	saved, err := saveMobileNotificationsConfig(store, mobileNotificationsConfig{
		Enabled:        true,
		Endpoint:       " https://ntfy.example.invalid/shiori ",
		IncludeProject: true,
	})
	if err != nil {
		t.Fatalf("saveMobileNotificationsConfig: %v", err)
	}
	if saved.Endpoint != "https://ntfy.example.invalid/shiori" || !saved.Enabled || !saved.IncludeProject {
		t.Fatalf("unexpected saved config: %+v", saved)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Remote     remoteConfig `json:"remote"`
		OpenCodeGo struct {
			APIKey string `json:"apiKey"`
		} `json:"opencodeGo"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Remote.Enabled || decoded.Remote.Bind != "192.0.2.1:4318" {
		t.Fatalf("remote key modified: %+v", decoded.Remote)
	}
	if decoded.OpenCodeGo.APIKey != "keep-me" {
		t.Fatalf("opencodeGo key modified: %+v", decoded.OpenCodeGo)
	}

	// Local-only: daemon UI methods expose mobileNotifications.*, remote methods do not.
	c := &commandLine{store: store}
	uiMethods := socketapi.Methods{}
	c.addRemoteProjectMethods(uiMethods)
	if _, rpcErr := uiMethods["mobileNotifications.get"](context.Background(), nil); rpcErr != nil {
		t.Fatalf("mobileNotifications.get failed: %v", rpcErr)
	}
	remoteMutations := c.remoteMutationMethods(nil, uiMethods)
	for _, name := range []string{"mobileNotifications.get", "mobileNotifications.set"} {
		if _, exposed := remoteMutations[name]; exposed {
			t.Fatalf("%s must not be exposed in remoteMutationMethods", name)
		}
	}
}
