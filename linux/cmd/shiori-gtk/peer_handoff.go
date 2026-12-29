package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/3arc-dev/shiori/internal/socketclient"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type handoffPreview struct {
	HandoffID, Digest, SourceID, SourceMachineID, LastTurnID     string
	SourceSequence, Size                                         uint64
	Snapshot, Omitted                                            bool
	ProjectID, Cwd, Revision, Worktree, Provider, PermissionMode string
	AdditionalDirs                                               []string
	Prompt, State, ID, Problem                                   string
	DraftGeneration                                              *uint64
}

func (v handoffPreview) action() string {
	if v.HandoffID == "" || v.Digest == "" || v.Prompt == "" || v.Problem != "" {
		return ""
	}
	switch v.State {
	case "preview", "missing", "pending":
		return "accept"
	case "accepted":
		if v.ID != "" && v.DraftGeneration != nil && *v.DraftGeneration > 0 {
			return "send"
		}
	}
	return ""
}

func (v handoffPreview) args(target peerTarget, action string) params {
	args := target.args()
	args["handoffId"], args["action"] = v.HandoffID, action
	if action == "accept" || action == "send" {
		args["digest"] = v.Digest
	}
	if action == "send" {
		args["id"], args["draftGeneration"] = v.ID, *v.DraftGeneration
	}
	return args
}

type handoffSheet struct {
	peerPage
	core    *socketclient.Client
	target  peerTarget
	scope   string
	content *gtk.Box
	status  *gtk.Label
	busy    bool
	current *handoffPreview
}

func (p peerPage) newHandoff(target peerTarget, scope, title string) *handoffSheet {
	page, b := p.sheet(title)
	h := &handoffSheet{peerPage: page, core: p.w.core, target: target, scope: scope, content: column(8), status: paragraph("")}
	b.Append(paragraph(tr("Destination: ") + target.identity()))
	b.Append(h.content)
	b.Append(h.status)
	page.win.ConnectCloseRequest(func() bool { return h.busy })
	page.win.Present()
	return h
}

func (h *handoffSheet) request(method string, args params, result any, done func()) {
	if h.busy || !h.live() {
		return
	}
	connected := func() bool {
		if h.core == h.w.core {
			return true
		}
		h.content.SetSensitive(false)
		h.status.SetText(tr("The daemon connection changed. Reopen Device Sharing and use Check in Saved handoffs."))
		return false
	}
	if !connected() {
		return
	}
	h.busy = true
	h.content.SetSensitive(false)
	h.status.SetText(tr("Working…"))
	h.call(method, args, result, func(err error) {
		h.busy = false
		h.content.SetSensitive(true)
		h.status.SetText("")
		if !connected() {
			return
		}
		if err != nil {
			h.status.SetText(errorText(err) + tr("\nUse Check in Saved handoffs to verify the result. Nothing is sent or retried automatically."))
			return
		}
		done()
	})
}

func (s session) canHandoffTo(targetID string) bool {
	return !s.archived() && s.ID != "" && s.OwnerMachineID != "" && s.OwnerMachineID != targetID &&
		s.RewindTurnID == "" && s.QueuedCount == 0 && len(s.QueuedMessages) == 0 &&
		(s.Status == "idle" || s.Status == "stopped") && s.finishedCount() > 0
}

func (w *window) peerHandoffActions(source session) []action {
	var actions []action
	for _, target := range w.peerTargets {
		if !source.canHandoffTo(target.MachineID) {
			continue
		}
		actions = append(actions, action{target.label(w.peerTargets), func() {
			current := w.seen[source.ID]
			if current.OwnerMachineID != source.OwnerMachineID || !current.canHandoffTo(target.MachineID) {
				w.notice(tr("This session is no longer available for handoff."))
				return
			}
			page := peerPage{w, w.win, w.win.Visible}
			page.prepareHandoff(target, current)
		}})
	}
	return actions
}

