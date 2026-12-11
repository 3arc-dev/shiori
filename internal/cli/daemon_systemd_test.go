package cli

import (
	"os"
	"os/exec"
	"path/filepath"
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
	data, err := daemonSystemdUnit("/tmp/my $binary", "/tmp/home space 100%", env)
	if err != nil {
		t.Fatal(err)
	}
	unit := string(data)
	for _, value := range []string{`ExecStart="/tmp/my $$binary" daemon`, `WorkingDirectory=/tmp/home space 100%%`, `Environment="PATH=/bin:100%%"`, `Environment="SHIORI_CODEX_BIN=/tmp/codex"`, "Restart=on-failure", "WantedBy=default.target"} {
		if !strings.Contains(unit, value) {
			t.Errorf("unit missing %q", value)
		}
	}
	if strings.Contains(unit, "secret-token") || strings.Contains(unit, "OPENAI_API_KEY") {
		t.Fatal("unit contains a secret")
	}
}

func TestSystemdUnitRejectsInvalidHome(t *testing.T) {
	for _, home := range []string{"relative", "/tmp/home\nInjected=yes", "/tmp/home\t", "/tmp/home ", `/tmp/home\`} {
		if _, err := daemonSystemdUnit("/bin/true", home, nil); err == nil {
			t.Errorf("accepted home %q", home)
		}
	}
}

func TestSystemdUnitVerify(t *testing.T) {
	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("systemd-analyze is unavailable")
	}
	unit, err := daemonSystemdUnit("/bin/true", "/tmp/home space 100%", map[string]string{"PATH": "/bin:100%"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), systemdUnitName)
	if err := os.WriteFile(path, unit, 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(analyze, "--user", "verify", path).CombinedOutput(); err != nil || len(output) != 0 {
		t.Fatalf("systemd-analyze verify: %v\n%s", err, output)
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
