package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

// Run records the local information necessary to reconcile a committed turn.
type Run struct {
	ID              string                      `json:"id"`
	TurnID          string                      `json:"turnId"`
	Cwd             string                      `json:"cwd"`
	Owner           runner.Identity             `json:"owner"`
	ChildID         string                      `json:"acpChildId,omitempty"`
	Reaped          bool                        `json:"reaped,omitempty"`
	ApprovalVersion int                         `json:"approvalVersion"`
	Approvals       map[string]ApprovalProgress `json:"approvals"`
}

func (r Run) instanceID() string {
	if r.ChildID != "" {
		return r.ChildID
	}
	return r.ID
}

type child struct {
	Owner   runner.Identity `json:"owner"`
	Process runner.Identity `json:"process"`
}

type Started struct {
	Run         Run
	Thread      domain.Thread
	Prompt      string
	Attachments []domain.Attachment
	PriorTurns  []domain.Turn
	ForkContext string
	CodexFork   *CodexCheckpoint
}

// ActiveRunTarget identifies a local live run before routing a stop to its worker.
func (tx *Tx) ActiveRunTarget(id string) (string, string, error) {
	thread, err := tx.Get(id, nil)
	if err != nil {
		return "", "", err
	}
	if thread.ReadOnly {
		return "", "", domain.ErrReadOnly
	}
	run, err := tx.run(id)
	if err != nil {
		return "", "", err
	}
	if run == nil || !thread.Running() || len(thread.Turns) == 0 || thread.Turns[len(thread.Turns)-1].ID != run.TurnID {
		return "", "", domain.ErrConflict
	}
	if err := tx.ValidateActiveRunInstance(id, run.instanceID()); err != nil {
		return "", "", err
	}
	return run.ID, run.TurnID, nil
}

func (tx *Tx) runPath(id string) string {
	return filepath.Join(tx.store.root, "local", "runs", id+".json")
}

func (tx *Tx) childPath(run Run) string {
	return filepath.Join(tx.store.root, "local", "children", run.ID+".json")
}

func validIdentity(i runner.Identity) bool {
	return i.PID > 1 && i.PGID > 0 && i.UID >= 0 && i.StartedAt != ""
}

func (tx *Tx) run(id string) (*Run, error) {
	var r Run
	err := readJSON(tx.runPath(id), &r, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !domain.ValidID(r.ID) || !domain.ValidID(r.TurnID) ||
		!filepath.IsAbs(r.Cwd) || !validIdentity(r.Owner) || r.ChildID != "" && !domain.ValidID(r.ChildID) {
		return nil, fmt.Errorf("Invalid run record for session %s", id)
	}
	return &r, nil
}

// StartCLI consumes a saved generation once, for any provider (agy runs over
// its own ACP process from the CLI executor, not through the CLI passthrough).
func (tx *Tx) StartCLI(id string, generation uint64, owner runner.Identity, now time.Time) (Started, error) {
	return tx.startRun(id, generation, owner, now)
}

func (tx *Tx) StartCLIWithWebhook(id string, generation uint64, owner runner.Identity, now time.Time, notification WebhookNotification) (Started, error) {
	return tx.startRunWithTurnID(id, generation, owner, now, "", notification)
}

func (tx *Tx) StartUI(id string, generation uint64, owner runner.Identity, now time.Time) (Started, error) {
	return tx.startRun(id, generation, owner, now)
}

func (tx *Tx) startRun(id string, generation uint64, owner runner.Identity, now time.Time) (Started, error) {
	return tx.startRunWithTurnID(id, generation, owner, now, "")
}

func (tx *Tx) startRunWithTurnID(id string, generation uint64, owner runner.Identity, now time.Time, reservedTurnID string, notification ...WebhookNotification) (Started, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return Started{}, err
	}
	if reservedTurnID == "" {
		if err := tx.checkManualDraft(id, h); err != nil {
			return Started{}, err
		}
	}
	// Block temporarily disabled providers from launching through either the CLI or the UI.
	if domain.ProviderDisabled(local.Metadata.Provider) {
		return Started{}, domain.ProviderDisabledError(local.Metadata.Provider)
	}
	if generation <= h.generation || generation != local.Generation || local.Draft == nil {
		return Started{}, domain.ErrConflict
	}
	return tx.startDraftRun(id, h, local, generation, *local.Draft, owner, now, reservedTurnID, notification...)
}

