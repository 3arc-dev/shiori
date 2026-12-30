package update

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/release"
	"github.com/3arc-dev/shiori/internal/runner"
	"golang.org/x/sys/unix"
)

type Settings struct {
	Channel string `json:"channel"`
	Checks  string `json:"checks"`
}
type Status struct {
	Granted bool `json:"granted"`
	Settings
	Installed string `json:"installed"`
	Target    string `json:"target"`
	Phase     string `json:"phase"`
	ID        string `json:"id"`
	Bytes     int64  `json:"bytes"`
	Total     int64  `json:"total"`
	Runs      int    `json:"runs"`
	Approvals int    `json:"approvals"`
	Queued    int    `json:"queued"`
	Open      bool   `json:"open"`
	WhenIdle  bool   `json:"whenIdle"`
	Withdrawn bool   `json:"withdrawn"`
	Message   string `json:"message"`
}
type operation struct {
	Proposer, Confirmer authority
	Owner               runner.Identity
	Status
	Asset                          release.Asset
	Expiry                         time.Time
	Old                            receipt
	Tree                           string
	HadGUI, HadDaemon, StartDaemon bool
}

func (o operation) ownerGone() bool {
	owner, err := runner.Identify(o.Owner.PID)
	return o.Owner.PID <= 0 || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || err == nil && owner != o.Owner
}

func (o operation) applying() bool {
	return o.Phase == "authorizing recovery" || o.Phase == "restarting" || o.Phase == "checking startup" || o.Phase == "restoring" || o.Phase == "recovery required"
}
func (o operation) active() bool {
	return o.applying() || o.Phase == "confirming" || o.Phase == "awaiting confirmation" || o.Phase == "downloading" || o.Phase == "verifying" || o.Phase == "waiting for idle"
}
func (s Status) watchFailed() bool {
	switch s.Phase {
	case "confirmation interrupted", "expired", "cancelled", "failed", "rolled back", "recovery required":
		return true
	}
	return false
}
func (i installation) operation() (operation, error) {
	var o operation
	err := i.load("operation", &o)
	if errors.Is(err, os.ErrNotExist) {
		return operation{}, nil
	}
	return o, err
}
func (i installation) preferences() (Settings, error) {
	p := Settings{"stable", "manual"}
	err := i.load("preferences", &p)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	return p, err
}
func (i installation) offer(ctx context.Context, r receipt, p Settings) (release.Asset, bool, error) {
	c, err := i.catalog(ctx, r.Pin, nil)
	if err != nil {
		return release.Asset{}, false, err
	}
	a, err := c.Offer(release.Target(), r.Asset.Tag, p.Channel)
	return a, slices.Contains(c.Withdrawn, r.Asset.Tag), err
}

