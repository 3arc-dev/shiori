// Package update manages only bootstrapped, per-user desktop installations.
package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/release"
	"github.com/3arc-dev/shiori/internal/statepath"
	"golang.org/x/sys/unix"
)

var unmanaged = errors.New("unmanaged build: install a verified release with shiori-recovery")
var busy = errors.New("work is in progress; finish sessions, queues and approvals first")
var repair = errors.New("update interrupted; run shiori-recovery recover locally")
var invalid = errors.New("managed installation does not match its receipt")

type installation struct{ home, dir, current, cli, gui, tool, root string }
type receipt struct {
	Root, Pin, Tree string
	Asset           release.Asset
}

func paths() (installation, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return installation{}, invalid
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return installation{}, invalid
	}
	root, err := statepath.DefaultRoot()
	if err != nil {
		return installation{}, invalid
	}
	d := filepath.Join(home, ".local/lib/shiori")
	i := installation{home: home, dir: d, root: root, tool: filepath.Join(d, "shiori-recovery"), current: filepath.Join(d, "current"), cli: "bin/shiori", gui: "bin/shiori-gtk"}
	if runtime.GOOS == "darwin" {
		i.current = filepath.Join(home, "Applications/shiori.app")
		i.cli = "Contents/Resources/bin/shiori"
		i.gui = "Contents/MacOS/shiori"
	}
	return i, nil
}
func (i installation) file(name string) string { return filepath.Join(i.dir, name) }
func (i installation) core() string            { return filepath.Join(i.current, i.cli) }
func (i installation) app() string             { return filepath.Join(i.current, i.gui) }
func (i installation) load(name string, dst any) error {
	data, err := os.ReadFile(i.file(name))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst, json.RejectUnknownMembers(true))
}
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func (i installation) save(name string, v any) error {
	f, err := os.CreateTemp(i.dir, ".new-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = errors.Join(json.MarshalWrite(f, v), f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), i.file(name)); err != nil {
		return err
	}
	return syncDir(i.dir)
}
func (i installation) lock(name string, how int) (*os.File, error) {
	f, err := os.OpenFile(i.file(name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), how|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, busy
	}
	return f, nil
}
func (i installation) receipt() (receipt, error) {
	var r receipt
	if err := i.load("receipt", &r); errors.Is(err, os.ErrNotExist) {
		return r, unmanaged
	} else if err != nil || r.Root != i.root || r.Asset.Target != release.Target() || !release.ValidTag(r.Asset.Tag) {
		return r, invalid
	}
	for _, dir := range []string{i.dir, i.current} {
		var st unix.Stat_t
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || resolved != dir || unix.Stat(dir, &st) != nil || int(st.Uid) != os.Getuid() || st.Mode&0022 != 0 {
			return r, invalid
		}
	}
	return r, nil
}

func (i installation) catalog(ctx context.Context, pin string, data []byte) (release.Catalog, error) {
	var c release.Catalog
	key, err := release.PublicKey(pin)
	if err != nil {
		return c, err
	}
	if data == nil {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var buf bytes.Buffer
		if err = fetch(ctx, catalogURL, release.MaxCatalog, &buf); err != nil {
			return c, err
		}
		data = buf.Bytes()
	}
	lock, err := i.lock("catalog.lock", unix.LOCK_EX)
	if err != nil {
		return c, err
	}
	defer lock.Close()
	var cursor release.Cursor
	if err = i.load("sequence", &cursor); err != nil && !errors.Is(err, os.ErrNotExist) {
		return c, invalid
	}
	c, next, err := release.Open(data, []ed25519.PublicKey{key}, time.Now(), cursor)
	if err != nil {
		return c, err
	}
	return c, i.save("sequence", next)
}