func (tx *Tx) RetryComputerUse(id, turnID string, owner runner.Identity, now time.Time) (Started, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return Started{}, err
	}
	if local.Metadata.Provider != "codex" || local.SessionID == nil || len(h.thread.Turns) == 0 {
		return Started{}, domain.ErrConflict
	}
	turn := h.thread.Turns[len(h.thread.Turns)-1]
	if turn.ID != turnID || turn.Status != "error" || !slices.ContainsFunc(turn.Events, func(event domain.Event) bool {
		return event["type"] == "error" && event["subtype"] == domain.ComputerUseApprovalTimeout
	}) {
		return Started{}, domain.ErrConflict
	}
	generation := h.generation + 1
	if generation == 0 {
		return Started{}, domain.ErrConflict
	}
	// Keep an unsent draft newer than the retry's history entry.
	if local.Generation <= h.generation {
		local.Draft = nil
	} else if local.Draft != nil && local.Generation == generation {
		local.Generation++
		if local.Generation == 0 {
			return Started{}, domain.ErrConflict
		}
	}
	local.Generation = max(local.Generation, generation)
	retry := domain.Draft{
		Prompt: "Retry the action whose Computer Use approval timed out, then continue the previous task.",
		Fast:   local.Fast != nil && *local.Fast,
	}
	return tx.startDraftRun(id, h, local, generation, retry, owner, now, "")
}

