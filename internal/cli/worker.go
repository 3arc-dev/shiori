package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

type workerJob struct {
	ID          string                `json:"id"`
	Generation  uint64                `json:"generation"`
	Hook        string                `json:"hook"`
	Webhook     string                `json:"webhook"`
	Notify      bool                  `json:"notify,omitempty"`
	Root        string                `json:"root,omitempty"`
	Reservation *state.SubagentRecord `json:"reservation,omitempty"`
	AfterTurn   string                `json:"afterTurn,omitempty"`
	Queue       bool                  `json:"queue,omitempty"`
}

type workerReply struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

const (
	defaultWorkerAckTimeout  = 10 * time.Second
	workerStopConfirmTimeout = 2 * time.Second
	workerExitConfirmTimeout = 100 * time.Millisecond
)

func spawnWorker(job workerJob) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	return spawnWorkerCommand(job, executable, []string{"_run-worker"}, defaultWorkerAckTimeout)
}

func spawnWorkerCommand(job workerJob, executable string, args []string, ackTimeout time.Duration) error {
	_, err := launchWorkerCommand(job, executable, args, ackTimeout)
	return err
}

func launchSubagentWorker(root string, reservation state.SubagentRecord, generation uint64) (failureConfirmed bool, err error) {
	executable, err := os.Executable()
	if err != nil {
		return true, err
	}
	job := workerJob{ID: reservation.ChildID, Generation: generation, Root: root, Reservation: &reservation}
	return launchWorkerCommand(job, executable, []string{"_run-worker"}, defaultWorkerAckTimeout)
}

