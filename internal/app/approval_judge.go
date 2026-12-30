package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/judge"
	"github.com/3arc-dev/shiori/internal/state"
)

// approvalJudge is owner-local. Production has no verified isolation observer.
type approvalJudge struct {
	store       *state.Store
	credentials *judgeCredentialResolver
	observe     func(GuardRequest) GuardObservation
	now         func() time.Time
}

const (
	prepareTimeoutReason = "The approval review timed out before starting."
	prepareVerifyReason  = "The review could not start because approval settings could not be verified."
)

func (e *approvalJudge) nowTime() time.Time {
	if e != nil && e.now != nil {
		return e.now()
	}
	return time.Now()
}

type approvalJudgeConfig struct {
	AutoApprove struct {
		ApprovalSettings
		Judge      state.JudgeSettings    `json:"judge"`
		Credential judgeCredentialBinding `json:"judgeCredential"`
	} `json:"autoApprove"`
	OpenCode struct {
		APIKey string `json:"apiKey"`
	} `json:"opencodeGo"`
}

type approvalJudgeJob struct {
	engine     *approvalJudge
	request    GuardRequest
	snapshot   *state.JudgeSnapshot
	credential judgeCredentialInput
	identity   string
	settings   state.JudgeSettings
	config     approvalJudgeConfig
	route      GuardDecision
	publicID   string
	generation uint64
	deadline   time.Time

	auditDanger *int
	allowed     atomic.Bool
}

type approvalJudgeCompletion struct {
	Model      string
	RequestID  string
	Generation uint64
	Result     judge.Result
}

func newApprovalJudge(store *state.Store) (*approvalJudge, error) {
	if store == nil {
		return nil, errors.New("missing store")
	}
	resolver, err := newJudgeCredentialResolver()
	if err != nil {
		return nil, err
	}
	return &approvalJudge{store: store, credentials: resolver, observe: func(GuardRequest) GuardObservation { return GuardObservation{} }}, nil
}