func (tx *Tx) startDraftRun(id string, h historyThread, local *localThread, generation uint64, draft domain.Draft, owner runner.Identity, now time.Time, turnID string, notification ...WebhookNotification) (Started, error) {
	// Queued turns can precede the reviewed draft without consuming it.
	// Check the binding before preparing any run until that draft is used,
	// even after an edit has advanced its generation.
	awaitingHandoff := h.handoff != nil && (len(h.thread.Turns) == 0 || h.thread.Turns[len(h.thread.Turns)-1].PreservesHandoffDraft())
	if awaitingHandoff {
		r, err := tx.incoming(h.handoff.HandoffID)
		if err != nil {
			return Started{}, err
		}
		if err := tx.verifyHandoffLocation(r, local); err != nil {
			return Started{}, err
		}
		if generation == 1 && turnID == "" {
			turnID = r.TurnID
		}
	}
	if err := tx.checkApprovalOutcomeRecovery(id); err != nil {
		return Started{}, err
	}
	if owner, err := tx.ownership(id); err != nil || owner != nil {
		return Started{}, errors.New("The previous active run ownership must be reconciled")
	}
	if h.thread.Running() || domain.StringValue(h.thread.ArchivedAt) != nil || domain.StringValue(local.ArchivedAt) != nil {
		return Started{}, domain.ErrConflict
	}
	if !domain.HasPrompt(draft.Prompt, draft.Attachments) {
		return Started{}, domain.Invalid("Prompt is empty")
	}
	if !validIdentity(owner) {
		return Started{}, errors.New("Invalid calling process identity")
	}
	if prev, err := tx.run(id); err != nil {
		return Started{}, err
	} else if prev != nil {
		return Started{}, errors.New("The previous run record must be reconciled")
	}
	cwd, err := domain.WorkDir(local.Cwd)
	if err != nil {
		return Started{}, err
	}
	if _, err := domain.WorkDirs(local.AdditionalDirs, cwd); err != nil {
		return Started{}, err
	}
	instance, err := domain.NewID()
	if err != nil {
		return Started{}, err
	}
	if turnID == "" {
		turnID, err = domain.NewID()
		if err != nil {
			return Started{}, err
		}
	}
	if len(notification) > 0 {
		if err := tx.saveWebhookNotification(turnID, notification[0]); err != nil {
			return Started{}, err
		}
	}
	// Pi assigns its new session ID here, so check for a fresh session first.
	var priorTurns []domain.Turn
	if local.SessionID == nil && local.Rewind == nil {
		turns := h.thread.Turns
		priorTurns = turns[max(0, len(turns)-3):]
	}
	var forkContext string
	var checkpoint *CodexCheckpoint
	if local.Rewind != nil {
		prefix, err := beforePrompt(h.thread.Turns, local.Rewind.TurnID)
		if err != nil {
			return Started{}, err
		}
		local.SessionID = nil
		if len(prefix) > 0 {
			last := prefix[len(prefix)-1]
			if local.Metadata.Provider == "codex" && last.Status == "completed" {
				settings, err := tx.replySettings(h, local, last.ID)
				if err != nil {
					return Started{}, err
				}
				checkpoint = settings.Codex
			}
			forkContext, err = tx.forkContext(id, prefix, draft)
			if err != nil {
				return Started{}, err
			}
		}
	} else if local.Fork != nil && h.thread.ID == "" {
		source, settings, err := tx.forkSource(*local.Fork)
		if err != nil {
			return Started{}, err
		}
		if local.Metadata.Provider == "codex" && settings.Provider == "codex" {
			checkpoint = settings.Codex
		}
		forkContext, err = tx.forkContext(id, source.Turns, draft)
		if err != nil {
			return Started{}, err
		}
	}
	if local.Metadata.Provider == "pi" && local.SessionID == nil {
		session, err := domain.NewID()
		if err != nil {
			return Started{}, err
		}
		local.SessionID = &session
	}
	if local.Effort == nil {
		local.Effort = []byte("null")
	}
	fast := draft.Fast
	local.Fast = &fast
	if err := writeJSON(tx.localFile(id), local, false); err != nil {
		return Started{}, err
	}
	r := Run{ID: instance, TurnID: turnID, Cwd: cwd, Owner: owner, ApprovalVersion: approvalProgressVersion, Approvals: map[string]ApprovalProgress{}}
	if err := writeJSON(tx.ownershipPath(id), activeRunOwnership{Version: approvalProgressVersion, RunID: instance, TurnID: turnID}, true); err != nil {
		return Started{}, err
	}
	if err := writeJSON(tx.runPath(id), r, true); err != nil {
		return Started{}, err
	}
	at := domain.Timestamp(now)
	changes := []change{}
	if h.thread.ID == "" {
		changes = append(changes, change{Kind: "create", Thread: &local.Metadata})
	}
	events := []Event{{"running", domain.Event{"type": "status", "status": "running"}}}
	if awaitingHandoff && local.Draft != nil && local.Generation > generation {
		events[0].Value["preservesHandoffDraft"] = true
	}
	if local.Rewind != nil {
		events[0].Value["rewindTurnId"] = local.Rewind.TurnID
	}
	if h.thread.ID == "" && local.Fork != nil {
		events[0].Value["forkFrom"] = local.Fork.From
		events[0].Value["forkTurnId"] = local.Fork.TurnID
	}
	if len(draft.Attachments) > 0 {
		data, err := json.Marshal(draft.Attachments)
		if err != nil {
			return Started{}, err
		}
		// Older readers accept raw events and continue replaying the shared history.
		events = append(events, Event{ID: promptAttachmentEventID, Value: domain.Event{
			"type": "raw", "line": "The prompt includes attachments", "attachments": string(data),
		}})
	}
	changes = append(changes,
		change{Kind: "start", Start: &start{turnID, draft.Prompt, at, generation}},
		change{Kind: "events", Events: events},
	)
	if err := tx.append(id, at, changes...); err != nil {
		// The preparation may be orphaned or the directory sync may have
		// failed after publication. Leave it for replay to disambiguate.
		return Started{}, err
	}
	if err := tx.clearCrashRecovery(id); err != nil {
		return Started{}, err
	}
	thread, err := tx.Get(id, nil)
	return Started{Run: r, Thread: thread, Prompt: draft.Prompt, Attachments: draft.Attachments, PriorTurns: priorTurns, ForkContext: forkContext, CodexFork: checkpoint}, err
}

