package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/3arc-dev/shiori/internal/remotetls"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestRejectDifferentUID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	// Use a different expected UID so the test needs no second user or privileges.
	listener := verifiedListener{l, os.Getuid() + 1}
	accepted := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			conn.Close()
		}
		accepted <- err
	}()
	client, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("expected closed socket, got %v", err)
	}
	l.Close()
	if err := <-accepted; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("unexpected Accept result: %v", err)
	}
}

func TestHTTPS(t *testing.T) {
	bundle, err := remotetls.EnsureBundle(remotetls.Options{Dir: filepath.Join(t.TempDir(), "tls"), IPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}})
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(httpsHandler())
	s.TLS = bundle.TLSConfig()
	s.EnableHTTP2 = true
	s.StartTLS()
	defer s.Close()

	roots := x509.NewCertPool()
	roots.AddCert(bundle.CACert)
	mismatch := errors.New("CA pin mismatch")
	redirect := errors.New("redirect denied")
	client := func(pin string) *connect.Client {
		cfg := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13, VerifyConnection: func(cs tls.ConnectionState) error {
			chain := cs.VerifiedChains[0]
			sum := sha256.Sum256(chain[len(chain)-1].RawSubjectPublicKeyInfo)
			if base64.RawURLEncoding.EncodeToString(sum[:]) != pin {
				return mismatch
			}
			return nil
		}}
		hc := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg, ForceAttemptHTTP2: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return redirect }}
		t.Cleanup(hc.CloseIdleConnections)
		return connect.NewClient(connecthttp.NewTransport(hc, s.URL))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	auth := func(ctx context.Context) context.Context {
		ctx, info := connect.NewClientContext(ctx)
		info.RequestHeader().Set("Authorization", "Bearer probe-only")
		return ctx
	}
	rpc := client(bundle.CASPKIPin)
	input := wrapperspb.String("go")
	unary := func(c *connect.Client, name string) error {
		var output wrapperspb.StringValue
		err := c.CallUnary(auth(ctx), connect.Spec{Procedure: service + name, StreamType: connect.StreamTypeUnary}, input, &output)
		if err == nil && output.Value != input.Value {
			t.Fatal("unexpected " + name + " output")
		}
		return err
	}
	if err := unary(rpc, "Echo"); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"SetTitle", "AddProject", "Notify", "Unknown"} {
		if err := unary(rpc, method); connect.CodeOf(err) != connect.CodeUnimplemented {
			t.Fatalf("%s should be unregistered on HTTPS, got %v", method, err)
		}
	}
	if err := unary(client("wrong"), "Echo"); !errors.Is(err, mismatch) {
		t.Fatalf("expected pin failure, got %v", err)
	}
	if err := unary(rpc, "Redirect"); !errors.Is(err, redirect) {
		t.Fatalf("expected redirect failure, got %v", err)
	}
	watchCtx, stop := context.WithCancel(ctx)
	defer stop()
	stream, err := rpc.CallServerStream(auth(watchCtx), connect.Spec{Procedure: service + "Watch", StreamType: connect.StreamTypeServer}, input)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var msg wrapperspb.StringValue
	if err := stream.Receive(&msg); err != nil || msg.Value != input.Value {
		t.Fatalf("Watch returned %q, %v", msg.Value, err)
	}
	stop()
	if err := unary(rpc, "Canceled"); err != nil {
		t.Fatal(err)
	}
}