// launchWorkerCommand reports whether the worker is known to have failed to start its turn.
func launchWorkerCommand(job workerJob, executable string, args []string, ackTimeout time.Duration) (bool, error) {
	requestR, requestW, err := os.Pipe()
	if err != nil {
		return true, err
	}
	defer requestR.Close()
	defer requestW.Close()
	replyR, replyW, err := os.Pipe()
	if err != nil {
		return true, err
	}
	defer replyR.Close()
	defer replyW.Close()
	cmd := exec.Command(executable, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{requestR, replyW}
	if err := cmd.Start(); err != nil {
		return true, err
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	_ = requestR.Close()
	_ = replyW.Close()
	stopWorker := func() bool {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-waitDone:
			return true
		case <-time.After(workerStopConfirmTimeout):
			return false
		}
	}
	deadline := time.Now().Add(ackTimeout)
	_ = requestW.SetWriteDeadline(deadline)
	_ = replyR.SetReadDeadline(deadline)
	subagent := job.Reservation != nil || job.Queue
	if err := json.NewEncoder(requestW).Encode(job); err != nil {
		if !subagent {
			stopWorker()
		}
		return false, fmt.Errorf("could not send the request to start a background run for session %s: %w", job.ID, err)
	}
	_ = requestW.Close()
	var reply workerReply
	if err := json.NewDecoder(io.LimitReader(replyR, 64<<10)).Decode(&reply); err != nil {
		if subagent {
			ackErr := fmt.Errorf("could not confirm the delegated run started for session %s: %w", job.ID, err)
			if errors.Is(err, io.EOF) {
				select {
				case <-waitDone:
					// The caller checks persisted history before marking the reservation failed.
					return true, fmt.Errorf("the delegation worker exited before acknowledging startup for session %s: %w", job.ID, err)
				case <-time.After(workerExitConfirmTimeout):
				}
			}
			return false, ackErr
		}
		stopped := stopWorker()
		if stopped {
			return false, fmt.Errorf("could not confirm the background run started for session %s. It may have started. Check with shiori show %s: %w", job.ID, job.ID, err)
		}
		return false, fmt.Errorf("could not confirm startup or shutdown of the background run for session %s. It may still be running. Check with shiori show %s: %w", job.ID, job.ID, err)
	}
	if !reply.OK {
		if subagent && reply.Error == "" {
			return false, fmt.Errorf("invalid startup response for delegated session %s", job.ID)
		}
		return true, errors.New(reply.Error)
	}
	return false, nil
}

func (c *commandLine) worker(args []string) error {
	if len(args) != 0 {
		return errors.New("The internal worker cannot be invoked directly")
	}
	request, err := runner.OpenInheritedPipe(3)
	if err != nil {
		return err
	}
	defer request.Close()
	reply, err := runner.OpenInheritedPipe(4)
	if err != nil {
		return err
	}
	defer reply.Close()
	var job workerJob
	if err := json.NewDecoder(io.LimitReader(request, 1<<20)).Decode(&job); err != nil {
		return err
	}
	_ = request.Close()
	ack := json.NewEncoder(reply)
	fail := func(err error) error {
		_ = ack.Encode(workerReply{Error: err.Error()})
		return err
	}
	if !domain.ValidID(job.ID) || job.Generation == 0 && !job.Queue {
		return fail(errors.New("Invalid draft for the internal worker"))
	}
	if c.ctx.Err() != nil {
		return fail(c.ctx.Err())
	}
	subagent := job.Reservation != nil
	if job.Queue {
		if !filepath.IsAbs(job.Root) || subagent || job.Generation != 0 {
			return fail(errors.New("Invalid message queue for the internal worker"))
		}
		c.store, err = state.Open(job.Root)
	} else if subagent {
		if !filepath.IsAbs(job.Root) || job.ID != job.Reservation.ChildID {
			return fail(errors.New("Invalid delegation for the internal worker"))
		}
		c.store, err = state.Open(job.Root)
	} else {
		err = c.openStore()
	}
	if err != nil {
		return fail(err)
	}
	if c.ctx.Err() != nil {
		return fail(c.ctx.Err())
	}
	var started state.Started
	if subagent || job.Queue {
		owner, identifyErr := runner.Identify(os.Getpid())
		if identifyErr != nil {
			return fail(identifyErr)
		}
		err = c.store.Update(func(tx *state.Tx) error {
			if job.Queue {
				if job.AfterTurn != "" {
					t, err := tx.Get(job.ID, nil)
					if err != nil || t.Status != "idle" || len(t.Turns) == 0 || t.Turns[len(t.Turns)-1].ID != job.AfterTurn {
						return err
					}
				} else if ready, err := tx.SubagentQueueReady(job.ID); err != nil || !ready {
					return err
				}
				var startErr error
				started, _, startErr = tx.StartNextQueued(job.ID, owner, time.Now())
				return startErr
			}
			var startErr error
			started, startErr = tx.StartSubagent(*job.Reservation, job.Generation, owner, time.Now())
			return startErr
		})
	} else {
		started, err = app.StartCLI(c.store, job.ID, job.Generation, webhookNotification(job.Notify, job.Webhook)...)
	}
	if err != nil {
		return fail(err)
	}
	if started.Run.ID == "" {
		return ack.Encode(workerReply{OK: true})
	}
	socketapi.Notify(c.store.Root())
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	var beforeFinish func()
	if subagent || job.Queue {
		cleanup, err := app.StartWorkerControlSocket(c.ctx, c.store, started, cancel)
		if err != nil {
			cancel()
			c.warn(err)
		} else {
			// A result can start the moment the parent finish is persisted.
			// Release its old control socket before publishing that finish.
			beforeFinish = sync.OnceFunc(cleanup)
			defer beforeFinish()
		}
	}
	if ctx.Err() != nil || (ack.Encode(workerReply{OK: true}) != nil && !subagent && !job.Queue) {
		cancel()
	}
	_ = reply.Close()
	thread, err := app.ExecuteStartedCLI(ctx, c.store, started, beforeFinish, c.warn)
	socketapi.Notify(c.store.Root())
	if err == nil {
		c.resumeQueues(thread)
		if !subagent && !job.Queue {
			app.Complete(c.store, thread, job.Hook, c.warn)
		}
	}
	return err
}

// A CLI-owned completion can advance its own queue and wake a parent.
// The worker rechecks the queue and idle state under the store's write lock.
func (c *commandLine) resumeQueues(thread domain.Thread) {
	if thread.Status == "idle" && len(thread.QueuedMessages) > 0 && len(thread.Turns) > 0 {
		if err := spawnWorker(workerJob{ID: thread.ID, Root: c.store.Root(), Queue: true, AfterTurn: thread.Turns[len(thread.Turns)-1].ID}); err != nil {
			c.warn(err)
		}
		if thread.SubagentFrom == "" {
			return
		}
	}
	id := thread.SubagentFrom
	if id == "" {
		id = thread.ID
	}
	var ready bool
	if err := c.store.Read(func(tx *state.Tx) error {
		var err error
		ready, err = tx.SubagentQueueReady(id)
		return err
	}); err != nil {
		c.warn(err)
	} else if ready {
		c.startSubagentQueue(id)
	}
}

func (c *commandLine) startSubagentQueue(id string) {
	if socketapi.NotifySubagentQueue(c.store.Root(), id) {
		return
	}
	if err := spawnWorker(workerJob{ID: id, Root: c.store.Root(), Queue: true}); err != nil {
		c.warn(err)
	}
}

func (c *commandLine) warn(err error) { fmt.Fprintln(c.stderr, "[shiori]", err) }

func webhookNotification(enabled bool, override string) []state.WebhookNotification {
	if !enabled && override == "" {
		return nil
	}
	return []state.WebhookNotification{{Override: override}}
}