func (tx *Tx) ownedRun(id, runID string) (*Run, *localThread, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return nil, nil, err
	}
	r, err := tx.run(id)
	if err != nil {
		return nil, nil, err
	}
	if r == nil || r.ID != runID || !h.thread.Running() || h.thread.Turns[len(h.thread.Turns)-1].ID != r.TurnID {
		return nil, nil, domain.ErrConflict
	}
	return r, local, nil
}

func (tx *Tx) Attach(id, runID string, identity runner.Identity) error {
	r, local, err := tx.ownedRun(id, runID)
	if err != nil {
		return err
	}
	if local.Metadata.Provider == "agy" {
		return domain.ErrJSONLRunnerNotAGY
	}
	if !domain.CLIProvider(local.Metadata.Provider) {
		return fmt.Errorf("unsupported provider %q for the JSONL runner", local.Metadata.Provider)
	}
	if !validIdentity(identity) || identity.PID != identity.PGID || identity.UID != r.Owner.UID {
		return errors.New("Invalid child process identity")
	}
	return writeJSON(tx.childPath(*r), child{r.Owner, identity}, true)
}

type diskFullFinish struct {
	events []Event
	end    End
}

func (f diskFullFinish) eventsFor(h historyThread) []Event {
	if h.thread.Status == "waiting_permission" {
		last := h.thread.Turns[len(h.thread.Turns)-1]
		return append(cancelPermissions(last.Events, h.eventIndex), f.events...)
	}
	return f.events
}

// FinishDiskFull keeps a failed turn visible while the on-disk run continues
// to exclude new writers. Only the daemon that observed provider exit retries.
func (s *Store) FinishDiskFull(ctx context.Context, started Started, pending []Event, session *string) (domain.Thread, error) {
	id, run := started.Thread.ID, started.Run
	message := "Shiori ran out of disk space while saving this turn."
	f := diskFullFinish{end: End{TurnID: run.TurnID, Status: "error", ExitCode: 1, ErrorKind: domain.ErrorKindInternal, Error: &message}}
	f.events = slices.Clone(pending)
	for i, e := range f.events {
		if e.Value["type"] == "permission" && e.Value["decision"] == nil {
			f.events[i].Value = maps.Clone(e.Value)
			f.events[i].Value["decision"] = "cancelled"
		}
	}
	f.events = append(f.events,
		Event{"disk-full", domain.Event{"type": "error", "kind": string(domain.ErrorKindInternal), "message": message}},
		Event{"disk-full-status", domain.Event{"type": "status", "status": "error"}},
	)
	s.diskFull.Store(run.TurnID, f)
	defer s.diskFull.Delete(run.TurnID)
	s.notifyUpdate()
	var thread domain.Thread
	for delay := time.Second; ; delay = min(2*delay, 30*time.Second) {
		select {
		case <-ctx.Done():
			return thread, ctx.Err()
		case <-time.After(delay):
		}
		err := s.Update(func(tx *Tx) error {
			h := tx.history[id]
			if h.finish != nil && h.finish.TurnID == run.TurnID {
				// The history append succeeded but completion projection ran out of space.
				if err := tx.recoverRun(id, time.Now()); err != nil {
					return err
				}
			} else if err := tx.SaveOutput(id, run.ID, f.eventsFor(h), session, &f.end, time.Now()); err != nil {
				return err
			}
			var err error
			thread, err = tx.Get(id, nil)
			return err
		})
		if !errors.Is(err, syscall.ENOSPC) {
			return thread, err
		}
	}
}

