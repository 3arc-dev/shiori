package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/notify"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/update"
)

const acpCapacity = 4
const acpIdle = 5 * time.Minute

var ErrCapacity = errors.New("Reached the limit for concurrent agy sessions")

type UI struct {
	mobile  *mobileNotifications
	store   *state.Store
	Lookup  Lookup
	owner   runner.Identity
	ctx     context.Context
	cancel  context.CancelFunc
	warn    func(error)
	mu      sync.Mutex
	active  map[string]*uiRun
	idle    map[string]*idleACP
	retired []*acpSession
	jobs    sync.WaitGroup
}

type uiRun struct {
	completionHook       string
	notificationMu       sync.Mutex
	notificationStopped  bool
	notificationContext  context.Context
	notificationCancel   context.CancelFunc
	mobile               *mobileNotifications
	started              state.Started
	cancel               context.CancelFunc
	done                 chan struct{}
	mu                   sync.Mutex
	pending              []state.Event
	reapUnconfirmed      bool
	pendingSession       *string
	permissions          chan permissionAnswer
	steers               chan steerRequest
	steering             bool
	interruptSteerID     string
	interruptSteerResult chan steerOutcome
}

type steerRequest struct {
	messageID   string
	prompt      string
	attachments []domain.Attachment
	result      chan error
	ctx         context.Context
}

type steerOutcome struct {
	turnID string
	err    error
}

type SteerResult struct {
	Mode   string
	TurnID string
}

type idleACP struct {
	acp *acpSession
	at  time.Time
}

func NewUI(ctx context.Context, store *state.Store, warn func(error)) (*UI, error) {
	return NewUIWithNotifications(ctx, store, warn, nil, false)
}

// NewUIWithNotifications installs a daemon-owned dispatcher before queued work starts.
func NewUIWithNotifications(ctx context.Context, store *state.Store, warn func(error), dispatcher *notify.Dispatcher, includeProject bool) (*UI, error) {
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	ui := &UI{store: store, owner: owner, ctx: ctx, cancel: cancel, warn: warn,
		active: map[string]*uiRun{}, idle: map[string]*idleACP{}}
	if dispatcher != nil {
		ui.mobile = &mobileNotifications{dispatcher: dispatcher, includeProject: includeProject}
	}
	// Lookup reads the OpenCodeGo API key from local/config.json.
	ui.Lookup.root = store.Root()
	if !update.Probing() {
		ui.StartPending()
	}
	return ui, nil
}

func (ui *UI) StartPending() {
	store, warn := ui.store, ui.warn
	var ready []string
	var crashed []string
	if err := store.Read(func(tx *state.Tx) error {
		var readyErr, crashErr error
		ready, readyErr = tx.ReadySubagentQueues()
		crashed, crashErr = tx.PendingCrashRecoveries()
		return errors.Join(readyErr, crashErr)
	}); err != nil {
		warn(err)
	}
	for _, id := range ready {
		ui.DrainQueue(id)
	}
	for _, id := range crashed {
		ui.autoResumeCrashed(id)
	}
}

func (u *UI) Close() {
	u.mu.Lock()
	for _, job := range u.active {
		job.stopNotifications()
	}
	u.cancel()
	for id, item := range u.idle {
		delete(u.idle, id)
		item.acp.cancel()
	}
	u.mu.Unlock()
	u.jobs.Wait()
}

// Send starts a turn for a local UI client. The request's context never
// controls a turn already committed to the store.
func (u *UI) Send(id string, generation uint64) (string, error) {
	return u.send(id, generation, "", "", nil)
}

// SendRemote applies the remote execution policy inside the start transaction.
func (u *UI) SendRemote(id string, generation uint64, deviceID string) (string, error) {
	if deviceID == "" {
		return "", state.ErrRemoteForbidden
	}
	return u.send(id, generation, deviceID, "", nil)
}

// SendCLI accepts completion commands only from the private daemon endpoint.
func (u *UI) SendCLI(id string, generation uint64, hook string, notification ...state.WebhookNotification) (string, error) {
	return u.send(id, generation, "", hook, nil, notification...)
}

// ContinueRemote uses an independent prompt except for a Full device replacing a pending rewind.
func (u *UI) ContinueRemote(id string, generation uint64, deviceID string, next state.Continuation) (string, error) {
	if deviceID == "" {
		return "", state.ErrRemoteForbidden
	}
	return u.send(id, generation, deviceID, "", &next)
}

