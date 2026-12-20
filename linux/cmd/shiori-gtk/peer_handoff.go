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
	b.Append(paragraph("Destination: " + target.identity()))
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
		h.status.SetText("The daemon connection changed. Reopen Computers and use Check in Saved handoffs.")
		return false
	}
	if !connected() {
		return
	}
	h.busy = true
	h.content.SetSensitive(false)
	h.status.SetText("Working…")
	h.call(method, args, result, func(err error) {
		h.busy = false
		h.content.SetSensitive(true)
		h.status.SetText("")
		if !connected() {
			return
		}
		if err != nil {
			h.status.SetText(err.Error() + "\nUse Check in Saved handoffs to verify the result. Nothing is sent or retried automatically.")
			return
		}
		done()
	})
}

func handoffSources(sessions []session, targetID, selected string) ([]session, int) {
	var sources []session
	index := 0
	for _, s := range sessions {
		if s.ID == "" || s.OwnerMachineID == "" || s.OwnerMachineID == targetID ||
			s.RewindTurnID != "" || s.QueuedCount != 0 || len(s.QueuedMessages) > 0 ||
			(s.Status != "idle" && s.Status != "stopped") || s.FinishedTurnCount == 0 {
			continue
		}
		if s.ID == selected {
			index = len(sources)
		}
		sources = append(sources, s)
	}
	return sources, index
}

func (p peerPage) prepareHandoff(target peerTarget, project peerProject, scope string) {
	h := p.newHandoff(target, scope, "Hand off a session")
	var local struct{ MachineID string }
	h.request("app.status", nil, &local, func() {
		if local.MachineID == "" {
			h.status.SetText("Cannot identify this computer.")
			return
		}
		sources, index := handoffSources(p.w.sessions, target.MachineID, p.w.sel)
		if len(sources) == 0 {
			h.status.SetText("No completed or stopped sessions are available. Sessions owned by the destination cannot be handed off to it.")
			return
		}
		b := h.content
		b.Append(paragraph("Project: " + project.Name + "\n" + project.Cwd + "\nProject ID: " + project.ID))
		ids := make([]string, len(sources))
		for i := range sources {
			ids[i] = strconv.Itoa(i)
		}
		identity := paragraph("")
		snapshot := check("Use history as of the last sync", false)
		selectSource := func(key string) {
			index, _ = strconv.Atoi(key)
			s := sources[index]
			identity.SetText(s.name() + "\nSession ID: " + s.ID + "\nOwner: " + s.OwnerMachineID)
			snapshot.SetActive(false)
			snapshot.SetVisible(s.OwnerMachineID != local.MachineID)
		}
		selectSource(ids[index])
		picker := dropdown(ids, ids[index], func(key string) string {
			i, _ := strconv.Atoi(key)
			s := sources[i]
			return fmt.Sprintf("%d. %.34s  ·  %.12s", i+1, s.name(), s.ref())
		}, selectSource)
		b.Append(label("Source session"))
		b.Append(picker)
		b.Append(identity)
		b.Append(snapshot)
		agent, selection := peerAgentFields()
		b.Append(agent)
		turns := 3
		b.Append(namedField("Recent turns", dropdown([]string{"1", "2", "3"}, "3", nil, func(n string) { turns, _ = strconv.Atoi(n) })))
		instruction, area := textArea("", 100)
		b.Append(label("Next instruction"))
		b.Append(area)
		b.Append(paragraph("Preparing saves the full prompt on this computer for review. Nothing is transferred yet.", "dim-label"))
		b.Append(button("Prepare preview", func() {
			source := sources[index]
			remote := source.OwnerMachineID != local.MachineID
			if remote && !snapshot.Active() {
				h.status.SetText("Confirm that the last synced history may be out of date.")
				return
			}
			text := body(instruction)
			if strings.TrimSpace(text) == "" {
				h.status.SetText("Enter the next instruction.")
				return
			}
			args := target.args()
			args["sourceId"], args["sourceMachineId"] = source.ID, source.OwnerMachineID
			args["projectId"], args["nextInstruction"] = project.ID, text
			args["provider"], args["permissionMode"] = selection()
			args["turns"], args["snapshot"] = turns, remote
			var v handoffPreview
			h.request("targets.prepareHandoff", args, &v, func() {
				if v.SourceID != source.ID || v.SourceMachineID != source.OwnerMachineID || v.Snapshot != remote ||
					v.ProjectID != project.ID || v.Provider != args["provider"] || v.PermissionMode != args["permissionMode"] {
					h.status.SetText("Unexpected handoff details. Check Saved handoffs.\n" + v.Problem)
					return
				}
				h.show(&v)
			})
		}))
	})
}

func (p peerPage) savedHandoffs(target peerTarget) {
	h := p.newHandoff(target, target.Scope, "Saved handoffs")
	var saved struct {
		Items []struct{ HandoffID, SourceID, CreatedAt string }
	}
	h.request("targets.listHandoffs", target.args(), &saved, func() {
		if len(saved.Items) == 0 {
			h.status.SetText("No saved handoffs for this computer.")
		}
		for _, item := range saved.Items {
			v := &handoffPreview{HandoffID: item.HandoffID, SourceID: item.SourceID}
			h.content.Append(row(6, paragraph(item.CreatedAt+"\nSource: "+item.SourceID+"\nHandoff: "+item.HandoffID),
				button("Check", func() { h.perform(v, "check") })))
		}
	})
}

