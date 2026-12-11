package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonUninstall(t *testing.T) {
	for _, tc := range []struct {
		name, load, active               string
		uninstall, show, disable, reload string
		wantErr, wantFile                bool
		wantCalls                        string
	}{
		{name: "success", uninstall: "0", show: "0", disable: "0", reload: "0", wantCalls: "disable --now\ndaemon-reload\n"},
		{name: "bad setting", load: "bad-setting", active: "inactive", uninstall: "5", show: "0", disable: "1", reload: "0", wantCalls: "disable --now\nshow\ndisable\ndaemon-reload\n"},
		{name: "not found", load: "not-found", active: "inactive", uninstall: "5", show: "0", disable: "0", reload: "0", wantCalls: "disable --now\nshow\ndisable\ndaemon-reload\n"},
		{name: "failed unit", load: "bad-setting", active: "failed", uninstall: "5", show: "0", disable: "0", reload: "0", wantCalls: "disable --now\nshow\ndisable\ndaemon-reload\n"},
		{name: "loaded stop failure", load: "loaded", active: "active", uninstall: "1", show: "0", disable: "0", reload: "0", wantErr: true, wantFile: true, wantCalls: "disable --now\nshow\n"},
		{name: "unloadable but active", load: "bad-setting", active: "active", uninstall: "1", show: "0", disable: "0", reload: "0", wantErr: true, wantFile: true, wantCalls: "disable --now\nshow\n"},
		{name: "state query failure", load: "not-found", active: "inactive", uninstall: "1", show: "1", disable: "0", reload: "0", wantErr: true, wantFile: true, wantCalls: "disable --now\nshow\n"},
		{name: "reload failure", load: "not-found", active: "inactive", uninstall: "5", show: "0", disable: "0", reload: "1", wantErr: true, wantCalls: "disable --now\nshow\ndisable\ndaemon-reload\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("XDG_CONFIG_HOME", dir)
			t.Setenv("PATH", dir)
			t.Setenv("CALLS", filepath.Join(dir, "calls"))
			t.Setenv("LOAD", tc.load)
			t.Setenv("ACTIVE", tc.active)
			t.Setenv("UNINSTALL_EXIT", tc.uninstall)
			t.Setenv("SHOW_EXIT", tc.show)
			t.Setenv("DISABLE_EXIT", tc.disable)
			t.Setenv("RELOAD_EXIT", tc.reload)
			script := `#!/bin/sh
case "$2 $3" in
  'disable --now') echo 'disable --now' >> "$CALLS"; exit "$UNINSTALL_EXIT" ;;
  'show --property=LoadState') echo show >> "$CALLS"; printf 'LoadState=%s\nActiveState=%s\n' "$LOAD" "$ACTIVE"; exit "$SHOW_EXIT" ;;
  'disable '*) echo disable >> "$CALLS"; exit "$DISABLE_EXIT" ;;
  'daemon-reload ') echo daemon-reload >> "$CALLS"; exit "$RELOAD_EXIT" ;;
  *) exit 99 ;;
esac
`
			if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "systemd", "user", systemdUnitName)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("unit"), 0600); err != nil {
				t.Fatal(err)
			}
			c := commandLine{ctx: context.Background(), out: io.Discard, stderr: io.Discard}
			err := c.manageDaemon([]string{"uninstall"})
			if (err != nil) != tc.wantErr {
				t.Fatalf("uninstall error = %v, want error %v", err, tc.wantErr)
			}
			_, err = os.Stat(path)
			if tc.wantFile && err != nil || !tc.wantFile && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("unit file stat error = %v, want file %v", err, tc.wantFile)
			}
			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil || strings.TrimSpace(string(calls)) != strings.TrimSpace(tc.wantCalls) {
				t.Errorf("calls = %q, error = %v, want %q", calls, err, tc.wantCalls)
			}
		})
	}
}