func (u *UI) send(id string, generation uint64, deviceID, hook string, next *state.Continuation, notification ...state.WebhookNotification) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.active[id] != nil || (generation == 0 && next == nil) {
		return "", domain.ErrConflict
	}
	gate, gateErr := update.Enter(false)
	if gateErr != nil {
		return "", gateErr
	}
	defer func() {
		if gate != nil {
			gate.Close()
		}
	}()
	var started state.Started
	var use, retire *acpSession
	err := u.store.Update(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if t.ReadOnly {
			return domain.ErrReadOnly
		}
		if deviceID != "" {
			if err := tx.ValidateRemoteExecution(t, deviceID); err != nil {
				return err
			}
			if t.RewindTurnID != "" {
				if next == nil || next.RewindTurnID != t.RewindTurnID {
					return state.ErrRemoteForbidden
				}
				if err := tx.ValidateRemoteAccess(t, deviceID, domain.RemoteFull); err != nil {
					return err
				}
			}
			if next != nil {
				if err := next.ApplySettings(&t); err != nil {
					return err
				}
			}
		}
		if err := u.Lookup.checkQuota(t.Provider, t.Model, time.Now()); err != nil {
			return err
		}
		if t.Provider == "agy" {
			available, err := u.acpSlot(t)
			if err != nil {
				return err
			}
			if available != nil {
				if available.acp.thread.ID == id && available.acp.matches(t) {
					use = available.acp
				} else {
					retire = available.acp
				}
			}
		}
		if next != nil {
			started, err = tx.StartContinuation(t, generation, *next, u.owner, time.Now())
		} else if len(notification) > 0 {
			started, err = tx.StartCLIWithWebhook(id, generation, u.owner, time.Now(), notification[0])
		} else {
			started, err = tx.StartUI(id, generation, u.owner, time.Now())
		}
		return err
	})
	if err != nil {
		return "", err
	}
	u.startJobLocked(gate, started, use, retire).completionHook = hook
	gate = nil
	return started.Run.TurnID, nil
}

func (u *UI) RetryComputerUse(id, turnID string) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.active[id] != nil {
		return "", domain.ErrConflict
	}
	gate, gateErr := update.Enter(false)
	if gateErr != nil {
		return "", gateErr
	}
	defer func() {
		if gate != nil {
			gate.Close()
		}
	}()
	var started state.Started
	err := u.store.Update(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if t.ReadOnly {
			return domain.ErrReadOnly
		}
		if err := u.Lookup.checkQuota(t.Provider, t.Model, time.Now()); err != nil {
			return err
		}
		started, err = tx.RetryComputerUse(id, turnID, u.owner, time.Now())
		return err
	})
	if err != nil {
		return "", err
	}
	u.startJobLocked(gate, started, nil, nil)
	gate = nil
	return started.Run.TurnID, nil
}

func (u *UI) autoResumeCrashed(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.active[id] != nil {
		return
	}
	gate, gateErr := update.Enter(false)
	if gateErr != nil {
		u.warn(gateErr)
		return
	}
	defer func() {
		if gate != nil {
			gate.Close()
		}
	}()
	var started state.Started
	var use, retire *acpSession
	now := time.Now()
	err := u.store.Update(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if t.ReadOnly || t.Status != "stopped" || domain.StringValue(t.ArchivedAt) != nil {
			return nil
		}
		rec := t.CrashRecovery
		if rec == nil || rec.Status != domain.CrashRecoveryStatusPending {
			return nil
		}
		if domain.ProviderDisabled(t.Provider) {
			return tx.MarkCrashRecoveryManual(id, "provider_disabled", domain.ProviderDisabledError(t.Provider).Error(), now)
		}
		if err := u.Lookup.checkQuota(t.Provider, t.Model, now); err != nil {
			return tx.MarkCrashRecoveryManual(id, "quota_exhausted", err.Error(), now)
		}
		if t.Provider == "agy" {
			available, err := u.acpSlot(t)
			if err != nil {
				return tx.MarkCrashRecoveryManual(id, "capacity", err.Error(), now)
			}
			if available != nil {
				if available.acp.thread.ID == id && available.acp.matches(t) {
					use = available.acp
				} else {
					retire = available.acp
				}
			}
		}
		started, err = tx.StartCrashResume(id, rec.InterruptedTurnID, true, u.owner, now)
		if err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return nil
			}
			return tx.MarkCrashRecoveryManual(id, "start_failed", err.Error(), now)
		}
		return nil
	})
	if err != nil {
		u.warn(err)
		return
	}
	if started.Run.ID != "" {
		u.startJobLocked(gate, started, use, retire)
		gate = nil
	}
}

