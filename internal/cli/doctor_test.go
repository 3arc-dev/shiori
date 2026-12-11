package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/socketapi"
)

func TestDoctorJSONLocal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", filepath.Join(dir, "state"))
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	for _, key := range []string{"SHIORI_CODEX_BIN", "SHIORI_CURSOR_BIN", "SHIORI_PI_BIN", "SHIORI_AGY_BIN", "SHIORI_CLAUDE_BIN"} {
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
	go func() { defer close(done); _ = socketapi.ServeNamed(ctx, listener, methods) }()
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
