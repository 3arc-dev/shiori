package cli

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/3arc-dev/shiori/internal/socketapi"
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
	read, err := net.Dial("unix", filepath.Join(root, "local/run/shiori.sock"))
	if err != nil {
		t.Fatal(err)
	}
	reader := socketapi.NewClient(read)
	defer reader.Close()
	client := socketapi.NewClient(ui)
	defer client.Close()
	requestCtx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	for _, method := range []string{"threads.createDraft", "executionProjects.get", "executionProjects.set", "remote.devices"} {
		if err := reader.Call(requestCtx, method, nil, nil); err == nil {
			t.Fatalf("read socket accepted %s", method)
		}
	}
	for _, method := range []string{"remoteProjects.get", "remoteProjects.set"} {
		for _, socket := range []*socketapi.Client{reader, client} {
			if err := socket.Call(requestCtx, method, nil, nil); connect.CodeOf(err) != connect.CodeUnimplemented {
				t.Fatalf("retired %s: %v", method, err)
			}
		}
	}
	if err := client.Call(requestCtx, "executionProjects.get", nil, nil); err != nil {
		t.Fatal(err)
	}
	notices := make(chan uint64, 3)
	stopped := make(chan error, 1)
	go func() {
		stopped <- client.Watch(requestCtx, func(instance string, gen uint64) {
			if instance == "" {
				t.Error("missing instance")
			}
			select {
			case notices <- gen:
			case <-requestCtx.Done():
			}
		})
	}()
	next := func() uint64 {
		t.Helper()
		select {
		case gen := <-notices:
			return gen
		case err := <-stopped:
			t.Fatal(err)
		case <-requestCtx.Done():
			t.Fatal(requestCtx.Err())
		}
		return 0
	}
	first := next()
	var draft mutationResult
	if err := client.Call(requestCtx, "threads.createDraft", map[string]any{"cwd": root, "draft": map[string]any{"provider": "pi", "prompt": "first"}}, &draft); err != nil || draft.ID == "" {
		t.Fatalf("create: %+v, %v", draft, err)
	}
	if next() <= first {
		t.Fatal("committed write not signalled")
	}
	params := map[string]any{"id": draft.ID, "expectedDraftGeneration": draft.DraftGeneration, "draft": map[string]any{"provider": "pi", "prompt": "second"}}
	if err := client.Call(requestCtx, "threads.saveDraft", params, nil); err != nil {
		t.Fatal(err)
	}
	var summaries []struct {
		ID              string
		DraftGeneration uint64
		HasDraft        bool
		Draft           json.RawMessage
	}
	if err := client.Call(requestCtx, "threads.list", nil, &summaries); err != nil || len(summaries) != 1 || summaries[0].DraftGeneration <= draft.DraftGeneration || !summaries[0].HasDraft || len(summaries[0].Draft) != 0 {
		t.Fatalf("invalid summaries: %+v %v", summaries, err)
	}
	var failure *socketapi.Error
	if err := client.Call(requestCtx, "threads.saveDraft", params, nil); !errors.As(err, &failure) || failure.Code != "conflict" {
		t.Fatalf("stale save: %v", err)
	}
	if err := client.Call(requestCtx, "threads.stop", map[string]any{"id": draft.ID}, nil); !errors.As(err, &failure) || failure.Code != "invalid_params" {
		t.Fatalf("unguarded stop: %v", err)
	}
	stop()
	<-stopped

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
		case "SHIORI_HISTORY_COMPRESSION":
			return "1", true
		case "SHIORI_GROK_BIN":
			return "/usr/local/bin/grok", true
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
	if env["SHIORI_HISTORY_COMPRESSION"] != "1" || env["SHIORI_GROK_BIN"] != "/usr/local/bin/grok" || env["GROK_HOME"] != "/tmp/grok-home" || env["PATH"] != "/usr/bin" {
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
