package cli

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/state"
)

func TestDaemonSocketBoundariesAndCommittedNotifications(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-daemon-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("SHIORI_STATE_DIR", root)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, []string{"daemon"}, nil, io.Discard, io.Discard) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("daemon did not stop")
		}
	}()
	var ui net.Conn
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		ui, err = net.Dial("unix", filepath.Join(root, "local/run/ui.sock"))
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	diagnostics, err := os.ReadFile(filepath.Join(root, "local/daemon.log"))
	if err != nil || !strings.Contains(string(diagnostics), "Created a new state directory") {
		t.Fatalf("daemon diagnostic was not persisted with stderr discarded: %q, %v", diagnostics, err)
	}
	call := func(c net.Conn, method string, params any) map[string]json.RawMessage {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"v": 1, "id": 1, "method": method, "params": params})
		_ = c.SetDeadline(time.Now().Add(4 * time.Second))
		if err := binary.Write(c, binary.BigEndian, uint32(len(b))); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write(b); err != nil {
			t.Fatal(err)
		}
		var n uint32
		if err := binary.Read(c, binary.BigEndian, &n); err != nil {
			t.Fatal(err)
		}
		body := make([]byte, n)
		if _, err := io.ReadFull(c, body); err != nil {
			t.Fatal(err)
		}
		var result map[string]json.RawMessage
		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	read, err := net.Dial("unix", filepath.Join(root, "local/run/shiori.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	denied := call(read, "threads.createDraft", map[string]any{})
	if !json.Valid(denied["error"]) || string(denied["error"]) == "null" {
		t.Fatalf("read socket accepted mutation: %s", denied)
	}
	for _, method := range []string{"remoteProjects.get", "remoteProjects.set"} {
		if reply := call(read, method, map[string]any{}); !json.Valid(reply["error"]) || string(reply["error"]) == "null" {
			t.Fatalf("read socket accepted %s: %s", method, reply)
		}
	}
	if reply := call(ui, "remoteProjects.get", map[string]any{}); reply["error"] != nil {
		t.Fatalf("UI socket get: %s", reply)
	}
	result := call(ui, "threads.createDraft", map[string]any{"cwd": root, "draft": map[string]any{"provider": "pi", "prompt": "first"}})
	var draft mutationResult
	if err := json.Unmarshal(result["result"], &draft); err != nil || draft.ID == "" {
		t.Fatalf("create: %s %v", result, err)
	}
	wait := call(ui, "ui.waitChanges", map[string]any{"generation": 0})
	var change struct {
		Generation uint64 `json:"generation"`
	}
	if err := json.Unmarshal(wait["result"], &change); err != nil || change.Generation == 0 {
		t.Fatalf("committed write not signalled: %s %v", wait, err)
	}
	params := map[string]any{"id": draft.ID, "expectedDraftGeneration": draft.DraftGeneration, "draft": map[string]any{"provider": "pi", "prompt": "second"}}
	if reply := call(ui, "threads.saveDraft", params); reply["error"] != nil {
		t.Fatalf("save: %s", reply)
	}
	listed := call(ui, "threads.list", nil)
	var summaries []struct {
		ID              string          `json:"id"`
		DraftGeneration uint64          `json:"draftGeneration"`
		HasDraft        bool            `json:"hasDraft"`
		Draft           json.RawMessage `json:"draft"`
	}
	if err := json.Unmarshal(listed["result"], &summaries); err != nil || len(summaries) != 1 || summaries[0].DraftGeneration <= draft.DraftGeneration || !summaries[0].HasDraft || len(summaries[0].Draft) != 0 {
		t.Fatalf("list draft metadata: %s, %v", listed["result"], err)
	}
	if reply := call(ui, "threads.saveDraft", params); !json.Valid(reply["error"]) {
		t.Fatalf("stale save accepted: %s", reply)
	}
	if reply := call(ui, "threads.stop", map[string]any{"id": draft.ID}); !json.Valid(reply["error"]) {
		t.Fatalf("stop without turn accepted: %s", reply)
	}
}

func TestDaemonStderrRotatesPrivateLog(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), "local", "daemon.log")
	const limit = 1 << 20
	if err := os.WriteFile(path, []byte(strings.Repeat("x", limit)), 0600); err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	writer := &daemonStderr{store: store, out: &stderr}
	const message = "turnId=t1: could not finalize the turn\n"
	if _, err := io.WriteString(writer, message); err != nil || stderr.String() != message {
		t.Fatalf("stderr = %q, err = %v", stderr.String(), err)
	}
	previous, err := os.Stat(path + ".1")
	if err != nil || previous.Size() != limit || previous.Mode().Perm() != 0600 {
		t.Fatalf("previous log = %v, err = %v", previous, err)
	}
	current, err := os.Stat(path)
	if err != nil || current.Mode().Perm() != 0600 {
		t.Fatalf("current log = %v, err = %v", current, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	timestamp, logMessage, _ := strings.Cut(string(data), " ")
	if _, err := time.Parse(time.RFC3339Nano, timestamp); err != nil || !strings.Contains(logMessage, strings.TrimSpace(message)) {
		t.Fatalf("current log = %q, err = %v", data, err)
	}
}

func TestDaemonPlistPinsEnvironmentAndEscapesValues(t *testing.T) {
	data := daemonPlist("/tmp/a&b/shiori", "/tmp/home", map[string]string{"PATH": "/bin:/tmp/a&b", "SHIORI_STATE_DIR": "/tmp/state"})
	var node any
	if err := xml.Unmarshal(data, &node); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"/tmp/a&amp;b/shiori", "/bin:/tmp/a&amp;b", "<key>SuccessfulExit</key><false/>", "<key>ExitTimeOut</key><integer>20</integer>", "<key>SHIORI_STATE_DIR</key>", "<string>" + daemonLabel + "</string>"} {
		if !strings.Contains(string(data), value) {
			t.Errorf("missing %s in plist", value)
		}
	}
	if daemonLabel != "dev.3arc.shiori.daemon" || strings.Contains(string(data), "com.u1tnk") {
		t.Fatalf("plist label = %s\n%s", daemonLabel, data)
	}
}