func (p peerPage) prepareHandoff(target peerTarget, source session) {
	h := p.newHandoff(target, target.Scope, tr("Hand off a session"))
	b := h.content
	b.Append(paragraph(source.name() + tr("\nSession ID: ") + source.ID + tr("\nOwner: ") + source.OwnerMachineID))
	b.Append(button(tr("Saved handoffs…"), func() { h.savedHandoffs(target) }))
	var result peerCheck
	h.request("targets.check", target.args(), &result, func() {
		if result.MachineID != target.MachineID {
			h.status.SetText(tr("The computer identity changed. Refresh the registration list."))
			return
		}
		if !result.canRun() {
			h.status.SetText(tr("Execute or Full access is required to run a session."))
			return
		}
		if len(result.Projects) == 0 {
			h.status.SetText(tr("No projects available."))
			return
		}
		h.scope = result.Scope
		snapshot := check(tr("Use history as of the last sync"), false)
		snapshot.SetVisible(source.ReadOnly)
		b.Append(snapshot)
		ids, names := []string{""}, map[string]string{"": tr("Select a project")}
		for _, project := range result.Projects {
			ids = append(ids, project.ID)
			names[project.ID] = project.Name + " · " + project.Cwd
		}
		projectID := ""
		if len(result.Projects) == 1 {
			projectID = result.Projects[0].ID
		}
		b.Append(namedField(tr("Project"), dropdown(ids, projectID, func(id string) string { return names[id] }, func(id string) { projectID = id })))
		agent, selection := peerAgentFields()
		b.Append(agent)
		turns := 3
		b.Append(namedField(tr("Recent turns"), dropdown([]string{"1", "2", "3"}, "3", nil, func(n string) { turns, _ = strconv.Atoi(n) })))
		instruction, area := textArea("", 100)
		b.Append(label(tr("Next instruction")))
		b.Append(area)
		b.Append(paragraph(tr("Preparing saves the full prompt on this computer for review. Nothing is transferred yet."), "dim-label"))
		b.Append(button(tr("Prepare preview"), func() {
			if projectID == "" {
				h.status.SetText(tr("Select a project"))
				return
			}
			remote := source.ReadOnly
			if remote && !snapshot.Active() {
				h.status.SetText(tr("Confirm that the last synced history may be out of date."))
				return
			}
			text := body(instruction)
			if strings.TrimSpace(text) == "" {
				h.status.SetText(tr("Enter the next instruction."))
				return
			}
			args := target.args()
			args["sourceId"], args["sourceMachineId"] = source.ID, source.OwnerMachineID
			args["projectId"], args["nextInstruction"] = projectID, text
			args["provider"], args["permissionMode"] = selection()
			args["turns"], args["snapshot"] = turns, remote
			var v handoffPreview
			h.request("targets.prepareHandoff", args, &v, func() {
				if v.SourceID != source.ID || v.SourceMachineID != source.OwnerMachineID || v.Snapshot != remote ||
					v.State != "preview" || v.ProjectID != projectID || v.Provider != args["provider"] || v.PermissionMode != args["permissionMode"] {
					h.status.SetText(tr("Unexpected handoff details. Check Saved handoffs.\n") + problemText(v.Problem))
					return
				}
				h.show(&v)
			})
		}))
	})
}

func (p peerPage) savedHandoffs(target peerTarget) {
	h := p.newHandoff(target, target.Scope, tr("Saved handoffs"))
	var saved struct {
		Items []struct{ HandoffID, SourceID, CreatedAt string }
	}
	h.request("targets.listHandoffs", target.args(), &saved, func() {
		if len(saved.Items) == 0 {
			h.status.SetText(tr("No saved handoffs for this computer."))
		}
		for _, item := range saved.Items {
			v := &handoffPreview{HandoffID: item.HandoffID, SourceID: item.SourceID}
			h.content.Append(row(6, paragraph(localTimestamp(item.CreatedAt)+tr("\nSource: ")+item.SourceID+tr("\nHandoff: ")+item.HandoffID),
				button(tr("Check"), func() { h.perform(v, "check") })))
		}
	})
}

func (h *handoffSheet) perform(v *handoffPreview, action string) {
	if h.busy || (action != "check" && (h.current != v || v.action() != action)) {
		return
	}
	h.current = nil
	clear(h.content)
	h.content.Append(paragraph(tr("Handoff: ") + v.HandoffID))
	h.content.Append(button(tr("Check"), func() { h.perform(v, "check") }))
	var next handoffPreview
	h.request("targets.handoff", v.args(h.target, action), &next, func() {
		if next.HandoffID != v.HandoffID || next.SourceID != v.SourceID || (v.Digest != "" && next.Digest != v.Digest) {
			h.status.SetText(tr("Unexpected handoff result. Reopen Saved handoffs and check again.\n") + problemText(next.Problem))
			return
		}
		h.show(&next)
		if action == "send" && next.State == "sent" && next.ID != "" {
			h.openChild(next.ID)
		}
	})
}

func (h *handoffSheet) openChild(id string) {
	h.win.Close()
	h.w.openPeerSession(h.target, id, nil)
}

