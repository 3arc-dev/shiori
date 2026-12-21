// Package remotetls manages the local CA, leaf server certificate, and
// gateway bind validation for shiori's direct TLS 1.3 remote gateway.
package remotetls

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	caValidFor    = 10 * 365 * 24 * time.Hour
	leafValidFor  = 365 * 24 * time.Hour
	leafRenewLead = 30 * 24 * time.Hour
	clockSkewPad  = 5 * time.Minute
)

var (
	tailscaleV4Prefix = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleV6Prefix = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

// Options controls certificate generation and renewal.
type Options struct {
	Dir      string
	IPs      []netip.Addr
	DNSNames []string
	Now      func() time.Time
}

// Bundle holds the loaded local CA and leaf TLS keypair ready for serving.
type Bundle struct {
	CACert      *x509.Certificate
	LeafCert    *x509.Certificate
	TLSCert     tls.Certificate
	CASPKIPin   string // base64url(SHA-256(CACert.RawSubjectPublicKeyInfo))
	LeafRenewed bool
	CACreated   bool
}

// TLSConfig returns a TLS 1.3-only server configuration sending [leaf, ca].
func (b *Bundle) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{b.TLSCert},
	}
}

// LiveBundle keeps the serving certificate in memory while it is renewed.
type LiveBundle struct {
	opts Options
	pin  string
	cert atomic.Pointer[tls.Certificate]
	mu   sync.Mutex
}

// NewLiveBundle loads the initial certificate and fixes the CA pin for its lifetime.
func NewLiveBundle(opts Options) (*LiveBundle, error) {
	b, err := EnsureBundle(opts)
	if err != nil {
		return nil, err
	}
	opts.IPs = slices.Clone(opts.IPs)
	opts.DNSNames = slices.Clone(opts.DNSNames)
	live := &LiveBundle{opts: opts, pin: b.CASPKIPin}
	live.cert.Store(&b.TLSCert)
	return live, nil
}

// CASPKIPin returns the CA pin established when the live bundle was created.
func (b *LiveBundle) CASPKIPin() string { return b.pin }

// TLSConfig returns a TLS 1.3 server configuration backed by the current leaf.
func (b *LiveBundle) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return b.cert.Load(), nil
		},
	}
}

// Refresh checks for renewal. A failure leaves the current certificate in use.
func (b *LiveBundle) Refresh() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	next, err := EnsureBundle(b.opts)
	if err != nil {
		return err
	}
	if next.CASPKIPin != b.pin {
		return errors.New("The CA public key pin has changed since startup")
	}
	b.cert.Store(&next.TLSCert)
	return nil
}

// Run checks for renewal hourly until ctx is canceled. report is called for
// each failed check when non-nil; a later check will retry.
func (b *LiveBundle) Run(ctx context.Context, report func(error)) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := b.Refresh(); err != nil && report != nil {
				report(err)
			}
		}
	}
}

// IsTailscaleIP reports whether ip falls in Tailscale's CGNAT IPv4 or ULA IPv6 range.
func IsTailscaleIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	if ip.Is4() {
		return tailscaleV4Prefix.Contains(ip)
	}
	return tailscaleV6Prefix.Contains(ip)
}

// DetectTailscaleIPs returns all Tailscale IPs currently assigned to UP non-loopback interfaces.
func DetectTailscaleIPs() ([]netip.Addr, error) {
	return detectGatewayIPs(false)
}

func gatewayIP(ip netip.Addr, allowLAN bool) bool {
	return IsTailscaleIP(ip) || (allowLAN && ip.Is4() && ip.IsPrivate())
}

func detectGatewayIPs(allowLAN bool) ([]netip.Addr, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("Could not list network interfaces: %w", err)
	}
	var ips []netip.Addr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range addrs {
			var ip net.IP
			switch v := raw.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			addr, ok := netip.AddrFromSlice(ip)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if gatewayIP(addr, allowLAN) && !slices.Contains(ips, addr) {
				ips = append(ips, addr)
			}
		}
	}
	slices.SortFunc(ips, func(a, b netip.Addr) int {
		if a.Is4() != b.Is4() {
			if a.Is4() {
				return -1
			}
			return 1
		}
		return a.Compare(b)
	})
	return ips, nil
}

// ValidateGatewayBindAddr ensures addr is a permitted IP:port assigned to this host.
func ValidateGatewayBindAddr(addr string, allowLAN bool) (netip.AddrPort, error) {
	localIPs, err := detectGatewayIPs(allowLAN)
	if err != nil {
		return netip.AddrPort{}, err
	}
	return validateGatewayBindAddrWith(addr, localIPs, allowLAN)
}

