package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
)

func TestProviderDiagnosticsRPCAndHTTP(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'codex test-version\\n'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	for _, key := range []string{"SHIORI_CODEX_BIN", "SHIORI_PI_BIN", "SHIORI_AGY_BIN", "SHIORI_CLAUDE_BIN", "SHIORI_GROK_BIN", "SHIORI_CURSOR_BIN"} {
		t.Setenv(key, "")
	}
	t.Setenv("SHIORI_AGY_BIN", filepath.Join(dir, "missing-agy"))
	c := &commandLine{daemonMode: true}
	handler := c.uiMethods(nil, func(error) {})["providers.diagnostics"]
	if handler == nil {
		t.Fatal("missing providers.diagnostics RPC")
	}
	result, rpcErr := handler(context.Background(), json.RawMessage(`{}`))
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"source":"daemon"`, `"provider":"codex"`, `"path":` + strconvQuote(bin), `codex test-version`} {
		if !bytes.Contains(encoded, []byte(want)) {
			t.Fatalf("RPC result %s lacks %s", encoded, want)
		}
	}
	if _, rpcErr := handler(context.Background(), json.RawMessage(`{"extra":true}`)); rpcErr == nil || rpcErr.Code != "invalid_params" {
		t.Fatalf("invalid params: %+v", rpcErr)
	}

	devices, err := remote.OpenDevices(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, err := devices.PairCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := devices.Exchange(code, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	gateway := remote.Gateway{Devices: devices, Methods: socketapi.Methods{"providers.diagnostics": handler}}
	request := func(auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/rpc", strings.NewReader(`{"v":1,"id":1,"method":"providers.diagnostics","params":{}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, req)
		return w
	}
	if got := request(""); got.Code != 401 {
		t.Fatalf("unauthenticated HTTP status: %d", got.Code)
	}
	got := request("Bearer " + token)
	if got.Code != 200 || !strings.Contains(got.Body.String(), "codex test-version") || !strings.Contains(got.Body.String(), `"source":"daemon"`) {
		t.Fatalf("HTTP status=%d body=%s", got.Code, got.Body.String())
	}
}

func strconvQuote(s string) string { data, _ := json.Marshal(s); return string(data) }
