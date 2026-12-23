package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestMirrorRejectsNonPortableSnapshots(t *testing.T) {
	s := syncStore(t)
	for _, data := range []string{
		`null`, `{"macOS":null}`, `{"macOS":{"fontSize":12,"fontSize":13}}`, `{"macOS":{"fontSize":12}} trailing`,
		`{"macOS":{"hiddenProviders":["pi"]}}`, `{"macOS":{"fontFamily":"private"}}`, `{"macOS":{"dark":"nightfox"}}`,
		`{"macOS":{"notifyPermission":1}}`, `{"macOS":{"notifyDraft":null}}`, `{"macOS":{"FontSize":14}}`,
		`{"macOS":{"shiori.lastModelSettings.v1":{"permissionMode":"auto"}}}`,
		`{"autoArchive":{"keep":3,"hours":12},"autoApprove":{"patterns":["shell .*"]}}`,
		`{"daemon":{"enabled":true}}`, `{"mobileNotifications":{"includeProject":true}}`,
		`{"autoArchive":{"keep":3,"hours":12,"extra":1}}`, `{"autoArchive":{"keep":3}}`,
	} {
		if mirrorPreferences(t.Context(), s, []byte(data), true, "dev.3arc.shiori.test."+rand.Text()) == nil {
			t.Fatal(data)
		}
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "local", "auto-archive.json")); !os.IsNotExist(err) {
		t.Fatal("unexpected archive write", err)
	}
}

