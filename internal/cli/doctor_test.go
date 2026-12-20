package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func TestDoctorJSONLocal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", filepath.Join(dir, "state"))
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	for _, key := range []string{"SHIORI_CODEX_BIN", "SHIORI_GROK_BIN", "SHIORI_PI_BIN", "SHIORI_AGY_BIN", "SHIORI_CLAUDE_BIN"} {
		t.Setenv(key, "")
	}
	t.Setenv("SHIORI_AGY_BIN", filepath.Join(dir, "missing"))
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho codex-test\n"), 0755); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := Run(context.Background(), []string{"doctor", "--json"}, nil, &output, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var report provider.DiagnosticReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Source != "local" || len(report.Providers) != 5 || report.Providers[0].Path != bin || report.Providers[0].Version != "codex-test" {
		t.Fatalf("report: %+v", report)
	}
	if _, err := os.Stat(filepath.Join(dir, "state")); !os.IsNotExist(err) {
		t.Fatalf("doctor created state: %v", err)
	}
}

func TestDoctorJSONUsesDaemon(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "sdoc-test-")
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
	defer cancel()
	methods := socketapi.Methods{"providers.diagnostics": handle(func(_ context.Context, _ struct{}) (any, error) {
		return provider.DiagnosticReport{Source: "daemon", Providers: []provider.Diagnostic{{Provider: "codex", Path: "/daemon/codex", Version: "daemon-version", Available: true}}}, nil
	})}
	done := make(chan struct{})
	go func() { defer close(done); _ = socketapi.ServeNamed(ctx, listener, methods, wire.UI|wire.Daemon) }()
	var output bytes.Buffer
	if err := Run(ctx, []string{"doctor", "--json"}, nil, &output, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var report provider.DiagnosticReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Source != "daemon" || len(report.Providers) != 1 || report.Providers[0].Version != "daemon-version" {
		t.Fatalf("report: %+v", report)
	}
	cancel()
	cleanup()
	<-done
}

func TestDoctorReportsHistory(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	t.Setenv("PATH", t.TempDir())
	s, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	remote := "11111111-1111-4111-8111-111111111111"
	dir := filepath.Join(root, "history", remote)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"00000000000000000002.json", "00000000000000000002.sync-conflict-test.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"doctor", "--json"}, nil, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var report struct {
		History state.HistoryReport `json:"history"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.History.LocalMachineID != s.MachineID() || len(report.History.Findings) != 2 {
		t.Fatalf("report: %+v", report)
	}
	out.Reset()
	if err := Run(context.Background(), []string{"doctor"}, nil, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Waiting for missing batch 1") || !strings.Contains(out.String(), "Conflict copy") {
		t.Fatalf("output: %s", out.String())
	}
}
