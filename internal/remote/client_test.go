package remote

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/remotetls"
	"github.com/3arc-dev/shiori/internal/socketapi"
)

func TestClientGateway(t *testing.T) {
	root := t.TempDir()
	devices, err := OpenDevices(filepath.Join(root, "devices"))
	if err != nil {
		t.Fatal(err)
	}
	var sends atomic.Int32
	gateway := &Gateway{Devices: devices, Methods: socketapi.Methods{"projects.list": func(context.Context, json.RawMessage) (any, *socketapi.Error) {
		return []map[string]string{{"name": "project"}}, nil
	}, "threads.send": func(context.Context, json.RawMessage) (any, *socketapi.Error) { sends.Add(1); return struct{}{}, nil }}}
	bundle, err := remotetls.EnsureBundle(remotetls.Options{Dir: filepath.Join(root, "tls"), IPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}})
	if err != nil {
		t.Fatal(err)
	}
	var drop atomic.Bool
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if drop.Load() && strings.HasSuffix(r.URL.Path, "/Send") {
			gateway.ServeHTTP(httptest.NewRecorder(), r)
			h, _, e := w.(http.Hijacker).Hijack()
			if e == nil {
				h.Close()
			}
			return
		}
		gateway.ServeHTTP(w, r)
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{bundle.TLSCert}}
	server.StartTLS()
	defer server.Close()
	code, err := gateway.NewCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	offer := Target{URL: server.URL, Pin: bundle.CASPKIPin}
	wrong := offer
	wrong.Pin = strings.Repeat("A", 43)
	if _, err = NewClient(wrong).Pair(context.Background(), code, "test"); err == nil || !strings.Contains(err.Error(), "pin mismatch") {
		t.Fatalf("pin mismatch: %v", err)
	}
	target, err := NewClient(offer).Pair(context.Background(), code, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err = SaveTarget(root, target); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "local/targets/test.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("file permissions: %v %v", info, err)
	}
	info, err = os.Stat(filepath.Join(root, "local/targets"))
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("dir permissions: %v %v", info, err)
	}
	listed, err := ListTargets(root)
	if err != nil || len(listed) != 1 || listed[0].Token != "" {
		t.Fatalf("list: %+v %v", listed, err)
	}
	client := NewClient(target)
	var projects []map[string]any
	if err = client.RPC(context.Background(), "projects.list", struct{}{}, &projects); err != nil || len(projects) != 1 {
		t.Fatalf("projects: %v %v", projects, err)
	}
	drop.Store(true)
	var result struct{}
	if err = client.RPC(context.Background(), "threads.send", struct{}{}, &result); err == nil {
		t.Fatal("expected lost response")
	}
	if sends.Load() != 1 {
		t.Fatalf("send count %d", sends.Load())
	}
	drop.Store(false)
	if err = devices.Revoke(target.DeviceID); err != nil {
		t.Fatal(err)
	}
	if err = client.RPC(context.Background(), "projects.list", struct{}{}, &projects); err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("revocation: %v", err)
	}
	server.Close()
	if err = client.RPC(context.Background(), "projects.list", struct{}{}, &projects); err == nil {
		t.Fatal("expected offline error")
	}
}
