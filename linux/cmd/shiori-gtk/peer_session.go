package main

import (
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
	sheet, b := p.sheet("Computer details")
	b.Append(paragraph(target.identity()))
	details := column(8)
	var refresh *gtk.Button
	load := func() {
		refresh.SetSensitive(false)
		clear(details)
		details.Append(paragraph("Checking connection…"))
		var result peerCheck
		sheet.call("targets.check", target.args(), &result, func(err error) {
			refresh.SetSensitive(true)
			clear(details)
			if err != nil {
				details.Append(paragraph(err.Error(), "error"))
				return
			}
			if result.MachineID != target.MachineID {
				details.Append(paragraph("The computer identity changed. Refresh the registration list.", "error"))
				return
			}
			details.Append(paragraph("Connected  ·  Current access: "+result.Scope, "heading"))
			details.Append(label("Projects", "heading"))
			canRun := result.Scope == "execute" || result.Scope == "full"
			if !canRun {
				details.Append(paragraph("Execute or Full access is required to run a session.", "dim-label"))
			}
			if len(result.Projects) == 0 {
				details.Append(paragraph("No projects available.", "dim-label"))
			}
			for _, project := range result.Projects {
				run := button("Run…", func() { sheet.runTarget(target, project, result.Scope) })
				run.SetSensitive(canRun)
				handoff := button("Hand off…", func() { sheet.prepareHandoff(target, project, result.Scope) })
				handoff.SetSensitive(canRun)
				details.Append(row(8, paragraph(project.Name+"\n"+project.Cwd), run, handoff))
			}
			details.Append(label("Sessions on this computer", "heading"))
			if len(result.Sessions) == 0 {
				details.Append(paragraph("No sessions available.", "dim-label"))
			}
			for _, session := range result.Sessions {
				summary := session.Title + "\n" + session.Provider + "  ·  " + session.Status + "\n" + session.ID
				details.Append(row(8, paragraph(summary), button("View…", func() {
					sheet.targetSession(target, result.Scope, session.ID, "")
				})))
			}
		})
	}
	refresh = button("Refresh connection and sessions", load)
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
		modeBox.Append(namedField("Permissions", dropdown(modes, mode, modeName, func(m string) { mode = m })))
	}
	choose(provider)
	providers := dropdown([]string{"codex", "pi", "agy", "claude", "cursor"}, provider, func(id string) string { return providerName(id) + " (" + id + ")" }, choose)
	return column(8, namedField("Provider", providers), modeBox, paragraph("The project must allow remote execution. Inherit requires separate permission on the other computer.", "dim-label")), func() (string, string) { return provider, mode }
}

