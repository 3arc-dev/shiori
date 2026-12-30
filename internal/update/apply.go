package update

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/release"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"golang.org/x/sys/unix"
)

func run(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, name, args...).Output()
	return string(b), err
}
func (i installation) phase(o *operation, phase string) error {
	o.Phase = phase
	return i.save("operation", o)
}
func (i installation) cancelled(o *operation) bool {
	var id string
	return i.load("cancel", &id) == nil && id == o.ID
}

func Apply(id string) error {
	i, err := paths()
	if err != nil {
		return err
	}
	lock, err := i.lock("operation.lock", unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	o, err := i.operation()
	if err != nil {
		return err
	}
	o.Owner, err = runner.Identify(os.Getpid())
	if err != nil {
		return err
	}
	if o.applying() && id == "recover-"+o.ID {
		o.Message = "Authenticate to restore the previous installation."
		if err = i.phase(&o, "authorizing recovery"); err != nil {
			return err
		}
		if err = i.save("accepted", id); err != nil {
			return err
		}
		if !authenticate("Restore Shiori " + o.Old.Asset.Tag) {
			o.Message = noPrompt.Error()
			return errors.Join(noPrompt, i.phase(&o, "recovery required"))
		}
		return i.recover(&o)
	}
	if o.ID != id || o.Phase != "awaiting confirmation" || time.Now().After(o.Expiry) {
		return stale
	}
	if i.cancelled(&o) {
		o.Message = ""
		return i.phase(&o, "cancelled")
	}
	o.Message = "Approve or decline the authentication prompt on this computer."
	if err = i.phase(&o, "confirming"); err != nil {
		return err
	}
	if err = i.save("accepted", id); err != nil {
		return err
	}
	msg := fmt.Sprintf("Install Shiori %s (%s) and restart running components?\nChannel %s. Wait for idle: %t. Open app: %t.\nRequest %s\nSHA-256 %s", o.Target, o.Installed, o.Channel, o.WhenIdle, o.Open, id, o.Asset.SHA256)
	approved := authenticate(msg)
	if i.cancelled(&o) {
		o.Message = ""
		return i.phase(&o, "cancelled")
	}
	if !approved {
		o.Phase = "awaiting confirmation"
		o.Message = noPrompt.Error()
		return i.save("operation", o)
	}
	o.Message = ""
	ctx, cancel := context.WithDeadline(context.Background(), o.Expiry)
	defer cancel()
	if err = i.install(ctx, &o); err != nil {
		if o.applying() {
			return i.recover(&o)
		}
		o.Message = "Update failed before replacement. Check desktop access, work and release availability."
		if i.cancelled(&o) {
			o.Message = ""
			return i.phase(&o, "cancelled")
		}
		if errors.Is(err, busy) {
			o.Message = busy.Error()
		}
		if errors.Is(err, stale) {
			o.Message = stale.Error()
		}
		return errors.Join(err, i.phase(&o, "failed"))
	}
	return nil
}

func (i installation) validate(ctx context.Context, o *operation) error {
	r, err := i.receipt()
	if err != nil || !reflect.DeepEqual(r, o.Old) {
		return invalid
	}
	p, err := i.preferences()
	if err != nil || p != o.Settings {
		return stale
	}
	a, _, err := i.offer(ctx, r, p)
	if err != nil {
		return err
	}
	if !i.authorized(o.Proposer) || !i.authorized(o.Confirmer) || !reflect.DeepEqual(a, o.Asset) || time.Now().After(o.Expiry) || i.cancelled(o) {
		return stale
	}
	return nil
}

type progress struct {
	File *os.File
	i    installation
	o    *operation
	last time.Time
}

func (p *progress) Write(b []byte) (int, error) {
	n, err := p.File.Write(b)
	p.o.Bytes += int64(n)
	if time.Since(p.last) > 300*time.Millisecond {
		if p.i.cancelled(p.o) {
			return n, stale
		}
		p.last = time.Now()
		err = errors.Join(err, p.i.save("operation", p.o))
	}
	return n, err
}

func (i installation) install(ctx context.Context, o *operation) error {
	if err := i.validate(ctx, o); err != nil {
		return err
	}
	if err := i.phase(o, "downloading"); err != nil {
		return err
	}
	f, err := os.CreateTemp(i.dir, "download-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	a := o.Asset
	url := "https://github.com/" + release.Repository + "/releases/download/" + a.Tag + "/" + a.Filename()
	err = fetch(ctx, url, a.Size, &progress{File: f, i: i, o: o})
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	o.Bytes = a.Size
	if err = i.phase(o, "verifying"); err != nil {
		return err
	}
	stage := i.current + ".stage-" + o.ID
	defer func() {
		if !o.applying() && o.Phase != "updated" {
			os.RemoveAll(stage)
		}
	}()
	if err = unpack(f.Name(), stage, a); err != nil {
		return err
	}
	if err = i.probe(stage, a); err != nil {
		return err
	}
	o.Tree, err = treeDigest(stage)
	if err != nil {
		return err
	}
	if err = i.phase(o, "waiting for idle"); err != nil {
		return err
	}
	for {
		if ctx.Err() != nil || i.cancelled(o) || !i.authorized(o.Proposer) || !i.authorized(o.Confirmer) {
			return stale
		}
		lock, e := i.lock("admission", unix.LOCK_EX)
		if e == nil {
			e = i.blockers(&o.Status)
			if e == nil {
				defer lock.Close()
				break
			}
			lock.Close()
		}
		if !o.WhenIdle || !errors.Is(e, busy) {
			return e
		}
		if err = i.save("operation", o); err != nil {
			return err
		}
		time.Sleep(2 * time.Second)
	}
	if err = i.validate(ctx, o); err != nil {
		return err
	}
	if sum, e := hashFile(f.Name(), a.Size); e != nil || sum != a.SHA256 {
		return errArchive
	}
	if sum, e := treeDigest(stage); e != nil || sum != o.Tree {
		return errArchive
	}
	if sum, e := treeDigest(i.current); e != nil || sum != o.Old.Tree {
		return invalid
	}
	pid, err := i.window()
	if err != nil {
		return err
	}
	o.HadGUI = pid != 0
	if (o.HadGUI || o.Open) && !desktop() {
		return invalid
	}
	if o.Open || o.HadGUI {
		var config struct{ Daemon struct{ Enabled bool } }
		data, e := os.ReadFile(filepath.Join(i.root, "local/config.json"))
		if e == nil {
			if json.Unmarshal(data, &config) != nil {
				return invalid
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		o.StartDaemon = config.Daemon.Enabled
	}
	o.HadDaemon, err = i.daemon()
	if err != nil {
		return err
	}
	if err = i.blockers(&o.Status); err != nil {
		return err
	}
	if i.cancelled(o) || ctx.Err() != nil {
		return stale
	}
	barrier, err := i.lock("cancel.lock", unix.LOCK_EX)
	if err != nil {
		return err
	}
	if i.cancelled(o) || !i.authorized(o.Proposer) || !i.authorized(o.Confirmer) {
		barrier.Close()
		return stale
	}
	err = i.phase(o, "restarting")
	barrier.Close()
	if err != nil {
		return err
	}
	notify("Restarting Shiori " + o.Target)
	if err = i.stop(pid, o.HadDaemon); err != nil {
		return err
	}
	if err = i.blockers(&o.Status); err != nil {
		return err
	}
	if err = exchange(i.current, stage); err != nil {
		return err
	}
	if err = syncDir(filepath.Dir(i.current)); err != nil {
		return err
	}
	if err = i.phase(o, "checking startup"); err != nil {
		return err
	}
	if err = i.start(o, a); err != nil {
		return err
	}
	r := o.Old
	r.Tree = o.Tree
	r.Asset = a
	if err = i.save("receipt", r); err != nil {
		return err
	}
	if err = i.phase(o, "updated"); err != nil {
		o.Phase = "checking startup"
		return err
	}
	previous := i.current + ".previous"
	if _, e := os.Lstat(previous); errors.Is(e, os.ErrNotExist) {
		_ = os.Rename(stage, previous)
	} else if exchange(previous, stage) == nil {
		_ = os.RemoveAll(stage)
	}
	notify("Updated Shiori to " + a.Tag)
	return nil
}

func wait(check func() bool) error {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("desktop readiness timeout")
}

func (i installation) stop(pid int, daemon bool) error {
	if pid != 0 {
		defer os.Remove(i.file("close-window"))
		if err := i.closeWindow(pid); err != nil {
			return err
		}
		if err := wait(func() bool { p, e := i.window(); return e == nil && p == 0 }); err != nil {
			return err
		}
	}
	if daemon {
		if running, e := i.daemon(); e != nil || !running {
			return invalid
		}
		if err := i.service("stop"); err != nil {
			return err
		}
	}
	return wait(func() bool {
		f, e := socketapi.Lock(i.root)
		if e != nil {
			return false
		}
		f.Close()
		return true
	})
}

func (i installation) start(o *operation, a release.Asset) error {
	if err := i.probe(i.current, a); err != nil {
		return err
	}
	if o.HadDaemon || o.StartDaemon {
		running, err := i.daemon()
		if err != nil {
			return err
		}
		// systemd start is idempotent and waits for an in-progress stop.
		if !running || runtime.GOOS == "linux" {
			if err = i.service("start"); err != nil {
				return err
			}
		}
		if err = wait(func() bool {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			c, err := socketapi.DialUI(ctx, i.root)
			if err != nil {
				return false
			}
			defer c.Close()
			var status struct {
				Version  string `json:"version"`
				Root     string `json:"stateRoot"`
				Instance string `json:"daemonInstanceId"`
			}
			return c.Call(ctx, "app.status", nil, &status) == nil && status.Version == a.Tag && status.Root == i.root && status.Instance != ""
		}); err != nil {
			return err
		}
	}
	if o.Open || o.HadGUI {
		pid, err := i.window()
		if err != nil {
			return err
		}
		if pid == 0 {
			return i.show(rand.Text())
		}
		if o.Phase != "restoring" {
			return invalid
		}
	}
	return nil
}

func (i installation) recover(o *operation) error {
	lock, err := i.lock("admission", unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	o.Owner, err = runner.Identify(os.Getpid())
	if err != nil {
		return err
	}
	o.Message = ""
	if err := i.phase(o, "restoring"); err != nil {
		return err
	}
	if err := i.restore(o); err != nil {
		o.Message = repair.Error()
		return errors.Join(repair, i.phase(o, "recovery required"))
	}
	o.Message = "Restored " + o.Old.Asset.Tag + " after failed update to " + o.Target
	notify(o.Message)
	if err := i.phase(o, "rolled back"); err != nil {
		return err
	}
	stage := i.current + ".stage-" + o.ID
	if sum, e := treeDigest(stage); e == nil && sum == o.Tree {
		_ = os.RemoveAll(stage)
	}
	return nil
}
func (i installation) restore(o *operation) error {
	current, err := treeDigest(i.current)
	if err != nil {
		return err
	}
	stage := i.current + ".stage-" + o.ID
	if current == o.Tree {
		if old, e := treeDigest(stage); e != nil || old != o.Old.Tree {
			return invalid
		}
		pid, e := i.window()
		if e != nil {
			return e
		}
		running := false
		if o.HadDaemon || o.Open || o.HadGUI {
			running, e = i.daemon()
			if e != nil {
				return e
			}
		}
		if err = i.stop(pid, running); err != nil {
			return err
		}
		if err = exchange(i.current, stage); err != nil {
			return err
		}
		if err = syncDir(filepath.Dir(i.current)); err != nil {
			return err
		}
	} else if current != o.Old.Tree {
		return invalid
	}
	if err = i.save("receipt", o.Old); err != nil {
		return err
	}
	// Only previously running components are mandatory for recovery.
	prior := *o
	prior.Open = false
	prior.StartDaemon = false
	if err := i.start(&prior, o.Old.Asset); err != nil {
		return err
	}
	if o.Open && !o.HadGUI && (!o.StartDaemon || o.HadDaemon) && desktop() {
		if pid, err := i.window(); err == nil && pid == 0 {
			_ = i.show(rand.Text())
		}
	}
	return nil
}

// AcknowledgeWindow is called only after a mapped GUI has completed its core handshake.
func AcknowledgeWindow(id string) {
	if id == "" || release.Version == "" {
		return
	}
	i, err := paths()
	if err == nil {
		_ = i.save("window-ready", fmt.Sprintf("%s %d %s", id, os.Getpid(), release.Version))
	}
}
func (i installation) waitWindow(id string, want int) error {
	defer os.Remove(i.file("window-ready"))
	return wait(func() bool {
		var ack string
		if i.load("window-ready", &ack) != nil {
			return false
		}
		pid, e := i.window()
		if e != nil || pid == 0 || want != 0 && pid != want {
			return false
		}
		o, e := i.operation()
		if e != nil {
			return false
		}
		tag := o.Target
		if o.Phase == "restoring" {
			tag = o.Old.Asset.Tag
		}
		return strings.TrimSpace(ack) == fmt.Sprintf("%s %d %s", id, pid, tag)
	})
}