func (e *approvalJudge) current(r GuardRequest) (GuardRequest, approvalJudgeConfig, error) {
	var cfg approvalJudgeConfig
	cfg.AutoApprove.Judge = state.DefaultJudgeSettings()
	data, err := os.ReadFile(filepath.Join(e.store.Root(), "local", "config.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return r, cfg, err
	}
	if len(data) != 0 {
		if !judgeCredentialJSONUnique(data) || json.Unmarshal(data, &cfg) != nil {
			return r, cfg, errors.New("invalid approval configuration")
		}
	}
	r.Projects, err = e.store.Projects()
	if err != nil {
		return r, cfg, err
	}
	r.Settings, r.Static = cfg.AutoApprove.Judge, cfg.AutoApprove.ApprovalSettings
	r.Observation = e.observe(r)
	return r, cfg, nil
}

// prepare makes the initial routing decision synchronously. reserve is the
// owner's durable and in-memory reservation; it must finish before launch.
// When routing falls back to GuardManual because preparation itself failed,
// reason carries a fixed public explanation instead of letting later fallback
// inspection guess the cause.
func (e *approvalJudge) prepare(ctx context.Context, request GuardRequest, publicID string, generation uint64, reserve func() error) (GuardDecision, *approvalJudgeJob, string) {
	began := e.nowTime()
	request.AdditionalDirs = slices.Clone(request.AdditionalDirs)
	if ctx == nil || ctx.Err() != nil {
		return GuardManual, nil, "The review was cancelled or timed out."
	}
	if !domain.ValidID(publicID) || generation == 0 {
		return GuardManual, nil, ""
	}
	r, cfg, err := e.current(request)
	if err != nil {
		return GuardManual, nil, "Automatic approval settings could not be loaded or are invalid."
	}
	decision := AssessApprovalGuard(r)
	if decision == GuardManual {
		return decision, nil, ""
	}
	snap, err := e.store.ReserveJudgeSnapshot(nil)
	if err != nil {
		return GuardManual, nil, prepareVerifyReason
	}
	// Reread after the snapshot so it cannot bless stale registration or config.
	r, cfg, err = e.current(request)
	if err != nil {
		return GuardManual, nil, "Automatic approval settings could not be loaded or are invalid."
	}
	next := AssessApprovalGuard(r)
	if next == GuardManual {
		return GuardManual, nil, ""
	}
	if next != decision {
		return GuardManual, nil, "The approval settings changed."
	}
	if err := e.store.VerifyJudgeSnapshot(snap); err != nil {
		if errors.Is(err, state.ErrJudgeStateChanged) {
			return GuardManual, nil, "The approval settings changed."
		}
		return GuardManual, nil, prepareVerifyReason
	}
	request.Projects = r.Projects
	job := &approvalJudgeJob{engine: e, request: request, snapshot: snap, route: decision, publicID: publicID, generation: generation}
	if decision == GuardStatic {
		return decision, job, ""
	}
	effective, err := cfg.AutoApprove.Judge.Effective(r.ProjectID)
	if err != nil {
		return GuardManual, nil, ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return GuardManual, nil, "The reviewer was unavailable."
	}
	in := judgeCredentialInput{Settings: cfg.AutoApprove.Judge, ProjectID: r.ProjectID, Binding: cfg.AutoApprove.Credential, BindingVerified: true, StateRoot: e.store.Root(), OpenCodeKey: cfg.OpenCode.APIKey, Home: home}
	deadline := began.Add(time.Duration(effective.TimeoutSeconds) * time.Second)
	job.credential, job.settings, job.config = in, effective, cfg
	job.deadline = deadline
	if !e.nowTime().Before(deadline) {
		return GuardManual, nil, prepareTimeoutReason
	}
	if reserve == nil {
		return GuardManual, nil, "The reviewer was unavailable."
	}
	if reserve() != nil {
		return GuardManual, nil, ""
	}
	return GuardJudge, job, ""
}

func (j *approvalJudgeJob) valid(ctx context.Context, want GuardDecision) bool {
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	r, cfg, err := j.engine.current(j.request)
	if err != nil {
		return false
	}
	if route := AssessApprovalGuard(r); route != want {
		return false
	}
	if want == GuardJudge {
		if !reflect.DeepEqual(cfg, j.config) {
			return false
		}
		if j.settings.Preset == "session" {
			return j.engine.store.VerifyJudgeSnapshot(j.snapshot) == nil
		}
		c, err := j.engine.credentials.resolve(ctx, j.credential)
		if err != nil || !c.Refreshable || c.Identity != j.identity {
			return false
		}
	}
	return j.engine.store.VerifyJudgeSnapshot(j.snapshot) == nil
}

var approvalJudgeAdmission = make(chan struct{}, 6)

// launch never blocks the owner. Cancellation and the total deadline include
// queueing and credential acquisition. The owner must discard stale generations.
func (j *approvalJudgeJob) launch(parent context.Context) (<-chan approvalJudgeCompletion, context.CancelFunc) {
	ctx, cancel := context.WithDeadline(parent, j.deadline)
	out := make(chan approvalJudgeCompletion, 1)
	go func() {
		defer close(out)
		defer cancel()
		select {
		case approvalJudgeAdmission <- struct{}{}:
			defer func() { <-approvalJudgeAdmission }()
		default:
			out <- approvalJudgeCompletion{RequestID: j.publicID, Generation: j.generation, Result: judge.Result{Reason: "The review queue is full."}}
			return
		}
		if j.settings.Preset == "session" {
			watched, stop := j.engine.store.WatchJudgeSnapshot(ctx, j.snapshot, 0)
			defer stop()
			completion := approvalJudgeCompletion{RequestID: j.publicID, Generation: j.generation}
			result := judge.Result{Reason: "The approval settings changed."}
			if j.valid(watched, GuardJudge) {
				completion.Model = domain.PublicApprovalModel(j.settings.Model)
				result = reviewSession(watched, j.engine.store, j.settings, j.request)
				if result.Allow && !j.valid(watched, GuardJudge) {
					result = judge.Result{Reason: "The operation or review settings changed.", LatencyMS: result.LatencyMS}
				} else if result.Allow {
					j.auditDanger = result.Danger
					j.allowed.Store(true)
				}
			}
			completion.Result = result
			out <- completion
			return
		}
		credential, err := j.engine.credentials.resolve(ctx, j.credential)
		j.identity = credential.Identity
		if err != nil || !credential.Refreshable || !j.valid(ctx, GuardJudge) {
			reason := "manual"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				reason = "The model review timed out."
			}
			out <- approvalJudgeCompletion{RequestID: j.publicID, Generation: j.generation, Result: judge.Result{Reason: reason}}
			return
		}
		watched, stop := j.engine.store.WatchJudgeSnapshot(ctx, j.snapshot, 0)
		defer stop()
		watched, stopCredentials := context.WithCancel(watched)
		defer stopCredentials()
		go func() {
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-watched.Done():
					return
				case <-ticker.C:
					c, err := j.engine.credentials.resolve(watched, j.credential)
					if err != nil || !c.Refreshable || c.Identity != j.identity {
						stopCredentials()
						return
					}
				}
			}
		}()
		result := judge.Evaluate(watched, j.settings, judge.Input{ContainsSecret: approvalSecret, Command: j.request.Command, Cwd: j.request.Cwd, Tool: "shell", Paths: j.request.AdditionalDirs, Language: approvalLanguage(j.engine.store)}, func(ctx context.Context) (string, error) {
			if !j.valid(ctx, GuardJudge) {
				return "", errors.New("approval state changed")
			}
			c, err := j.engine.credentials.resolve(ctx, j.credential)
			if err != nil || !c.Refreshable || c.Identity != j.identity {
				return "", errJudgeCredential
			}
			return c.Key, nil
		}, func(start func() error) error {
			if !j.valid(watched, GuardJudge) {
				return errors.New("approval state changed")
			}
			return j.engine.store.JudgeTransition(j.snapshot, start)
		})
		if result.Allow && !j.valid(watched, GuardJudge) {
			result = judge.Result{Reason: "The operation or review settings changed.", LatencyMS: result.LatencyMS}
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result = judge.Result{Reason: "The model review timed out.", LatencyMS: result.LatencyMS}
		}
		if result.Allow {
			j.auditDanger = result.Danger
			j.allowed.Store(true)
		}
		out <- approvalJudgeCompletion{RequestID: j.publicID, Generation: j.generation, Result: result}
	}()
	return out, cancel
}

