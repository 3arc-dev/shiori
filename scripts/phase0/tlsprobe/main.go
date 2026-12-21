// Command tlsprobe is a Phase 0 verification server for direct TLS 1.3 on a Tailscale IP.
package main

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/remotetls"
)

type startupInfo struct {
	Mode      string `json:"mode"`
	Addr      string `json:"addr"`
	URL       string `json:"url"`
	CASPKIPin string `json:"caSpkiPin"`
	Dir       string `json:"dir"`
}

func main() {
	mode := flag.String("mode", "serve", "serve | impostor | detect")
	addr := flag.String("addr", "", "Tailscale IP:port to bind (default: auto-detect IPv4 :4318)")
	port := flag.Int("port", 4318, "Port when --addr is omitted")
	dns := flag.String("dns", "", "Optional MagicDNS hostname to include in leaf SAN")
	dir := flag.String("dir", "", "Certificate directory (default: temp dir)")
	token := flag.String("token", "phase0-dummy-token", "Expected Bearer token for /health")
	flag.Parse()

	if *mode == "detect" {
		ips, err := remotetls.DetectTailscaleIPs()
		if err != nil {
			fatalf("could not detect the Tailscale IP: %v", err)
		}
		out := make([]string, 0, len(ips))
		for _, ip := range ips {
			out = append(out, ip.String())
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"tailscaleIPs": out})
		return
	}

	if *mode != "serve" && *mode != "impostor" {
		fatalf("invalid --mode: %s", *mode)
	}

	bindAddr := *addr
	if bindAddr == "" {
		ips, err := remotetls.DetectTailscaleIPs()
		if err != nil || len(ips) == 0 {
			fatalf("no Tailscale IP address found: %v", err)
		}
		bindAddr = net.JoinHostPort(ips[0].String(), fmt.Sprintf("%d", *port))
	}

	ap, err := remotetls.ValidateGatewayBindAddr(bindAddr, false)
	if err != nil {
		fatalf("invalid bind address: %v", err)
	}

	certDir := *dir
	var cleanupDir string
	if certDir == "" {
		tmp, err := os.MkdirTemp("", "shiori-phase0-tls-*")
		if err != nil {
			fatalf("could not create a temporary directory: %v", err)
		}
		cleanupDir = tmp
		certDir = filepath.Join(tmp, "remote")
	}
	if cleanupDir != "" {
		defer os.RemoveAll(cleanupDir)
	}

	var dnsNames []string
	if strings.TrimSpace(*dns) != "" {
		dnsNames = []string{strings.TrimSpace(*dns)}
	}
	bundle, err := remotetls.EnsureBundle(remotetls.Options{
		Dir:      certDir,
		IPs:      []netip.Addr{ap.Addr()},
		DNSNames: dnsNames,
	})
	if err != nil {
		fatalf("could not prepare the certificate: %v", err)
	}

	var hits atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		auth := r.Header.Get("Authorization")
		want := "Bearer " + *token
		if subtle.ConstantTimeCompare([]byte(auth), []byte(want)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"unauthorized"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":   true,
			"mode": *mode,
		})
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/health", http.StatusFound)
	})

	rawLn, err := net.Listen("tcp", ap.String())
	if err != nil {
		fatalf("listen failed (%s): %v", ap.String(), err)
	}
	tlsLn := tls.NewListener(rawLn, bundle.TLSConfig())
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	host := ap.Addr().String()
	if ap.Addr().Is6() {
		host = "[" + host + "]"
	}
	info := startupInfo{
		Mode:      *mode,
		Addr:      ap.String(),
		URL:       fmt.Sprintf("https://%s:%d", host, ap.Port()),
		CASPKIPin: bundle.CASPKIPin,
		Dir:       certDir,
	}
	_ = json.NewEncoder(os.Stdout).Encode(info)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	err = srv.Serve(tlsLn)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		fatalf("serve failed: %v", err)
	}
	fmt.Fprintf(os.Stderr, "PHASE0_HITS=%d\n", hits.Load())
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