func (u *UI) ResumeInterrupted(id, turnID string) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.active[id] != nil {
		return "", domain.ErrConflict
	}
	gate, gateErr := update.Enter(false)
	if gateErr != nil {
		return "", gateErr
	}
	defer func() {
		if gate != nil {
			gate.Close()
		}
	}()
	var started state.Started
	var use, retire *acpSession
	now := time.Now()
	err := u.store.Update(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if t.ReadOnly {
			return domain.ErrReadOnly
		}
		if err := u.Lookup.checkQuota(t.Provider, t.Model, now); err != nil {
			return err
		}
		if t.Provider == "agy" {
			available, err := u.acpSlot(t)
			if err != nil {
				return err
			}
			if available != nil {
				if available.acp.thread.ID == id && available.acp.matches(t) {
					use = available.acp
				} else {
					retire = available.acp
				}
			}
		}
		started, err = tx.StartCrashResume(id, turnID, false, u.owner, now)
		return err
	})
	if err != nil {
		return "", err
	}
	u.startJobLocked(gate, started, use, retire)
	gate = nil
	return started.Run.TurnID, nil
}

func (u *UI) DismissCrashRecovery(id string) error {
	return u.store.Update(func(tx *state.Tx) error {
		return tx.DismissCrashRecovery(id)
	})
}

func (u *UI) startJobLocked(gate *os.File, started state.Started, use, retire *acpSession) *uiRun {
	if use != nil {
		delete(u.idle, use.thread.ID)
	}
	if retire != nil {
		delete(u.idle, retire.thread.ID)
		retire.cancel()
	}
	ctx, cancel := context.WithCancel(u.ctx)
	job := &uiRun{
		mobile:      u.mobile,
		started:     started,
		cancel:      cancel,
		done:        make(chan struct{}),
		permissions: make(chan permissionAnswer),
		steers:      make(chan steerRequest),
	}
	u.active[started.Thread.ID] = job
	u.jobs.Add(1)
	// Hold admission through asynchronous completion hooks and queue delivery.
	go func() {
		if gate != nil {
			defer gate.Close()
		}
		u.execute(ctx, job, use, retire)
	}()
	return job
}

func (u *UI) startNextQueuedLocked(id string) (string, bool, error) {
	return u.startQueuedLocked(id, "", false)
}

func (u *UI) startQueuedLocked(id, messageID string, automatic bool) (string, bool, error) {
	if u.ctx.Err() != nil || u.active[id] != nil {
		return "", false, domain.ErrConflict
	}
	gate, gateErr := update.Enter(false)
	if gateErr != nil {
		return "", false, gateErr
	}
	defer func() {
		if gate != nil {
			gate.Close()
		}
	}()
	var started state.Started
	var ok bool
	var use, retire *acpSession
	err := u.store.Update(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if t.ReadOnly {
			return domain.ErrReadOnly
		}
		if automatic && (t.Status != "idle" || domain.StringValue(t.ArchivedAt) != nil) {
			return nil
		}
		if len(t.QueuedMessages) == 0 {
			if messageID != "" {
				return domain.ErrNotFound
			}
			return nil
		}
		if err := u.Lookup.checkQuota(t.Provider, t.Model, time.Now()); err != nil {
			return err
		}
		if t.Provider == "agy" {
			available, err := u.acpSlot(t)
			if err != nil {
				return err
			}
			if available != nil {
				if available.acp.thread.ID == id && available.acp.matches(t) {
					use = available.acp
				} else {
					retire = available.acp
				}
			}
		}
		started, ok, err = tx.StartQueuedMessage(id, messageID, u.owner, time.Now())
		return err
	})
	if err != nil || !ok {
		return "", ok, err
	}
	u.startJobLocked(gate, started, use, retire)
	gate = nil
	return started.Run.TurnID, true, nil
}

// Enqueue appends a follow-up message to the thread's queue. If the thread is
// idle and had no previously queued items (e.g. a turn finished just before
// this call), it immediately starts the message as the next turn.
func (u *UI) Enqueue(id, prompt string, attachments []domain.Attachment) (domain.QueuedMessage, string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return domain.QueuedMessage{}, "", domain.ErrConflict
	}
	var msg domain.QueuedMessage
	var shouldStart bool
	err := u.store.Update(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if t.ReadOnly {
			return domain.ErrReadOnly
		}
		hadQueued := len(t.QueuedMessages) > 0
		msg, err = tx.Enqueue(id, prompt, attachments, time.Now())
		if err != nil {
			return err
		}
		shouldStart = u.active[id] == nil && !t.Running() && !hadQueued
		return nil
	})
	if err != nil {
		return domain.QueuedMessage{}, "", err
	}
	if shouldStart {
		turnID, _, startErr := u.startNextQueuedLocked(id)
		if errors.Is(startErr, ErrQuotaExhausted) {
			return msg, "", nil
		}
		if startErr != nil {
			return msg, "", startErr
		}
		return msg, turnID, nil
	}
	return msg, "", nil
}

