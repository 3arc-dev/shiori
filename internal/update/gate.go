package update

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/3arc-dev/shiori/internal/release"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"golang.org/x/sys/unix"
)

// Enter precedes opening state and covers direct CLI commands for their lifetime.
// Server RPCs take the same shared lock without waiting behind cutover.
func Enter(server bool) (*os.File, error) {
	if release.Version == "" {
		return nil, nil
	}
	i, err := paths()
	if err != nil {
		return nil, err
	}
	exe, _ := os.Executable()
	exe, _ = filepath.EvalSymlinks(exe)
	if exe != i.core() {
		return nil, unmanaged
	}
	lock, err := i.lock("admission", unix.LOCK_SH)
	r, e := i.receipt()
	if e != nil {
		if lock != nil {
			lock.Close()
		}
		return nil, e
	}
	o, e := i.operation()
	if e != nil {
		if lock != nil {
			lock.Close()
		}
		return nil, repair
	}
	if o.applying() {
		if lock != nil {
			lock.Close()
		}
		if server && errors.Is(err, busy) && (o.Phase == "checking startup" && o.Target == release.Version || o.Phase == "restoring" && o.Old.Asset.Tag == release.Version) {
			return nil, nil
		}
		return nil, repair
	}
	if err != nil {
		return nil, err
	}
	if r.Asset.Tag != release.Version || r.Asset.Commit != release.Commit {
		lock.Close()
		return nil, invalid
	}
	return lock, nil
}

// WaitReady keeps startup work dormant until the helper commits or the server stops.
func WaitReady(ctx context.Context) (*os.File, bool) {
	for ctx.Err() == nil {
		lock, err := Enter(false)
		if err == nil {
			return lock, true
		}
		if !errors.Is(err, repair) && !errors.Is(err, busy) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil, false
}

func Guard(methods socketapi.Methods, desktop bool) {
	if release.Version == "" {
		return
	}
	for name, handler := range methods {
		switch name {
		case "updates.status", "updates.manage", "app.status", "ui.waitChanges", "events.watch", "threads.list", "threads.get", "projects.list", "models.list", "quota.get", "targets.list", "defaultPermissionModes.get", "judgeStatus.get", "providers.diagnostics":
			continue
		}
		methods[name] = func(ctx context.Context, data json.RawMessage) (any, *socketapi.Error) {
			if desktop && (name == "threads.saveDraft" || name == "threads.createDraft") {
				if i, e := paths(); e == nil {
					o, e := i.operation()
					if e == nil && o.Phase == "restarting" && o.Installed == release.Version {
						return handler(ctx, data)
					}
				}
			}
			f, err := Enter(false)
			if err != nil {
				return nil, &socketapi.Error{Code: "unavailable", Message: "Updating Shiori. Retry shortly."}
			}
			if f != nil {
				defer f.Close()
			}
			return handler(ctx, data)
		}
	}
}

func (i installation) blockers(s *Status) error {
	s.Runs, s.Approvals, s.Queued = 0, 0, 0
	store, err := state.Open(i.root)
	if err != nil {
		return err
	}
	return store.Read(func(tx *state.Tx) error {
		projects, err := tx.Projects()
		if err != nil {
			return err
		}
		threads, err := tx.List(projects)
		if err != nil || len(tx.Diagnostics) > 0 {
			return invalid
		}
		for _, t := range threads {
			if t.ReadOnly {
				continue
			}
			if t.Status == "waiting_permission" {
				s.Approvals++
			} else if t.Running() {
				s.Runs++
			}
			s.Queued += len(t.QueuedMessages)
			for _, child := range t.SubagentTo {
				if child.LaunchStatus == "reserved" {
					s.Queued++
				}
			}
			pending, err := tx.PendingSubagentResults(t.ID)
			if err != nil {
				return err
			}
			s.Queued += len(pending)
			_, active, err := tx.HandoffActiveRecord(t.ID)
			if err != nil {
				return err
			}
			if active {
				s.Queued++
			}
		}
		incoming, err := tx.PreparedHandoffs()
		if err != nil {
			return err
		}
		s.Queued += incoming
		crashed, err := tx.PendingCrashRecoveries()
		if err != nil {
			return err
		}
		s.Queued += len(crashed)
		if s.Runs+s.Approvals+s.Queued != 0 {
			return busy
		}
		return nil
	})
}

func Daily(ctx context.Context) {
	if release.Version == "" {
		return
	}
	i, err := paths()
	if err != nil {
		return
	}
	for {
		i.daily(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}
func (i installation) daily(ctx context.Context) {
	p, err := i.preferences()
	if err != nil || p.Checks != "daily" {
		return
	}
	r, err := i.receipt()
	if err != nil {
		return
	}
	lock, err := i.lock("daily.lock", unix.LOCK_EX)
	if err != nil {
		return
	}
	defer lock.Close()
	var last time.Time
	if err = i.load("last-check", &last); err == nil && time.Since(last) < 24*time.Hour {
		return
	}
	if i.save("last-check", time.Now()) != nil {
		return
	}
	a, withdrawn, err := i.offer(ctx, r, p)
	if err == nil && withdrawn {
		notify("Installed Shiori release withdrawn. Run shiori update check.")
	} else if err == nil && a.Tag != "" {
		notify("Shiori update available " + a.Tag + ". Run shiori update check.")
	}
}

func Probing() bool {
	if release.Version == "" {
		return false
	}
	i, err := paths()
	if err != nil {
		return true
	}
	o, err := i.operation()
	return err != nil || o.applying()
}