func (h *handoffSheet) show(v *handoffPreview) {
	b := h.content
	clear(b)
	h.current = v
	b.Append(paragraph(tr("State: ") + statusText(v.State) + tr("\nHandoff: ") + v.HandoffID))
	if v.Problem != "" {
		b.Append(paragraph(problemText(v.Problem)+tr("\nUse Check to verify the result before continuing."), "error"))
	}
	if v.State == "changed" {
		b.Append(paragraph(tr("The draft changed. Review it on the destination computer."), "error"))
	}
	if v.State == "unknown" {
		b.Append(paragraph(tr("The result is unknown. Use Check before taking further action."), "error"))
	}
	b.Append(button(tr("Check"), func() { h.perform(v, "check") }))
	if v.ID != "" {
		b.Append(row(6, paragraph(tr("Child session: ")+v.ID), button(tr("View session…"), func() {
			if v.State == "sent" || v.State == "changed" {
				h.openChild(v.ID)
			} else {
				h.targetSession(h.target, h.scope, v.ID, problemText(v.Problem))
			}
		})))
	}
	b.Append(paragraph(fmt.Sprintf(tr("Source: %s\nOwner: %s\nSequence: %d  ·  Last turn: %s"), v.SourceID, v.SourceMachineID, v.SourceSequence, v.LastTurnID)))
	if v.Snapshot {
		b.Append(paragraph(tr("Snapshot from the last sync. Newer changes on the source computer are not included."), "warning"))
	}
	settings := tr("Project ID: ") + v.ProjectID + tr("\nWorking directory: ") + v.Cwd
	if len(v.AdditionalDirs) > 0 {
		settings += tr("\nAdditional directories:\n") + strings.Join(v.AdditionalDirs, "\n")
	}
	if v.Revision != "" {
		settings += tr("\nRevision: ") + v.Revision
	}
	settings += tr("\nWorktree: ") + statusText(v.Worktree) + tr("\nProvider: ") + providerName(v.Provider) + tr("\nPermissions: ") + modeName(v.PermissionMode)
	b.Append(paragraph(settings))
	b.Append(paragraph(tr("Checkouts are not synchronized. The two computers may edit files concurrently on different branches. Review the full prompt for secrets. A copy is saved locally."), "warning"))
	if v.Omitted {
		b.Append(paragraph(tr("Some earlier turns, attachments or generated prompts were omitted."), "warning"))
	}
	b.Append(paragraph(fmt.Sprintf(tr("Digest: %s\nFull prompt  ·  %d protobuf bytes"), v.Digest, v.Size)))
	view, area := textArea(v.Prompt, 260)
	view.SetEditable(false)
	b.Append(area)
	action := v.action()
	if action == "" {
		return
	}
	title, accept := tr("Create a draft on the destination computer?"), tr("Create draft")
	effect := tr("Transfer the reviewed prompt and permissions as a draft only. A separate Send action is required to start the session.")
	if action == "send" {
		title, accept = tr("Send the unchanged draft and start the session?"), tr("Send")
		effect = fmt.Sprintf(tr("Child session: %s\nDraft generation: %d\nThis starts execution on the destination computer."), v.ID, *v.DraftGeneration)
	}
	b.Append(button(accept+"…", func() {
		message := h.target.identity() + "\n" + settings + tr("\nHandoff: ") + v.HandoffID + tr("\nDigest: ") + v.Digest + "\n" + effect + "\n\n" + v.Prompt
		h.confirm(title, message, accept, func() { h.perform(v, action) })
	}))
}

func handoffWriteWarning() string {
	return tr("Enable receiving handoffs on this computer. Update the CLI, daemon, desktop and iPhone apps on every device and check your backup first. After the first write, downgrades are unsupported. Disabling writes preserves existing links.")
}

func (p peerPage) handoffWrites(b *gtk.Box) {
	b.Append(label(tr("Receive handoffs on this computer"), "heading"))
	warning := handoffWriteWarning()
	b.Append(paragraph(warning, "dim-label"))
	controls := column(6)
	b.Append(controls)
	var change func(string)
	change = func(action string) {
		clear(controls)
		controls.Append(paragraph(tr("Checking handoff writes…")))
		if p.w.changingHandoffWrites {
			// A previous visit is still committing the writer setting.
			glib.TimeoutAdd(200, func() bool {
				if !p.live() {
					return false
				}
				if p.w.changingHandoffWrites {
					return true
				}
				change("status")
				return false
			})
			return
		}
		args := params{"action": action}
		if action == "enable" {
			args["allReadersUpdated"] = true
		}
		if action != "status" {
			p.w.changingHandoffWrites = true
			p.w.rpc("remote.handoffWrites", args, nil, func(err error) {
				p.w.changingHandoffWrites = false
				if err != nil {
					p.w.notice(errorText(err))
				}
				if p.live() {
					change("status")
				}
			})
			return
		}
		var result struct{ Enabled bool }
		p.call("remote.handoffWrites", args, &result, func(err error) {
			clear(controls)
			if err != nil {
				controls.Append(paragraph(errorText(err), "error"))
				controls.Append(button(tr("Check status"), func() { change("status") }))
				return
			}
			if result.Enabled {
				controls.Append(row(8, label(tr("Writes enabled")), button(tr("Disable"), func() { change("disable") })))
				return
			}
			controls.Append(row(8, label(tr("Writes disabled")), button(tr("Enable…"), func() {
				p.confirm(tr("Have you updated all readers?"), warning, tr("I updated all readers — enable"), func() { change("enable") })
			})))
		})
	}
	change("status")
}
