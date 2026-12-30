package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/release"
	"github.com/3arc-dev/shiori/internal/update"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

func localUpdate(ctx context.Context, args ...string) (s update.Status) {
	path, err := binaryPath()
	if len(args) == 2 && args[1] == "recover" {
		home, e := os.UserHomeDir()
		path, err = filepath.Join(home, ".local/lib/shiori/shiori-recovery"), e
		args = []string{"launch-recovery"}
	}
	if err == nil {
		data, runErr := exec.CommandContext(ctx, path, append(args, "--json")...).Output()
		if json.Unmarshal(data, &s) == nil {
			if runErr != nil && s.Phase == "saved" {
				s.Phase = "unavailable"
			}
			return s
		}
	}
	s.Phase = "unavailable"
	s.Message = tr("Could not reach the local updater.")
	return s
}

func (w *window) updateSettings(win *gtk.Window, b *gtk.Box) {
	version := release.Version
	if version == "" {
		version = "dev"
	}
	b.Append(label("Shiori for Linux · "+version+" "+release.Commit, "heading"))
	status := paragraph(tr("Checking installation…"))
	info := paragraph("", "dim-label")
	progress := gtk.NewProgressBar()
	progress.SetVisible(false)
	b.Append(status)
	b.Append(info)
	b.Append(progress)
	preview := check(tr("Include preview releases"), false)
	daily := check(tr("Check GitHub daily and notify me"), false)
	idle := check(tr("Wait for running sessions and approvals"), false)
	open := check(tr("Open app afterward"), true)
	actions := row(8)
	b.Append(actions)
	b.Append(idle)
	b.Append(open)
	b.Append(gtk.NewSeparator(gtk.OrientationHorizontal))
	b.Append(label(tr("Update preferences"), "heading"))
	b.Append(preview)
	b.Append(daily)
	b.Append(paragraph(tr("Checks are manual by default. Installation always requires approval."), "dim-label"))
	result := paragraph("")
	save, changed := saveControl(tr("Save"), result)
	b.Append(row(8, save, result))
	var current update.Status
	var loading, closed, polling bool
	win.ConnectHide(func() { closed = true })
	edited := func() {
		changed(preview.Active() != (current.Channel == "preview") || daily.Active() != (current.Checks == "daily"))
	}
	preview.ConnectToggled(edited)
	daily.ConnectToggled(edited)
	var request func(...string)
	var show func(update.Status)
	request = func(args ...string) {
		if loading || closed {
			return
		}
		loading = true
		actions.SetSensitive(false)
		if len(args) > 1 && args[1] == "check" {
			status.SetText(tr("Checking for updates…"))
			info.SetText("")
		}
		go func() {
			s := localUpdate(w.ctx, args...)
			if s.Phase == "unavailable" && len(args) > 1 && (args[1] == "--version" || args[1] == "confirm" || args[1] == "cancel" || args[1] == "recover") {
				fresh := localUpdate(w.ctx, "update", "status")
				if fresh.Phase != "unavailable" {
					fresh.Message = s.Message
					s = fresh
				}
			}
			glib.IdleAdd(func() {
				loading = false
				if closed {
					return
				}
				actions.SetSensitive(true)
				if s.Phase == "unavailable" && current.ID != "" && len(args) > 1 && args[1] != "check" {
					current.Message = s.Message
					s = current
				}
				show(s)
			})
		}()
	}
	show = func(s update.Status) {
		current = s
		clear(actions)
		title := s.Phase
		if s.Target != "" {
			title += " · " + s.Target
		}
		if s.Withdrawn {
			title = tr("Installed release withdrawn") + " · " + title
		}
		if s.Runs+s.Approvals+s.Queued > 0 {
			title += fmt.Sprintf(tr(" · %d running, %d approvals, %d queued"), s.Runs, s.Approvals, s.Queued)
		}
		status.SetText(title)
		info.SetText(s.Message)
		info.SetSelectable(true)
		progress.SetVisible(s.Phase == "downloading")
		if s.Total > 0 {
			progress.SetFraction(float64(s.Bytes) / float64(s.Total))
			progress.SetShowText(true)
			progress.SetText(fmt.Sprintf("%d / %d bytes", s.Bytes, s.Total))
		}
		managed := s.Phase != "unmanaged" && release.Version != ""
		pending := false
		switch s.Phase {
		case "available":
			actions.Append(button(tr("Install and restart"), func() {
				args := []string{"update", "--version", s.Target}
				if idle.Active() {
					args = append(args, "--when-idle")
				}
				if open.Active() {
					args = append(args, "--open")
				}
				request(args...)
			}))
		case "awaiting confirmation", "confirmation interrupted":
			pending = true
			if s.Phase == "awaiting confirmation" {
				actions.Append(button(tr("Confirm installation"), func() { win.SetModal(false); request("update", "confirm", s.ID) }))
			}
			actions.Append(button(tr("Cancel"), func() { request("update", "cancel", s.ID) }))
		case "authorizing recovery", "confirming", "downloading", "verifying", "waiting for idle", "restarting", "checking startup", "restoring":
			pending = true
			win.SetModal(false)
			if s.Phase == "downloading" || s.Phase == "verifying" || s.Phase == "waiting for idle" {
				actions.Append(button(tr("Cancel"), func() { request("update", "cancel", s.ID) }))
			}
			if !polling {
				polling = true
				glib.TimeoutAdd(900, func() bool { polling = false; request("update", "status"); return false })
			}
		case "recovery required":
			pending = true
			actions.Append(button(tr("Retry recovery"), func() { win.SetModal(false); request("update", "recover") }))
		default:
			checkNow := button(tr("Check for updates"), func() { request("update", "check") })
			checkNow.SetSensitive(managed)
			actions.Append(checkNow)
		}
		if pending {
			idle.SetActive(s.WhenIdle)
			open.SetActive(s.Open)
		}
		for _, c := range []*gtk.CheckButton{idle, open, preview, daily} {
			c.SetSensitive(managed && !pending)
		}
		preview.SetActive(s.Channel == "preview")
		daily.SetActive(s.Checks == "daily")
		edited()
	}
	save.ConnectClicked(func() {
		if loading {
			return
		}
		channel, checks := "stable", "manual"
		if preview.Active() {
			channel = "preview"
		}
		if daily.Active() {
			checks = "daily"
		}
		old := current
		loading = true
		b.SetSensitive(false)
		go func() {
			ok := true
			if old.Channel != channel {
				ok = localUpdate(w.ctx, "settings", "set", "update.channel", channel).Phase == "saved"
			}
			if ok && old.Checks != checks {
				ok = localUpdate(w.ctx, "settings", "set", "update.checks", checks).Phase == "saved"
			}
			s := localUpdate(w.ctx, "update", "status")
			glib.IdleAdd(func() {
				loading = false
				if closed {
					return
				}
				b.SetSensitive(true)
				show(s)
				if ok {
					result.SetText(tr("Saved"))
				} else {
					result.SetText(tr("Could not save update preferences."))
				}
			})
		}()
	})
	request("update", "status")
}

// Show the helper's durable result once when a managed window reconnects.
func (w *window) updateOutcome() {
	if release.Version == "" {
		return
	}
	go func() {
		for {
			s := localUpdate(w.ctx, "update", "status")
			if s.Phase != "checking startup" && s.Phase != "restoring" {
				if s.Phase == "updated" || s.Phase == "rolled back" || s.Phase == "recovery required" {
					glib.IdleAdd(func() { w.notice(strings.TrimSpace(s.Phase + " · " + s.Installed + " " + s.Message)) })
				}
				return
			}
			select {
			case <-w.ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
}