func TestInstalledDaemonLabelPrefersCurrentPlist(t *testing.T) {
	dir := t.TempDir()
	check := func(want string) {
		t.Helper()
		if got := installedDaemonLabel(dir); got != want {
			t.Fatalf("selected %q, want %q", got, want)
		}
	}
	check(daemonLabel)
	for _, label := range []string{legacyDaemonLabel, daemonLabel} {
		if err := os.WriteFile(filepath.Join(dir, label+".plist"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		check(label)
	}
}

func TestDaemonProcessEnvOmitsProviderSecrets(t *testing.T) {
	const secret = "cursor-test-token"
	env := daemonProcessEnv("/tmp/home", "/tmp/state", "/usr/bin", func(key string) (string, bool) {
		switch key {
		case "XAI_API_KEY", "GROK_BUILD_API_KEY", "CURSOR_API_KEY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY":
			return secret, true
		case "SHIORI_GROK_BIN":
			return "/usr/local/bin/grok", true
		case "SHIORI_CURSOR_BIN":
			return "/usr/local/bin/agent", true
		case "GROK_HOME":
			return "/tmp/grok-home", true
		default:
			return "", false
		}
	})
	for _, secretKey := range []string{"XAI_API_KEY", "GROK_BUILD_API_KEY", "CURSOR_API_KEY"} {
		if _, ok := env[secretKey]; ok {
			t.Fatalf("LaunchAgent environment copied %s", secretKey)
		}
	}
	if env["SHIORI_GROK_BIN"] != "/usr/local/bin/grok" || env["SHIORI_CURSOR_BIN"] != "/usr/local/bin/agent" || env["GROK_HOME"] != "/tmp/grok-home" || env["PATH"] != "/usr/bin" {
		t.Fatalf("expected non-secret paths to be copied: %#v", env)
	}
	plist := string(daemonPlist("/bin/shiori", "/tmp/home", env))
	if strings.Contains(plist, "XAI_API_KEY") || strings.Contains(plist, "GROK_BUILD_API_KEY") || strings.Contains(plist, "CURSOR_API_KEY") || strings.Contains(plist, secret) || strings.Contains(plist, "ANTHROPIC_API_KEY") {
		t.Fatal("provider secret reached the LaunchAgent plist")
	}
}

func TestRemoveLegacyLaunchAgentsKeepsCurrentLabel(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		legacyLaunchAgentPrefix + ".daemon.plist",
		legacyLaunchAgentPrefix + ".phase0.probe.plist",
		daemonLabel + ".plist",
		"com.example.other.plist",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("plist"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var booted []string
	err := removePrefixedLaunchAgents(dir, "gui/1", legacyLaunchAgentPrefix, func(service string) bool {
		return strings.HasSuffix(service, legacyLaunchAgentPrefix+".daemon")
	}, func(service string) error {
		booted = append(booted, service)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(booted) != 1 || booted[0] != "gui/1/"+legacyLaunchAgentPrefix+".daemon" {
		t.Fatalf("bootout = %v", booted)
	}
	for _, name := range []string{legacyLaunchAgentPrefix + ".daemon.plist", legacyLaunchAgentPrefix + ".phase0.probe.plist"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s still present: %v", name, err)
		}
	}
	for _, name := range []string{daemonLabel + ".plist", "com.example.other.plist"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, legacyLaunchAgentPrefix+".daemon.plist"), []byte("plist"), 0600); err != nil {
		t.Fatal(err)
	}
	err = removePrefixedLaunchAgents(dir, "gui/1", legacyLaunchAgentPrefix, func(string) bool { return true }, func(string) error {
		return os.ErrPermission
	})
	if err == nil {
		t.Fatal("bootout failure was ignored")
	}
	if _, err := os.Stat(filepath.Join(dir, legacyLaunchAgentPrefix+".daemon.plist")); err != nil {
		t.Fatalf("plist removed after bootout failure: %v", err)
	}
}
