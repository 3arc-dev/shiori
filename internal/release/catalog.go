// Package release defines the offline publisher and desktop verifier's shared contract.
package release

import (
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const Repository = "3arc-dev/shiori"
const MaxCatalog = 1 << 20
const MaxAsset = 512 << 20
const ToolVersion = 1

// Set together by distribution builds. Empty for a source build.
var Version, Commit string

func Target() string         { return runtime.GOOS + "-" + runtime.GOARCH }
func Digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

var targetPattern = regexp.MustCompile(`^[a-z0-9]{1,16}-[a-z0-9]{1,16}$`)
var tagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})(?:-(alpha|beta|rc)\.([1-9][0-9]{0,8}))?$`)

func ValidTag(tag string) bool { return tagPattern.MatchString(tag) }

// Compare orders validated tags. Finals sort after every preview of the same triple.
func Compare(a, b string) int {
	parts := func(tag string) [5]int {
		m := tagPattern.FindStringSubmatch(tag)
		if m == nil {
			return [5]int{-1}
		}
		var v [5]int
		for i := range v {
			if i == 3 {
				v[i] = slices.Index([]string{"alpha", "beta", "rc", ""}, m[i+1])
			} else {
				v[i], _ = strconv.Atoi(m[i+1])
			}
		}
		return v
	}
	x, y := parts(a), parts(b)
	for i := range x {
		if d := cmp.Compare(x[i], y[i]); d != 0 {
			return d
		}
	}
	return 0
}

type Signature struct {
	KeyID string `json:"keyID"`
	Value []byte `json:"signature"`
}
type Envelope struct {
	Payload    []byte      `json:"payload"`
	Signatures []Signature `json:"signatures"`
}
type Catalog struct {
	Schema    int       `json:"schema"`
	Repo      string    `json:"repository"`
	Sequence  uint64    `json:"sequence"`
	Issued    time.Time `json:"issued"`
	Expires   time.Time `json:"expires"`
	Releases  []Asset   `json:"releases"`
	Withdrawn []string  `json:"withdrawn"`
}
type Asset struct {
	Tag           string   `json:"tag"`
	Commit        string   `json:"commit"`
	Target        string   `json:"target"`
	Size          int64    `json:"size"`
	SHA256        string   `json:"sha256"`
	From          []string `json:"from"`
	Updater       int      `json:"updater"`
	Compatibility string   `json:"compatibility"`
}

func (a Asset) Filename() string {
	ext := ".tar.gz"
	if strings.HasPrefix(a.Target, "darwin-") {
		ext = ".zip"
	}
	return "shiori-" + a.Tag + "-" + a.Target + ext
}

func PublicKey(pin string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.Strict().DecodeString(pin)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid release public key")
	}
	return ed25519.PublicKey(b), nil
}
func Verify(data []byte, sigs []Signature, keys []ed25519.PublicKey) error {
	valid := false
	if len(sigs) > 8 {
		return errors.New("too many signatures")
	}
	for _, s := range sigs {
		if !hexID(s.KeyID, 64) || len(s.Value) != ed25519.SignatureSize {
			return errors.New("malformed signature")
		}
		for _, k := range keys {
			if len(k) == ed25519.PublicKeySize && Digest(k) == s.KeyID && ed25519.Verify(k, data, s.Value) {
				valid = true
			}
		}
	}
	if !valid {
		return errors.New("no trusted release signature")
	}
	return nil
}
func hexID(s string, n int) bool {
	if len(s) != n || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

type Cursor struct {
	Sequence uint64
	Digest   string
}

func Open(data []byte, keys []ed25519.PublicKey, now time.Time, prev Cursor) (Catalog, Cursor, error) {
	var env Envelope
	var c Catalog
	if len(data) > MaxCatalog || json.Unmarshal(data, &env, json.RejectUnknownMembers(true)) != nil {
		return c, prev, errors.New("invalid catalog envelope")
	}
	if err := Verify(env.Payload, env.Signatures, keys); err != nil {
		return c, prev, err
	}
	if err := c.Parse(env.Payload, now); err != nil {
		return Catalog{}, prev, err
	}
	next := Cursor{c.Sequence, Digest(env.Payload)}
	if next.Sequence < prev.Sequence || next.Sequence == prev.Sequence && next.Digest != prev.Digest {
		return Catalog{}, prev, errors.New("stale or conflicting release catalog")
	}
	return c, next, nil
}

func (c *Catalog) Parse(payload []byte, now time.Time) error {
	*c = Catalog{}
	if len(payload) > MaxCatalog/2 || json.Unmarshal(payload, c, json.RejectUnknownMembers(true)) != nil || c.Schema != 1 || c.Repo != Repository || c.Sequence == 0 || c.Issued.IsZero() || !c.Expires.After(c.Issued) || c.Expires.Sub(c.Issued) > 30*24*time.Hour || now.Before(c.Issued.Add(-5*time.Minute)) || !now.Before(c.Expires.Add(5*time.Minute)) {
		return errors.New("invalid or expired release catalog")
	}
	seen := map[string]bool{}
	commits := map[string]string{}
	for _, tag := range c.Withdrawn {
		if !ValidTag(tag) || seen[tag] {
			return errors.New("invalid withdrawal")
		}
		seen[tag] = true
	}
	for _, a := range c.Releases {
		if !ValidTag(a.Tag) || !hexID(a.Commit, 40) || !hexID(a.SHA256, 64) || a.Size <= 0 || a.Size > MaxAsset || !targetPattern.MatchString(a.Target) || seen[a.Filename()] || a.Updater < 1 || a.Compatibility == "" || commits[a.Tag] != "" && commits[a.Tag] != a.Commit {
			return errors.New("invalid release metadata")
		}
		seen[a.Filename()] = true
		commits[a.Tag] = a.Commit
		for _, t := range a.From {
			if !ValidTag(t) || Compare(t, a.Tag) >= 0 {
				return errors.New("invalid upgrade path")
			}
		}
	}
	return nil
}

func (c Catalog) Offer(target, current, channel string) (Asset, error) {
	var best Asset
	if current != "" && !ValidTag(current) || channel != "stable" && channel != "preview" {
		return best, errors.New("invalid installed version or channel")
	}
	incompatible := false
	for _, a := range c.Releases {
		if a.Target != target || channel != "preview" && strings.Contains(a.Tag, "-") || slices.Contains(c.Withdrawn, a.Tag) || current != "" && Compare(a.Tag, current) <= 0 {
			continue
		}
		if a.Updater > ToolVersion || a.Compatibility != "desktop-v1" || current != "" && !slices.Contains(a.From, current) {
			incompatible = true
			continue
		}
		if best.Tag == "" || Compare(a.Tag, best.Tag) > 0 {
			best = a
		}
	}
	if best.Tag == "" && incompatible {
		return best, errors.New("manual upgrade or bridge release required")
	}
	return best, nil
}
