package remotetls

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateTailscaleBindAddr(t *testing.T) {
	// Use the lower bounds of the Tailscale ranges as assigned fixtures.
	ts4 := netip.MustParseAddr("100.64.0.0")
	ts6 := netip.MustParseAddr("fd7a:115c:a1e0::")
	local := []netip.Addr{ts4, ts6}

	valid := []string{
		"100.64.0.0:4318",
		"[fd7a:115c:a1e0::]:4318",
	}
	for _, addr := range valid {
		got, err := validateGatewayBindAddrWith(addr, local, false)
		if err != nil {
			t.Fatalf("expected %s to succeed, got %v", addr, err)
		}
		if got.Port() != 4318 {
			t.Fatalf("expected port 4318, got %d", got.Port())
		}
	}

	invalid := []string{
		"0.0.0.0:4318",
		"[::]:4318",
		"127.0.0.1:4318",
		"[::1]:4318",
		"192.168.0.0:4318",     // Private LAN range.
		"100.127.255.255:4318", // Upper bound of the Tailscale IPv4 range, not assigned locally.
		"100.64.0.0:0",         // port 0
		":4318",                // missing host
		"not-an-address",       // invalid
	}
	for _, addr := range invalid {
		if _, err := validateGatewayBindAddrWith(addr, local, false); err == nil {
			t.Fatalf("expected %s to be rejected", addr)
		}
	}
}

func TestGatewayLANRequiresOptInAndAssignedPrivateIPv4(t *testing.T) {
	for _, host := range []string{"10.0.0.0", "172.16.0.0", "192.168.0.0", "172.15.255.255", "172.32.0.0", "192.0.2.1", "169.254.0.0", "fc00::", "fe80::", "0.0.0.0", "127.0.0.1"} {
		ip := netip.MustParseAddr(host)
		addr := netip.AddrPortFrom(ip, 4318).String()
		local := []netip.Addr{ip}
		if _, err := validateGatewayBindAddrWith(addr, local, false); err == nil {
			t.Errorf("accepted %s without opt-in", host)
		}
		if _, err := validateGatewayBindAddrWith(addr, nil, true); err == nil {
			t.Errorf("accepted unassigned %s", host)
		}
		want := host == "10.0.0.0" || host == "172.16.0.0" || host == "192.168.0.0"
		if _, err := validateGatewayBindAddrWith(addr, local, true); (err == nil) != want {
			t.Errorf("LAN bind %s: %v", host, err)
		}
	}
}

