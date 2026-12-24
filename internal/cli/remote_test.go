package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func TestRemoteDisabledAndInvalidBind(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	methods := socketapi.Methods{}
	stop := setupRemote(ctx, store, "instance", methods, nil, func(error) {})
	defer stop()
	if _, rpcErr := methods["remote.pair"](ctx, nil); rpcErr == nil || rpcErr.Code != "remote_disabled" {
		t.Fatalf("pair while disabled: %v", rpcErr)
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("pair changed config: %v", err)
	}
	for _, config := range []string{`{"remote":{"enabled":false,"bind":"127.0.0.1:4318"}}`, `{"remote":{"enabled":false,"bind":"0.0.0.0:4318"}}`} {
		if err := os.WriteFile(path, []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := methods["remote.enableAndPair"](ctx, []byte("{}")); err == nil {
			t.Fatalf("accepted %s", config)
		}
		saved, err := os.ReadFile(path)
		if err != nil || string(saved) != config {
			t.Fatalf("failed activation changed config: %s %v", saved, err)
		}
	}
}

func TestSaveRemoteConfigPreservesOtherSettings(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	if err := os.WriteFile(path, []byte(`{"daemon":{"enabled":true},"remote":{"dnsName":"shiori.example.invalid","other":123}}`), 0600); err != nil {
		t.Fatal(err)
	}
	previous, err := readRemoteConfig(store.Root())
	if err != nil {
		t.Fatal(err)
	}
	next := remoteConfig{Enabled: true, Bind: "192.0.2.1:4318", DNSName: previous.DNSName}
	if err := saveRemoteConfig(store, previous, next); err != nil {
		t.Fatal(err)
	}
	if got, err := readRemoteConfig(store.Root()); err != nil || got != next {
		t.Fatalf("settings = %+v, %v", got, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]map[string]json.RawMessage
	if err := json.Unmarshal(data, &config); err != nil || string(config["daemon"]["enabled"]) != "true" || string(config["remote"]["other"]) != "123" {
		t.Fatalf("other settings changed: %s, %v", data, err)
	}
}

func TestRemoteAutoBindUsesTailscaleAddress(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	cli := filepath.Join(bin, "tailscale")
	for _, sample := range []struct {
		address, bind string
	}{
		{"100.64.0.0", "100.64.0.0:4318"}, // Lower bound of the Tailscale IPv4 range.
		{"192.0.2.1", ""},
	} {
		if err := os.WriteFile(cli, []byte("#!/bin/sh\n[ \"$*\" = \"ip -4\" ] || exit 1\nprintf '%s\\n' '"+sample.address+"'\n"), 0700); err != nil {
			t.Fatal(err)
		}
		got, err := completeRemoteConfig(context.Background(), remoteConfig{})
		if sample.bind == "" {
			if err == nil {
				t.Fatal("accepted a non-Tailscale address")
			}
		} else if err != nil || !got.Enabled || got.Bind != sample.bind {
			t.Fatalf("auto bind = %+v, %v", got, err)
		}
	}
}

func TestRemoteCLIUsesUISocket(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-remote-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("SHIORI_STATE_DIR", root)
	if err := os.MkdirAll(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	listener, cleanup, err := socketapi.ListenUI(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	methods := socketapi.Methods{"remote.pair": handle(func(_ context.Context, _ struct{}) (any, error) {
		return map[string]string{"uri": "shiori-pair://v1?code=dummy"}, nil
	})}
	go func() { done <- socketapi.ServeNamed(ctx, listener, methods, wire.UI|wire.Daemon) }()
	defer func() { cancel(); <-done }()
	var out bytes.Buffer
	if err := Run(ctx, []string{"remote", "pair"}, nil, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "shiori-pair://v1?code=dummy" {
		t.Fatal(out.String())
	}
}

func TestManageDevicesWhileGatewayOffline(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRemoteDevices([]state.RemoteDevice{{ID: "phone", Scope: wire.Full, TokenHash: "fixture"}}); err != nil {
		t.Fatal(err)
	}
	methods := socketapi.Methods{}
	stop := setupRemote(t.Context(), store, "test", methods, nil, func(err error) { t.Error(err) })
	defer stop()
	for _, step := range []struct {
		method, params string
		count          int
	}{
		{"remote.scope", `{"id":"phone","scope":"read-only"}`, 1}, {"remote.revoke", `{"id":"phone"}`, 0},
	} {
		if _, e := methods[step.method](t.Context(), []byte(step.params)); e != nil {
			t.Fatal(e)
		}
		list, e := methods["remote.devices"](t.Context(), nil)
		if e != nil {
			t.Fatal(e)
		}
		devices := list.([]remote.DeviceView)
		if len(devices) != step.count || len(devices) > 0 && (devices[0].Scope != wire.ReadOnly || devices[0].TokenHash != "") {
			t.Fatal("wrong device list")
		}
	}
}