// EnqueueRemote accepts only the exact turn currently owned by this daemon.
func (u *UI) EnqueueRemote(id, turnID, prompt, deviceID string) (domain.QueuedMessage, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	job := u.active[id]

	var msg domain.QueuedMessage
	err := u.store.Update(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}

		if err := tx.ValidateRemoteExecution(t, deviceID); err != nil {
			return err
		}
		if u.ctx.Err() != nil || job == nil || job.started.Run.TurnID != turnID || !t.Running() || len(t.Turns) == 0 || t.Turns[len(t.Turns)-1].ID != turnID {
			return domain.ErrConflict
		}
		msg, err = tx.EnqueueRemote(id, prompt, deviceID, time.Now())
		return err
	})
	return msg, err
}

func (u *UI) Dequeue(id, messageID string) (domain.QueuedMessage, error) {
	var msg domain.QueuedMessage
	err := u.store.Update(func(tx *state.Tx) error {
		var err error
		msg, err = tx.Dequeue(id, messageID)
		return err
	})
	return msg, err
}

func (u *UI) SendQueued(id string) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	turnID, ok, err := u.startNextQueuedLocked(id)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", domain.ErrConflict
	}
	return turnID, nil
}

func queuedSteerTarget(tx *state.Tx, t domain.Thread, messageID string) (domain.QueuedMessage, error) {
	if t.ReadOnly {
		return domain.QueuedMessage{}, domain.ErrReadOnly
	}
	for _, item := range t.QueuedMessages {
		if messageID != "" && item.ID != messageID {
			continue
		}
		if item.Remote {
			if err := tx.ValidateQueuedRemote(t, item, "queue.steer"); err != nil {
				return domain.QueuedMessage{}, err
			}
		}
		if domain.ProviderDisabled(t.Provider) {
			return domain.QueuedMessage{}, domain.ProviderDisabledError(t.Provider)
		}
		if domain.StringValue(t.ArchivedAt) != nil {
			return domain.QueuedMessage{}, domain.ErrConflict
		}
		return item, nil
	}
	if messageID != "" {
		return domain.QueuedMessage{}, domain.ErrNotFound
	}
	return domain.QueuedMessage{}, domain.ErrConflict
}

