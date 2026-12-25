package app

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/judge"
	"github.com/3arc-dev/shiori/internal/state"
)

type approvalOwnerRequest struct {
	reference  string
	generation uint64
	job        *approvalJudgeJob
	manual     bool
}
type approvalOwner struct {
	mu         sync.Mutex
	engine     *approvalJudge
	lifecycle  *approvalLifecycle
	started    state.Started
	results    chan approvalJudgeCompletion
	done       chan struct{}
	pending    map[string]*approvalOwnerRequest
	generation uint64
	stopped    bool
}

func newApprovalOwner(store *state.Store, started state.Started) *approvalOwner {
	if store == nil {
		return nil
	}
	engine, err := newApprovalJudge(store)
	if err != nil {
		return nil
	}
	lifecycle := newApprovalLifecycle(store, started.Thread.ID, started.Run.ID)
	lifecycle.audit = lifecycle.saveAudit
	return &approvalOwner{engine: engine, lifecycle: lifecycle, started: started, results: make(chan approvalJudgeCompletion, 64), done: make(chan struct{}), pending: make(map[string]*approvalOwnerRequest)}
}

func (o *approvalOwner) request(command string, unique bool) GuardRequest {
	r := GuardRequest{Kind: "shell", Command: command, Cwd: o.started.Run.Cwd, AdditionalDirs: o.started.Thread.AdditionalDirs, UniqueAllowOnce: unique}
	if projects, err := o.engine.store.Projects(); err == nil {
		if project, err := state.ResolveJudgeProject(projects, r.Cwd, r.AdditionalDirs); err == nil {
			r.ProjectID = project.ID
		}
	}
	return r
}
func (o *approvalOwner) enabled() bool {
	if o == nil || o.engine == nil {
		return false
	}
	r := o.request("", true)
	current, _, err := o.engine.current(r)
	if err != nil {
		return false
	}
	if rules, err := current.Static.withProject(current.Settings, r.ProjectID).compile(); err == nil && rules.hasShell {
		return true
	}
	if current.Settings.Preset == "session" {
		s, err := current.Settings.Effective(r.ProjectID)
		return err == nil && s.Enabled && s.Preset == "session" && !domain.ProviderDisabled(s.Provider)
	}
	for _, candidate := range current.Settings.Candidates {
		if candidate.ProjectID == r.ProjectID && o.engine.enabledForThread(o.request(candidate.Command, true)) {
			return true
		}
	}
	return false
}

func (o *approvalOwner) begin(ctx context.Context, id, reference string, event domain.Event, unique bool) (bool, error) {
	if o == nil {
		return false, nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stopped || id == "" || reference == "" {
		return false, errApprovalStopped
	}
	if _, ok := o.pending[id]; ok {
		return false, errApprovalStopped
	}
	for _, p := range o.pending {
		if p.reference == reference {
			return false, errApprovalStopped
		}
	}
	o.generation++
	if o.generation == 0 {
		o.stopped = true
		return false, errApprovalStopped
	}
	gen := o.generation
	p := &approvalOwnerRequest{reference: reference, generation: gen}
	o.pending[id] = p
	var reserveErr error
	r := o.request(str(event["command"]), unique)
	r.worktree = str(event["commandCwd"])
	if op := reviewToolOperation(event); op != "" {
		r.Kind, _, _ = strings.Cut(op, " ")
		r.Command = op
	}
	decision, job, reason := o.engine.prepare(ctx, r, id, gen, func() error { reserveErr = o.lifecycle.reserve(id, reference, gen, nil); return reserveErr })
	if reserveErr != nil {
		delete(o.pending, id)
		return false, reserveErr
	}
	if decision == GuardManual {
		p.manual = true
		if reason != "" {
			event["approvalReason"] = reason
		}
		return false, nil
	}
	if decision == GuardStatic {
		if err := o.lifecycle.reserve(id, reference, gen, nil); err != nil {
			delete(o.pending, id)
			return false, err
		}
	}
	p.job = job
	if decision == GuardStatic {
		select {
		case o.results <- approvalJudgeCompletion{RequestID: id, Generation: gen}:
			return true, nil
		default:
			_ = o.lifecycle.cancel(id, gen)
			delete(o.pending, id)
			return false, errApprovalStopped
		}
	}
	ch, cancel := job.launch(ctx)
	if !o.lifecycle.setCancel(id, gen, cancel) {
		delete(o.pending, id)
		return false, errApprovalStopped
	}
	go func() {
		select {
		case result := <-ch:
			select {
			case o.results <- result:
			case <-o.done:
			}
		case <-o.done:
			cancel()
		}
	}()
	return true, nil
}

func (o *approvalOwner) finish(ctx context.Context, result *approvalJudgeCompletion, send func() error) (bool, error) {
	if o == nil {
		return false, nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	p := o.pending[result.RequestID]
	if o.stopped || p == nil || p.generation != result.Generation || p.manual || p.job == nil {
		return true, nil
	}
	if p.job.route == GuardJudge && (!result.Result.Allow || o.lifecycle.audit == nil) {
		// The owner can receive a completed review after the settings changed.
		if result.Result.Danger != nil && !p.job.validBeforeDeadline(ctx) {
			result.Result = judge.Result{Reason: "The operation or review settings changed.", LatencyMS: result.Result.LatencyMS}
		}
		if !o.lifecycle.manual(result.RequestID, p.generation) {
			return true, nil
		}
		p.manual = true
		return false, nil
	}
	err := o.lifecycle.allowJob(ctx, result.RequestID, p.generation, p.job, p.job.route, send)
	if err == nil {
		return true, nil
	}
	o.lifecycle.mu.Lock()
	state := o.lifecycle.pending[result.RequestID]
	manual := state != nil && state.phase == "manual" && !o.lifecycle.stopped
	o.lifecycle.mu.Unlock()
	if manual {
		p.manual = true
		return false, nil
	}
	return false, err
}

func (o *approvalOwner) answer(ctx context.Context, id, reference string, send func() error) error {
	if o == nil {
		if send == nil {
			return errors.New("missing response")
		}
		return send()
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	p := o.pending[id]
	if o.stopped || p == nil || !p.manual || p.reference != reference || ctx == nil || ctx.Err() != nil || send == nil {
		return errApprovalStopped
	}
	if p.job == nil {
		if err := o.lifecycle.reserveManual(id, reference, p.generation); err != nil {
			return err
		}
	}
	err := o.lifecycle.allow(id, p.generation, true, false, func() bool { return ctx.Err() == nil }, send)
	if err == nil {
		p.manual = false
	}
	return err
}
func (o *approvalOwner) cancel(id string) error {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	p := o.pending[id]
	if p == nil {
		return nil
	}
	if p.job != nil {
		if err := o.lifecycle.cancel(id, p.generation); err != nil {
			return err
		}
	}
	delete(o.pending, id)
	return nil
}
func (o *approvalOwner) completed(reference string) error {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var id string
	for requestID, p := range o.pending {
		if p.reference == reference {
			id = requestID
			break
		}
	}
	if id == "" {
		return nil
	}
	o.lifecycle.mu.Lock()
	p := o.lifecycle.pending[id]
	sent := p != nil && p.phase == "sent"
	o.lifecycle.mu.Unlock()
	if !sent {
		return nil
	}
	if err := o.lifecycle.completed(reference); err != nil {
		return err
	}
	delete(o.pending, id)
	return nil
}
func (o *approvalOwner) stop() {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stopped {
		return
	}
	o.stopped = true
	close(o.done)
	_ = o.lifecycle.stop()
}
