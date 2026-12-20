package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/wire"
)

func testGateway(t *testing.T, methods socketapi.Methods) (*Gateway, *httptest.Server, *Client) {
	t.Helper()
	devices, err := OpenDevices(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	g := &Gateway{Devices: devices, Instance: "test", Methods: methods}
	server := httptest.NewUnstartedServer(g)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	c := &Client{http: server.Client(), client: connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL))}
	t.Cleanup(c.Close)
	return g, server, c
}

func testPair(t *testing.T, g *Gateway, c *Client) {
	t.Helper()
	code, err := g.NewCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c.target, err = c.Pair(t.Context(), code, "Test")
	if err != nil {
		t.Fatal(err)
	}
}

func wantFailure(t *testing.T, err error, reason string) {
	t.Helper()
	var e *socketapi.Error
	if !errors.As(err, &e) || e.Code != reason {
		t.Fatalf("wanted %s, got %v", reason, err)
	}
}

func TestHTTPSPairHealthAndLimits(t *testing.T) {
	g, server, c := testGateway(t, nil)
	request := func(method, path, token, origin string, status int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		if response.StatusCode != status || response.Header.Get("Cache-Control") != "no-store" || response.Header.Get("Access-Control-Allow-Origin") != "" || response.TLS.Version != tls.VersionTLS13 || response.ProtoMajor != 2 {
			t.Fatalf("unexpected %s %s status %d: %q", method, path, response.StatusCode, body)
		}
		if (status == 200) != bytes.Contains(body, []byte("daemonInstanceId")) {
			t.Fatalf("unexpected health details: %s", body)
		}
	}
	request("GET", "/health", "", "", 401)
	for _, path := range []string{"/rpc", "/pair", "/shiori.session.v1.SessionService/Unknown"} {
		request("POST", path, "", "", 404)
	}
	request("GET", wire.ByName("app.status").Procedure, "", "", 405)
	request("POST", wire.ByName("app.status").Procedure, "", "https://example.org", 403)
	if _, err := c.Pair(t.Context(), strings.Repeat("x", 5000), "Test"); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("pair limit: %v", err)
	}
	code, err := g.NewCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan Target, 12)
	for range cap(results) {
		go func() { paired, _ := c.Pair(t.Context(), code, "test"); results <- paired }()
	}
	successes := 0
	var chosen Target
	for range cap(results) {
		if paired := <-results; paired.Token != "" {
			successes++
			chosen = paired
		}
	}
	c.target = chosen
	if successes != 1 {
		t.Fatalf("accepted %d uses of a single code", successes)
	}
	request("GET", "/health", c.target.Token, "", 200)
	saved, err := os.ReadFile(g.Devices.path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(saved, []byte(c.target.Token)) || bytes.Contains(saved, []byte(code)) {
		t.Fatal("plaintext saved")
	}
	list := wire.ByName("remote.devices").Output.New().Interface()
	if err := wire.Encode(g.Devices.List(), list); err != nil {
		t.Fatalf("device list: %v", err)
	}
	for _, attachments := range []any{nil, []any{}} {
		wantFailure(t, c.RPC(t.Context(), "threads.enqueue", map[string]any{"attachments": attachments}, nil), "invalid_params")
	}
	if g.Devices.List()[0].LastSeenAt == nil {
		t.Fatal("missing last seen")
	}
	if err := g.Devices.Revoke(c.target.DeviceID); err != nil {
		t.Fatal(err)
	}
	request("GET", "/health", c.target.Token, "", 401)
	code, _ = g.NewCode(time.Now().Add(-4 * time.Minute))
	_, err = c.Pair(t.Context(), code, "expired")
	wantFailure(t, err, "unauthorized")
	_, err = c.Pair(t.Context(), code, "throttled")
	wantFailure(t, err, "capacity")
	testPair(t, g, c)
}

func TestRPCReadBoundary(t *testing.T) {
	methods := socketapi.Methods{
		"judgeStatus.get": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
			return map[string]bool{"enabled": true, "available": false}, nil
		},
		"ui.waitChanges": func(ctx context.Context, p json.RawMessage) (any, *socketapi.Error) {
			if string(p) == "{}" {
				return map[string]any{"daemonInstanceId": "test", "generation": uint64(0)}, nil
			}
			<-ctx.Done()
			return nil, &socketapi.Error{Code: "cancelled", Message: "cancelled"}
		},
	}
	local := []string{"threads.handoff", "threads.delete", "threads.get", "autoApproval.set", "autoApproval.test", "judgeSettings.get", "judgeKey.set", "threads.approvalRecovery", "threads.resolveApprovalOutcome"}
	for _, name := range local {
		methods[name] = func(context.Context, json.RawMessage) (any, *socketapi.Error) {
			t.Error("local method was invoked over HTTPS")
			return nil, nil
		}
	}
	g, _, c := testGateway(t, methods)
	wantFailure(t, c.RPC(t.Context(), "judgeStatus.get", nil, nil), "unauthorized")
	testPair(t, g, c)
	var result map[string]bool
	if err := c.RPC(t.Context(), "judgeStatus.get", nil, &result); err != nil || !result["enabled"] || len(result) != 2 {
		t.Fatalf("status: %v, %v", result, err)
	}
	for _, name := range local {
		err := socketapi.Call(c.authorized(t.Context()), c.client, name, nil, nil)
		if connect.CodeOf(err) != connect.CodeUnimplemented {
			t.Fatalf("%s: %v", name, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- c.Watch(ctx, func(id string, gen uint64) {
			if id != "test" || gen != 0 {
				t.Errorf("initial change: %q/%d", id, gen)
			}
			started <- struct{}{}
		})
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("failed watch: %v", err)
	case <-ctx.Done():
		t.Fatal("missing initial notice")
	}
	wantFailure(t, c.Watch(ctx, func(string, uint64) {}), "capacity")
	if err := g.Devices.Revoke(c.target.DeviceID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wait not cancelled")
	}
	wantFailure(t, c.RPC(ctx, "judgeStatus.get", nil, nil), "unauthorized")
}

func TestRPCResponseLimitBeforeCompression(t *testing.T) {
	g, _, c := testGateway(t, socketapi.Methods{"app.status": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
		return map[string]string{"version": strings.Repeat("a", rpcResponseLimit)}, nil
	}})
	testPair(t, g, c)
	wantFailure(t, c.RPC(t.Context(), "app.status", nil, nil), "response_too_large")
}

func TestRevocationDoesNotCancelAcceptedMutation(t *testing.T) {
	started, finish, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	g, _, c := testGateway(t, socketapi.Methods{"threads.send": func(ctx context.Context, _ json.RawMessage) (any, *socketapi.Error) {
		close(started)
		<-finish
		if ctx.Err() != nil {
			t.Error("accepted mutation canceled")
		}
		return map[string]string{"id": "thread", "turnId": "turn"}, nil
	}})
	testPair(t, g, c)
	go func() { done <- c.RPC(t.Context(), "threads.send", nil, nil) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("start timed out")
	}
	err := g.Devices.Revoke(c.target.DeviceID)
	if err != nil {
		close(finish)
		t.Fatal(err)
	}
	rejected := c.RPC(t.Context(), "threads.send", nil, nil)
	close(finish)
	wantFailure(t, rejected, "unauthorized")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