// SteerQueued applies a queued message immediately even while a turn is active.
// For Codex, it sends an in-turn turn/steer request without cancelling the turn.
// For other providers, it interrupts the active turn and immediately starts the
// selected queued message as the next turn. When no turn is active, it starts
// the queued message immediately.
func (u *UI) SteerQueued(ctx context.Context, id, messageID string) (SteerResult, error) {
	if messageID != "" && !domain.ValidID(messageID) {
		return SteerResult{}, domain.Invalid("Invalid queue item ID")
	}
	u.mu.Lock()
	if u.ctx.Err() != nil {
		u.mu.Unlock()
		return SteerResult{}, domain.ErrConflict
	}
	job := u.active[id]
	if job == nil {
		var thread domain.Thread
		var runID, turnID, target string
		err := u.store.Read(func(tx *state.Tx) error {
			var e error
			thread, e = tx.Get(id, nil)
			if e != nil {
				return e
			}
			if thread.ReadOnly {
				return domain.ErrReadOnly
			}
			if thread.Running() {
				item, err := queuedSteerTarget(tx, thread, messageID)
				if err != nil {
					return err
				}
				target = item.ID
				runID, turnID, e = tx.ActiveRunTarget(id)
			}
			return e
		})
		if err != nil {
			u.mu.Unlock()
			return SteerResult{}, err
		}
		if thread.Running() {
			if thread.Provider != "codex" {
				u.mu.Unlock()
				return SteerResult{}, domain.ErrConflict
			}
			if err := u.Lookup.checkQuota(thread.Provider, thread.Model, time.Now()); err != nil {
				u.mu.Unlock()
				return SteerResult{}, err
			}
			u.mu.Unlock()
			path, err := steerSocketPath(u.store.Root(), id)
			if err != nil {
				return SteerResult{}, err
			}
			params := struct {
				ThreadID  string `json:"threadId"`
				RunID     string `json:"runId"`
				TurnID    string `json:"turnId"`
				MessageID string `json:"messageId"`
			}{id, runID, turnID, target}
			err = callRunSocket(ctx, path, "run.steer", params)
			if err == nil {
				return SteerResult{Mode: "steer", TurnID: turnID}, nil
			}
			// Acknowledgement can be lost after the steer was recorded.
			var current domain.Thread
			deadline := time.NewTimer(3 * time.Second)
			defer deadline.Stop()
			for {
				readErr := u.store.Read(func(tx *state.Tx) error { var e error; current, e = tx.Get(id, nil); return e })
				if readErr != nil {
					return SteerResult{}, normalizeSteerSocketErr(err)
				}
				if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) || !current.Running() || len(current.Turns) == 0 || current.Turns[len(current.Turns)-1].ID != turnID {
					break
				}
				select {
				case <-time.After(25 * time.Millisecond):
				case <-deadline.C:
					return SteerResult{}, normalizeSteerSocketErr(err)
				case <-ctx.Done():
					return SteerResult{}, ctx.Err()
				}
			}
			if res, ok := deliveredResultInThread(current, target); ok {
				return res, nil
			}
			queued := false
			for _, m := range current.QueuedMessages {
				if m.ID == target {
					queued = true
					break
				}
			}
			if queued && !current.Running() {
				return u.fallbackStartAfterDone(id, target)
			}
			if !queued && current.Running() && len(current.Turns) > 0 && current.Turns[len(current.Turns)-1].ID != turnID {
				return SteerResult{Mode: "started", TurnID: current.Turns[len(current.Turns)-1].ID}, nil
			}
			return SteerResult{}, normalizeSteerSocketErr(err)
		}
		turnID, ok, err := u.startQueuedLocked(id, messageID, false)
		u.mu.Unlock()
		if err != nil {
			return SteerResult{}, err
		}
		if !ok {
			return SteerResult{}, domain.ErrConflict
		}
		return SteerResult{Mode: "started", TurnID: turnID}, nil
	}
	var target domain.QueuedMessage
	readErr := u.store.Read(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		target, err = queuedSteerTarget(tx, t, messageID)
		return err
	})
	if readErr != nil {
		u.mu.Unlock()
		return SteerResult{}, readErr
	}
	if err := u.Lookup.checkQuota(job.started.Thread.Provider, job.started.Thread.Model, time.Now()); err != nil {
		u.mu.Unlock()
		return SteerResult{}, err
	}
	job.mu.Lock()
	if job.steering || job.interruptSteerID != "" {
		job.mu.Unlock()
		u.mu.Unlock()
		return SteerResult{}, domain.ErrConflict
	}
	if job.started.Thread.Provider == "codex" {
		job.steering = true
		job.mu.Unlock()
		u.mu.Unlock()
		defer func() {
			job.mu.Lock()
			job.steering = false
			job.mu.Unlock()
		}()
		req := steerRequest{
			messageID:   target.ID,
			prompt:      target.Prompt,
			attachments: target.Attachments,
			result:      make(chan error, 1),
			ctx:         ctx,
		}
		select {
		case job.steers <- req:
		case <-job.done:
			return u.fallbackStartAfterDone(id, target.ID)
		case <-ctx.Done():
			return SteerResult{}, ctx.Err()
		}
		var err error
		select {
		case err = <-req.result:
		case <-job.done:
			select {
			case err = <-req.result:
			default:
				return u.fallbackStartAfterDone(id, target.ID)
			}
		}
		if err != nil {
			if errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrNotFound) {
				if res, ok := u.deliveredQueuedResult(id, target.ID); ok {
					return res, nil
				}
			}
			if errors.Is(err, domain.ErrConflict) {
				select {
				case <-job.done:
					return u.fallbackStartAfterDone(id, target.ID)
				default:
				}
			}
			return SteerResult{}, err
		}
		return SteerResult{Mode: "steer", TurnID: job.started.Run.TurnID}, nil
	}
	ch := make(chan steerOutcome, 1)
	job.interruptSteerID = target.ID
	job.interruptSteerResult = ch
	job.mu.Unlock()
	u.mu.Unlock()
	job.stopNotifications()
	job.cancel()
	select {
	case outcome := <-ch:
		if outcome.err != nil {
			return SteerResult{}, outcome.err
		}
		return SteerResult{Mode: "interrupt", TurnID: outcome.turnID}, nil
	case <-ctx.Done():
		return SteerResult{}, ctx.Err()
	}
}

func deliveredResultInThread(thread domain.Thread, messageID string) (SteerResult, bool) {
	if messageID == "" {
		return SteerResult{}, false
	}
	for _, turn := range thread.Turns {
		if turn.ID == messageID {
			return SteerResult{Mode: "started", TurnID: turn.ID}, true
		}
		for _, event := range turn.Events {
			if event["subtype"] == "steer" && event["queueMessageId"] == messageID {
				return SteerResult{Mode: "steer", TurnID: turn.ID}, true
			}
		}
	}
	return SteerResult{}, false
}

func (u *UI) deliveredQueuedResult(id, messageID string) (SteerResult, bool) {
	var current domain.Thread
	if err := u.store.Read(func(tx *state.Tx) error {
		var readErr error
		current, readErr = tx.Get(id, nil)
		return readErr
	}); err != nil {
		return SteerResult{}, false
	}
	return deliveredResultInThread(current, messageID)
}

func normalizeSteerSocketErr(err error) error {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return domain.ErrConflict
	}
	var rpc *socketapi.Error
	if errors.As(err, &rpc) {
		switch rpc.Code {
		case "conflict":
			return domain.ErrConflict
		case "not_found":
			return domain.ErrNotFound
		case "invalid_params":
			return domain.Invalid(rpc.Message)
		case "read_only":
			return domain.ErrReadOnly
		default:
			return errors.New(rpc.Message)
		}
	}
	return err
}