func (p peerPage) runTarget(target peerTarget, project peerProject, scope string) {
	sheet, b := p.sheet("Run a remote session")
	starting := false
	sheet.win.ConnectCloseRequest(func() bool { return starting })
	destination := "Computer: " + target.identity() + "\nProject: " + project.Name + "\n" + project.Cwd + "\nProject ID: " + project.ID
	b.Append(paragraph(destination))
	agent, selection := peerAgentFields()
	prompt, area := textArea("", 120)
	form := column(8, agent, label("Prompt"), area)
	b.Append(form)
	status := paragraph("")
	b.Append(status)
	form.Append(button("Review and run…", func() {
		text := body(prompt)
		if strings.TrimSpace(text) == "" {
			status.SetText("Enter a prompt.")
			return
		}
		provider, mode := selection()
		args := target.args()
		args["projectId"], args["provider"], args["permissionMode"], args["prompt"] = project.ID, provider, mode, text
		sheet.confirm("Start a remote session?", destination+"\nProvider: "+provider+"\nPermissions: "+mode+"\nPrompt:\n"+text, "Run", func() {
			if starting {
				return
			}
			starting = true
			form.SetSensitive(false)
			status.SetText("Starting session…")
			var result struct {
				ID, Problem string
				Sent        bool
			}
			sheet.call("targets.run", args, &result, func(err error) {
				starting = false
				if err != nil || result.ID == "" {
					message := "The result is unknown. Refresh sessions on the computer before trying again. Nothing will be resent automatically."
					if err != nil {
						message += "\n" + err.Error()
					}
					status.SetText(message)
					return
				}
				note := ""
				if !result.Sent {
					note = "Session created. Prompt delivery was not confirmed. Check the session before retrying.\n" + result.Problem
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
	Approvals                                   []struct {
		RequestID, Title, Command string
		Options                   []struct{ OptionID, Name string }
	}
}

func (p peerPage) targetSession(target peerTarget, scope, id, note string) {
	sheet, b := p.sheet("Remote session")
	identity := "Computer: " + target.identity() + "\nSession ID: " + id
	b.Append(paragraph(identity))
	if note != "" {
		b.Append(paragraph(note, "error"))
	}
	answerStatus := paragraph("")
	content := column(8)
	var refresh *gtk.Button
	var load func()
	load = func() {
		refresh.SetSensitive(false)
		clear(content)
		content.Append(paragraph("Loading session…"))
		args := target.args()
		args["id"] = id
		var session peerSession
		sheet.call("targets.session", args, &session, func(err error) {
			refresh.SetSensitive(true)
			clear(content)
			if err != nil {
				content.Append(paragraph(err.Error(), "error"))
				return
			}
			if id != session.ID {
				content.Append(paragraph("Unexpected session ID. Refresh the session list.", "error"))
				return
			}
			content.Append(paragraph(session.Title+"\n"+session.Provider+"  ·  "+session.Status, "heading"))
			content.Append(label("Pending approvals", "heading"))
			if len(session.Approvals) == 0 {
				content.Append(paragraph("No pending approvals.", "dim-label"))
			}
			canAnswer := scope == "full" && session.CanAnswer && session.TurnID != ""
			if len(session.Approvals) > 0 && !canAnswer {
				content.Append(paragraph("Only devices with Full access can answer an active request. Refresh the connection after changing access.", "dim-label"))
			}
			for _, request := range session.Approvals {
				description := request.Title + "\nRequest ID: " + request.RequestID
				if request.Command != "" {
					description += "\nCommand:\n" + request.Command
				}
				content.Append(paragraph(description))
				for _, option := range request.Options {
					choice := option.Name + " (" + option.OptionID + ")"
					choose := button("Choose…", func() {
						message := identity + "\nTurn ID: " + session.TurnID + "\n" + description + "\nAnswer: " + choice
						sheet.confirm("Send this answer?", message, "Send answer", func() {
							refresh.SetSensitive(false)
							content.SetSensitive(false)
							answerStatus.SetText("Sending answer…")
							response := target.args()
							response["id"], response["turnId"] = id, session.TurnID
							response["requestId"], response["optionId"] = request.RequestID, option.OptionID
							sheet.call("targets.answer", response, nil, func(err error) {
								content.SetSensitive(true)
								if err != nil {
									answerStatus.SetText("Answer not confirmed. Check the refreshed request before retrying.\n" + err.Error())
								} else {
									answerStatus.SetText("Answer sent.")
								}
								load()
							})
						})
					})
					choose.SetSensitive(canAnswer && request.RequestID != "" && option.OptionID != "")
					content.Append(row(6, paragraph(choice), choose))
				}
			}
			content.Append(label("Latest reply", "heading"))
			if session.Truncated {
				content.Append(paragraph("This turn is shortened. Open it on the other computer for full details."))
			}
			if session.Output == "" {
				content.Append(paragraph("No reply yet.", "dim-label"))
			} else {
				content.Append(paragraph(session.Output))
			}
		})
	}
	refresh = button("Refresh session", load)
	b.Append(refresh)
	b.Append(answerStatus)
	b.Append(content)
	sheet.win.Present()
	load()
}