// SaveOutput commits only the pending changes. A final batch carries its
// completion record, and the local run survives until projection has succeeded.
func (tx *Tx) SaveOutput(id, runID string, events []Event, session *string, end *End, now time.Time) error {
	return tx.SaveRunOutput(id, runID, events, session, nil, nil, end, now)
}

func (tx *Tx) SaveRunOutput(id, runID string, events []Event, session, title *string, commands *[]domain.AvailableCommand, end *End, now time.Time) error {
	r, local, err := tx.ownedRun(id, runID)
	if err != nil {
		return err
	}
	if session != nil {
		if !domain.ValidSession(local.Metadata.Provider, session) {
			return errors.New("Invalid provider session ID")
		}
		local.SessionID = session
	}
	if end != nil && end.TurnID != r.TurnID {
		return domain.ErrConflict
	}
	completed := end != nil && end.Status == "completed"
	if completed {
		if local.Replies == nil {
			local.Replies = map[string]replySettings{}
		}
		settings := replySettings{Provider: local.Metadata.Provider, Model: local.Model}
		if settings.Provider == "codex" && local.SessionID != nil && domain.ValidID(end.CodexTurnID) {
			settings.Codex = &CodexCheckpoint{ThreadID: *local.SessionID, TurnID: end.CodexTurnID}
		}
		local.Replies[r.TurnID] = settings
	}
	if session != nil || completed {
		if err := writeJSON(tx.localFile(id), local, false); err != nil {
			return err
		}
	}
	changes := []change{}
	if title != nil {
		current := tx.history[id].thread.Title
		if isUntitledDraftTitle(current) {
			normalized := domain.ShortName(*title)
			if normalized != "" {
				changes = append(changes, change{Kind: "title", Value: &normalized})
			}
		}
	}
	if commands != nil {
		changes = append(changes, change{Kind: "commands", Commands: commands})
	}
	if len(events) != 0 {
		changes = append(changes, change{Kind: "events", Events: events})
	}
	var activeRecovery *domain.CrashRecovery
	if end != nil {
		activeRecovery, _ = tx.crashRecovery(id)
		if !end.ReapUnconfirmed {
			// The provider has returned or the child has been reaped.
			r.Reaped = true
			if err := writeJSON(tx.runPath(id), r, false); err != nil {
				return err
			}
		}
		changes = append(changes, change{Kind: "finish", Finish: end})
	}
	if len(changes) != 0 {
		if err := tx.append(id, domain.Timestamp(now), changes...); err != nil {
			return err
		}
	}
	if end != nil {
		if err := tx.projectCompletion(id, *r); err != nil {
			return err
		}
		if rec, err := tx.readCrashRecoveryRaw(id); err != nil {
			return err
		} else if rec != nil && rec.Reason == CrashRecoveryApprovalOutcomeUnknown {
			return nil
		}
		if activeRecovery != nil && activeRecovery.ResumeTurnID == end.TurnID {
			if end.Status == "error" {
				nextRec := *activeRecovery
				nextRec.Status = domain.CrashRecoveryStatusManualRequired
				nextRec.InterruptedTurnID = end.TurnID
				nextRec.ResumeTurnID = ""
				nextRec.Reason = "resume_failed"
				if end.Error != nil && strings.TrimSpace(*end.Error) != "" {
					nextRec.Error = strings.TrimSpace(*end.Error)
				} else {
					nextRec.Error = "The automatically resumed turn ended with an error."
				}
				nextRec.UpdatedAt = domain.Timestamp(now)
				return tx.saveCrashRecovery(id, nextRec)
			}
			return tx.clearCrashRecovery(id)
		}
	}
	return nil
}

