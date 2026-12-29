package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"
)

// An editor belongs to a session, not to whichever row is currently selected.
// GTK owns it. Workers receive immutable snapshots and post their results back.
type editor struct {
	id, project, cwd, mode          string
	value, saved                    domain.Draft
	modelBaseline                   *domain.Draft
	generation                      uint64
	busy, running, awaiting, taking bool
	unavailable, modelChosen        bool
	sendConflict                    bool
	sending                         *submission
	remoteID                        string
	remoteTarget                    peerTarget
	problem                         string
}

type submission struct {
	draft  domain.Draft
	queue  bool
	remote *peerRun
}

type peerRun struct {
	target        peerTarget
	project, mode string
}

type editRequest struct {
	method string
	args   params
	draft  domain.Draft
}

func editSession(s session) *editor {
	d := s.draft()
	return &editor{id: s.ID, cwd: s.Cwd, value: d, saved: d, generation: s.Generation, running: s.Running()}
}

func (e *editor) dirty() bool { return !sameDraft(e.value, e.saved) }

func (e *editor) update(d domain.Draft) { e.value = d }

// Only fresh snapshots requested after the last write may rebase this editor.
func (e *editor) observe(s session) {
	if e.busy || e.sending != nil {
		return
	}
	e.awaiting = false
	e.running = s.Running()
	if e.sendConflict && s.CrashRecovery != nil && s.CrashRecovery.Reason == "approval_outcome_unknown" {
		e.problem = tr("Choose Review unresolved approvals, check for side effects, then Mark reviewed. Check the conversation and queue before sending your draft again.")
	}
	if e.dirty() || e.problem != "" {
		if e.generation != s.Generation && e.problem == "" {
			e.problem = tr("The draft changed elsewhere. Review it before replacing either version.")
		}
		return
	}
	*e = *editSession(s)
}

func (e *editor) submit() bool {
	if e.problem != "" || e.sending != nil || e.awaiting || e.taking || !domain.HasPrompt(e.value.Prompt, e.value.Attachments) {
		return false
	}
	e.sending = &submission{draft: e.value, queue: e.running}
	e.value.Prompt = ""
	e.value.Attachments = nil
	return true
}

// A send waits for an outstanding autosave. It uses the exact generation
// returned for the submitted snapshot, never a generation from a later read.
func (e *editor) next(keep bool) *editRequest {
	if e.busy || e.awaiting || e.problem != "" {
		return nil
	}
	out := e.sending
	d := e.value
	if out != nil {
		d = out.draft
	}
	var r editRequest
	switch {
	case out != nil && out.queue:
		r = editRequest{"threads.enqueue", params{"id": e.id, "prompt": d.Prompt, "attachments": d.Attachments}, d}
	case e.running:
		return nil
	case e.id == "":
		if !keep && !domain.HasPrompt(d.Prompt, d.Attachments) {
			return nil
		}
		args := params{"draft": d}
		if e.project != "" {
			args["projectId"] = e.project
		} else {
			args["cwd"] = e.cwd
		}
		if e.mode != "" {
			args["permissionMode"] = e.mode
		}
		r = editRequest{"threads.createDraft", args, d}
	case !sameDraft(e.saved, d) || out != nil && e.generation == 0:
		r = editRequest{"threads.saveDraft", params{"id": e.id, "expectedDraftGeneration": e.generation, "draft": d}, d}
	case out != nil && out.remote != nil:
		peer := out.remote
		args := peer.target.args()
		args["projectId"], args["permissionMode"], args["draft"] = peer.project, peer.mode, d
		r = editRequest{"targets.run", args, d}
	case out != nil:
		r = editRequest{"threads.send", params{"id": e.id, "draftGeneration": e.generation}, d}
	default:
		return nil
	}
	e.busy = true
	return &r
}