func (u *UI) fallbackStartAfterDone(id, messageID string) (SteerResult, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if active := u.active[id]; active != nil {
		var stillQueued bool
		if err := u.store.Read(func(tx *state.Tx) error {
			t, err := tx.Get(id, nil)
			if err != nil {
				return err
			}
			for _, item := range t.QueuedMessages {
				if item.ID == messageID {
					stillQueued = true
					break
				}
			}
			return nil
		}); err == nil && !stillQueued {
			return SteerResult{Mode: "started", TurnID: active.started.Run.TurnID}, nil
		}
		return SteerResult{}, domain.ErrConflict
	}
	turnID, ok, err := u.startQueuedLocked(id, messageID, false)
	if err != nil {
		return SteerResult{}, err
	}
	if !ok {
		return SteerResult{}, domain.ErrConflict
	}
	return SteerResult{Mode: "started", TurnID: turnID}, nil
}

func (u *UI) DrainQueue(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, _, err := u.startQueuedLocked(id, "", true); err != nil && !errors.Is(err, domain.ErrConflict) {
		u.warn(err)
	}
}

func (u *UI) ResumeSubagentQueue(id string) error {
	if u.ctx.Err() != nil {
		return domain.ErrConflict
	}
	var ready bool
	err := u.store.Read(func(tx *state.Tx) error {
		var err error
		ready, err = tx.SubagentQueueReady(id)
		return err
	})
	if err == nil && ready {
		u.DrainQueue(id)
	}
	return err
}

func (u *UI) acpSlot(t domain.Thread) (*idleACP, error) {
	if own := u.idle[t.ID]; own != nil {
		return own, nil // Reuse matching settings, or retire this instance.
	}
	u.retired = slices.DeleteFunc(u.retired, func(a *acpSession) bool { return !a.alive() })
	used := len(u.idle) + len(u.retired)
	for _, job := range u.active {
		if job.started.Thread.Provider == "agy" {
			used++
		}
	}
	if used < acpCapacity {
		return nil, nil
	}
	var oldest *idleACP
	for _, item := range u.idle {
		if oldest == nil || item.at.Before(oldest.at) {
			oldest = item
		}
	}
	if oldest == nil {
		return nil, ErrCapacity
	}
	return oldest, nil
}

func (u *UI) execute(ctx context.Context, job *uiRun, acp, retire *acpSession) {
	defer u.jobs.Done()
	defer job.cancel()
	if retire != nil {
		<-retire.process.Done
	}
	var thread domain.Thread
	var err error
	if job.started.Thread.Provider == "agy" {
		acp, thread, err = u.executeACP(ctx, job, acp)
	} else {
		thread, err = executeJSONL(ctx, u.store, job.started, job, nil, u.warn)
	}
	u.finishJob(job, acp, thread, err)
}

func (u *UI) finishJob(job *uiRun, acp *acpSession, thread domain.Thread, err error) {
	u.mu.Lock()
	id := job.started.Thread.ID
	job.mu.Lock()
	interruptSteerID := job.interruptSteerID
	interruptSteerCh := job.interruptSteerResult
	job.interruptSteerID = ""
	job.interruptSteerResult = nil
	job.mu.Unlock()
	delete(u.active, id)
	if acp != nil && u.ctx.Err() == nil && acp.alive() {
		item := &idleACP{acp: acp, at: time.Now()}
		u.idle[id] = item
		time.AfterFunc(acpIdle, func() {
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.idle[id] == item {
				u.retireIdle(id, acp)
			}
		})
	} else if acp != nil {
		acp.cancel()
	}
	close(job.done)
	u.mu.Unlock()
	if errors.Is(err, syscall.ENOSPC) && !job.reapUnconfirmed {
		thread, err = u.store.FinishDiskFull(u.ctx, job.started, job.pending, job.pendingSession)
	}
	if err != nil {
		u.warn(fmt.Errorf("Failed to finalize turn sessionId=%s turnId=%s provider=%s: %w",
			id, job.started.Run.TurnID, job.started.Thread.Provider, err))
		if interruptSteerCh != nil {
			interruptSteerCh <- steerOutcome{err: err}
		}
	} else {
		if thread.SubagentFrom != "" && (thread.Status == "idle" || thread.Status == "error" || thread.Status == "stopped") {
			if err := u.ResumeSubagentQueue(thread.SubagentFrom); err != nil {
				u.warn(err)
			}
		}
		Complete(u.store, thread, job.completionHook, u.warn)
		if interruptSteerID != "" {
			if thread.Status == "stopped" || thread.Status == "idle" {
				u.mu.Lock()
				turnID, ok, startErr := u.startQueuedLocked(id, interruptSteerID, false)
				u.mu.Unlock()
				if startErr != nil {
					interruptSteerCh <- steerOutcome{err: startErr}
				} else if !ok {
					interruptSteerCh <- steerOutcome{err: domain.ErrConflict}
				} else {
					interruptSteerCh <- steerOutcome{turnID: turnID}
				}
			} else {
				interruptSteerCh <- steerOutcome{err: domain.ErrConflict}
			}
		} else if thread.Status == "idle" {
			u.DrainQueue(id)
		}
	}
}