func (i installation) probe(dir string, a release.Asset) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out []byte
	var err error
	if runtime.GOOS == "linux" {
		out, err = exec.CommandContext(ctx, filepath.Join(dir, i.gui), "--version").Output()
		if err != nil || strings.TrimSpace(string(out)) != a.Tag+" "+a.Commit {
			return invalid
		}
	} else {
		if exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", dir).Run() != nil {
			return invalid
		}
		for field, want := range map[string]string{"ShioriRelease": a.Tag, "ShioriCommit": a.Commit, "CFBundleIdentifier": "dev.3arc.shiori"} {
			out, err = exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", field, "raw", filepath.Join(dir, "Contents/Info.plist")).Output()
			if err != nil || strings.TrimSpace(string(out)) != want {
				return invalid
			}
		}
	}
	out, err = exec.CommandContext(ctx, filepath.Join(dir, i.cli), "--release-identity").Output()
	if err != nil || strings.TrimSpace(string(out)) != a.Tag+" "+a.Commit+" "+a.Target {
		return invalid
	}
	return nil
}

func copyExclusive(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		os.Remove(dest)
	}
	return err
}

// Bootstrap is invoked only from an independently verified copy of the recovery tool.
func Bootstrap(pin, catalog, archive string) (err error) {
	if os.Getenv("SHIORI_STATE_DIR") != "" || os.Getenv("XDG_STATE_HOME") != "" {
		return errors.New("bootstrap requires the default state root")
	}
	i, err := paths()
	if err != nil {
		return err
	}
	for _, d := range []string{i.dir, filepath.Dir(i.current), filepath.Join(i.home, ".local/bin")} {
		if err = os.MkdirAll(d, 0700); err != nil {
			return err
		}
	}
	lock, err := i.lock("operation.lock", unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	for _, name := range []string{i.current, i.tool, i.file("receipt")} {
		if _, err = os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return errors.New("existing installation preserved")
		}
	}
	data, err := os.ReadFile(catalog)
	if err != nil {
		return err
	}
	c, err := i.catalog(context.Background(), pin, data)
	if err != nil {
		return err
	}
	a, err := c.Offer(release.Target(), "", "preview")
	if err != nil || a.Tag == "" || a.Filename() != filepath.Base(archive) {
		return errors.New("expected newest eligible signed desktop archive")
	}
	stage, err := os.MkdirTemp(filepath.Dir(i.current), ".bootstrap-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	payload := filepath.Join(stage, filepath.Base(i.current))
	if err = unpack(archive, payload, a); err != nil {
		return err
	}
	if err = i.probe(payload, a); err != nil {
		return err
	}
	sum, err := treeDigest(payload)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err = copyExclusive(exe, i.tool); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(i.tool)
		}
	}()
	if runtime.GOOS == "darwin" {
		if err = copyExclusive(filepath.Join(payload, "Contents/Resources/bin/shiori-auth"), i.file("shiori-auth")); err != nil {
			return err
		}
		defer func() {
			if err != nil {
				os.Remove(i.file("shiori-auth"))
			}
		}()
	}
	if err = os.Rename(payload, i.current); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Rename(i.current, payload)
		}
	}()
	links := map[string]string{"bin/shiori": i.core(), "bin/shiori-recovery": i.tool}
	if runtime.GOOS == "linux" {
		links["bin/shiori-gtk"] = i.app()
		for _, file := range []string{"share/applications/dev._3arc.shiori.desktop", "share/icons/hicolor/1024x1024/apps/dev.3arc.shiori.png"} {
			links[file] = filepath.Join(i.current, file)
		}
	}
	for rel, target := range links {
		dest := filepath.Join(i.home, ".local", rel)
		if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			return err
		}
		if strings.HasSuffix(rel, ".desktop") {
			data, e := os.ReadFile(target)
			if e != nil {
				return e
			}
			if strings.ContainsAny(i.home, "\\\"$`%\n") {
				return invalid
			}
			entry := strings.Replace(string(data), "Exec=shiori-gtk ", "Exec=\""+filepath.Join(i.home, ".local/bin/shiori-gtk")+"\" ", 1)
			f, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
			if e != nil {
				return e
			}
			_, e = f.WriteString(entry)
			if err = errors.Join(e, f.Sync(), f.Close()); err != nil {
				os.Remove(dest)
				return err
			}
		} else if err = os.Symlink(target, dest); err != nil {
			return fmt.Errorf("existing desktop integration preserved: %s", rel)
		}
		defer func() {
			if err != nil {
				os.Remove(dest)
			}
		}()
	}
	return i.save("receipt", receipt{i.root, pin, sum, a})
}