func (h *handoffSheet) perform(v *handoffPreview, action string) {
	if h.busy || (action != "check" && (h.current != v || v.action() != action)) {
		return
	}
	h.current = nil
	clear(h.content)
	h.content.Append(paragraph("Handoff: " + v.HandoffID))
	h.content.Append(button("Check", func() { h.perform(v, "check") }))
	var next handoffPreview
	h.request("targets.handoff", v.args(h.target, action), &next, func() {
		if next.HandoffID != v.HandoffID || next.SourceID != v.SourceID || (v.Digest != "" && next.Digest != v.Digest) {
			h.status.SetText("Unexpected handoff result. Reopen Saved handoffs and check again.\n" + next.Problem)
			return
		}
		h.show(&next)
	})
}

func (h *handoffSheet) show(v *handoffPreview) {
	b := h.content
	clear(b)
	h.current = v
	b.Append(paragraph("State: " + v.State + "\nHandoff: " + v.HandoffID))
	if v.Problem != "" {
		b.Append(paragraph(v.Problem+"\nUse Check to verify the result before continuing.", "error"))
	}
	if v.State == "changed" {
		b.Append(paragraph("The draft changed. Review it on the destination computer.", "error"))
	}
	if v.State == "unknown" {
		b.Append(paragraph("The result is unknown. Use Check before taking further action.", "error"))
	}
	b.Append(button("Check", func() { h.perform(v, "check") }))
	if v.ID != "" {
		b.Append(row(6, paragraph("Child session: "+v.ID), button("View session…", func() {
			h.targetSession(h.target, h.scope, v.ID, v.Problem)
		})))
	}
	b.Append(paragraph(fmt.Sprintf("Source: %s\nOwner: %s\nSequence: %d  ·  Last turn: %s", v.SourceID, v.SourceMachineID, v.SourceSequence, v.LastTurnID)))
	if v.Snapshot {
		b.Append(paragraph("Snapshot from the last sync. Newer changes on the source computer are not included.", "warning"))
	}
	settings := "Project ID: " + v.ProjectID + "\nWorking directory: " + v.Cwd
	if len(v.AdditionalDirs) > 0 {
		settings += "\nAdditional directories:\n" + strings.Join(v.AdditionalDirs, "\n")
	}
	if v.Revision != "" {
		settings += "\nRevision: " + v.Revision
	}
	settings += "\nWorktree: " + v.Worktree + "\nProvider: " + v.Provider + "\nPermissions: " + v.PermissionMode
	b.Append(paragraph(settings))
	b.Append(paragraph("Checkouts are not synchronized. The two computers may edit files concurrently on different branches. Review the full prompt for secrets. A copy is saved locally.", "warning"))
	if v.Omitted {
		b.Append(paragraph("Some earlier turns, attachments or generated prompts were omitted.", "warning"))
	}
	b.Append(paragraph(fmt.Sprintf("Digest: %s\nFull prompt  ·  %d protobuf bytes", v.Digest, v.Size)))
	view, area := textArea(v.Prompt, 260)
	view.SetEditable(false)
	b.Append(area)
	action := v.action()
	if action == "" {
		return
	}
	title, accept := "Create a draft on the destination computer?", "Create draft"
	effect := "Transfer the reviewed prompt and permissions as a draft only. A separate Send action is required to start the session."
	if action == "send" {
		title, accept = "Send the unchanged draft and start the session?", "Send"
		effect = fmt.Sprintf("Child session: %s\nDraft generation: %d\nThis starts execution on the destination computer.", v.ID, *v.DraftGeneration)
	}
	b.Append(button(accept+"…", func() {
		message := h.target.identity() + "\n" + settings + "\nHandoff: " + v.HandoffID + "\nDigest: " + v.Digest + "\n" + effect
		h.confirm(title, message, accept, func() { h.perform(v, action) })
	}))
}

func (p peerPage) handoffWrites(b *gtk.Box) {
	b.Append(label("Receive handoffs on this computer", "heading"))
	const warning = "Update every history reader on all devices, including the CLI, daemon, desktop and iPhone apps, before enabling writes. Downgrades are unsupported after the first write. Disabling writes preserves existing events."
	b.Append(paragraph(warning, "dim-label"))
	controls := column(6)
	b.Append(controls)
	var change func(string)
	change = func(action string) {
		clear(controls)
		controls.Append(paragraph("Checking handoff writes…"))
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
					p.w.notice(err.Error())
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
				controls.Append(paragraph(err.Error(), "error"))
				controls.Append(button("Check status", func() { change("status") }))
				return
			}
			if result.Enabled {
				controls.Append(row(8, label("Writes enabled"), button("Disable", func() { change("disable") })))
				return
			}
			controls.Append(row(8, label("Writes disabled"), button("Enable…", func() {
				p.confirm("Have you updated all readers?", warning, "I updated all readers — enable", func() { change("enable") })
			})))
		})
	}
	change("status")
}
