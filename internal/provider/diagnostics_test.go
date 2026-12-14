package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiagnosticsUsesLaunchResolution(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	for _, key := range []string{"SHIORI_CODEX_BIN", "SHIORI_GROK_BIN", "SHIORI_CURSOR_BIN", "SHIORI_PI_BIN", "SHIORI_AGY_BIN", "SHIORI_CLAUDE_BIN"} {
		t.Setenv(key, "")
	}
	script := filepath.Join(dir, "real")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho fake-1.2\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(script, filepath.Join(dir, "codex")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "grok"), []byte("#!/bin/sh\nexit 2\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_AGY_BIN", filepath.Join(dir, "missing"))
	report := Diagnostics(context.Background())
	codex, cursor, pi := report.Providers[0], report.Providers[1], report.Providers[2]
	resolved, err := filepath.EvalSymlinks(script)
	if err != nil {
		t.Fatal(err)
	}
	if !codex.Available || codex.Path != filepath.Join(dir, "codex") || codex.ResolvedPath != resolved || codex.Version != "fake-1.2" {
		t.Fatalf("codex: %+v", codex)
	}
	if cursor.Available || cursor.Path != filepath.Join(dir, "grok") || !strings.Contains(cursor.Error, "version command failed") {
		t.Fatalf("cursor: %+v", cursor)
	}
	if pi.Available || pi.Error == "" {
		t.Fatalf("pi: %+v", pi)
	}
	if report.Providers[3].Available {
		t.Fatalf("agy: %+v", report.Providers[3])
	}
}
