package main

import (
	"path/filepath"
	"strings"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type peerProject struct{ ID, Name, Cwd string }
type peerCheck struct {
	MachineID, Scope string
	Projects         []peerProject
	Sessions         []struct{ ID, Title, Status, Provider string }
}

func (p peerPage) checkTarget(target peerTarget) {
	sheet, b := p.sheet(tr("Computer details"))
	b.Append(paragraph(target.identity()))
	details := column(8)
	var refresh *gtk.Button
	load := func() {
		refresh.SetSensitive(false)
		clear(details)
		details.Append(paragraph(tr("Checking connection…")))
		var result peerCheck
		sheet.call("targets.check", target.args(), &result, func(err error) {
			refresh.SetSensitive(true)
			clear(details)
			if err != nil {
				details.Append(paragraph(errorText(err), "error"))
				return
			}
			if result.MachineID != target.MachineID {
				details.Append(paragraph(tr("The computer identity changed. Refresh the registration list."), "error"))
				return
			}
			details.Append(paragraph(tr("Connected  ·  Current access: ")+peerScopeName(result.Scope), "heading"))
			details.Append(label(tr("Projects"), "heading"))
			canRun := result.Scope == "execute" || result.Scope == "full"
			if !canRun {
				details.Append(paragraph(tr("Execute or Full access is required to run a session."), "dim-label"))
			}
			if len(result.Projects) == 0 {
				details.Append(paragraph(tr("No projects available."), "dim-label"))
			}
			for _, project := range result.Projects {
				run := button(tr("Run…"), func() { sheet.runTarget(target, project, result.Scope) })
				run.SetSensitive(canRun)
				handoff := button(tr("Hand off…"), func() { sheet.prepareHandoff(target, project, result.Scope) })
				handoff.SetSensitive(canRun)
				details.Append(row(8, paragraph(project.Name+"\n"+project.Cwd), run, handoff))
			}
			details.Append(label(tr("Sessions on this computer"), "heading"))
			if len(result.Sessions) == 0 {
				details.Append(paragraph(tr("No sessions available."), "dim-label"))
			}
			for _, session := range result.Sessions {
				summary := session.Title + "\n" + providerName(session.Provider) + "  ·  " + statusText(session.Status) + "\n" + session.ID
				details.Append(row(8, paragraph(summary), button(tr("View…"), func() {
					sheet.targetSession(target, result.Scope, session.ID, "")
				})))
			}
		})
	}
	refresh = button(tr("Refresh connection and sessions"), load)
	b.Append(refresh)
	b.Append(details)
	sheet.win.Present()
	load()
}

// Local permission menus include modes that the remote API does not accept.
var peerModes = map[string][]string{
	"codex":  {"sandbox_read_only", "sandbox_workspace_write", "inherit"},
	"pi":     {"tools_read_only", "inherit"},
	"agy":    {"agy_plan", "agy_accept_edits", "agy_auto", "inherit"},
	"claude": {"claude_plan", "claude_accept_edits", "claude_auto", "inherit"},
	"cursor": {"cursor_ask", "cursor_plan", "cursor_sandbox", "inherit"},
}

func peerAgentFields() (*gtk.Box, func() (string, string)) {
	modeBox := column(4)
	provider, mode := "codex", ""
	choose := func(next string) {
		provider = next
		modes := peerModes[next]
		mode = modes[0]
		clear(modeBox)
		modeBox.Append(namedField(tr("Permissions"), dropdown(modes, mode, modeName, func(m string) { mode = m })))
	}
	choose(provider)
	providers := dropdown([]string{"codex", "pi", "agy", "claude", "cursor"}, provider, func(id string) string { return providerName(id) + " (" + id + ")" }, choose)
	return column(8, namedField(tr("Provider"), providers), modeBox, paragraph(tr("The project must allow remote execution. Inherit requires separate permission on the other computer."), "dim-label")), func() (string, string) { return provider, mode }
}

func (p peerPage) runTarget(target peerTarget, project peerProject, scope string) {
	sheet, b := p.sheet(tr("Run a remote session"))
	starting := false
	sheet.win.ConnectCloseRequest(func() bool { return starting })
	destination := tr("Computer: ") + target.identity() + tr("\nProject: ") + project.Name + "\n" + project.Cwd + tr("\nProject ID: ") + project.ID
	b.Append(paragraph(destination))
	agent, selection := peerAgentFields()
	prompt, area := textArea("", 120)
	form := column(8, agent, label(tr("Prompt")), area)
	b.Append(form)
	status := paragraph("")
	b.Append(status)
	form.Append(button(tr("Review and run…"), func() {
		text := body(prompt)
		if strings.TrimSpace(text) == "" {
			status.SetText(tr("Enter a prompt."))
			return
		}
		provider, mode := selection()
		args := target.args()
		args["projectId"], args["provider"], args["permissionMode"], args["prompt"] = project.ID, provider, mode, text
		sheet.confirm(tr("Start a remote session?"), destination+tr("\nProvider: ")+providerName(provider)+tr("\nPermissions: ")+modeName(mode)+tr("\nPrompt:\n")+text, tr("Run"), func() {
			if starting {
				return
			}
			starting = true
			form.SetSensitive(false)
			status.SetText(tr("Starting session…"))
			var result struct {
				ID, Problem string
				Sent        bool
			}
			sheet.call("targets.run", args, &result, func(err error) {
				starting = false
				if err != nil || result.ID == "" {
					message := tr("The result is unknown. Refresh sessions on the computer before trying again. Nothing will be resent automatically.")
					if err != nil {
						message += "\n" + errorText(err)
					}
					status.SetText(message)
					return
				}
				note := ""
				if !result.Sent {
					note = tr("Session created. Prompt delivery was not confirmed. Check the session before retrying.\n") + problemText(result.Problem)
				}
				sheet.win.Close()
				p.targetSession(target, scope, result.ID, note)
			})
		})
	}, "suggested-action"))
	sheet.win.Present()
}

type peerSession struct {
	ID, Title, Status, Provider, TurnID, Output string
	CanAnswer, Truncated                        bool
	Approvals                                   []liveApproval
}

func (p peerPage) targetSession(target peerTarget, scope, id, note string) {
	sheet, b := p.sheet(tr("Remote session"))
	identity := tr("Computer: ") + target.identity() + tr("\nSession ID: ") + id
	b.Append(paragraph(identity))
	if note != "" {
		b.Append(paragraph(note, "error"))
	}
	answerStatus := paragraph("")
	content := column(8)
	var refresh *gtk.Button
	var load func()
	ref := liveRef{target.MachineID, id}
	load = func() {
		refresh.SetSensitive(false)
		clear(content)
		content.Append(paragraph(tr("Loading session…")))
		if p.w.localStatus.MachineID == "" {
			var local liveLocal
			core := p.w.core
			sheet.call("app.status", nil, &local, func(err error) {
				if core != p.w.core || err != nil || local.MachineID == "" || !filepath.IsAbs(local.StateRoot) {
					refresh.SetSensitive(true)
					clear(content)
					content.Append(paragraph(daemonAdvice(), "error"))
					return
				}
				p.w.localStatus = local
				load()
			})
			return
		}
		st := p.w.liveStateFor(ref)
		args := target.args()
		args["id"] = id
		pending := st.pending
		var session peerSession
		sheet.call("targets.session", args, &session, func(err error) {
			refresh.SetSensitive(true)
			clear(content)
			if st.storageErr != nil {
				content.Append(paragraph(tr("Cannot access the local operation record. Check local directory permissions."), "error"))
			} else if st.busy {
				content.Append(paragraph(tr("Sending…")))
			} else if st.pending != nil {
				sheet.reviewPending(content, st, target.DeviceID, func() bool {
					return err == nil && id == session.ID && pending == st.pending &&
						p.w.liveStates[ref] == st && p.w.core != nil && p.w.core.Daemon()
				}, load)
			}
			if err != nil {
				content.Append(paragraph(errorText(err), "error"))
				return
			}
			if id != session.ID {
				content.Append(paragraph(tr("Unexpected session ID. Refresh the session list."), "error"))
				return
			}
			content.Append(paragraph(session.Title+"\n"+providerName(session.Provider)+"  ·  "+statusText(session.Status), "heading"))
			content.Append(label(tr("Pending approvals"), "heading"))
			if len(session.Approvals) == 0 {
				content.Append(paragraph(tr("No pending approvals."), "dim-label"))
			}
			canAnswer := scope == "full" && session.CanAnswer && session.TurnID != ""
			if len(session.Approvals) > 0 && !canAnswer {
				content.Append(paragraph(tr("Only devices with Full access can answer an active request. Refresh the connection after changing access."), "dim-label"))
			}
			for _, request := range session.Approvals {
				description := request.description()
				content.Append(paragraph(description))
				for _, option := range request.Options {
					choice := option.label()
					choose := button(tr("Choose…"), func() {
						message := identity + tr("\nTurn ID: ") + session.TurnID + "\n" + description + tr("\nAnswer: ") + choice
						sheet.confirm(tr("Send this answer?"), message, tr("Send answer"), func() {
							if st.locked() || p.w.liveStates[ref] != st || p.w.core == nil || !p.w.core.Daemon() || p.w.localStatus.MachineID == "" {
								load()
								return
							}
							refresh.SetSensitive(false)
							content.SetSensitive(false)
							answerStatus.SetText(tr("Sending answer…"))
							c := liveControl{liveTarget: liveTarget{liveRef: ref, Name: target.Name, DeviceID: target.DeviceID}, Action: "answer", TurnID: session.TurnID, RequestID: request.RequestID, OptionID: option.OptionID}
							p.w.issueLive(st, c, "targets.answer", func(reply liveResult) {
								if !sheet.live() {
									return
								}
								content.SetSensitive(true)
								if reply.Outcome == "accepted" {
									answerStatus.SetText(tr("Answer sent."))
								} else if reply.rpcErr != nil {
									answerStatus.SetText(tr("Answer not confirmed. Check the refreshed request before retrying.\n") + errorText(reply.rpcErr))
								} else {
									answerStatus.SetText(st.message)
								}
								load()
							})
						})
					})
					choose.SetSensitive(canAnswer && !st.locked() && request.RequestID != "" && option.OptionID != "")
					content.Append(row(6, paragraph(choice), choose))
				}
			}
			content.Append(label(tr("Latest reply"), "heading"))
			if session.Truncated {
				content.Append(paragraph(tr("This turn is shortened. Open it on the other computer for full details.")))
			}
			if session.Output == "" {
				content.Append(paragraph(tr("No reply yet."), "dim-label"))
			} else {
				content.Append(paragraph(session.Output))
			}
		})
	}
	refresh = button(tr("Refresh session"), load)
	b.Append(refresh)
	b.Append(answerStatus)
	b.Append(content)
	sheet.win.Present()
	load()
}