func (tx *Tx) projectCompletion(id string, r Run) error {
	h := tx.history[id]
	if h.finish == nil || h.finish.TurnID != r.TurnID {
		return domain.ErrConflict
	}
	owner, err := tx.ownership(id)
	if err != nil || owner == nil || owner.RunID != r.ID || owner.TurnID != r.TurnID || unresolvedApprovals(&r) {
		return tx.markUnknownApproval(id, r.TurnID, time.Now())
	}
	if err := tx.checkApprovalOutcomeRecovery(id); err != nil {
		return err
	}
	event := *h.finish
	if local, err := tx.readLocal(id); err == nil && local != nil && local.Metadata.Provider != "" {
		event.Provider = local.Metadata.Provider
	}
	event.Cwd = r.Cwd
	if err := appendCompletion(tx.store.CompletionFile(), event, func() error {
		return tx.queueSubagentResult(event, h.thread.Turns[len(h.thread.Turns)-1])
	}); err != nil {
		return err
	}
	if !r.Reaped {
		// Retain the run until orphan recovery confirms the process is gone.
		path := tx.childPath(r)
		if r.ChildID != "" {
			path = tx.acpPath(r.ChildID)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := removeFile(tx.childPath(r)); err != nil {
		return err
	}
	if err := removeFile(tx.runPath(id)); err != nil {
		return err
	}
	return removeFile(tx.ownershipPath(id))
}

// Recover reconciles only local records. An unproved process disappearance is
// diagnosed and the corresponding run is kept blocked.
func (tx *Tx) Recover(now time.Time) error {
	if err := tx.requireWrite(); err != nil {
		return err
	}
	dir := filepath.Dir(tx.runPath("x"))
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, file := range files {
		id := strings.TrimSuffix(file.Name(), ".json")
		if id == file.Name() || !domain.ValidID(id) {
			continue
		}
		if err := tx.recoverRun(id, now); err != nil {
			tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Reason: fmt.Sprintf("Session %s: %v", id, err), Kind: "run"})
		}
	}
	owners, err := os.ReadDir(filepath.Dir(tx.ownershipPath("x")))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, file := range owners {
		id := strings.TrimSuffix(file.Name(), ".json")
		if id == file.Name() || !domain.ValidID(id) {
			continue
		}
		owner, ownerErr := tx.ownership(id)
		r, runErr := tx.run(id)
		if ownerErr != nil {
			tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Kind: "run", Reason: ownerErr.Error()})
			if h := tx.history[id]; h.thread.OwnerMachineID == tx.store.machine && len(h.thread.Turns) > 0 {
				if err := tx.markUnknownApproval(id, h.thread.Turns[len(h.thread.Turns)-1].ID, now); err != nil {
					return err
				}
			}
			continue
		}
		if owner != nil && (runErr != nil || r == nil || r.ID != owner.RunID || r.TurnID != owner.TurnID) {
			if err := tx.markUnknownApproval(id, owner.TurnID, now); err != nil {
				tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Kind: "run", Reason: err.Error()})
			}
		}
	}
	for id, h := range tx.history {
		if h.thread.OwnerMachineID != tx.store.machine || !h.thread.Running() || len(h.thread.Turns) == 0 {
			continue
		}
		owner, ownerErr := tx.ownership(id)
		r, runErr := tx.run(id)
		if ownerErr != nil || runErr != nil || owner == nil || r == nil || owner.RunID != r.ID || owner.TurnID != r.TurnID {
			if err := tx.markUnknownApproval(id, h.thread.Turns[len(h.thread.Turns)-1].ID, now); err != nil {
				return err
			}
		}
	}
	tx.recoverSubagents()
	if err := tx.recoverDeferredSubagentResults(); err != nil {
		tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Kind: "subagent", Reason: err.Error()})
	}
	return nil
}