func TestPreferenceMirrorHTTPS(t *testing.T) {
	src, dst := syncStore(t), syncStore(t)
	sourceSuite, destSuite := "dev.3arc.shiori.test."+rand.Text(), "dev.3arc.shiori.test."+rand.Text()
	old := macDefaultsSuite
	macDefaultsSuite = sourceSuite
	t.Cleanup(func() { macDefaultsSuite = old })
	put := func(s *state.Store, file, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(s.Root(), "local", file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(file string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dst.Root(), "local", file))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const config = `{"autoApprove":{"patterns":["private"]},"opencodeGo":{"apiKey":"private"},"daemon":{"enabled":true}}`
	put(src, "config.json", config)
	put(dst, "config.json", `{"defaultPermissionModes":{"codex":"plan"}}`)
	put(src, "auto-archive.json", `{"keep":7,"hours":25}`)
	put(dst, "auto-archive.json", `{"keep":2,"hours":12}`)
	if runtime.GOOS == "darwin" {
		for _, suite := range []string{sourceSuite, destSuite} {
			t.Cleanup(func() {
				if err := exec.Command("/usr/bin/defaults", "delete", suite).Run(); err != nil {
					t.Error(err)
				}
			})
		}
		if _, err := macDefaults(t.Context(), sourceSuite, "write", preferences{
			"fontSize": []byte("16"), "fontFamily": []byte(`"Menlo"`), "uiLanguage": []byte(`"japanese"`), "sessionShortcutPrefix": []byte(`"B"`), "notifyPermission": []byte("false"), "hiddenProviders": []byte(`["pi"]`), "hiddenQuotaTools": []byte(`["agy"]`), "themeMode": []byte(`"fixed"`),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := macDefaults(t.Context(), destSuite, "write", preferences{"fontSize": []byte("12"), "hiddenProviders": []byte(`["codex"]`)}); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command("/usr/bin/defaults", "write", destSuite, "fontFamily", "-string", "private-unavailable").Run(); err != nil {
			t.Fatal(err)
		}
		theme := `{"mode":"automatic","dark":"import-private","light":"dayfox","fixed":"nightfox","imports":[],"favorites":["private"],"recent":[]}`
		if err := exec.Command("/usr/bin/defaults", "write", destSuite, "themePreferences", "-data", hex.EncodeToString([]byte(theme))).Run(); err != nil {
			t.Fatal(err)
		}
	}
	_, target := pairSyncPeer(t, dst, src, "desk")
	syncSession(t, src, "fixture")
	var received []byte
	pull := func(want uint64, warning string) {
		t.Helper()
		received = nil
		var issue string
		manager := remote.StartSync(t.Context(), dst, func(err error) { issue = err.Error() }, func(ctx context.Context, s *state.Store, data []byte, a bool) error {
			received = data
			return mirrorPreferences(ctx, s, data, a, destSuite)
		})
		defer manager.Close()
		st, err := manager.Pull(t.Context(), "desk", target.DeviceID)
		if err != nil || st.LastError != "" || st.Imported != want || issue != warning {
			t.Fatalf("history=%+v err=%v warning=%q", st, err, issue)
		}
	}
	const policy = "settings-sync.json"
	pull(2, "")
	if received != nil {
		t.Fatal("enabled by default")
	}
	put(dst, policy, fmt.Sprintf(`{"source":"desk","deviceId":%q}`, target.DeviceID))
	pull(0, "Peer denied settings sync")
	put(src, policy, fmt.Sprintf(`{"shareWith":[%q],"autoArchive":true}`, target.DeviceID))
	pull(0, "")
	if len(received) == 0 || strings.Contains(string(received), "private") || strings.Contains(string(received), "hiddenProviders") || get("auto-archive.json") != `{"keep":2,"hours":12}` {
		t.Fatal("unexpected snapshot or archive write", string(received))
	}
	if runtime.GOOS == "darwin" {
		local, err := macDefaults(t.Context(), destSuite, "inspect", nil)
		if err != nil || string(local["fontSize"]) != "16" || string(local["notifyPermission"]) != "false" || string(local["uiLanguage"]) != `"japanese"` || string(local["hiddenQuotaTools"]) != `["agy"]` || string(local["fontFamily"]) != "null" || !strings.Contains(string(local["themePreferences"]), "import-private") {
			t.Fatal(local, err)
		}
		saved, err := macDefaults(t.Context(), destSuite, "check", nil)
		if err != nil || string(saved["hiddenProviders"]) != `["codex"]` {
			t.Fatal("changed providers", err)
		}
		if _, err := macDefaults(t.Context(), destSuite, "write", preferences{"dark": []byte(`"nightfox"`)}); err != nil {
			t.Fatal(err)
		}
	}
	put(dst, policy, fmt.Sprintf(`{"source":"desk","deviceId":%q,"autoArchive":true}`, target.DeviceID))
	pull(0, "")
	if get("auto-archive.json") != `{"hours":25,"keep":7}` || get("config.json") != `{"defaultPermissionModes":{"codex":"plan"}}` {
		t.Fatal("unexpected destination")
	}
	if runtime.GOOS == "darwin" {
		local, err := macDefaults(t.Context(), destSuite, "inspect", nil)
		theme := string(local["themePreferences"])
		if err != nil || !strings.Contains(theme, "fixed") || !strings.Contains(theme, "private") {
			t.Fatal("theme metadata", err)
		}
		saved, err := inspectMac(t.Context(), destSuite)
		if err != nil || string(saved["themeMode"]) != `"fixed"` {
			t.Fatal("theme not applied", err)
		}
	}
	put(src, "auto-archive.json", `{"keep":4,"hours":10}`)
	pull(0, "")
	if get("auto-archive.json") != `{"hours":10,"keep":4}` {
		t.Fatal("edit did not propagate")
	}
	put(dst, "auto-archive.json", `{"keep":4,"hours":10,"private":1}`)
	pull(0, "Cannot apply peer preferences")
	if !strings.Contains(get("auto-archive.json"), "private") {
		t.Fatal("extended file overwritten")
	}
	put(dst, policy, fmt.Sprintf(`{"source":"desk","deviceId":%q,"autoArchive":null}`, target.DeviceID))
	pull(0, "Invalid local settings sync policy")
	if received != nil {
		t.Fatal("invalid policy accepted")
	}
}

func TestMirrorPreservesLocalMacSelections(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS defaults")
	}
	suite := "dev.3arc.shiori.test." + rand.Text()
	t.Cleanup(func() {
		if err := exec.Command("/usr/bin/defaults", "delete", suite).Run(); err != nil {
			t.Error(err)
		}
	})
	ctx := t.Context()
	write := func(key, kind, value string) {
		t.Helper()
		if err := exec.Command("/usr/bin/defaults", "write", suite, key, kind, value).Run(); err != nil {
			t.Fatal(err)
		}
	}
	write("themePreferences", "-data", "fffe80")
	local, err := inspectMac(ctx, suite)
	if _, present := local["themeMode"]; err != nil || !present || local["themeMode"] != nil {
		t.Fatalf("invalid theme treated as missing: %v %v", local, err)
	}
	data := []byte(`{"macOS":{"fontSize":14,"themeMode":"fixed","dark":"nightfox","light":"dayfox","fixed":"nightfox"}}`)
	if err := mirrorPreferences(ctx, syncStore(t), data, false, suite); err != nil {
		t.Fatal(err)
	}
	saved, err := macDefaults(ctx, suite, "inspect", nil)
	if err != nil || string(saved["fontSize"]) != "14" || string(saved["themePreferences"]) != "null" {
		t.Fatal(saved, err)
	}

	// Inject local edits between the two defaults processes.
	if err := exec.Command("/usr/bin/defaults", "delete", suite, "themePreferences").Run(); err != nil {
		t.Fatal(err)
	}
	before, err := inspectMac(ctx, suite)
	if err != nil {
		t.Fatal(err)
	}
	write("fontFamily", "-string", "local-private")
	write("themePreferences", "-data", hex.EncodeToString([]byte(`{"mode":"automatic","dark":"import-local","light":"dayfox","fixed":"nightfox","imports":[],"recent":[],"favorites":[]}`)))
	changes := preferences{"fontFamily": []byte(`""`), "dark": []byte(`"nightfox"`), "fontSize": []byte("15")}
	if _, err := runMacDefaults(ctx, suite, "mirror", changes, before); err != nil {
		t.Fatal(err)
	}
	saved, err = macDefaults(ctx, suite, "inspect", nil)
	if err != nil || string(saved["fontSize"]) != "15" || string(saved["fontFamily"]) != "null" || !strings.Contains(string(saved["themePreferences"]), "import-local") {
		t.Fatal(saved, err)
	}

	// A newly created empty object has no selection keys to compare.
	write("themePreferences", "-data", hex.EncodeToString([]byte(`{}`)))
	if _, err := runMacDefaults(ctx, suite, "mirror", changes, before); err != nil {
		t.Fatal(err)
	}
	saved, err = macDefaults(ctx, suite, "inspect", nil)
	if err != nil || string(saved["themePreferences"]) != `"{}"` {
		t.Fatal(saved, err)
	}

	// The selected IDs can stay unchanged while a local collection becomes invalid.
	theme := `{"mode":"automatic","dark":"nightfox","light":"dayfox","fixed":"nightfox","imports":{},"recent":[],"favorites":[]}`
	write("themePreferences", "-data", hex.EncodeToString([]byte(theme)))
	expected := preferences{"themeMode": []byte(`"automatic"`), "dark": []byte(`"nightfox"`), "light": []byte(`"dayfox"`), "fixed": []byte(`"nightfox"`)}
	if _, err := runMacDefaults(ctx, suite, "mirror", preferences{"dark": []byte(`"dayfox"`)}, expected); err != nil {
		t.Fatal(err)
	}
	saved, err = macDefaults(ctx, suite, "inspect", nil)
	var actual string
	if err != nil || json.Unmarshal(saved["themePreferences"], &actual) != nil || actual != theme {
		t.Fatal(saved, err)
	}
}