func TestEnsureBundleLifecycleAndRenewal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "remote")
	baseTime := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	ip := netip.MustParseAddr("192.0.2.1")

	b1, err := EnsureBundle(Options{
		Dir:      dir,
		IPs:      []netip.Addr{ip},
		DNSNames: []string{"shiori.example.invalid"},
		Now:      func() time.Time { return baseTime },
	})
	if err != nil {
		t.Fatalf("EnsureBundle initial: %v", err)
	}
	if !b1.CACreated || !b1.LeafRenewed {
		t.Fatalf("expected CACreated=true LeafRenewed=true, got %+v", b1)
	}
	if len(b1.TLSCert.Certificate) != 2 {
		t.Fatalf("expected [leaf, ca] chain length 2, got %d", len(b1.TLSCert.Certificate))
	}

	// Permissions must be 0700 dir and 0600 files.
	dirInfo, err := os.Lstat(dir)
	if err != nil || dirInfo.Mode().Perm() != 0700 {
		t.Fatalf("expected 0700 dir, got %v err=%v", dirInfo.Mode().Perm(), err)
	}
	for _, name := range []string{"ca.key", "ca.crt", "server.key", "server.crt"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("expected 0600 for %s, got %v err=%v", name, info.Mode().Perm(), err)
		}
	}

	// Reload within valid window reuses both CA and leaf.
	b2, err := EnsureBundle(Options{
		Dir:      dir,
		IPs:      []netip.Addr{ip},
		DNSNames: []string{"shiori.example.invalid"},
		Now:      func() time.Time { return baseTime.Add(100 * 24 * time.Hour) },
	})
	if err != nil {
		t.Fatalf("EnsureBundle reload: %v", err)
	}
	if b2.CACreated || b2.LeafRenewed {
		t.Fatalf("expected reuse, got CACreated=%v LeafRenewed=%v", b2.CACreated, b2.LeafRenewed)
	}
	if b2.CASPKIPin != b1.CASPKIPin {
		t.Fatalf("CA pin changed on reload")
	}

	// Within 30 days of leaf expiry: leaf renews while CA pin stays identical.
	b3, err := EnsureBundle(Options{
		Dir:      dir,
		IPs:      []netip.Addr{ip},
		DNSNames: []string{"shiori.example.invalid"},
		Now:      func() time.Time { return baseTime.Add(340 * 24 * time.Hour) },
	})
	if err != nil {
		t.Fatalf("EnsureBundle renew: %v", err)
	}
	if b3.CACreated || !b3.LeafRenewed {
		t.Fatalf("expected leaf renewal only, got CACreated=%v LeafRenewed=%v", b3.CACreated, b3.LeafRenewed)
	}
	if b3.CASPKIPin != b1.CASPKIPin {
		t.Fatalf("CA pin changed on leaf renewal")
	}
	if b3.LeafCert.SerialNumber.Cmp(b1.LeafCert.SerialNumber) == 0 {
		t.Fatalf("expected new leaf serial number on renewal")
	}

	// Loose permissions on key file must be rejected.
	if err := os.Chmod(filepath.Join(dir, "ca.key"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureBundle(Options{
		Dir: dir,
		IPs: []netip.Addr{ip},
		Now: func() time.Time { return baseTime },
	}); err == nil {
		t.Fatalf("expected loose ca.key permission to be rejected")
	}
}

func TestLiveBundleRenewalAndPin(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "remote")
	base := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	var seconds atomic.Int64
	seconds.Store(base.Unix())
	opts := Options{Dir: dir, IPs: []netip.Addr{netip.MustParseAddr("192.0.2.1")}, Now: func() time.Time {
		return time.Unix(seconds.Load(), 0)
	}}
	live, err := NewLiveBundle(opts)
	if err != nil {
		t.Fatal(err)
	}
	config := live.TLSConfig()
	if config.MinVersion != tls.VersionTLS13 {
		t.Fatal("TLS 1.3 required")
	}
	initial, _ := config.GetCertificate(nil)
	pin := live.CASPKIPin()

	// Exercise reads while Refresh replaces the certificate under the race detector.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 1000 {
				cert, err := config.GetCertificate(nil)
				if err != nil || cert == nil || len(cert.Certificate) != 2 {
					t.Error("missing certificate chain")
					return
				}
			}
		}()
	}
	seconds.Store(base.Add(340 * 24 * time.Hour).Unix())
	if err := live.Refresh(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	renewed, _ := config.GetCertificate(nil)
	if renewed.Leaf.SerialNumber.Cmp(initial.Leaf.SerialNumber) == 0 {
		t.Fatal("leaf was not renewed")
	}
	ca, err := x509.ParseCertificate(renewed.Certificate[1])
	if err != nil || sha256Pin(ca.RawSubjectPublicKeyInfo) != pin {
		t.Fatal("renewal changed CA pin")
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	serverConn, clientConn := net.Pipe()
	server := tls.Server(serverConn, config)
	client := tls.Client(clientConn, &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: opts.IPs[0].String(), Time: opts.Now})
	serverResult := make(chan error, 1)
	go func() { serverResult <- server.Handshake() }()
	if err := client.Handshake(); err != nil {
		t.Fatal(err)
	}
	if err := <-serverResult; err != nil {
		t.Fatal(err)
	}
	if client.ConnectionState().PeerCertificates[0].SerialNumber.Cmp(renewed.Leaf.SerialNumber) != 0 {
		t.Fatal("handshake served the old leaf")
	}
	_ = serverConn.Close()
	_ = clientConn.Close()

	// A temporary read error must preserve the leaf and allow a later retry.
	keyPath := filepath.Join(dir, "ca.key")
	if err := os.Chmod(keyPath, 0644); err != nil {
		t.Fatal(err)
	}
	if err := live.Refresh(); err == nil {
		t.Fatal("expected permission error")
	}
	if got, _ := config.GetCertificate(nil); got != renewed {
		t.Fatal("certificate changed after failure")
	}
	if err := os.Chmod(keyPath, 0600); err != nil {
		t.Fatal(err)
	}

	// Replace the CA with another valid CA and restore it after rejection.
	other := filepath.Join(t.TempDir(), "other")
	otherOpts := opts
	otherOpts.Dir = other
	if _, err := EnsureBundle(otherOpts); err != nil {
		t.Fatal(err)
	}
	originals := make(map[string][]byte)
	for _, name := range []string{"ca.key", "ca.crt"} {
		path := filepath.Join(dir, name)
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		originals[path] = original
		replacement, err := os.ReadFile(filepath.Join(other, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, replacement, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := live.Refresh(); err == nil {
		t.Fatal("expected changed CA pin to be rejected")
	}
	if got, _ := config.GetCertificate(nil); got != renewed {
		t.Fatal("certificate changed after CA replacement")
	}
	for path, original := range originals {
		if err := os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := live.Refresh(); err != nil {
		t.Fatalf("retry: %v", err)
	}
	got, _ := config.GetCertificate(nil)
	retryCA, err := x509.ParseCertificate(got.Certificate[1])
	if err != nil || sha256Pin(retryCA.RawSubjectPublicKeyInfo) != pin || got.Leaf.CheckSignatureFrom(retryCA) != nil {
		t.Fatal("retry failed to preserve pin")
	}
}

type pipeListener struct {
	ch     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{ch: make(chan net.Conn, 4), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 4318}
}

func (l *pipeListener) dial() (net.Conn, error) {
	c1, c2 := net.Pipe()
	select {
	case l.ch <- c2:
		return c1, nil
	case <-l.closed:
		_ = c1.Close()
		_ = c2.Close()
		return nil, net.ErrClosed
	}
}

func TestTLS13HandshakeAndImpostorRejection(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.1")
	legit, err := EnsureBundle(Options{
		Dir: filepath.Join(t.TempDir(), "legit"),
		IPs: []netip.Addr{ip},
	})
	if err != nil {
		t.Fatalf("legit bundle: %v", err)
	}
	impostor, err := EnsureBundle(Options{
		Dir: filepath.Join(t.TempDir(), "impostor"),
		IPs: []netip.Addr{ip},
	})
	if err != nil {
		t.Fatalf("impostor bundle: %v", err)
	}

	var legitHits, impostorHits atomic.Int32
	startServer := func(b *Bundle, hits *atomic.Int32) *pipeListener {
		ln := newPipeListener()
		srv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Cache-Control", "no-store")
				_, _ = io.WriteString(w, `{"ok":true}`)
			}),
		}
		go func() { _ = srv.Serve(tls.NewListener(ln, b.TLSConfig())) }()
		t.Cleanup(func() { _ = srv.Close() })
		return ln
	}

	legitLn := startServer(legit, &legitHits)
	impostorLn := startServer(impostor, &impostorHits)

	roots := x509.NewCertPool()
	roots.AddCert(legit.CACert)
	newClient := func(ln *pipeListener) *http.Client {
		return &http.Client{
			Transport: &http.Transport{
				DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
					return ln.dial()
				},
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS13,
					RootCAs:    roots,
					ServerName: ip.String(),
				},
			},
		}
	}

	req, _ := http.NewRequest(http.MethodGet, "https://192.0.2.1:4318/health", nil)
	req.Header.Set("Authorization", "Bearer secret-test-token")
	resp, err := newClient(legitLn).Do(req)
	if err != nil {
		t.Fatalf("legit request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.TLS == nil || resp.TLS.Version != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3, got %v", resp.TLS)
	}
	if len(resp.TLS.PeerCertificates) != 2 || sha256Pin(resp.TLS.PeerCertificates[1].RawSubjectPublicKeyInfo) != legit.CASPKIPin {
		t.Fatalf("expected [leaf, ca] peer chain with matching CA pin")
	}
	if legitHits.Load() != 1 {
		t.Fatalf("expected 1 legit hit, got %d", legitHits.Load())
	}

	// Impostor server must be rejected during TLS handshake before any HTTP header is sent.
	badReq, _ := http.NewRequest(http.MethodGet, "https://192.0.2.1:4318/health", nil)
	badReq.Header.Set("Authorization", "Bearer secret-test-token")
	if _, err := newClient(impostorLn).Do(badReq); err == nil {
		t.Fatalf("expected impostor server to fail TLS verification")
	}
	if impostorHits.Load() != 0 {
		t.Fatalf("impostor server received %d HTTP requests (Bearer leaked!)", impostorHits.Load())
	}
}