func (tx *Tx) recoverRun(id string, now time.Time) error {
	r, err := tx.run(id)
	if err != nil || r == nil {
		return err
	}
	h := tx.history[id]
	if h.thread.ID != "" && h.thread.OwnerMachineID != tx.store.machine {
		return domain.ErrReadOnly
	}
	ownerRecord, ownerErr := tx.ownership(id)
	unknown := ownerErr != nil || ownerRecord == nil || ownerRecord.RunID != r.ID || ownerRecord.TurnID != r.TurnID || unresolvedApprovals(r)
	if len(h.thread.Turns) > 0 && h.thread.Turns[len(h.thread.Turns)-1].ID != r.TurnID {
		unknown = true
	}
	if h.finish != nil && h.finish.TurnID == r.TurnID {
		return tx.projectCompletion(id, *r)
	}
	owner, err := runner.Identify(r.Owner.PID)
	if err == nil && owner == r.Owner && !r.Reaped {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) && !r.Reaped {
		return errors.New("Could not verify the calling process")
	}
	if !r.Reaped {
		path := tx.childPath(*r)
		if r.ChildID != "" {
			path = tx.acpPath(r.ChildID)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return errors.New("Could not confirm that the child process was reaped. Resending has been stopped")
		}
	}
	if unknown {
		if err := tx.markUnknownApproval(id, r.TurnID, now); err != nil {
			return err
		}
		if h.thread.Running() && len(h.thread.Turns) > 0 && h.thread.Turns[len(h.thread.Turns)-1].ID == r.TurnID {
			turn := h.thread.Turns[len(h.thread.Turns)-1]
			events := cancelPermissions(turn.Events, h.eventIndex)
			return tx.SaveOutput(id, r.ID, events, nil, &End{TurnID: r.TurnID, Status: "stopped", ExitCode: 1, ErrorKind: domain.ErrorKindCanceled}, now)
		}
		return nil
	}
	if !h.thread.Running() || h.thread.Turns[len(h.thread.Turns)-1].ID != r.TurnID {
		if err := removeFile(tx.runPath(id)); err != nil {
			return err
		}
		return removeFile(tx.ownershipPath(id))
	}
	turn := h.thread.Turns[len(h.thread.Turns)-1]
	prevRec, _ := tx.crashRecovery(id)
	cancelled := cancelPermissions(turn.Events, h.eventIndex)
	wasWaitingPermission := h.thread.Status == "waiting_permission" || len(cancelled) > 0
	events := cancelled
	eventID, err := domain.NewID()
	if err != nil {
		return err
	}
	events = append(events, Event{eventID, domain.Event{"type": "status", "status": "stopped"}})
	if err := tx.SaveOutput(id, r.ID, events, nil, &End{TurnID: r.TurnID, Status: "stopped", ExitCode: 1, ErrorKind: domain.ErrorKindCanceled}, now); err != nil {
		return err
	}
	return tx.recordCrashInterruption(id, r.TurnID, prevRec, wasWaitingPermission, now)
}

func cancelPermissions(events []domain.Event, index map[string]int) []Event {
	cancelled := []Event{}
	for id, i := range index {
		event := events[i]
		if event["type"] == "permission" && event["decision"] == nil {
			cancelledEvent := make(domain.Event, len(event)+1)
			for key, value := range event {
				cancelledEvent[key] = value
			}
			cancelledEvent["decision"] = "cancelled"
			cancelled = append(cancelled, Event{id, cancelledEvent})
		}
	}
	return cancelled
}

func appendCompletion(file string, event domain.Completion, beforeAppend func() error) error {
	data, err := readFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lastNewline := bytes.LastIndexByte(data, '\n') + 1
	if lastNewline < len(data) {
		id, err := domain.NewID()
		if err != nil {
			return err
		}
		if err := writeFile(file+".partial-"+id, data[lastNewline:], true); err != nil {
			return err
		}
		data = data[:lastNewline]
		if err := writeFile(file, data, false); err != nil {
			return err
		}
	}
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		var existing domain.Completion
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if err := decodeJSON(line, &existing, false); err != nil {
			return errors.New("The completion log contains a corrupt line")
		}
		if existing.ThreadID == event.ThreadID && existing.TurnID == event.TurnID {
			return syncDir(filepath.Dir(file))
		}
	}
	// Project only new completions. Recovery can retry the projection if the
	// run survives a crash between queuing the result and appending the event.
	if err := beforeAppend(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	out, err := openNoFollow(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND)
	if err != nil {
		return err
	}
	writeErr := writeCompletion(out, event)
	if err := errors.Join(writeErr, out.Close()); err != nil {
		return err
	}
	return syncDir(filepath.Dir(file))
}