func validateGatewayBindAddrWith(addr string, localIPs []netip.Addr, allowLAN bool) (netip.AddrPort, error) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("Specify the listen address as <IP>:<port>: %w", err)
	}
	ip := ap.Addr().Unmap()
	if ap.Port() == 0 {
		return netip.AddrPort{}, errors.New("Port 0 is not allowed")
	}
	if !gatewayIP(ip, allowLAN) {
		return netip.AddrPort{}, fmt.Errorf("Cannot bind to %s: use Tailscale or explicitly enable LAN for private IPv4", ip)
	}
	if !slices.Contains(localIPs, ip) {
		return netip.AddrPort{}, fmt.Errorf("No active interface on this device has the specified IP: %s", ip)
	}
	return netip.AddrPortFrom(ip, ap.Port()), nil
}

// EnsureBundle loads or creates the local CA and leaf server certificate under opts.Dir.
func EnsureBundle(opts Options) (*Bundle, error) {
	if opts.Dir == "" {
		return nil, errors.New("No certificate directory specified")
	}
	if len(opts.IPs) == 0 && len(opts.DNSNames) == 0 {
		return nil, errors.New("The certificate SAN must include at least one IP address or DNS name")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	if err := ensureOwnedDir(opts.Dir); err != nil {
		return nil, err
	}

	caKeyPath := filepath.Join(opts.Dir, "ca.key")
	caCertPath := filepath.Join(opts.Dir, "ca.crt")
	leafKeyPath := filepath.Join(opts.Dir, "server.key")
	leafCertPath := filepath.Join(opts.Dir, "server.crt")

	caKey, caCert, caCreated, err := loadOrCreateCA(caKeyPath, caCertPath, now)
	if err != nil {
		return nil, err
	}

	reqIPs := normalizeIPs(opts.IPs)
	reqDNS := normalizeDNS(opts.DNSNames)

	leafKey, leafCert, leafRenewed, err := loadOrCreateLeaf(leafKeyPath, leafCertPath, caKey, caCert, reqIPs, reqDNS, now)
	if err != nil {
		return nil, err
	}

	tlsCert := tls.Certificate{
		Certificate: [][]byte{leafCert.Raw, caCert.Raw},
		PrivateKey:  leafKey,
		Leaf:        leafCert,
	}

	return &Bundle{
		CACert:      caCert,
		LeafCert:    leafCert,
		TLSCert:     tlsCert,
		CASPKIPin:   sha256Pin(caCert.RawSubjectPublicKeyInfo),
		LeafRenewed: leafRenewed,
		CACreated:   caCreated,
	}, nil
}

func sha256Pin(der []byte) string {
	sum := sha256.Sum256(der)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func normalizeIPs(in []netip.Addr) []netip.Addr {
	var out []netip.Addr
	for _, a := range in {
		if !a.IsValid() {
			continue
		}
		u := a.Unmap()
		if !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b netip.Addr) int { return a.Compare(b) })
	return out
}

func normalizeDNS(in []string) []string {
	var out []string
	for _, s := range in {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

func ensureOwnedDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("Invalid certificate directory: %s", dir)
	}
	if !owned(info, 0700) {
		return fmt.Errorf("The certificate directory must be owned by the current user and have mode 0700: %s", dir)
	}
	return nil
}

func owned(info os.FileInfo, mode os.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid() && info.Mode().Perm() == mode
}

func readOwnedFile(path string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || !owned(info, 0600) {
		return nil, false, fmt.Errorf("Invalid certificate file type, owner, or permissions: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func writeOwnedFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func loadOrCreateCA(keyPath, certPath string, now time.Time) (*ecdsa.PrivateKey, *x509.Certificate, bool, error) {
	keyPEM, keyExists, err := readOwnedFile(keyPath)
	if err != nil {
		return nil, nil, false, err
	}
	certPEM, certExists, err := readOwnedFile(certPath)
	if err != nil {
		return nil, nil, false, err
	}
	if keyExists && certExists {
		key, err := parseECKeyPEM(keyPEM)
		if err != nil {
			return nil, nil, false, fmt.Errorf("Could not read the CA private key: %w", err)
		}
		cert, err := parseCertPEM(certPEM)
		if err != nil {
			return nil, nil, false, fmt.Errorf("Could not read the CA certificate: %w", err)
		}
		if !cert.IsCA || now.After(cert.NotAfter) {
			return nil, nil, false, errors.New("The existing CA certificate is invalid or has expired")
		}
		if !key.PublicKey.Equal(cert.PublicKey) {
			return nil, nil, false, errors.New("The CA private key does not match the certificate")
		}
		return key, cert, false, nil
	}
	if keyExists != certExists {
		return nil, nil, false, errors.New("Either the CA private key or its certificate is missing")
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, false, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, false, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "shiori-local-ca",
			Organization: []string{"shiori"},
		},
		NotBefore:             now.Add(-clockSkewPad),
		NotAfter:              now.Add(caValidFor),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, false, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, false, err
	}
	keyData, err := encodeECKeyPEM(key)
	if err != nil {
		return nil, nil, false, err
	}
	certData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := writeOwnedFile(keyPath, keyData); err != nil {
		return nil, nil, false, err
	}
	if err := writeOwnedFile(certPath, certData); err != nil {
		return nil, nil, false, err
	}
	return key, cert, true, nil
}

func loadOrCreateLeaf(
	keyPath, certPath string,
	caKey *ecdsa.PrivateKey,
	caCert *x509.Certificate,
	reqIPs []netip.Addr,
	reqDNS []string,
	now time.Time,
) (*ecdsa.PrivateKey, *x509.Certificate, bool, error) {
	keyPEM, keyExists, err := readOwnedFile(keyPath)
	if err != nil {
		return nil, nil, false, err
	}
	certPEM, certExists, err := readOwnedFile(certPath)
	if err != nil {
		return nil, nil, false, err
	}
	if keyExists && certExists {
		key, keyErr := parseECKeyPEM(keyPEM)
		cert, certErr := parseCertPEM(certPEM)
		if keyErr == nil && certErr == nil && leafValid(key, cert, caCert, reqIPs, reqDNS, now) {
			return key, cert, false, nil
		}
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, false, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, false, err
	}
	var netIPs []net.IP
	for _, a := range reqIPs {
		netIPs = append(netIPs, net.IP(a.AsSlice()))
	}
	cn := "shiori-remote"
	if len(reqDNS) > 0 {
		cn = reqDNS[0]
	} else if len(reqIPs) > 0 {
		cn = reqIPs[0].String()
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   cn,
			Organization: []string{"shiori"},
		},
		NotBefore:             now.Add(-clockSkewPad),
		NotAfter:              now.Add(leafValidFor),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		IPAddresses:           netIPs,
		DNSNames:              reqDNS,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		return nil, nil, false, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, false, err
	}
	keyData, err := encodeECKeyPEM(key)
	if err != nil {
		return nil, nil, false, err
	}
	certData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := writeOwnedFile(keyPath, keyData); err != nil {
		return nil, nil, false, err
	}
	if err := writeOwnedFile(certPath, certData); err != nil {
		return nil, nil, false, err
	}
	return key, cert, true, nil
}

func leafValid(
	key *ecdsa.PrivateKey,
	cert *x509.Certificate,
	caCert *x509.Certificate,
	reqIPs []netip.Addr,
	reqDNS []string,
	now time.Time,
) bool {
	if cert.IsCA || !key.PublicKey.Equal(cert.PublicKey) {
		return false
	}
	if now.Before(cert.NotBefore) || !cert.NotAfter.After(now.Add(leafRenewLead)) {
		return false
	}
	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	if _, err := cert.Verify(x509.VerifyOptions{
		Roots:       roots,
		CurrentTime: now,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return false
	}
	var certIPs []netip.Addr
	for _, raw := range cert.IPAddresses {
		if a, ok := netip.AddrFromSlice(raw); ok {
			certIPs = append(certIPs, a.Unmap())
		}
	}
	for _, want := range reqIPs {
		if !slices.Contains(certIPs, want) {
			return false
		}
	}
	for _, want := range reqDNS {
		if !slices.Contains(cert.DNSNames, want) {
			return false
		}
	}
	return true
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, err
	}
	if n.Sign() == 0 {
		n.SetInt64(1)
	}
	return n, nil
}

func encodeECKeyPEM(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

func parseECKeyPEM(data []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("No PEM block found")
	}
	raw, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := raw.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("Expected an ECDSA private key")
	}
	return key, nil
}

func parseCertPEM(data []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("No certificate PEM block found")
	}
	return x509.ParseCertificate(block.Bytes)
}
