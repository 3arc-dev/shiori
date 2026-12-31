package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/release"
	"github.com/3arc-dev/shiori/internal/runner"
	"golang.org/x/sys/unix"
)

func fixture(t *testing.T, tag, extra string) (release.Asset, string) {
	t.Helper()
	a := release.Asset{Tag: tag, Commit: "0123456789012345678901234567890123456789", Target: "linux-amd64", Updater: 1, Compatibility: "desktop-v1"}
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	paths := []string{"bin/shiori", "bin/shiori-gtk", "share/applications/dev._3arc.shiori.desktop", "share/icons/hicolor/1024x1024/apps/dev.3arc.shiori.png", "share/shiori/Base16/catalog.json", "share/shiori/Mermaid/mermaid.min.js", "share/shiori/LICENSE"}
	if extra != "" {
		paths = append(paths, extra)
	}
	for _, path := range paths {
		body := "fixture"
		if path == "bin/shiori" {
			body = "#!/bin/sh\necho " + tag + " " + a.Commit + " linux-amd64\n"
		}
		if path == "bin/shiori-gtk" {
			body = "#!/bin/sh\necho " + tag + " " + a.Commit + "\n"
		}
		h := tar.Header{Name: path, Mode: 0755, Size: int64(len(body))}
		if path == "share/link" {
			h.Typeflag = tar.TypeSymlink
			h.Linkname = "/tmp"
			h.Size = 0
			body = ""
		}
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	a.Size = int64(b.Len())
	a.SHA256 = release.Digest(b.Bytes())
	name := filepath.Join(t.TempDir(), a.Filename())
	if err := os.WriteFile(name, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return a, name
}
func TestRejectUnsafeArchives(t *testing.T) {
	for _, extra := range []string{"share/../../escaped", "share/link", "bin/shiori", "bin/unexpected", "/bin/shiori", ""} {
		a, file := fixture(t, "v1.0.0", extra)
		if extra == "" {
			a.SHA256 = release.Digest(nil)
		}
		if err := unpack(file, filepath.Join(t.TempDir(), "stage"), a); err == nil {
			t.Fatal(extra)
		}
	}
}

func TestBootstrapAndRecover(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHIORI_STATE_DIR", "")
	t.Setenv("XDG_STATE_HOME", "")
	pub, key, _ := ed25519.GenerateKey(nil)
	a, file := fixture(t, "v1.0.0", "")
	now := time.Now()
	c := release.Catalog{Schema: 1, Repo: release.Repository, Sequence: 1, Issued: now, Expires: now.Add(time.Hour), Releases: []release.Asset{a}}
	payload, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	env, err := json.Marshal(release.Envelope{Payload: payload, Signatures: []release.Signature{{KeyID: release.Digest(pub), Value: ed25519.Sign(key, payload)}}})
	if err != nil {
		t.Fatal(err)
	}
	catalog := filepath.Join(t.TempDir(), "catalog")
	if err = os.WriteFile(catalog, env, 0600); err != nil {
		t.Fatal(err)
	}
	pin := base64.StdEncoding.EncodeToString(pub)
	if err = Bootstrap(pin, catalog, file); err != nil {
		t.Fatal(err)
	}
	if err = Bootstrap(pin, catalog, file); err == nil {
		t.Fatal("overwrote existing installation")
	}
	i, _ := paths()
	r, err := i.receipt()
	if err != nil {
		t.Fatal(err)
	}
	if err = i.blockers(&Status{}); err != nil {
		t.Fatal(err)
	}
	gate, err := i.lock("admission", unix.LOCK_SH)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = i.lock("admission", unix.LOCK_EX); !errors.Is(err, busy) {
		t.Fatal("concurrent cutover")
	}
	gate.Close()
	next, archive := fixture(t, "v1.0.1", "")
	stage := i.current + ".stage-test"
	if err = unpack(archive, stage, next); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(stage, i.cli), []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	sum, _ := treeDigest(stage)
	o := operation{Status: Status{ID: "test", Phase: "checking startup", Target: next.Tag}, Asset: next, Old: r, Tree: sum}
	if err = exchange(i.current, stage); err != nil {
		t.Fatal(err)
	}
	if i.start(&o, next) == nil {
		t.Fatal("broken core accepted")
	}
	if err = i.restore(&o); err != nil {
		t.Fatal(err)
	}
	if err = i.restore(&o); err != nil {
		t.Fatal("recovery must be idempotent", err)
	}
	if digest, _ := treeDigest(i.current); digest != r.Tree {
		t.Fatal("previous payload not restored")
	}
}

func TestWatchFailed(t *testing.T) {
	for _, phase := range []string{"confirmation interrupted", "expired", "cancelled", "failed", "rolled back", "recovery required"} {
		if !(Status{Phase: phase}).watchFailed() {
			t.Errorf("watch missed failure: %s", phase)
		}
	}
	for _, phase := range []string{"checking startup", "restoring", "updated", "awaiting confirmation"} {
		if (Status{Phase: phase}).watchFailed() {
			t.Errorf("unexpected watch failure: %s", phase)
		}
	}
}

func TestConfirmationOwner(t *testing.T) {
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	o := operation{Owner: owner, Status: Status{Phase: "confirming"}}
	if o.ownerGone() {
		t.Fatal("live confirmation treated as interrupted")
	}
	o.Owner.StartedAt = "previous process"
	if !o.ownerGone() {
		t.Fatal("reused PID treated as the original confirmation")
	}
	o.Owner = runner.Identity{}
	if !o.ownerGone() {
		t.Fatal("missing owner treated as live")
	}
}
