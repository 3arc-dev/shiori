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
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/wire"
)

type Target struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Pin      string `json:"pin"`
	DeviceID string `json:"deviceId"`
	Token    string `json:"token,omitempty"`
}

var targetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

func targetPath(root, name string) (string, error) {
	if !targetName.MatchString(name) {
		return "", errors.New("invalid target name")
	}
	return filepath.Join(root, "local", "targets", name+".json"), nil
}
func LoadTarget(root, name string) (Target, error) {
	p, e := targetPath(root, name)
	if e != nil {
		return Target{}, e
	}
	b, e := os.ReadFile(p)
	if errors.Is(e, os.ErrNotExist) {
		return Target{}, fmt.Errorf("unknown target %q; pair it first", name)
	}
	if e != nil {
		return Target{}, e
	}
	var t Target
	if json.Unmarshal(b, &t) != nil || t.Name != name || !validToken(t.Token) || !validToken(t.Pin) || t.DeviceID == "" || !validURL(t.URL) {
		return Target{}, errors.New("invalid target record")
	}
	return t, nil
}
func SaveTarget(root string, t Target) error {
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
	return os.Remove(p)
}
func ListTargets(root string) ([]Target, error) {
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
		t, e := LoadTarget(root, strings.TrimSuffix(v.Name(), ".json"))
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
	target Target
	http   *http.Client
	client *connect.Client
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

func (c *Client) Pair(ctx context.Context, code, name string) (Target, error) {
	ctx, cancel := context.WithTimeout(ctx, 11*time.Minute)
	defer cancel()
	var reply struct {
		DeviceID string `json:"deviceId"`
		Token    string `json:"token"`
	}
	if err := socketapi.Call(ctx, c.client, "devices.pair", map[string]string{"code": code, "name": name}, &reply); err != nil {
		return Target{}, err
	}
	if !validToken(reply.Token) || !validToken(reply.DeviceID) {
		return Target{}, errors.New("invalid pairing response")
	}
	t := c.target
	t.Name = name
	t.DeviceID = reply.DeviceID
	t.Token = reply.Token
	return t, nil
}

func (c *Client) authorized(ctx context.Context) context.Context {
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+c.target.Token)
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