func (u *UI) ownedRun(id, deviceID string) (*uiRun, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.ownedRunLocked(id, deviceID, "")
}

func (u *UI) ownedRunLocked(id, deviceID, stopTurnID string) (*uiRun, error) {
	job := u.active[id]
	if err := u.store.Read(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if deviceID != "" {
			required := domain.RemoteFull
			if stopTurnID != "" {
				required = domain.RemoteExecute
			}
			if err := tx.ValidateRemoteAccess(t, deviceID, required); err != nil {
				return err
			}
		}
		if t.ReadOnly {
			return domain.ErrReadOnly
		}
		if job == nil || !t.Running() || len(t.Turns) == 0 || job.started.Run.TurnID != t.Turns[len(t.Turns)-1].ID {
			return domain.ErrConflict
		}
		if stopTurnID != "" {
			if job.started.Run.TurnID != stopTurnID {
				return domain.ErrConflict
			}
			job.cancel()
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return job, nil
}

// ActiveTurns returns a snapshot without holding the UI lock while reading the store.
func (u *UI) ActiveTurns() map[string]string {
	u.mu.Lock()
	defer u.mu.Unlock()
	turns := make(map[string]string, len(u.active))
	for id, job := range u.active {
		turns[id] = job.started.Run.TurnID
	}
	return turns
}

// StopTurn stops only the matching turn owned by this UI. Selection and
// cancellation share the same lock as starting and retiring UI runs.
func (u *UI) StopTurn(id, turnID string) error { return u.stopTurn(id, turnID, "") }
func (u *UI) StopRemoteTurn(id, turnID, deviceID string) error {
	if deviceID == "" {
		return state.ErrRemoteForbidden
	}
	return u.stopTurn(id, turnID, deviceID)
}
func (u *UI) stopTurn(id, turnID, deviceID string) error {
	if !domain.ValidID(id) || !domain.ValidID(turnID) {
		return domain.Invalid("Invalid session ID or turn ID")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	job, err := u.ownedRunLocked(id, deviceID, turnID)
	if err != nil {
		return err
	}
	// Notification checks can acquire state.lock under their own mutex.
	job.stopNotifications()
	return nil
}

func (u *UI) Stop(id string) error {
	job, err := u.ownedRun(id, "")
	if err == nil {
		job.stopNotifications()
		job.cancel()
	} else if errors.Is(err, domain.ErrConflict) {
		err = stopWorker(u.ctx, u.store, id)
		var rpc *socketapi.Error
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.As(err, &rpc) && rpc.Code == "conflict" {
			return domain.ErrConflict
		}
	}
	return err
}

func (u *UI) Answer(ctx context.Context, id, turnID, requestID, optionID string) error {
	return u.AnswerFrom(ctx, id, turnID, requestID, optionID, "")
}
func (u *UI) AnswerFrom(ctx context.Context, id, turnID, requestID, optionID, deviceID string) error {
	job, err := u.ownedRun(id, deviceID)
	if err == nil && usesApprovalHook(job.started.Thread.Provider) && job.started.Run.TurnID == turnID {
		return answerPermissionSocket(ctx, u.store.Root(), id, turnID, requestID, optionID, deviceID)
	}
	if err != nil {
		if !errors.Is(err, domain.ErrConflict) {
			return err
		}
		// CLI workers run in a different process from the UI core. Route only
		// live provider requests through their private, per-thread socket;
		// the worker checks the request and option again when it receives them.
		var thread domain.Thread
		if err := u.store.Read(func(tx *state.Tx) error {
			var readErr error
			thread, readErr = tx.Get(id, nil)
			if readErr == nil && deviceID != "" {
				return tx.ValidateRemoteAccess(thread, deviceID, domain.RemoteFull)
			}
			return readErr
		}); err != nil {
			return err
		}
		if thread.ReadOnly {
			return domain.ErrReadOnly
		}
		if !domain.ValidProvider(thread.Provider) || thread.Status != "waiting_permission" || len(thread.Turns) == 0 || thread.Turns[len(thread.Turns)-1].ID != turnID {
			return domain.ErrConflict
		}
		if err := answerPermissionSocket(ctx, u.store.Root(), id, turnID, requestID, optionID, deviceID); err != nil {
			var rpc *socketapi.Error
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.As(err, &rpc) && rpc.Code == "conflict" {
				return domain.ErrConflict
			}
			return err
		}
		return nil
	}
	if (job.started.Thread.Provider != "agy" && job.started.Thread.Provider != "codex") || job.started.Run.TurnID != turnID {
		return domain.ErrConflict
	}
	answer := permissionAnswer{id: requestID, option: optionID, deviceID: deviceID, result: make(chan error, 1), ctx: ctx}
	select {
	case job.permissions <- answer:
	case <-job.done:
		return domain.ErrConflict
	case <-ctx.Done():
		return ctx.Err()
	}
	// Once received, every handler returns a result even if the run ends.
	return <-answer.result
}

func (u *UI) ReadThread(ref string) (domain.Thread, uint64, []domain.Project, error) {
	// Lock the candidate before entering the store, in the same order as saveOutput.
	// Only ResolveThreadID can decide whether the reference is unique across all sessions.
	candidate := domain.NormalizeThreadRef(ref)
	u.mu.Lock()
	job := u.active[candidate]
	if job == nil {
		prefix := strings.ToLower(candidate)
		for id, active := range u.active {
			if strings.HasPrefix(strings.ToLower(id), prefix) {
				candidate, job = id, active
				if strings.EqualFold(id, prefix) {
					break
				}
			}
		}
	}
	u.mu.Unlock()
	if job != nil {
		job.mu.Lock()
		defer job.mu.Unlock()
	}
	var t domain.Thread
	var projects []domain.Project
	err := u.store.Read(func(tx *state.Tx) error {
		id, err := tx.ResolveThreadID(ref)
		for _, diagnostic := range tx.Diagnostics {
			u.warn(diagnostic)
		}
		if err != nil {
			return err
		}
		projects, err = tx.Projects()
		if err != nil {
			return err
		}
		t, err = tx.Get(id, projects)
		if err != nil {
			return err
		}
		if job != nil && id == candidate {
			t, err = tx.WithPending(t, job.started.Run.TurnID, job.pending)
		}
		return err
	})
	return t, t.DraftGeneration, projects, err
}

func (j *uiRun) publish(buffer *eventBuffer) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.pending = append(j.pending[:0], buffer.pending...)
	if buffer.lastText != "" {
		i := buffer.index[buffer.lastText]
		j.pending[i].Value = domain.Event{"type": "text", "text": buffer.text.String()}
	}
}

func saveOutput(store *state.Store, started state.Started, job *uiRun, buffer *eventBuffer, session, title *string, commands *[]domain.AvailableCommand, end *state.End, final *domain.Thread, notificationJobs ...*uiRun) error {
	if job != nil {
		job.mu.Lock()
		defer job.mu.Unlock()
	}
	err := store.Update(func(tx *state.Tx) error {
		err := tx.SaveRunOutput(started.Thread.ID, started.Run.ID, buffer.pending, session, title, commands, end, time.Now())
		if err == nil && end != nil {
			*final, err = tx.Get(started.Thread.ID, nil)
		}
		return err
	})
	if err == nil {
		notificationJob := job
		if notificationJob == nil && len(notificationJobs) != 0 {
			notificationJob = notificationJobs[0]
		}
		notifySavedPermissions(store, started, notificationJob, buffer.pending)
	}
	if job != nil && end != nil && errors.Is(err, syscall.ENOSPC) {
		job.pending = buffer.pending
		job.pendingSession = session
		job.reapUnconfirmed = end.ReapUnconfirmed
	}
	if err == nil && job != nil {
		job.pending = nil
		if job.mobile != nil {
			job.mobile.enqueueSaved(store, started, job, buffer.pending, end)
		}
	}
	return err
}

func (a *acpSession) matches(t domain.Thread) bool {
	if !a.alive() || a.thread.Cwd != t.Cwd || !slices.Equal(a.thread.AdditionalDirs, t.AdditionalDirs) {
		return false
	}
	if domain.AgyACPLaunchProfile(a.thread.PermissionMode) != domain.AgyACPLaunchProfile(t.PermissionMode) ||
		domain.CanCreateRunDraft(a.thread.PermissionMode) != domain.CanCreateRunDraft(t.PermissionMode) {
		return false
	}
	if a.sessionID != "" && (t.ProviderSessionID == nil || *t.ProviderSessionID != a.sessionID) {
		return false
	}
	return true
}

func (u *UI) ForgetIdle(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if item := u.idle[id]; item != nil {
		u.retireIdle(id, item.acp)
	}
}

func (u *UI) retireIdle(id string, acp *acpSession) {
	delete(u.idle, id)
	u.retired = append(u.retired, acp)
	acp.cancel()
}
