package remote

import (
	"bytes"
	"compress/gzip"
	"context"

	"crypto/tls"
	"encoding/json"
	"fmt"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHTTPSPairHealthAndLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	d, err := OpenDevices(path)
	if err != nil {
		t.Fatal(err)
	}
	g := &Gateway{Devices: d, Instance: "dummy"}
	server := httptest.NewUnstartedServer(g)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	server.StartTLS()
	defer server.Close()
	client := server.Client()
	request := func(method, path, body, auth, content string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if content != "" {
			req.Header.Set("Content-Type", content)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return 0, nil
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("headers: %v", resp.Header)
		}
		if resp.TLS.Version != tls.VersionTLS13 {
			t.Error("TLS version")
		}
		return resp.StatusCode, b
	}
	if status, _ := request("GET", "/health", "", "", ""); status != 401 {
		t.Fatal(status)
	}
	if status, _ := request("POST", "/rpc", "{}", "", "application/json"); status != 401 {
		t.Fatal(status)
	}
	if status, _ := request("POST", "/pair", "{}", "", "text/plain"); status != 415 {
		t.Fatal(status)
	}
	if status, _ := request("POST", "/pair", strings.Repeat("x", 5000), "", "application/json"); status != 400 {
		t.Fatal(status)
	}
	code, err := g.NewCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"code":%q,"name":"test"}`, code)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var token, id string
	success := 0
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, b := request("POST", "/pair", body, "", "application/json")
			if status == 200 {
				var v struct {
					Token  string `json:"token"`
					Device Device `json:"device"`
				}
				if err := json.Unmarshal(b, &v); err != nil {
					t.Error(err)
				}
				mu.Lock()
				success++
				token = v.Token
				id = v.Device.ID
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if success != 1 {
		t.Fatalf("success=%d", success)
	}
	if status, _ := request("GET", "/health", "", "Bearer "+token, ""); status != 200 {
		t.Fatal(status)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(saved, []byte(token)) || bytes.Contains(saved, []byte(code)) {
		t.Fatal("plaintext saved")
	}
	if d.List()[0].LastSeenAt == nil {
		t.Fatal("missing last seen")
	}
	if err := d.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if status, _ := request("GET", "/health", "", "Bearer "+token, ""); status != 401 {
		t.Fatal(status)
	}
	code, err = g.NewCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	wrong := fmt.Sprintf(`{"code":%q,"name":"test"}`, strings.Repeat("x", 43))
	if status, _ := request("POST", "/pair", wrong, "", "application/json"); status != 401 {
		t.Fatal(status)
	}
	if status, _ := request("POST", "/pair", fmt.Sprintf(`{"code":%q,"name":"test"}`, code), "", "application/json"); status != 429 {
		t.Fatal(status)
	}
	g.mu.Lock()
	g.next = time.Time{}
	g.mu.Unlock()
	if status, _ := request("POST", "/pair", fmt.Sprintf(`{"code":%q,"name":"test"}`, code), "", "application/json"); status != 200 {
		t.Fatal(status)
	}
	code, err = g.NewCode(time.Now().Add(-4 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := request("POST", "/pair", fmt.Sprintf(`{"code":%q,"name":"test"}`, code), "", "application/json"); status != 401 {
		t.Fatal(status)
	}
	if status, _ := request("POST", "/pair", fmt.Sprintf(`{"code":%q,"name":"test"}`, code), "", "application/json"); status != 429 {
		t.Fatal(status)
	}
	code, err = g.NewCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := request("POST", "/pair", fmt.Sprintf(`{"code":%q,"name":"test"}`, code), "", "application/json"); status != 200 {
		t.Fatal(status)
	}
}

func TestRPCReadBoundary(t *testing.T) {
	d, err := OpenDevices(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, _ := d.PairCode(time.Now())
	device, token, err := d.Exchange(code, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 2)
	g := &Gateway{Devices: d, Methods: socketapi.Methods{
		"judgeStatus.get": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
			return map[string]bool{"enabled": true, "available": false}, nil
		},
		"app.status": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
			return map[string]bool{"ok": true}, nil
		},
		"ui.waitChanges": func(ctx context.Context, _ json.RawMessage) (any, *socketapi.Error) {
			started <- struct{}{}
			<-ctx.Done()
			return nil, &socketapi.Error{Code: "cancelled", Message: "cancelled"}
		},
	}}
	for _, name := range []string{"autoApproval.set", "autoApproval.test", "judgeSettings.get", "judgeKey.set", "threads.approvalRecovery", "threads.resolveApprovalOutcome"} {
		g.Methods[name] = func(context.Context, json.RawMessage) (any, *socketapi.Error) { return "should not run", nil }
	}
	request := func(body, auth, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/rpc", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", auth)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w
	}
	good := "Bearer " + token
	for _, tc := range []struct {
		body, auth, origin string
		status             int
		contains           string
	}{
		{`{"v":1,"id":1,"method":"judgeStatus.get","params":{}}`, good, "", 200, `"available":false`},
		{`{"v":1,"id":1,"method":"judgeStatus.get","params":{}}`, "", "", 401, ""},
		{`{"v":1,"id":1,"method":"autoApproval.test","params":{}}`, good, "", 200, `"forbidden"`},
		{`{"v":1,"id":1,"method":"autoApproval.set","params":{}}`, good, "", 200, `"forbidden"`},
		{`{"v":1,"id":1,"method":"judgeSettings.get","params":{}}`, good, "", 200, `"forbidden"`},
		{`{"v":1,"id":1,"method":"judgeKey.set","params":{}}`, good, "", 200, `"forbidden"`},
		{`{"v":1,"id":1,"method":"threads.approvalRecovery","params":{}}`, good, "", 200, `"forbidden"`},
		{`{"v":1,"id":1,"method":"threads.resolveApprovalOutcome","params":{}}`, good, "", 200, `"forbidden"`},
		{`{"v":1,"id":1,"method":"threads.get","params":{}}`, good, "", 200, `"forbidden"`},
		{`{"v":1,"id":1,"method":"app.status","params":{}}`, "", "", 401, ""},
		{`{"v":1,"id":null,"method":"app.status","params":{}}`, good, "", 400, ""},
		{`{"v":1,"id":1,"method":"app.status","params":[]}`, good, "", 400, ""},
		{`{"v":1,"id":1,"method":"app.status","params":{}}`, good, "https://example.org", 403, ""},
		{`{"v":2,"id":1,"method":"app.status","params":{}}`, good, "", 200, `"unsupported_version"`},
	} {
		w := request(tc.body, tc.auth, tc.origin)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.contains) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); request(`{"v":1,"id":1,"method":"ui.waitChanges","params":{}}`, good, "") }()
	<-started
	w := request(`{"v":1,"id":2,"method":"ui.waitChanges","params":{}}`, good, "")
	if !strings.Contains(w.Body.String(), `"capacity"`) {
		t.Fatal(w.Body.String())
	}
	if err := d.Revoke(device.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wait not cancelled")
	}
	if w := request(`{"v":1,"id":1,"method":"app.status","params":{}}`, good, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
}

func TestRPCGzipAndResponseLimit(t *testing.T) {
	d, _ := OpenDevices(filepath.Join(t.TempDir(), "devices.json"))
	code, _ := d.PairCode(time.Now())
	_, token, err := d.Exchange(code, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	g := &Gateway{Devices: d, Methods: socketapi.Methods{"large": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
		return strings.Repeat("a", rpcResponseLimit), nil
	}}}
	req := httptest.NewRequest("POST", "/rpc", strings.NewReader(`{"v":1,"id":"x","method":"large","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal(w.Header())
	}
	z, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(z)
	if err != nil || !bytes.Contains(data, []byte(`"response_too_large"`)) {
		t.Fatalf("%s %v", data, err)
	}
	if acceptsGzip("br, gzip; q=0.000") || !acceptsGzip("GZIP;q=0.5") {
		t.Fatal("invalid gzip negotiation")
	}
}

func TestRevocationDoesNotCancelAcceptedMutation(t *testing.T) {
	root := t.TempDir()
	devices, err := OpenDevices(filepath.Join(root, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, err := devices.PairCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	device, token, err := devices.Exchange(code, "dummy", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	started, finish, done := make(chan struct{}), make(chan struct{}), make(chan int, 1)
	gateway := &Gateway{Devices: devices, Methods: socketapi.Methods{"threads.send": func(ctx context.Context, _ json.RawMessage) (any, *socketapi.Error) {
		close(started)
		<-finish
		if ctx.Err() != nil {
			t.Error("accepted mutation canceled")
		}
		return map[string]string{"id": "thread", "turnId": "turn"}, nil
	}}}
	request := func() int {
		req := httptest.NewRequest("POST", "/rpc", strings.NewReader(`{"v":1,"id":1,"method":"threads.send","params":{}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, req)
		return w.Code
	}
	go func() { done <- request() }()
	<-started
	if err := devices.Revoke(device.ID); err != nil {
		t.Fatal(err)
	}
	if status := request(); status != 401 {
		t.Fatalf("revoked: %d", status)
	}
	close(finish)
	if status := <-done; status != 200 {
		t.Fatalf("accepted: %d", status)
	}
}