// A credential provider may ignore cancellation. Bound concurrent lookups and
// stop waiting at the review deadline, including for manual score display.
func (j *approvalJudgeJob) validBeforeDeadline(ctx context.Context) bool {
	if ctx == nil || ctx.Err() != nil || !time.Now().Before(j.deadline) {
		return false
	}
	ctx, cancel := context.WithDeadline(ctx, j.deadline)
	defer cancel()
	select {
	case approvalJudgeAdmission <- struct{}{}:
	default:
		return false
	}
	validated := make(chan bool, 1)
	go func() {
		defer func() { <-approvalJudgeAdmission }()
		validated <- j.valid(ctx, GuardJudge)
	}()
	select {
	case valid := <-validated:
		return valid && ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

// transitionResponse rechecks immediately before an owner commits its response.
// commit must be short and must not perform network I/O or reacquire state lock.
func (j *approvalJudgeJob) transitionResponse(ctx context.Context, decision GuardDecision, commit func() error) error {
	fail := errors.New("approval state changed")
	if ctx == nil || commit == nil || decision != j.route || (decision != GuardStatic && decision != GuardJudge) {
		return fail
	}
	if decision == GuardJudge {
		if !j.allowed.Load() || !time.Now().Before(j.deadline) {
			return fail
		}
		if !j.validBeforeDeadline(ctx) {
			return fail
		}
	} else if !j.valid(ctx, decision) {
		return fail
	}
	return j.engine.store.JudgeTransition(j.snapshot, func() error {
		if ctx.Err() != nil || (decision == GuardJudge && !time.Now().Before(j.deadline)) {
			return fail
		}
		return commit()
	})
}

// enabledForThread preserves shell static-rule negotiation even when judge is
// off. MCP rules never enable the shell approval flag: they negotiate a
// different request kind and must not widen shell auto-approval.
func (e *approvalJudge) enabledForThread(request GuardRequest) bool {
	r, _, err := e.current(request)
	if err != nil {
		return false
	}
	if rules, err := r.Static.withProject(r.Settings, r.ProjectID).compile(); err == nil && rules.hasShell {
		return r.Static.Validate() == nil
	}
	return AssessApprovalGuard(r) == GuardJudge
}
