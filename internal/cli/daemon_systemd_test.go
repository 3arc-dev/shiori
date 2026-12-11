package cli

import (
	"reflect"
	"strings"
	"testing"
)

func TestSystemdUnitEscapesAndExcludesSecrets(t *testing.T) {
	env := daemonProcessEnv("/tmp/home space", "/tmp/state", "/bin:100%", func(key string) (string, bool) {
		if key == "SHIORI_CODEX_BIN" {
			return "/tmp/codex", true
		}
		if key == "OPENAI_API_KEY" {
			return "secret-token", true
		}
		return "", false
	})
	unit := string(daemonSystemdUnit("/tmp/my $binary", "/tmp/home space", env))
	for _, value := range []string{`ExecStart="/tmp/my $$binary" daemon`, `WorkingDirectory="/tmp/home space"`, `Environment="PATH=/bin:100%%"`, `Environment="SHIORI_CODEX_BIN=/tmp/codex"`, "Restart=on-failure", "WantedBy=default.target"} {
		if !strings.Contains(unit, value) {
			t.Errorf("unit missing %q", value)
		}
	}
	if strings.Contains(unit, "secret-token") || strings.Contains(unit, "OPENAI_API_KEY") {
		t.Fatal("unit contains a secret")
	}
}

func TestSystemctlArgs(t *testing.T) {
	for _, op := range []string{"start", "stop", "restart", "status", "enable", "disable"} {
		got, err := systemctlArgs(op)
		if err != nil || !reflect.DeepEqual(got, []string{"--user", op, systemdUnitName}) {
			t.Fatalf("%s: %v, %v", op, got, err)
		}
	}
	got, err := systemctlArgs("uninstall")
	if err != nil || !reflect.DeepEqual(got, []string{"--user", "disable", "--now", systemdUnitName}) {
		t.Fatalf("uninstall: %v, %v", got, err)
	}
	got, err = systemctlArgs("daemon-reload")
	if err != nil || !reflect.DeepEqual(got, []string{"--user", "daemon-reload"}) {
		t.Fatalf("reload: %v, %v", got, err)
	}
	if _, err := systemctlArgs("unknown"); err == nil {
		t.Fatal("accepted unknown operation")
	}
}
