package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProviderCLIEnvOptInFile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	unsetEnv(t, "XAI_API_KEY")
	unsetEnv(t, "GROK_BUILD_API_KEY")
	unsetEnv(t, "CURSOR_API_KEY")
	unsetEnv(t, "OPENAI_API_KEY")
	if err := os.MkdirAll(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(root, "daemon.env")
	body := "# comment\nexport XAI_API_KEY=\"xai-test-token\"\nGROK_BUILD_API_KEY=grok-build-token\nexport CURSOR_API_KEY=\"cursor-test-token\"\nOPENAI_API_KEY=openai-test-token\n"
	if err := os.WriteFile(envFile, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	config := `{"daemon":{"enabled":true,"providerEnvFile":"` + envFile + `"}}`
	if err := os.WriteFile(filepath.Join(root, "local", "config.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	env, err := providerCLIEnv(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := envValue(env, "XAI_API_KEY"); got != "xai-test-token" {
		t.Fatalf("XAI_API_KEY = %q", got)
	}
	if got := envValue(env, "GROK_BUILD_API_KEY"); got != "grok-build-token" {
		t.Fatalf("GROK_BUILD_API_KEY = %q", got)
	}
	if got := envValue(env, "CURSOR_API_KEY"); got != "cursor-test-token" {
		t.Fatalf("CURSOR_API_KEY = %q", got)
	}
	if got := envValue(env, "OPENAI_API_KEY"); got != "openai-test-token" {
		t.Fatalf("OPENAI_API_KEY = %q", got)
	}

	t.Setenv("CURSOR_API_KEY", "already-set")
	env, err = providerCLIEnv(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := envValue(env, "CURSOR_API_KEY"); got != "already-set" {
		t.Fatalf("process environment was overridden: %q", got)
	}

	if err := os.WriteFile(filepath.Join(root, "local", "config.json"), []byte(`{"webhook":{"url":"https://example.invalid"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	env, err = providerCLIEnv(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := envValue(env, "OPENAI_API_KEY"); got != "" {
		t.Fatalf("opt-in file applied without providerEnvFile: %q", got)
	}
}

func TestProviderCLIEnvRejectsUnsafeFile(t *testing.T) {
	root := t.TempDir()
	envFile := filepath.Join(root, "daemon.env")
	if err := os.WriteFile(envFile, []byte("CURSOR_API_KEY=cursor-test-token\nPATH=/tmp/evil\n"), 0644); err != nil {
		t.Fatal(err)
	}
	writeConfig := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(root, "local"), 0700); err != nil {
			t.Fatal(err)
		}
		config := `{"daemon":{"providerEnvFile":"` + path + `"}}`
		if err := os.WriteFile(filepath.Join(root, "local", "config.json"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(envFile)
	if _, err := providerCLIEnv(root); err == nil || !strings.Contains(err.Error(), "mode 0600") || strings.Contains(err.Error(), "cursor-test-token") {
		t.Fatalf("mode error = %v", err)
	}

	if err := os.Chmod(envFile, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := providerCLIEnv(root); err == nil || !strings.Contains(err.Error(), "PATH") || strings.Contains(err.Error(), "cursor-test-token") {
		t.Fatalf("allowlist error = %v", err)
	}

	writeConfig("daemon.env")
	if _, err := providerCLIEnv(root); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("relative path error = %v", err)
	}

	target := filepath.Join(root, "real.env")
	if err := os.WriteFile(target, []byte("CURSOR_API_KEY=cursor-test-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.env")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	writeConfig(link)
	if _, err := providerCLIEnv(root); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink error = %v", err)
	}
}

func unsetEnv(t *testing.T, key string) {
	t.Helper()
	value, ok := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv(key, value)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			return strings.TrimPrefix(item, prefix)
		}
	}
	return ""
}
