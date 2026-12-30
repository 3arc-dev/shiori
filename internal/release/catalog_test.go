package release

import (
	"crypto/ed25519"
	"encoding/json/v2"
	"strings"
	"testing"
	"time"
)

func TestPromotion(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	keys := []ed25519.PublicKey{pub}
	now := time.Now().UTC()
	a := Asset{"v0.2.0", strings.Repeat("a", 40), "linux-amd64", 42, strings.Repeat("b", 64), []string{"v0.1.0"}, 1, "desktop-v1"}
	b := a
	b.Tag = "v0.3.0-rc.10"
	c := Catalog{1, Repository, 2, now, now.Add(time.Hour), []Asset{a, b}, nil}
	seal := func(payload []byte) []byte {
		sig := Signature{Digest(pub), ed25519.Sign(key, payload)}
		data, _ := json.Marshal(Envelope{payload, []Signature{sig}})
		return data
	}
	future := a
	future.Target = "darwin-amd64"
	c.Releases = append(c.Releases, future)
	payload, _ := json.Marshal(c)
	data := seal(payload)
	catalog, cursor, err := Open(data, keys, now, Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	for channel, tag := range map[string]string{"stable": a.Tag, "preview": b.Tag} {
		got, err := catalog.Offer(a.Target, "v0.1.0", channel)
		if err != nil || got.Tag != tag {
			t.Fatal(channel, got, err)
		}
	}
	if _, err := catalog.Offer(a.Target, "v0.0.1", "stable"); err == nil {
		t.Fatal("skipped bridge")
	}
	if _, err := catalog.Offer(a.Target, "dev", "stable"); err == nil {
		t.Fatal("invalid version")
	}
	if _, err := catalog.Offer(a.Target, "", "test"); err == nil {
		t.Fatal("invalid channel")
	}
	catalog.Withdrawn = []string{b.Tag}
	if got, _ := catalog.Offer(a.Target, "v0.1.0", "preview"); got.Tag != a.Tag {
		t.Fatal("withdrawn")
	}
	if Compare(b.Tag, "v0.3.0-rc.2") <= 0 || Compare("v0.3.0", b.Tag) <= 0 || ValidTag("v01.2.3") || ValidTag("main") {
		t.Fatal("tag order")
	}
	for _, bad := range []Cursor{{3, cursor.Digest}, {2, "different"}} {
		if _, _, err := Open(data, keys, now, bad); err == nil {
			t.Fatal("replay")
		}
	}
	if _, _, err := Open(data, keys, now.Add(2*time.Hour), cursor); err == nil {
		t.Fatal("expired")
	}
	if _, _, err := Open(data, nil, now, cursor); err == nil {
		t.Fatal("untrusted")
	}
	for _, extra := range []string{`"schema":1,`, `"Schema":1,`, `"extra":1,`} {
		if _, _, err := Open(seal([]byte("{"+extra+string(payload[1:]))), keys, now, Cursor{}); err == nil {
			t.Fatal("ambiguous metadata")
		}
	}
}
