package remote

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/wire"
)

type Target struct {
	MachinePrefix string `json:"machinePrefix,omitempty"`
	MachineName   string `json:"machineName,omitempty"`
	Version       int    `json:"version"`
	MachineID     string `json:"machineId"`
	// Scope records the approved scope. Only the receiver knows the current grant.
	Scope    wire.Scope `json:"scope"`
	Name     string     `json:"name"`
	URL      string     `json:"url"`
	Pin      string     `json:"pin"`
	DeviceID string     `json:"deviceId"`
	Token    string     `json:"token,omitempty"`
}

var targetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

func targetPath(root, name string) (string, error) {
	if !targetName.MatchString(name) {
		return "", errors.New("invalid target name")
	}
	return filepath.Join(root, "local", "targets", name+".json"), nil
}

var ErrUnknownTarget = errors.New("unknown target")

func (t Target) valid() bool {
	return t.Version == 2 && domain.ValidMachineID(t.MachineID) && t.Scope.Covers(wire.ReadOnly) &&
		validToken(t.Token) && validToken(t.Pin) && validToken(t.DeviceID) && t.Token != t.DeviceID && validURL(t.URL)
}

// Old targets have no explicit grant. Serialize removal on the old inode so
// concurrent callers cannot erase a replacement installed under the same name.
func removeTargetFile(path string, old *Target) error {
	f, err := os.Open(path)
	if old != nil && old.Version == 0 && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	var current Target
	if old != nil && (json.NewDecoder(f).Decode(&current) != nil || current != *old) {
		return domain.ErrConflict
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	named, err := os.Lstat(path)
	if old != nil && old.Version == 0 && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(info, named) {
		return domain.ErrConflict
	}
	return os.Remove(path)
}

func LoadTarget(root, name string) (Target, error) {
	return loadTarget(root, name, true)
}
func loadTarget(root, name string, discardLegacy bool) (Target, error) {
	p, e := targetPath(root, name)
	if e != nil {
		return Target{}, e
	}
	b, e := os.ReadFile(p)
	if errors.Is(e, os.ErrNotExist) {
		return Target{}, fmt.Errorf("%w %q; pair it first", ErrUnknownTarget, name)
	}
	if e != nil {
		return Target{}, e
	}
	var t Target
	if json.Unmarshal(b, &t) != nil || t.Name != name {
		return Target{}, errors.New("invalid target record")
	}
	if t.Version == 0 && t.MachineID == "" && t.Scope == "" && validToken(t.Token) && validToken(t.DeviceID) && validToken(t.Pin) && validURL(t.URL) {
		if !discardLegacy {
			return Target{}, ErrUnknownTarget
		}
		if err := removeTargetFile(p, &t); err != nil {
			return Target{}, err
		}
		return Target{}, fmt.Errorf("%w %q; pair it again", ErrUnknownTarget, name)
	}
	if !t.valid() {
		return Target{}, errors.New("invalid target record")
	}
	return t, nil
}
func SaveTarget(root string, t Target) error {
	if !t.valid() {
		return errors.New("invalid target record")
	}
	p, e := targetPath(root, t.Name)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(p), ".target-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer func() {
		f.Close()
	}()
	if e = json.NewEncoder(f).Encode(t); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	return os.Link(f.Name(), p)
}
func RemoveTarget(root, name string) error {
	p, e := targetPath(root, name)
	if e != nil {
		return e
	}
	return removeTargetFile(p, nil)
}
func ListTargets(root string) ([]Target, error) {
	return listTargets(root, true)
}

// DisplayTargets skips obsolete registrations without migrating them.
func DisplayTargets(root string) ([]Target, error) { return listTargets(root, false) }

