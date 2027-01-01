package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"
	"github.com/diamondburned/gotk4/pkg/glib/v2"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type peerProject struct{ ID, Name, Cwd, Branch string }
type peerCheck struct {
	MachineID, Scope string
	Projects         []peerProject
	Sessions         []struct{ ID, Title, Status, Provider, Cwd string }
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
				details.Append(paragraph(project.Name + "\n" + project.Cwd))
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
		mode = "inherit"
		clear(modeBox)
		modeBox.Append(namedField(tr("Permissions"), dropdown(modes, mode, modeName, func(m string) { mode = m })))
	}
	choose(provider)
	providers := dropdown([]string{"codex", "pi", "agy", "claude", "cursor"}, provider, func(id string) string { return providerName(id) + " (" + id + ")" }, choose)
	return column(8, namedField(tr("Provider"), providers), modeBox, paragraph(tr("The project must allow remote execution. Inherit uses the provider settings on the other computer."), "dim-label")), func() (string, string) { return provider, mode }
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
			content.Append(label(liveApprovalHeading(session.Approvals), "heading"))
			if len(session.Approvals) == 0 {
				content.Append(paragraph(tr("No pending approvals."), "dim-label"))
			}
			canAnswer := scope == "full" && session.CanAnswer && session.TurnID != ""
			if len(session.Approvals) > 0 && !canAnswer {
				content.Append(paragraph(tr("Only devices with Full access can answer an active request. Refresh the connection after changing access."), "dim-label"))
			}
			for _, request := range session.Approvals {
				card := request.card()
				content.Append(card)
				for _, option := range request.Options {
					if !request.permits(option) {
						continue
					}
					choice := option.label()
					choose := button(tr("Choose…"), func() {
						message := identity + tr("\nTurn ID: ") + session.TurnID + "\n" + request.description() + tr("\nAnswer: ") + choice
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
					card.Append(row(6, paragraph(choice), choose))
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

// Owner notifications can race an explicit pull. A registration replacement
// also reports conflict, so only wait for a pull on the original registration.
func syncPeerSession(ctx context.Context, call func(context.Context, string, any, any) error, target peerTarget, id string) error {
	wait := func() error {
		for {
			var states []peerSync
			if err := call(ctx, "sync.status", params{"name": target.Name}, &states); err != nil {
				return err
			}
			if len(states) != 1 || !states[0].matches(target) {
				return errors.New(tr("The computer identity changed. Refresh the registration list."))
			}
			if !states[0].Running {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	available := func() (bool, error) {
		var list []session
		if err := call(ctx, "threads.list", nil, &list); err != nil {
			return false, err
		}
		ref := domain.ThreadRef{MachineID: target.MachineID, ThreadID: id}
		for _, s := range list {
			if s.ID == id {
				if s.ReadOnly && s.OwnerMachineID == target.MachineID && matchesSession(s, id, &ref) {
					return true, nil
				}
				return false, errors.New(tr("Unexpected session ID. Refresh the session list."))
			}
		}
		return false, nil
	}
	for attempt := 0; ; attempt++ {
		if err := wait(); err != nil {
			return err
		}
		if ok, err := available(); err != nil || ok {
			return err
		}
		err := call(ctx, "sync.pull", target.args(), nil)
		if err == nil {
			break
		}
		// A background pull may have taken the slot after wait(). Check
		// its result before requesting the missing history once more.
		var rpc *socketclient.RPCError
		if attempt != 0 || !errors.As(err, &rpc) || !rpc.IsConflict() || !strings.HasSuffix(rpc.Message, ": History sync is running") {
			return err
		}
	}
	if ok, err := available(); err != nil {
		return err
	} else if !ok {
		return errors.New(tr("The session is not in synced history yet. Refresh or pull history again."))
	}
	return nil
}

func (w *window) openPeerSession(target peerTarget, id string, draft *editor) {
	core, selected := w.core, w.sel
	if core == nil || !core.Daemon() || !domain.ValidID(id) {
		w.notice(id + "\n" + daemonAdvice())
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(w.ctx, 31*time.Minute)
		defer cancel()
		err := syncPeerSession(ctx, core.Call, target, id)
		glib.IdleAdd(func() {
			if core != w.core {
				return
			}
			if err != nil {
				w.notice(id + "\n" + errorText(err))
				return
			}
			w.refreshPeers()
			if w.sel != selected || draft != nil && (w.edits[selected] != draft || w.destination(selected).DeviceID != target.DeviceID ||
				domain.HasPrompt(draft.value.Prompt, draft.value.Attachments) || draft.sending != nil) {
				w.refresh()
				return
			}
			w.open(id)
		})
	}()
}