func writeCompletion(file *os.File, event domain.Completion) error {
	data, err := marshalLine(event)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}

// PermissionWorkerStatus checks process identity independently of daemon connectivity.
func (tx *Tx) PermissionWorkerStatus(id, turnID string) string {
	status, _ := tx.permissionWorker(id, turnID)
	return status
}

func (tx *Tx) permissionWorker(id, turnID string) (string, *Run) {
	r, err := tx.run(id)
	if err != nil || r != nil && r.TurnID != turnID {
		return "conflict", nil
	}
	active, err := tx.ownership(id)
	if err != nil || active != nil && (active.TurnID != turnID || r != nil && active.RunID != r.ID) {
		return "conflict", nil
	}
	if r != nil {
		if status := permissionProcess(r.Owner); status != "gone" {
			return status, r
		}
		if r.Reaped {
			return "gone", r
		}
	} else if active == nil {
		return "unknown", nil
	}
	// A surviving child record may identify the worker even without a run.
	var path string
	if r == nil {
		path = tx.childPath(Run{ID: active.RunID})
	} else if r.ChildID != "" {
		path = tx.acpPath(r.ChildID)
	} else {
		path = tx.childPath(*r)
	}
	var c child
	if err := readJSON(path, &c, true); err == nil {
		if !validIdentity(c.Owner) || !validIdentity(c.Process) {
			return "conflict", nil
		}
		if status := permissionProcess(c.Owner); status != "gone" {
			return status, r
		}
		if permissionProcess(c.Process) != "gone" {
			return "conflict", nil
		}
		return "unknown", r
	} else if !errors.Is(err, os.ErrNotExist) {
		return "conflict", nil
	}
	if r == nil {
		return "unknown", nil
	}
	return "gone", r
}

func permissionProcess(identity runner.Identity) string {
	current, err := runner.Identify(identity.PID)
	if err == nil && current.StartedAt == identity.StartedAt {
		return "alive"
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		if !errors.Is(syscall.Kill(identity.PID, 0), syscall.ESRCH) {
			return "conflict"
		}
		return "unknown"
	}
	return "gone"
}

// StopStalePermission never signals a process or answers an approval. Bind the
// operator's decision to the waiting turn and recheck it under the writer lock.
func (tx *Tx) StopStalePermission(id, turnID string, confirmed bool, now time.Time) error {
	h, _, err := tx.owned(id)
	if err != nil {
		return err
	}
	if h.thread.Status != "waiting_permission" || len(h.thread.Turns) == 0 {
		return domain.ErrConflict
	}
	turn := h.thread.Turns[len(h.thread.Turns)-1]
	if turn.ID != turnID {
		return domain.ErrConflict
	}
	status, r := tx.permissionWorker(id, turnID)
	switch status {
	case "alive":
		return errors.New("The worker is still running")
	case "gone":
		return tx.recoverRun(id, now)
	case "unknown":
		if !confirmed {
			return errors.New("Cannot verify worker or child exit. Verify both have exited before retrying with --confirm-worker-gone")
		}
	default:
		return domain.ErrConflict
	}
	events := cancelPermissions(turn.Events, h.eventIndex)
	end := &End{TurnID: turnID, Status: "stopped", ExitCode: 1, ErrorKind: domain.ErrorKindCanceled, ReapUnconfirmed: true}
	if r != nil {
		return tx.SaveOutput(id, r.ID, events, nil, end, now)
	}
	// Without a run record there is no completion to project. Preserve the
	// unknown approval outcome so this turn cannot silently resume.
	if err := tx.markUnknownApproval(id, turnID, now); err != nil {
		return err
	}
	return tx.append(id, domain.Timestamp(now), change{Kind: "events", Events: events}, change{Kind: "finish", Finish: end})
}