func listTargets(root string, discardLegacy bool) ([]Target, error) {
	entries, e := os.ReadDir(filepath.Join(root, "local", "targets"))
	if errors.Is(e, os.ErrNotExist) {
		return []Target{}, nil
	}
	if e != nil {
		return nil, e
	}
	result := []Target{}
	for _, v := range entries {
		if v.IsDir() || !strings.HasSuffix(v.Name(), ".json") {
			continue
		}
		t, e := loadTarget(root, strings.TrimSuffix(v.Name(), ".json"), discardLegacy)
		if errors.Is(e, ErrUnknownTarget) {
			continue
		}
		if e != nil {
			return nil, e
		}
		t.Token = ""
		result = append(result, t)
	}
	return result, nil
}
func validToken(s string) bool {
	b, e := base64.RawURLEncoding.DecodeString(s)
	return e == nil && len(b) == 32 && base64.RawURLEncoding.EncodeToString(b) == s
}
func validURL(s string) bool {
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return true
}
func ParseOffer(s string) (Target, string, error) {
	if len(s) > 2048 {
		return Target{}, "", errors.New("invalid pairing URI")
	}
	u, e := url.Parse(strings.TrimSpace(s))
	if e != nil || u.Scheme != "shiori-pair" || u.Host != "v1" || u.User != nil || u.Path != "" || u.Fragment != "" {
		return Target{}, "", errors.New("invalid pairing URI")
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil || len(q) != 3 || len(q["url"]) != 1 || len(q["pin"]) != 1 || len(q["code"]) != 1 || !validURL(q.Get("url")) || !validToken(q.Get("pin")) || !validToken(q.Get("code")) {
		return Target{}, "", errors.New("invalid pairing URI")
	}
	return Target{URL: q.Get("url"), Pin: q.Get("pin")}, q.Get("code"), nil
}
func NewClient(t Target) *Client {
	u, _ := url.Parse(t.URL)
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) < 2 {
			return errors.New("missing pinned CA")
		}
		ca := cs.PeerCertificates[len(cs.PeerCertificates)-1]
		pin := sha256.Sum256(ca.RawSubjectPublicKeyInfo)
		if base64.RawURLEncoding.EncodeToString(pin[:]) != t.Pin {
			return errors.New("CA pin mismatch")
		}
		roots := x509.NewCertPool()
		roots.AddCert(ca)
		intermediates := x509.NewCertPool()
		for _, cert := range cs.PeerCertificates[1 : len(cs.PeerCertificates)-1] {
			intermediates.AddCert(cert)
		}
		_, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{DNSName: u.Hostname(), Roots: roots, Intermediates: intermediates})
		return err
	}}
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg, ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{target: t, http: httpClient, client: connect.NewClient(connecthttp.NewTransport(httpClient, t.URL, connecthttp.WithReadMaxBytes(rpcResponseLimit), connecthttp.WithSendMaxBytes(socketapi.RequestLimit)))}
}

type Client struct {
	syncedName   string
	syncedPrefix string
	target       Target
	http         *http.Client
	client       *connect.Client
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

func (c *Client) Pair(ctx context.Context, code, name string) (Target, error) {
	if !ValidDeviceName(name) {
		return Target{}, errDeviceName
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var reply struct {
		MachinePrefix string
		MachineName   string     `json:"machineName"`
		MachineID     string     `json:"machineId"`
		Scope         wire.Scope `json:"scope"`
		DeviceID      string     `json:"deviceId"`
		Token         string     `json:"token"`
	}
	if err := socketapi.Call(ctx, c.client, "devices.pair", map[string]string{"code": code, "name": name}, &reply); err != nil {
		return Target{}, err
	}
	if !validToken(reply.Token) || !validToken(reply.DeviceID) || reply.DeviceID == reply.Token || !reply.Scope.Covers(wire.ReadOnly) || !domain.ValidMachineID(reply.MachineID) {
		return Target{}, errors.New("invalid pairing response")
	}
	t := c.target
	t.Version = 2
	t.MachineID = reply.MachineID
	if reply.MachinePrefix != "" && !domain.ValidMachinePrefix(reply.MachinePrefix) {
		return Target{}, errors.New("Invalid machine prefix")
	}
	t.MachinePrefix = strings.ToLower(reply.MachinePrefix)
	if ValidDeviceName(reply.MachineName) {
		t.MachineName = reply.MachineName
	}
	t.Scope = reply.Scope
	t.Name = name
	t.DeviceID = reply.DeviceID
	t.Token = reply.Token
	return t, nil
}

func (c *Client) authorized(ctx context.Context) context.Context {
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+c.target.Token)
	info.RequestHeader().Set("Shiori-Machine-Id", c.target.MachineID)
	return ctx
}

func (c *Client) RPC(ctx context.Context, method string, params, out any) error {
	route := wire.ByName(method)
	if route == nil || route.Listeners&wire.HTTPS == 0 || route.Minimum == wire.PairCode {
		return errors.New("gateway method forbidden")
	}
	if method == "threads.enqueue" {
		// ProtoJSON maps null to absence. The remote queue rejects the key
		// altogether, including a null or an empty list.
		data, err := json.Marshal(params)
		var input struct {
			Attachments json.RawMessage `json:"attachments"`
		}
		if err != nil || json.Unmarshal(data, &input) != nil || input.Attachments != nil {
			return &socketapi.Error{Code: "invalid_params", Message: "Remote queue messages cannot carry attachments"}
		}
		params = json.RawMessage(data)
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	err := socketapi.Call(c.authorized(ctx), c.client, method, params, out)
	var failure *socketapi.Error
	if errors.As(err, &failure) {
		return fmt.Errorf("gateway %s: %w", failure.Code, err)
	}
	return err
}

func (c *Client) Watch(ctx context.Context, notify func(string, uint64)) error {
	return socketapi.Watch(c.authorized(ctx), c.client, notify)
}