func Command(ctx context.Context, args []string, out io.Writer, version string) error {
	asJSON := slices.Contains(args, "--json")
	watch := slices.Contains(args, "--watch")
	args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--json" || arg == "--watch" })
	if watch && strings.Join(args, " ") != "update status" {
		return errors.New("use --watch with update status")
	}
	for {
		s, err := command(ctx, args, version)
		if err != nil {
			s.Message = "Update unavailable. Check the installation and retry."
			for _, safe := range []error{busy, unmanaged, repair, invalid, errArchive, errFetch, usage, promptOpen, noPrompt, stale, needFull} {
				if errors.Is(err, safe) {
					s.Message = safe.Error()
				}
			}
			if s.Phase == "" {
				s.Phase = "unavailable"
			}
		}
		if len(args) >= 3 && args[0] == "settings" && !asJSON && err == nil {
			value := s.Channel
			if args[2] == "update.checks" {
				value = s.Checks
			}
			return json.NewEncoder(out).Encode(map[string]any{args[2]: map[string]string{"value": value, "scope": "machine"}})
		}
		if asJSON {
			if e := json.NewEncoder(out).Encode(s); e != nil {
				return e
			}
		} else {
			fmt.Fprintf(out, "%s %s %s → %s (%s, %s) %d/%d bytes | running %d, approvals %d, queued %d. %s\n", s.Phase, s.ID, s.Installed, s.Target, s.Channel, s.Checks, s.Bytes, s.Total, s.Runs, s.Approvals, s.Queued, s.Message)
			if s.Withdrawn {
				fmt.Fprintln(out, "Warning: installed release withdrawn.")
			}
		}
		if err != nil {
			return errors.New(s.Message)
		}
		if watch && s.watchFailed() {
			return errors.New("update did not complete")
		}
		if !watch || !(operation{Status: s}).active() || s.Phase == "awaiting confirmation" {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

var usage = errors.New("usage: shiori update [check | status [--watch] | confirm ID | cancel ID | recover | --version TAG [--when-idle] [--open]] [--json]")
var stale = errors.New("offer changed or expired; check for updates again")
var promptOpen = errors.New("Approve or decline the authentication prompt on this computer.")
var noPrompt = errors.New("local authentication unavailable or declined; no change applied")

func command(ctx context.Context, args []string, version string) (Status, error) {
	s := Status{Installed: version, Settings: Settings{"stable", "manual"}}
	i, err := paths()
	if err != nil {
		return s, err
	}
	p, err := i.preferences()
	if err != nil {
		return s, err
	}
	s.Settings = p
	if len(args) == 3 && args[0] == "settings" && args[1] == "get" {
		if args[2] != "update.channel" && args[2] != "update.checks" {
			return s, usage
		}
		return s, nil
	}
	r, err := i.receipt()
	if errors.Is(err, unmanaged) {
		s.Phase = "unmanaged"
	}
	if errors.Is(err, unmanaged) && slices.Equal(args, []string{"update", "status"}) {
		s.Phase = "unmanaged"
		s.Message = unmanaged.Error()
		return s, nil
	}
	if err != nil {
		return s, err
	}
	exe, _ := os.Executable()
	exe, _ = filepath.EvalSymlinks(exe)
	if exe != i.tool && exe != i.core() {
		s.Phase, s.Message = "unmanaged", unmanaged.Error()
		if slices.Equal(args, []string{"update", "status"}) {
			return s, nil
		}
		return s, unmanaged
	}
	s.Installed = r.Asset.Tag
	actor, _ := ctx.Value(actorKey{}).(authority)
	if len(args) == 4 && args[0] == "update" && args[1] == "access" && actor.Device == "" {
		err = i.access(args[2], args[3])
		if err == nil {
			s.Phase = "saved"
		}
		return s, err
	}
	if slices.Equal(args, []string{"update", "status"}) {
		o, err := i.operation()
		if err != nil {
			return s, err
		}
		if o.ID != "" {
			s = o.Status
			// Never compete with the helper for the operation lock.
			if o.active() && !o.applying() && time.Now().After(o.Expiry) {
				s.Phase = "expired"
				s.Message = stale.Error()
			} else if (o.Phase == "confirming" || o.applying() && o.Phase != "recovery required") && o.ownerGone() {
				latest, readErr := i.operation()
				if readErr != nil {
					return s, readErr
				}
				s = latest.Status
				if latest.ID == o.ID && latest.Owner == o.Owner {
					if latest.Phase == "confirming" {
						s.Phase = "confirmation interrupted"
						s.Message = "Cancel this request before trying again."
					} else if latest.applying() && latest.Phase != "recovery required" {
						s.Phase = "recovery required"
						s.Message = repair.Error()
					}
				}
			}
			s.Settings = p
			s.Installed = r.Asset.Tag
		} else {
			s.Phase = "idle"
		}
		return s, nil
	}
	if slices.Equal(args, []string{"update", "check"}) {
		a, withdrawn, err := i.offer(ctx, r, p)
		s.Withdrawn = withdrawn
		if err != nil {
			return s, err
		}
		s.Target, s.Total = a.Tag, a.Size
		s.Phase = "current"
		if a.Tag != "" {
			s.Phase = "available"
			s.Message = "https://github.com/" + release.Repository + "/releases/tag/" + a.Tag
		}
		return s, nil
	}
	if len(args) == 3 && args[0] == "update" && args[1] == "cancel" {
		o, err := i.operation()
		if err != nil || !o.active() || o.applying() || o.ID != args[2] || time.Now().After(o.Expiry) {
			return s, stale
		}
		if o.Phase == "confirming" && !o.ownerGone() {
			return o.Status, promptOpen
		}
		if !authenticateContext(ctx, "Cancel Shiori update "+o.Target+" ("+o.ID+")") || ctx.Err() != nil || !i.authorized(actor) {
			return s, noPrompt
		}
		barrier, err := i.lock("cancel.lock", unix.LOCK_EX)
		if err != nil {
			return s, err
		}
		latest, err := i.operation()
		if err != nil || latest.ID != o.ID || !latest.active() || latest.applying() || time.Now().After(latest.Expiry) {
			barrier.Close()
			return s, stale
		}
		err = i.save("cancel", o.ID)
		barrier.Close()
		if err != nil {
			return s, err
		}
		owner, e := i.lock("operation.lock", unix.LOCK_EX)
		if errors.Is(e, busy) {
			return latest.Status, nil
		}
		if e != nil {
			return s, e
		}
		defer owner.Close()
		cur, e := i.operation()
		if e != nil || cur.ID != latest.ID || cur.applying() {
			return s, stale
		}
		if !cur.active() {
			return cur.Status, nil
		}
		cur.Message = ""
		if e = i.phase(&cur, "cancelled"); e != nil {
			return s, e
		}
		return cur.Status, nil
	}
	lock, err := i.lock("operation.lock", unix.LOCK_EX)
	if err != nil {
		return s, err
	}
	defer lock.Close()
	o, err := i.operation()
	if err != nil {
		return s, err
	}
	if slices.Equal(args, []string{"update", "recover"}) || slices.Equal(args, []string{"update", "recover", "--launch"}) {
		if !o.applying() {
			return s, stale
		}
		if exe != i.tool || slices.Contains(args, "--launch") {
			if err = i.save("accepted", ""); err != nil {
				return s, err
			}
			lock.Close()
			if err = launch(i.tool, "recover-"+o.ID); err != nil {
				return s, err
			}
			if err = wait(func() bool { var id string; return i.load("accepted", &id) == nil && id == "recover-"+o.ID }); err != nil {
				return s, err
			}
			latest, err := i.operation()
			if err != nil {
				return s, err
			}
			if latest.ID != o.ID {
				return s, stale
			}
			if latest.Phase == "recovery required" {
				if latest.Message == noPrompt.Error() {
					return latest.Status, noPrompt
				}
				return latest.Status, repair
			}
			return latest.Status, nil
		}
		if !authenticate("Restore Shiori " + o.Old.Asset.Tag) {
			return s, noPrompt
		}
		err = i.recover(&o)
		return o.Status, err
	}
	if o.applying() {
		return s, repair
	}
	if len(args) >= 3 && args[0] == "settings" {
		if len(args) == 5 && args[2] == "update.preferences" && actor.Device != "" {
			if o.active() && time.Now().Before(o.Expiry) {
				return s, busy
			}
			next := Settings{Channel: args[3], Checks: args[4]}
			if next != p {
				if !authenticateContext(ctx, "Set Shiori updates to "+next.Channel+" / "+next.Checks) || ctx.Err() != nil || !i.authorized(actor) {
					return s, noPrompt
				}
				if err = i.save("preferences", next); err != nil {
					return s, err
				}
			}
			s.Settings = next
			s.Phase = "saved"
			return s, nil
		}
		var choice *string
		switch args[2] {
		case "update.channel":
			choice = &s.Channel
		case "update.checks":
			choice = &s.Checks
		default:
			return s, usage
		}
		if o.active() && time.Now().Before(o.Expiry) {
			return s, busy
		}
		if len(args) != 4 || args[1] != "set" {
			return s, usage
		}
		*choice = args[3]
		if s.Channel != "stable" && s.Channel != "preview" || s.Checks != "manual" && s.Checks != "daily" {
			return s, usage
		}
		if !authenticate("Set Shiori updates to " + s.Channel + " / " + s.Checks) {
			return s, noPrompt
		}
		if err = i.save("preferences", s.Settings); err != nil {
			s.Settings = p
			return s, err
		}
		s.Phase = "saved"
		return s, nil
	}
	if len(args) == 3 && args[0] == "update" && args[1] == "confirm" {
		if o.Phase != "awaiting confirmation" || o.ID != args[2] {
			return s, stale
		}
		if o.Settings != p || time.Now().After(o.Expiry) {
			return s, stale
		}
		if !i.authorized(o.Proposer) || !i.authorized(actor) {
			return s, stale
		}
		if actor != o.Confirmer {
			o.Confirmer = actor
			if err = i.save("operation", o); err != nil {
				return s, err
			}
		}
		if err = i.save("accepted", ""); err != nil {
			return s, err
		}
		lock.Close()
		if err = launch(i.tool, o.ID); err != nil {
			return s, err
		}
		if err = wait(func() bool { var id string; return i.load("accepted", &id) == nil && id == o.ID }); err != nil {
			return s, err
		}
		latest, e := i.operation()
		if e != nil || latest.ID != o.ID {
			return s, stale
		}
		if latest.Phase == "awaiting confirmation" {
			return latest.Status, noPrompt
		}
		return latest.Status, nil
	}
	if len(args) == 0 || args[0] != "update" {
		return s, usage
	}
	var tag string
	for n := 1; n < len(args); n++ {
		switch args[n] {
		case "--version":
			n++
			if n >= len(args) || !release.ValidTag(args[n]) || tag != "" {
				return s, usage
			}
			tag = args[n]
		case "--when-idle":
			s.WhenIdle = true
		case "--open":
			s.Open = true
		default:
			return s, usage
		}
	}
	if o.active() && time.Now().Before(o.Expiry) {
		return o.Status, busy
	}
	a, withdrawn, err := i.offer(ctx, r, p)
	if err != nil {
		return s, err
	}
	if tag != "" && tag != a.Tag {
		return s, stale
	}
	if a.Tag == "" {
		s.Phase = "current"
		s.Withdrawn = withdrawn
		return s, nil
	}
	s.Target, s.Total, s.Withdrawn = a.Tag, a.Size, withdrawn
	if err = i.blockers(&s); err != nil && (!s.WhenIdle || !errors.Is(err, busy)) {
		if errors.Is(err, busy) {
			s.Phase = "available"
		}
		return s, err
	}
	s.ID = rand.Text()
	s.Phase = "awaiting confirmation"
	s.Message = "Install and restart the running desktop and daemon with shiori update confirm " + s.ID
	o = operation{Proposer: actor, Status: s, Asset: a, Old: r, Expiry: time.Now().Add(24 * time.Hour)}
	return s, i.save("operation", o)
}