// Restore the pending prompt without erasing anything typed after Send.
// A transport failure can be ambiguous. Pause all writes until reviewed.
func (e *editor) failed(err error) {
	var rpc *socketclient.RPCError
	e.sendConflict = e.sending != nil && errors.As(err, &rpc) && rpc.Code == "conflict"
	if e.sending != nil {
		d := e.sending.draft
		if e.value.Prompt != "" {
			if d.Prompt != "" {
				d.Prompt = strings.TrimRight(d.Prompt, "\n") + "\n\n"
			}
			d.Prompt += e.value.Prompt
		}
		d.Attachments = append(slices.Clone(d.Attachments), e.value.Attachments...)
		e.update(d)
		e.sending = nil
	}
	e.problem = errorText(err)
}

func (e *editor) complete(r *editRequest, result mutation, err error) {
	e.busy = false
	if r.method == "targets.run" {
		if err != nil || !domain.ValidID(result.ID) {
			message := tr("The result is unknown. Refresh sessions on the computer before trying again. Nothing will be resent automatically.")
			if err != nil {
				message += "\n" + errorText(err)
			}
			e.failed(errors.New(message))
		} else if !result.Sent {
			e.remoteID, e.remoteTarget = result.ID, e.sending.remote.target
			e.failed(errors.New(tr("Session created. Prompt delivery was not confirmed. Check the session before retrying.\n") + result.ID + "\n" + problemText(result.Problem)))
		} else {
			// Keep the local generation until the cleared draft or subsequent
			// edits are saved. This prompt ran only on the peer.
			e.sending = nil
		}
		return
	}
	if err == nil {
		switch r.method {
		case "threads.createDraft", "threads.saveDraft":
			if !domain.ValidID(result.ID) || e.id != "" && result.ID != e.id || result.DraftGeneration == 0 {
				err = errors.New(tr("Invalid draft acknowledgement"))
				break
			}
			e.id = result.ID
			e.generation = result.DraftGeneration
			e.saved = r.draft
			return
		case "threads.enqueue", "threads.send":
			if result.ID != e.id || r.method == "threads.enqueue" && result.MessageID == "" || r.method == "threads.send" && result.TurnID == "" {
				err = fmt.Errorf(tr("Missing %s acknowledgement"), r.method)
				break
			}
			// A queued message with a start error was still persisted.
			e.sending = nil
			if r.method == "threads.send" {
				e.saved = r.draft
				e.saved.Prompt = ""
				e.saved.Attachments = nil
				e.generation = 0
			}
			e.awaiting = true
			return
		}
	}
	e.failed(err)
}

// A queue edit moves the original message into the current input. A lost
// acknowledgement may mean it was removed. Keep a reviewable local copy when
// neither the queue nor completed history can confirm where the message went.
func (e *editor) takeMessage(m domain.QueuedMessage, fresh *session, err error) {
	e.busy, e.taking = false, false
	if err != nil {
		if fresh != nil {
			for _, item := range fresh.QueuedMessages {
				if item.ID == m.ID {
					return
				}
			}
			for _, t := range fresh.Turns {
				if t.ID == m.ID {
					return
				}
				for _, event := range t.Events {
					if event["type"] == "raw" && event["subtype"] == "steer" && event["queueMessageId"] == m.ID {
						return
					}
				}
			}
		}
		e.problem = tr("Queue edit could not be confirmed. Check the queue before sending again. ") + errorText(err)
	}
	d := e.value
	if d.Prompt != "" && m.Prompt != "" {
		d.Prompt = "\n\n" + d.Prompt
	}
	d.Prompt = m.Prompt + d.Prompt
	d.Attachments = append(slices.Clone(m.Attachments), d.Attachments...)
	e.update(d)
}

func (e *editor) review(s session, keep bool) {
	if e.id == "" {
		e.problem = ""
		e.sendConflict = false
		if !keep {
			e.update(e.saved)
		}
		return
	}
	d := e.value
	*e = *editSession(s)
	if keep {
		e.update(d)
	}
}
