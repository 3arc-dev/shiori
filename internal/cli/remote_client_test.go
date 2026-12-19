package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/remotetls"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestRemoteClientRunGateway(t *testing.T) {
	targetRoot := t.TempDir()
	clientRoot := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", clientRoot)
	fake := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexec /bin/sleep 20\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CODEX_BIN", fake)
	store, err := state.Open(targetRoot)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.SaveProject("", domain.Project{Name: "demo", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ui, err := app.NewUI(context.Background(), store, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	serverCLI := &commandLine{store: store}
	local := serverCLI.uiMethods(ui, func(error) {})
	methods := serverCLI.remoteMutationMethods(ui, local)
	methods["projects.list"] = local["projects.list"]
	methods["app.status"] = local["app.status"]
	methods["threads.getMobile"] = func(ctx context.Context, p json.RawMessage) (any, *socketapi.Error) {
		r, e := local["threads.get"](ctx, p)
		if e != nil {
			return nil, e
		}
		m, err := makeMobileDetails(r.(threadDetails))
		return m, rpcError(err)
	}
	devices, err := remote.OpenDevices(filepath.Join(targetRoot, "local/devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	gateway := &remote.Gateway{Devices: devices, Methods: methods}
	code, err := gateway.NewCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := remotetls.EnsureBundle(remotetls.Options{Dir: filepath.Join(targetRoot, "tls"), IPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(gateway)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{bundle.TLSCert}}
	server.StartTLS()
	defer server.Close()
	offer := "shiori-pair://v1?" + (url.Values{"url": {server.URL}, "pin": {bundle.CASPKIPin}, "code": {code}}).Encode()
	var out, stderr bytes.Buffer
	run := func(in string, args ...string) error {
		return Run(context.Background(), args, strings.NewReader(in), &out, &stderr)
	}
	if err = run(offer, "remote", "targets", "pair", "target"); err != nil {
		t.Fatal(err)
	}
	target, err := remote.LoadTarget(clientRoot, "target")
	if err != nil {
		t.Fatal(err)
	}
	if err = run("", "remote", "projects", "--target", "target"); err != nil {
		t.Fatal(err)
	}
	if err = run("", "remote", "run", "--target", "target", "--project", project.Name, "--permission-mode", "sandbox_workspace_write", "hello"); err != nil {
		t.Fatalf("run: %v; output %s", err, stderr.String())
	}
	if !strings.Contains(out.String(), store.MachineID()) || !strings.Contains(stderr.String(), "project: demo") {
		t.Fatalf("output: %s / %s", out.String(), stderr.String())
	}
	if strings.Contains(out.String(), target.Token) || strings.Contains(stderr.String(), target.Token) || strings.Contains(out.String(), code) || strings.Contains(stderr.String(), code) {
		t.Fatal("credentials appeared in output")
	}
}

type failRemoteWriter struct{ writes, failAt int }

func (w *failRemoteWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		return 0, errors.New("output unavailable")
	}
	return len(p), nil
}

func TestRemoteClientOutputAndApprovalFailures(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	devices, err := remote.OpenDevices(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, err := devices.PairCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	device, token, err := devices.Exchange(code, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	const machineID = "machine-123"
	const threadID = "thread-123"
	var sends, answers atomic.Int32
	methods := socketapi.Methods{
		"app.status": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
			return map[string]string{"machineId": machineID}, nil
		},
		"projects.list": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
			return []domain.Project{{ID: "project-123", Name: "demo"}}, nil
		},
		"threads.createDraft": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
			return mutationResult{ID: threadID, DraftGeneration: 1}, nil
		},
		"threads.send": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
			sends.Add(1)
			return mutationResult{ID: threadID}, nil
		},
		"threads.getMobile": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
			return map[string]any{"id": threadID, "turns": []any{map[string]string{"id": "turn-123"}}}, nil
		},
		"threads.answerPermission": func(_ context.Context, raw json.RawMessage) (any, *socketapi.Error) {
			var params struct {
				ID        string `json:"id"`
				TurnID    string `json:"turnId"`
				RequestID string `json:"requestId"`
				OptionID  string `json:"optionId"`
			}
			if json.Unmarshal(raw, &params) != nil || params.ID != threadID || params.TurnID != "turn-123" || params.RequestID != "request-123" || params.OptionID != "allow" {
				return nil, &socketapi.Error{Code: "invalid_params", Message: "unexpected approval"}
			}
			answers.Add(1)
			return mutationResult{ID: threadID}, nil
		},
	}
	gateway := &remote.Gateway{Devices: devices, Methods: methods}
	bundle, err := remotetls.EnsureBundle(remotetls.Options{Dir: filepath.Join(t.TempDir(), "tls"), IPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			http.Error(w, "read error", 500)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &req)
		if req.Method == "threads.answerPermission" {
			gateway.ServeHTTP(httptest.NewRecorder(), r)
			conn, _, hijackErr := w.(http.Hijacker).Hijack()
			if hijackErr == nil {
				_ = conn.Close()
			}
			return
		}
		gateway.ServeHTTP(w, r)
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{bundle.TLSCert}}
	server.StartTLS()
	defer server.Close()
	if err = remote.SaveTarget(root, remote.Target{Name: "target", URL: server.URL, Pin: bundle.CASPKIPin, DeviceID: device.ID, Token: token}); err != nil {
		t.Fatal(err)
	}
	args := []string{"remote", "run", "--target", "target", "--project", "demo", "hello"}
	err = Run(context.Background(), args, strings.NewReader(""), io.Discard, &failRemoteWriter{failAt: 2})
	if err == nil || !strings.Contains(err.Error(), threadID) || sends.Load() != 0 {
		t.Fatalf("thread display failure: %v; sends=%d", err, sends.Load())
	}
	err = Run(context.Background(), args, strings.NewReader(""), &failRemoteWriter{failAt: 1}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), machineID) || !strings.Contains(err.Error(), threadID) || sends.Load() != 1 {
		t.Fatalf("result display failure: %v; sends=%d", err, sends.Load())
	}
	err = Run(context.Background(), []string{"remote", "answer", "--target", "target", threadID, "request-123", "allow"}, strings.NewReader(""), io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "reply lost") || !strings.Contains(err.Error(), "inspect session "+threadID) || answers.Load() != 1 {
		t.Fatalf("lost approval response: %v; answers=%d", err, answers.Load())
	}
}
