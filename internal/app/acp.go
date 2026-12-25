package app

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

type acpSession struct {
	process        *runner.ACPProcess
	cancel         context.CancelFunc
	instance       string
	thread         domain.Thread
	lines          <-chan string
	nextID         int
	initialized    bool
	supportsImages bool
	sessionID      string
	defaultModeID  string
	appliedModeID  string
	draftMCP       *runner.DraftMCPServer
}

type acpMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params map[string]any  `json:"params"`
	Result map[string]any  `json:"result"`
	Error  *acpError       `json:"error"`
}

type acpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *acpError) Error() string { return e.Message }

type permissionRequest struct {
	id        json.RawMessage
	event     domain.Event
	method    string
	optionIDs map[string]string
	tracked   bool
	callID    string
	itemID    string
}

type permissionAnswer struct {
	id, option, deviceID string
	result               chan error
	ctx                  context.Context
}

// The owning event loop accepts a remote decision only after matching the
// pending request and checking the current grants. No lock crosses provider I/O.
func (a permissionAnswer) authorize(store *state.Store, started state.Started, event domain.Event) error {
	if a.deviceID == "" {
		return nil
	}
	if event["masked"] == true {
		options, _ := event["options"].([]any)
		allowed := false
		for _, raw := range options {
			option := object(raw)
			if option["optionId"] == a.option && option["kind"] == "reject_once" {
				allowed = true
				break
			}
		}
		if !allowed {
			return state.ErrRemoteForbidden
		}
	}
	return store.Read(func(tx *state.Tx) error {
		thread, err := tx.Get(started.Thread.ID, nil)
		if err != nil || !thread.Running() || len(thread.Turns) == 0 || thread.Turns[len(thread.Turns)-1].ID != started.Run.TurnID {
			return domain.ErrConflict
		}
		if err := tx.ValidateRemoteAccess(thread, a.deviceID, domain.RemoteFull); err != nil {
			return state.ErrRemoteForbidden
		}
		if a.ctx == nil || a.ctx.Err() != nil {
			return domain.ErrConflict
		}
		return nil
	})
}

// acpHost holds the state store and warning handler shared by UI and CLI ACP runs.
type acpHost struct {
	store *state.Store
	warn  func(error)
}

type acpToolCallState struct {
	toolCallID string
	title      string
	status     string
	rawInput   any
	rawOutput  any
	content    []any
}

type acpTurn struct {
	host        *acpHost
	job         *uiRun
	acp         *acpSession
	buffer      *eventBuffer
	loopGuard   *commandLoopGuard
	loopErr     error
	permissions map[string]permissionRequest
	owner       *approvalOwner
	judging     map[string]bool
	toolCalls   map[string]*acpToolCallState
	session     *string
	title       *string
	commands    *[]domain.AvailableCommand
	approvals   approvalRules
	tick        <-chan time.Time
	ctx         context.Context
	stopped     bool
	stopTimer   *time.Timer
	saveErr     error
	final       domain.Thread
}

func (a *acpSession) alive() bool {
	select {
	case <-a.process.Done:
		return false
	default:
		return true
	}
}

func (u *UI) openACP(ctx context.Context, started state.Started, current *acpSession) (*acpSession, error) {
	if current != nil && !current.alive() {
		current = nil
	}
	instance := started.Run.ID
	if current != nil {
		instance = current.instance
	}
	if err := u.store.Update(func(tx *state.Tx) error {
		return tx.LinkACP(started.Thread.ID, started.Run.ID, instance)
	}); err != nil {
		return nil, err
	}
	if current != nil {
		current.thread = started.Thread
		return current, nil
	}
	thread := started.Thread
	host := &acpHost{store: u.store, warn: u.warn}
	return openACPProcess(ctx, host, u.owner, &u.jobs, started, instance, func(a *acpSession) {
		u.mu.Lock()
		if idle := u.idle[thread.ID]; idle != nil && idle.acp == a {
			delete(u.idle, thread.ID)
		}
		u.mu.Unlock()
	})
}

// openACPProcess starts and watches the ACP child process for both UI and CLI runs.
// The watcher calls exited after the child exits so the UI can clean up its idle pool.
// The CLI passes nil.
func openACPProcess(ctx context.Context, host *acpHost, owner runner.Identity, jobs *sync.WaitGroup, started state.Started, instance string, exited func(*acpSession)) (*acpSession, error) {
	t := started.Thread
	processCtx, cancel := context.WithCancel(context.Background())
	if ctx.Err() != nil {
		cancel()
		return nil, ctx.Err()
	}
	draftMCP, err := draftMCPServer(host.store, t.ID, instance)
	if err != nil {
		cancel()
		return nil, err
	}
	cliEnv, err := providerCLIEnv(host.store.Root())
	if err != nil {
		cancel()
		return nil, err
	}
	command := runner.Command{Provider: "agy", Cwd: t.Cwd, AdditionalDirs: t.AdditionalDirs, PermissionMode: t.PermissionMode, Env: cliEnv}
	process, err := runner.StartACP(processCtx, command, func(i runner.Identity) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return host.store.TrackACP(instance, owner, i)
	})
	if err != nil {
		cancel()
		if !errors.Is(err, runner.ErrReapUnconfirmed) {
			_ = host.store.ForgetACP(instance)
		}
		return nil, err
	}
	lines := make(chan string, 64)
	a := &acpSession{process: process, cancel: cancel, instance: instance, thread: t, lines: lines, draftMCP: draftMCP}
	if jobs != nil {
		jobs.Add(1)
	}
	go func() {
		if jobs != nil {
			defer jobs.Done()
		}
		<-process.Done
		if exited != nil {
			exited(a)
		}
		if !errors.Is(process.Err, runner.ErrReapUnconfirmed) {
			if err := host.store.ForgetACP(instance); err != nil {
				host.warn(err)
			}
		}
	}()
	go func() {
		defer close(lines)
		defer process.Out.Close()
		scanner := bufio.NewScanner(process.Out)
		scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-process.Done:
				return
			}
		}
	}()
	return a, nil
}

// acpFinish classifies turn completion for both UI and CLI runs and adds any
// resulting error event to the buffer.
func acpFinish(t *acpTurn, runErr error) (state.End, string) {
	end := state.End{TurnID: t.job.started.Run.TurnID, Status: "completed"}
	status := "idle"
	switch {
	case t.saveErr != nil:
		classified := provider.ClassifyError(provider.ClassifyInput{
			Provider:    "agy",
			EventError:  "Failed to save output",
			InternalErr: true,
		})
		end.Status, status = "error", "error"
		end.ExitCode = 1
		end.ErrorKind = classified.Kind
		msg := classified.Message
		end.Error = &msg
		t.buffer.add("", buildErrorEvent(classified))
	case t.loopErr != nil:
		end.Status, status = "error", "error"
		end.ExitCode = 1
		end.ErrorKind = domain.ErrorKindProviderError
		msg := t.loopErr.Error()
		end.Error = &msg
		t.buffer.add("", buildErrorEvent(domain.RunError{Kind: domain.ErrorKindProviderError, Message: msg}))
	case t.stopped || t.ctx.Err() != nil:
		end.Status, status = "stopped", "stopped"
		end.ExitCode = 1
		end.ErrorKind = domain.ErrorKindCanceled
	case runErr != nil:
		exitCode := provider.ExtractExitCode(runErr)
		if exitCode == 0 {
			exitCode = 1
		}
		message := runErr.Error()
		var rpc *acpError
		if errors.As(runErr, &rpc) {
			message = rpc.Message
		}
		classified := provider.ClassifyError(provider.ClassifyInput{
			Provider:   "agy",
			ExitCode:   exitCode,
			EventError: message,
		})
		if errors.As(runErr, &rpc) && classified.Kind == domain.ErrorKindUnknown {
			classified.Kind = domain.ErrorKindProviderError
		}
		end.Status, status = "error", "error"
		end.ExitCode = exitCode
		end.ErrorKind = classified.Kind
		classified.ResetAt = provider.ValidatedResetAt(classified.ResetAt)
		end.ResetAt = classified.ResetAt
		msg := classified.Message
		end.Error = &msg
		t.buffer.add("", buildErrorEvent(classified))
	}
	return end, status
}

// ExecuteACPCLI runs one agy turn in the CLI foreground or a background worker.
// It launches the official agy binary through the same ACP session path as the UI.
// The thread's approval socket accepts responses from shiori answer or the UI,
// and the run can proceed without the GUI.
func ExecuteACPCLI(ctx context.Context, store *state.Store, started state.Started, beforeFinish func(), warn func(error)) (domain.Thread, error) {
	if warn == nil {
		warn = func(error) {}
	}
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		return started.Thread, fmt.Errorf("Could not determine when the calling process started: %w", err)
	}
	host := &acpHost{store: store, warn: warn}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	job := &uiRun{started: started, cancel: cancel, done: make(chan struct{}), permissions: make(chan permissionAnswer)}
	defer close(job.done)
	done := make(chan struct{})
	cleanup, sockErr := StartPermissionSocket(ctx, store.Root(), started.Thread.ID, started.Run.TurnID, func(c context.Context, requestID, optionID, deviceID string) error {
		answer := permissionAnswer{deviceID: deviceID, id: requestID, option: optionID, result: make(chan error, 1), ctx: c}
		select {
		case job.permissions <- answer:
		case <-done:
			return domain.ErrConflict
		case <-c.Done():
			return c.Err()
		}
		// The unbuffered handoff guarantees a result, even if the turn
		// finishes before this handler resumes.
		return <-answer.result
	})
	closePermissionSocket := sync.OnceFunc(func() {
		close(done)
		if cleanup != nil {
			cleanup()
		}
	})
	defer closePermissionSocket()
	var a *acpSession
	var runErr error
	if sockErr != nil {
		runErr = sockErr
	} else {
		// Record the ACP child for recovery checks, as the UI does.
		if err := store.Update(func(tx *state.Tx) error { return tx.LinkACP(started.Thread.ID, started.Run.ID, started.Run.ID) }); err != nil {
			runErr = err
		} else {
			a, runErr = openACPProcess(ctx, host, owner, nil, started, started.Run.ID, nil)
		}
	}
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	t := &acpTurn{host: host, job: job, acp: a, owner: newApprovalOwner(store, started), buffer: newEventBuffer(), loopGuard: newCommandLoopGuard(0), permissions: map[string]permissionRequest{}, tick: ticker.C, ctx: ctx}
	if runErr == nil && t.owner == nil {
		runErr = errors.New("approval owner unavailable")
	}
	if runErr == nil {
		runErr = t.run()
	}
	defer t.owner.stop()
	if t.stopTimer != nil {
		t.stopTimer.Stop()
	}
	if err := t.cancelPermissions(false); err != nil && runErr == nil {
		runErr = err
	}
	t.owner.stop()
	if a != nil {
		a.cancel()
		<-a.process.Done
		if errors.Is(a.process.Err, runner.ErrReapUnconfirmed) {
			return started.Thread, a.process.Err
		}
		if tail := stderrTail(a.process.Stderr); tail != "" && runErr != nil {
			runErr = fmt.Errorf("%w\n%s", runErr, tail)
		}
	}
	if errors.Is(runErr, runner.ErrReapUnconfirmed) {
		return started.Thread, runErr
	}
	end, status := acpFinish(t, runErr)
	t.buffer.add("", domain.Event{"type": "status", "status": status})
	closePermissionSocket()
	beforeFinish()
	if err := t.flush(&end); err != nil {
		return started.Thread, errors.Join(domain.ErrStorage, err)
	}
	return t.final, nil
}

func (u *UI) executeACP(ctx context.Context, job *uiRun, current *acpSession) (*acpSession, domain.Thread, error) {
	started := job.started
	st := started.Thread
	a, runErr := u.openACP(ctx, started, current)
	if runErr != nil && current != nil {
		current.cancel()
		<-current.process.Done
	}
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	t := &acpTurn{host: &acpHost{store: u.store, warn: u.warn}, job: job, acp: a, owner: newApprovalOwner(u.store, started), buffer: newEventBuffer(), loopGuard: newCommandLoopGuard(0), permissions: map[string]permissionRequest{}, tick: ticker.C, ctx: ctx}
	if runErr == nil && t.owner == nil {
		runErr = errors.New("approval owner unavailable")
	}
	if runErr == nil {
		runErr = t.run()
	}
	defer t.owner.stop()
	if t.stopTimer != nil {
		t.stopTimer.Stop()
	}
	if err := t.cancelPermissions(false); err != nil && runErr == nil {
		runErr = err
	}
	t.owner.stop()
	if runErr != nil && a != nil {
		a.cancel()
		<-a.process.Done
		if errors.Is(a.process.Err, runner.ErrReapUnconfirmed) {
			return nil, st, a.process.Err
		}
		if tail := stderrTail(a.process.Stderr); tail != "" {
			runErr = fmt.Errorf("%w\n%s", runErr, tail)
		}
		a = nil
	}
	if errors.Is(runErr, runner.ErrReapUnconfirmed) {
		return nil, st, runErr
	}
	end, status := acpFinish(t, runErr)
	t.buffer.add("", domain.Event{"type": "status", "status": status})
	if err := t.flush(&end); err != nil {
		if a != nil {
			a.cancel()
		}
		return nil, st, errors.Join(domain.ErrStorage, err)
	}
	return a, t.final, nil
}

func (t *acpTurn) flush(end *state.End) error {
	if len(t.buffer.pending) == 0 && t.session == nil && t.title == nil && t.commands == nil && end == nil {
		return nil
	}
	t.buffer.sealText()
	err := saveOutput(t.host.store, t.job.started, t.job, t.buffer, t.session, t.title, t.commands, end, &t.final)
	if err == nil {
		t.buffer.clear()
		t.session, t.title, t.commands = nil, nil, nil
	} else if t.saveErr == nil {
		t.saveErr = err
	}
	return err
}

func (t *acpTurn) add(key string, value domain.Event) {
	eventID := t.buffer.add(key, value)
	if t.job != nil {
		t.job.publish(t.buffer)
	}
	if t.loopErr == nil {
		if err := t.loopGuard.observe(eventID, value); err != nil {
			t.loopErr = err
		}
	}
}

func (a *acpSession) write(message map[string]any) error {
	message["jsonrpc"] = "2.0"
	_ = a.process.In.SetWriteDeadline(time.Now().Add(time.Second))
	return json.NewEncoder(a.process.In).Encode(message)
}

func (t *acpTurn) request(method string, params any) (map[string]any, error) {
	if t.ctx.Err() != nil {
		t.stopped = true
		return nil, t.ctx.Err()
	}
	a := t.acp
	a.nextID++
	id := a.nextID
	if err := a.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, errors.New("Failed to send request to agy")
	}
	var deadline <-chan time.Time
	if method != "session/prompt" {
		timer := time.NewTimer(15 * time.Second)
		defer timer.Stop()
		deadline = timer.C
	}
	stop := t.ctx.Done()
	var ownerResults <-chan approvalJudgeCompletion
	if t.owner != nil {
		ownerResults = t.owner.results
	}
	for {
		select {
		case <-deadline:
			return nil, fmt.Errorf("agy request %s timed out", method)
		case <-stop:
			stop = nil
			t.stopped = true
			// Give session/cancel three seconds before TERM, then allow
			// two further seconds before the managed process sends KILL.
			t.stopTimer = time.AfterFunc(3*time.Second, a.cancel)
			if err := t.cancelPermissions(true); err != nil {
				return nil, err
			}
			t.owner.stop()
			if method == "session/prompt" {
				if err := a.write(map[string]any{"method": "session/cancel", "params": map[string]any{"sessionId": a.sessionID}}); err != nil {
					return nil, err
				}
			}
		case <-t.tick:
			if err := t.flush(nil); err != nil {
				return nil, err
			}
		case result := <-ownerResults:
			if err := t.finishApproval(result); err != nil {
				return nil, err
			}
		case answer := <-t.job.permissions:
			err := t.answer(answer)
			answer.result <- err
			if err != nil && !errors.Is(err, domain.ErrConflict) && !errors.Is(err, state.ErrRemoteForbidden) {
				return nil, err
			}
		case line, ok := <-a.lines:
			if !ok {
				return nil, errors.New("agy ACP session ended")
			}
			var message acpMessage
			if err := json.Unmarshal([]byte(line), &message); err != nil {
				t.add("", domain.Event{"type": "raw", "line": line})
				continue
			}
			if message.Method == "" && (string(message.ID) == strconv.Itoa(id) || string(message.ID) == strconv.Quote(strconv.Itoa(id))) {
				if message.Error != nil {
					return nil, message.Error
				}
				return message.Result, nil
			}
			if err := t.handle(message, line, method == "session/prompt"); err != nil {
				return nil, err
			}
		}
	}
}

var missingSession = regexp.MustCompile(`(?i)^(not found|unknown session\b|session.*\bnot found\b)`)

func (t *acpTurn) run() error {
	a := t.acp
	if rules, err := loadApprovalRules(t.host.store.Root()); err != nil {
		t.add("", domain.Event{"type": "error", "message": "Could not load approval rules"})
	} else {
		t.approvals = rules
	}
	if !a.initialized {
		result, err := t.request("initialize", map[string]any{
			"protocolVersion":    1,
			"clientInfo":         map[string]string{"name": "shiori", "version": "0.1.0"},
			"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		})
		if err != nil {
			return err
		}
		a.initialized = true
		a.supportsImages, _ = object(object(result["agentCapabilities"])["promptCapabilities"])["image"].(bool)
		t.add("", domain.Event{"type": "raw", "line": "Initialized agy ACP"})
	}
	input := map[string]any{"cwd": a.thread.Cwd, "mcpServers": []any{}}
	if a.draftMCP != nil {
		input["mcpServers"] = []any{map[string]any{
			"name": "shiori", "command": a.draftMCP.Command, "args": a.draftMCP.Args, "env": []any{},
		}}
	}
	thread := t.job.started.Thread
	if a.sessionID == "" && thread.ProviderSessionID != nil {
		input["sessionId"] = *thread.ProviderSessionID
		loaded, err := t.request("session/load", input)
		delete(input, "sessionId")
		if err == nil {
			a.sessionID = str(loaded["sessionId"])
			if a.sessionID == "" {
				a.sessionID = *thread.ProviderSessionID
			}
			if !domain.ValidSession("agy", &a.sessionID) {
				return errors.New("agy returned an invalid session ID")
			}
			if a.sessionID != *thread.ProviderSessionID {
				session := a.sessionID
				t.session = &session
			}
			if cur := str(object(loaded["modes"])["currentModeId"]); cur != "" {
				a.defaultModeID = cur
			}
		} else {
			var rpc *acpError
			if !errors.As(err, &rpc) || (rpc.Code != -32601 && !(rpc.Code == -32602 && missingSession.MatchString(rpc.Message))) {
				return err
			}
			t.add("", domain.Event{"type": "raw", "line": "Created a new agy session because the previous session could not be restored"})
		}
	}
	if a.sessionID == "" {
		created, err := t.request("session/new", input)
		if err != nil {
			return err
		}
		a.sessionID = str(created["sessionId"])
		if !domain.ValidSession("agy", &a.sessionID) {
			return errors.New("agy returned an invalid session ID")
		}
		session := a.sessionID
		t.session = &session
		if cur := str(object(created["modes"])["currentModeId"]); cur != "" {
			a.defaultModeID = cur
		}
	}
	if thread.Model != nil {
		if _, err := t.request("session/set_model", map[string]string{"sessionId": a.sessionID, "modelId": *thread.Model}); err != nil {
			var rpc *acpError
			if !errors.As(err, &rpc) {
				return err
			}
			t.add("", domain.Event{"type": "raw", "line": "Could not set the agy model"})
		}
	}
	if err := t.applyMode(thread.PermissionMode); err != nil {
		return err
	}
	started := t.job.started
	var prompt []map[string]string
	if text := startedPrompt(started); text != "" {
		prompt = append(prompt, map[string]string{"type": "text", "text": text})
	}
	for _, attachment := range started.Attachments {
		if len(attachment.Image) > 0 {
			if !a.supportsImages {
				return errors.New("This version of agy does not support image input")
			}
			prompt = append(prompt, map[string]string{
				"type": "image", "mimeType": "image/jpeg", "data": base64.StdEncoding.EncodeToString(attachment.Image),
			})
		}
	}
	result, err := t.request("session/prompt", map[string]any{"sessionId": a.sessionID, "prompt": prompt})
	if str(result["stopReason"]) == "cancelled" {
		t.stopped = true
	}
	return err
}

func agyACPModeID(permissionMode string) string {
	switch domain.EffectivePermissionMode("agy", permissionMode) {
	case "agy_plan":
		return "plan"
	case "agy_accept_edits":
		return "accept-edits"
	case "agy_auto":
		return "auto"
	default:
		return ""
	}
}

func (t *acpTurn) applyMode(permissionMode string) error {
	a := t.acp
	targetMode := agyACPModeID(permissionMode)
	if targetMode == "" {
		if a.appliedModeID == "" {
			return nil
		}
		resetMode := a.defaultModeID
		if resetMode == "" {
			resetMode = "default"
		}
		if _, err := t.request("session/set_mode", map[string]string{"sessionId": a.sessionID, "modeId": resetMode}); err != nil {
			return fmt.Errorf("Could not restore the default agy mode (%s): %w", resetMode, err)
		}
		a.appliedModeID = ""
		return nil
	}
	if targetMode == a.appliedModeID {
		return nil
	}
	if _, err := t.request("session/set_mode", map[string]string{"sessionId": a.sessionID, "modeId": targetMode}); err != nil {
		return fmt.Errorf("Could not set the agy mode (%s): %w", targetMode, err)
	}
	a.appliedModeID = targetMode
	return nil
}

func str(value any) string {
	s, _ := value.(string)
	return s
}

func object(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}

func (t *acpTurn) handle(m acpMessage, line string, prompting bool) error {
	if m.Method == "session/update" && len(m.ID) == 0 {
		update := object(m.Params["update"])
		if prompting || isACPSessionMetadataUpdate(str(update["sessionUpdate"])) {
			t.update(update, line)
		}
		if t.saveErr != nil {
			return t.saveErr
		}
		return t.loopErr
	}
	if m.Method == "" || len(m.ID) == 0 || string(m.ID) == "null" {
		return nil
	}
	if m.Method != "session/request_permission" {
		return t.acp.write(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
	}
	if t.stopped {
		return t.respond(m.ID, "")
	}
	return t.permission(m, prompting && t.acp.sessionID != "" && m.Params["sessionId"] == t.acp.sessionID)
}

func isACPSessionMetadataUpdate(kind string) bool {
	return kind == "session_info_update" || kind == "available_commands_update"
}

func (t *acpTurn) update(update map[string]any, line string) {
	content := object(update["content"])
	switch kind := str(update["sessionUpdate"]); kind {
	case "agent_message_chunk", "agent_thought_chunk":
		if text, ok := content["text"].(string); ok && content["type"] == "text" {
			event := "text"
			if kind == "agent_thought_chunk" {
				event = "thought"
			}
			t.add("", domain.Event{"type": event, "text": text})
		}
	case "usage_update":
		if used, ok := update["used"].(float64); ok {
			event := domain.Event{"type": "usage", "used": used}
			if size, ok := update["size"].(float64); ok {
				event["size"] = size
			}
			t.add("", event)
		}
	case "session_info_update":
		if title := strings.TrimSpace(str(update["title"])); title != "" {
			t.title = &title
		}
	case "available_commands_update":
		if raw, ok := update["availableCommands"].([]any); ok {
			commands := []domain.AvailableCommand{}
			for _, item := range raw {
				c := object(item)
				if name := str(c["name"]); name != "" {
					commands = append(commands, domain.AvailableCommand{Name: name, Description: str(c["description"])})
				}
			}
			t.commands = &commands
		}
	case "current_mode_update", "config_option_update":
	case "tool_call", "tool_call_update":
		id := str(update["toolCallId"])
		if id == "" {
			return
		}
		cwd := ""
		if t.acp != nil {
			cwd = t.acp.thread.Cwd
		}
		if kind == "tool_call_update" && (str(update["status"]) == "completed" || str(update["status"]) == "failed") {
			if err := t.completeApproval(id); err != nil {
				t.saveErr = err
				return
			}
		}
		t.add("agy:"+id, t.mergeToolCall(id, kind, update, cwd))
	default:
		t.add("", domain.Event{"type": "raw", "line": line})
	}
}

func (t *acpTurn) mergeToolCall(id, kind string, update map[string]any, cwd string) domain.Event {
	if t.toolCalls == nil {
		t.toolCalls = map[string]*acpToolCallState{}
	}
	st := t.toolCalls[id]
	if st == nil {
		st = &acpToolCallState{toolCallID: id}
		t.toolCalls[id] = st
	}

	if title := str(update["title"]); title != "" {
		st.title = title
	}
	if status := str(update["status"]); status != "" {
		st.status = status
	}

	if rawInput, exists := update["rawInput"]; exists && rawInput != nil {
		rawIncomingMap, _ := rawInput.(map[string]any)
		normalized := normalizeACPToolInput(rawInput, cwd)
		if incomingMap, ok := normalized.(map[string]any); ok {
			if prevMap, prevOK := st.rawInput.(map[string]any); prevOK {
				merged := make(map[string]any, len(prevMap)+len(incomingMap))
				for k, v := range prevMap {
					merged[k] = cloneJSONValue(v)
				}
				for k := range rawIncomingMap {
					if isACPStructuredPathKey(k) {
						if _, kept := incomingMap[k]; !kept {
							delete(merged, k)
						} else if _, explicitDisplay := rawIncomingMap["displayName"]; !explicitDisplay {
							delete(merged, "displayName")
						}
					}
				}
				for k, v := range incomingMap {
					merged[k] = cloneJSONValue(v)
				}
				st.rawInput = merged
			} else {
				st.rawInput = cloneJSONValue(incomingMap)
			}
		} else {
			st.rawInput = cloneJSONValue(normalized)
		}
	}

	if rawOutput, exists := update["rawOutput"]; exists {
		if rawOutput == nil {
			st.rawOutput = nil
		} else {
			st.rawOutput = cloneJSONValue(rawOutput)
		}
	}

	if rawContent, exists := update["content"]; exists {
		if rawContent == nil {
			st.content = nil
		} else if parts, ok := rawContent.([]any); ok {
			st.content = cloneJSONSlice(parts)
		}
	}

	name := st.title
	if name == "" {
		name = "tool"
	}
	status := st.status
	if status == "" {
		status = "running"
		if kind == "tool_call" {
			status = "pending"
		}
	}
	var output any
	if st.rawOutput != nil {
		output = cloneJSONValue(st.rawOutput)
	} else {
		output = extractACPContentText(st.content)
	}
	return domain.Event{
		"type":   "tool",
		"name":   name,
		"input":  cloneJSONValue(st.rawInput),
		"output": output,
		"status": status,
	}
}

func extractACPContentText(parts []any) any {
	if len(parts) == 0 {
		return nil
	}
	var texts []string
	for _, part := range parts {
		p := object(part)
		if text := str(p["text"]); text != "" {
			texts = append(texts, text)
		} else if text := str(object(p["content"])["text"]); text != "" {
			texts = append(texts, text)
		}
	}
	if len(texts) == 0 {
		return nil
	}
	return strings.Join(texts, "\n")
}

func cloneJSONValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = cloneJSONValue(item)
		}
		return out
	case []any:
		return cloneJSONSlice(v)
	default:
		return v
	}
}

func cloneJSONSlice(items []any) []any {
	if items == nil {
		return nil
	}
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = cloneJSONValue(item)
	}
	return out
}

func isACPStructuredPathKey(key string) bool {
	switch key {
	case "Path", "path", "file_path", "image_path":
		return true
	default:
		return false
	}
}

func normalizeACPToolInput(value any, cwd string) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		var outsideDisplayName string
		for k, item := range v {
			if isACPStructuredPathKey(k) {
				if rawPath, ok := item.(string); ok {
					rel, displayName, inside := normalizePathForHistory(rawPath, cwd)
					if inside {
						out[k] = rel
					} else if displayName != "" && outsideDisplayName == "" {
						outsideDisplayName = displayName
					}
					continue
				}
			}
			out[k] = normalizeACPToolInput(item, cwd)
		}
		if outsideDisplayName != "" {
			if _, exists := out["displayName"]; !exists {
				out["displayName"] = outsideDisplayName
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = normalizeACPToolInput(item, cwd)
		}
		return out
	default:
		return v
	}
}

// normalizePathForHistory converts a structured file path into a workspace-relative path
// when it resolves inside cwd (after symlink resolution of existing path components).
// Paths outside cwd (or absolute/escaping paths when cwd is empty) are rejected from
// structured path fields and reduced to a basename-only display name.
func normalizePathForHistory(rawPath, cwd string) (rel string, displayName string, inside bool) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", "", true
	}
	cleanedRaw := filepath.Clean(trimmed)
	base := filepath.Base(cleanedRaw)
	if base == "." || base == string(filepath.Separator) || base == "" {
		base = ""
	}

	if strings.HasPrefix(trimmed, "~") {
		return "", base, false
	}
	if strings.TrimSpace(cwd) == "" {
		if filepath.IsAbs(trimmed) || cleanedRaw == ".." || strings.HasPrefix(cleanedRaw, ".."+string(filepath.Separator)) {
			return "", base, false
		}
		return filepath.ToSlash(cleanedRaw), "", true
	}

	root, err := resolvePathWithExistingAncestors(cwd, "")
	if err != nil {
		return "", base, false
	}
	target, err := resolvePathWithExistingAncestors(trimmed, root)
	if err != nil {
		return "", base, false
	}

	relative, err := filepath.Rel(root, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", base, false
	}
	return filepath.ToSlash(relative), "", true
}

func resolvePathWithExistingAncestors(path, base string) (string, error) {
	resolved := base
	if filepath.IsAbs(path) {
		resolved = string(filepath.Separator)
	}
	// Resolve each link before applying any subsequent "..". New files and
	// directories may not exist yet, but every existing ancestor still matters.
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		resolved = filepath.Join(resolved, part)
		if part == ".." {
			continue
		}
		info, err := os.Lstat(resolved)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, err = filepath.EvalSymlinks(resolved)
			if err != nil {
				return "", err
			}
		}
	}
	return filepath.Clean(resolved), nil
}

func (t *acpTurn) permission(m acpMessage, inCurrentPrompt bool) error {
	for _, pending := range t.permissions {
		if string(pending.id) == string(m.ID) {
			return errors.New("agy reused a pending permission request ID")
		}
	}
	raw, ok := m.Params["options"].([]any)
	if !ok || len(raw) == 0 {
		return t.respond(m.ID, "")
	}
	seen := make(map[string]bool)
	for _, item := range raw {
		o := object(item)
		id := str(o["optionId"])
		if id == "" {
			continue
		}
		if seen[id] {
			return t.respond(m.ID, "")
		}
		seen[id] = true
	}
	tool := object(m.Params["toolCall"])
	reference := str(tool["toolCallId"])
	if reference != "" {
		for oldID, old := range t.permissions {
			if old.itemID == reference {
				if old.tracked {
					if err := t.owner.cancel(oldID); err != nil {
						return err
					}
				}
				delete(t.judging, oldID)
				if _, waiting := t.buffer.ids["permission:"+oldID]; waiting {
					t.decide(oldID, old, "cancelled")
				} else {
					delete(t.permissions, oldID)
				}
				if err := t.respond(old.id, ""); err != nil {
					return err
				}
			}
		}
	}
	id, err := domain.NewID()
	if err != nil {
		return err
	}
	options := make([]any, 0, len(raw))
	optionIDs := make(map[string]string)
	for _, item := range raw {
		o := object(item)
		privateID := str(o["optionId"])
		if privateID == "" {
			continue
		}
		name := str(o["name"])
		if name == "" {
			name = privateID
		}
		publicID, err := domain.NewID()
		if err != nil {
			return err
		}
		optionIDs[publicID] = privateID
		option := map[string]any{"optionId": publicID, "name": name}
		if kind := str(o["kind"]); kind != "" {
			option["kind"] = kind
		}
		options = append(options, option)
	}
	if len(options) == 0 {
		return t.respond(m.ID, "")
	}
	title := permissionTitle(tool, str(m.Params["title"]))
	event := domain.Event{"type": "permission", "requestId": id, "title": title, "options": options}
	optionID, command, isShellApproval := acpApprovalCommand(tool, raw)
	input := tool["rawInput"]
	if input == nil && t.toolCalls[reference] != nil {
		input = t.toolCalls[reference].rawInput
	}
	shell := parseApprovalShell(command)
	secret := shell.secret(title, input)
	var ops []string
	var lines []int
	var allowed, structuredTool bool
	if secret {
		markSecret(event)
		isShellApproval = false
	} else if isShellApproval {
		ops = shell.operations()
		if inCurrentPrompt && t.approvalCwdMatches(tool) {
			lines, allowed = t.owner.staticLines(shell, t.approvals)
		}
	} else if rules, ok := t.owner.currentRules(t.approvals); ok {
		if server, name, ok := acpMCPName(tool, str(m.Params["title"]), rules); ok {
			op := toolOperation("mcp", server, name, input)
			ops = []string{op}
			event["serverName"] = server
			if optionID, ok = acpUniqueAllowOnce(raw); ok && inCurrentPrompt {
				lines, allowed = rules.toolMatch(op)
				structuredTool = str(tool["serverName"]) != "" && object(input) != nil
			}
		} else if name := str(tool["toolName"]); validToolName(name) && tool["serverName"] == nil && object(input) != nil && (tool["kind"] == "read" || tool["kind"] == "search" || tool["kind"] == "edit") {
			op := toolOperation("tool", "", name, input)
			ops = []string{op}
			if optionID, ok = acpUniqueAllowOnce(raw); ok && inCurrentPrompt && t.approvalCwdMatches(tool) {
				lines, allowed = rules.toolMatch(op)
				structuredTool = true
			}
		}
	}
	if allowed {
		if err := t.ctx.Err(); err != nil {
			return err
		}
		if isShellApproval {
			event["command"] = command
		}
		event["decision"], event["autoApproved"], event["autoApprovedReason"] = optionID, true, "allowed_list"
		ruleOperations(event, ops, lines)
		t.add("permission:"+id, event)
		if err := t.flush(nil); err != nil {
			return err
		}
		if err := t.ctx.Err(); err != nil {
			return err
		}
		return t.respond(m.ID, optionID)
	}
	if !secret {
		manualOperations(event, ops)
	} else {
		event["approvalOutcome"] = "pending"
	}
	if inCurrentPrompt && isShellApproval {
		cwd := ""
		if t.job != nil && t.approvalCwdMatches(tool) {
			cwd = t.job.started.Run.Cwd
		}
		addApprovalContext(event, shell, cwd, str(object(input)["description"]), str(object(input)["explanation"]))
		event["command"] = command
		if candidates := shell.candidates(); len(candidates) > 0 {
			event["commandCandidates"] = candidates
		}
	}
	tracked := inCurrentPrompt && (isShellApproval || structuredTool) && reference != "" && t.approvalCwdMatches(tool) && t.owner != nil
	pending := permissionRequest{id: m.ID, event: event, optionIDs: optionIDs, tracked: tracked, itemID: reference}
	t.permissions[id] = pending
	if tracked {
		waiting, err := t.owner.begin(t.ctx, id, reference, event, true)
		if err != nil {
			delete(t.permissions, id)
			return err
		}
		if waiting {
			if t.judging == nil {
				t.judging = map[string]bool{}
			}
			t.judging[id] = true
			return nil
		}
	}
	fallbackReason := ""
	if tool["kind"] == "execute" && !isShellApproval {
		fallbackReason = acpExecuteFallbackReason(tool, raw)
	}
	t.owner.explainManualWithReason(pending.event, fallbackReason)
	return t.publishApproval(id, pending)
}

func (t *acpTurn) publishApproval(id string, pending permissionRequest) error {
	if t.stopped || t.ctx == nil || t.ctx.Err() != nil {
		return nil
	}
	t.add("permission:"+id, pending.event)
	return t.flush(nil)
}
func (t *acpTurn) finishApproval(result approvalJudgeCompletion) error {
	if t.stopped || t.ctx == nil || t.ctx.Err() != nil {
		return nil
	}
	pending, ok := t.permissions[result.RequestID]
	if !ok || !t.judging[result.RequestID] {
		return nil
	}
	var publicID, privateID string
	for _, option := range pending.event["options"].([]any) {
		o := object(option)
		if o["kind"] == "allow_once" {
			publicID = str(o["optionId"])
			privateID = pending.optionIDs[publicID]
		}
	}
	if publicID == "" || privateID == "" {
		return errors.New("invalid approval options")
	}
	sent := false
	approved, err := t.owner.finish(t.ctx, &result, func() error { sent = true; return t.respond(pending.id, privateID) })
	if err != nil {
		return err
	}
	if !approved {
		if t.stopped || t.ctx.Err() != nil {
			return nil
		}
		delete(t.judging, result.RequestID)
		result.explainManual(pending.event)
		return t.publishApproval(result.RequestID, pending)
	}
	if sent {
		delete(t.judging, result.RequestID)
		delete(t.permissions, result.RequestID)
		return nil
	}
	return nil
}
func (t *acpTurn) completeApproval(reference string) error {
	if reference == "" {
		return nil
	}
	// A terminal tool update also withdraws an unanswered request for that tool.
	for id, p := range t.permissions {
		if p.itemID != reference {
			continue
		}
		if err := t.owner.cancel(id); err != nil {
			return err
		}
		if t.judging[id] {
			delete(t.judging, id)
			delete(t.permissions, id)
		} else {
			t.decide(id, p, "cancelled")
		}
	}
	return t.owner.completed(reference)
}

// approvalCwdMatches checks any explicitly supplied directory against the
// execution owner's existing canonical working directory.
func (t *acpTurn) approvalCwdMatches(tool map[string]any) bool {
	input := object(tool["rawInput"])
	for _, field := range []string{"cwd", "Cwd"} {
		value, exists := input[field]
		if !exists {
			continue
		}
		path, ok := value.(string)
		if !ok || path == "" || !filepath.IsAbs(path) || t.job == nil || !filepath.IsAbs(t.job.started.Run.Cwd) {
			return false
		}
		actual, err := filepath.EvalSymlinks(t.job.started.Run.Cwd)
		if err != nil {
			return false
		}
		declared, err := filepath.EvalSymlinks(path)
		if err != nil || filepath.Clean(declared) != filepath.Clean(actual) {
			return false
		}
		info, err := os.Stat(declared)
		if err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

func acpUniqueAllowOnce(options []any) (string, bool) {
	var optionID string
	for _, raw := range options {
		option := object(raw)
		if option["kind"] == "allow_once" {
			if optionID != "" {
				return "", false
			}
			optionID = str(option["optionId"])
		}
	}
	return optionID, optionID != ""
}

func acpMCPName(tool map[string]any, fallback string, rules approvalRules) (string, string, bool) {
	switch str(tool["kind"]) {
	case "other", "mcp", "":
	default:
		return "", "", false
	}
	name := str(tool["toolName"])
	if name == "" {
		name = str(object(tool["_meta"])["tool_name"])
	}
	if server := str(tool["serverName"]); server != "" {
		return server, name, validToolName(server) && validToolName(name)
	}
	title := permissionTitle(tool, fallback)
	var server, toolName string
	var ok bool
	switch {
	case strings.HasPrefix(title, "mcp__"):
		server, toolName, ok = strings.Cut(title[5:], "__")
	case strings.HasPrefix(title, "Run mcp_") || strings.HasPrefix(title, "mcp_"):
		key := strings.TrimPrefix(strings.TrimPrefix(title, "Run "), "mcp_")
		// Some servers contain underscores. Do not choose between ambiguous rules.
		for m := range rules.mcp {
			if key == m.Server+"_"+m.Tool {
				if ok {
					return "", "", false
				}
				server, toolName, ok = m.Server, m.Tool, true
			}
		}
		if !ok {
			server, toolName, ok = strings.Cut(key, "_")
		}
	default:
		server, toolName, ok = strings.Cut(title, ": ")
	}
	return server, toolName, ok && validToolName(server) && validToolName(toolName) && (name == "" || name == toolName)
}

func acpApprovalCommand(tool map[string]any, options []any) (string, string, bool) {
	if tool["kind"] != "execute" {
		return "", "", false
	}
	input := object(tool["rawInput"])
	for key := range input {
		switch key {
		case "CommandLine", "command", "Cwd", "cwd", "SafeToAutoRun", "WaitMsBeforeAsync",
			"toolSummary", "NotificationTimeoutSeconds", "IsDaemon":
		case "BypassSandbox":
			if bypass, ok := input["BypassSandbox"].(bool); !ok || bypass {
				return "", "", false
			}
		default:
			return "", "", false
		}
	}
	command := str(input["CommandLine"])
	if _, present := input["CommandLine"]; !present {
		command = str(input["command"])
	}
	if alias, present := input["command"]; strings.TrimSpace(command) == "" || (present && alias != command) {
		return "", "", false
	}
	if cwd, present := input["Cwd"]; present {
		if alias, alsoPresent := input["cwd"]; alsoPresent && str(cwd) != alias {
			return "", "", false
		}
	}
	optionID, ok := acpUniqueAllowOnce(options)
	if !ok {
		return "", "", false
	}
	return optionID, command, true
}

func acpExecuteFallbackReason(tool map[string]any, options []any) string {
	input := object(tool["rawInput"])
	if bypass, ok := input["BypassSandbox"].(bool); ok && bypass {
		return "Commands running outside the sandbox require manual approval."
	}
	if _, ok := acpUniqueAllowOnce(options); !ok {
		return "This shell approval request does not offer a single allow-once option for automatic review."
	}
	return "This shell approval request has unsupported options or parameters for automatic review."
}

func permissionTitle(tool map[string]any, fallback string) string {
	title := str(tool["title"])
	if title == "" {
		title = fallback
	}
	if title == "" {
		return "Permission request"
	}
	if !strings.HasPrefix(title, "File ") {
		return title
	}
	path := strings.TrimPrefix(title, "File ")
	if path == "" {
		return title
	}
	switch fileToolAction(tool) {
	case "edit":
		return "Edit: " + path
	case "create":
		return "Create: " + path
	case "read":
		return "Read: " + path
	default:
		return title
	}
}

func fileToolAction(tool map[string]any) string {
	if input := object(tool["rawInput"]); input != nil {
		if _, hasReplacement := input["Replacement"]; hasReplacement {
			return "edit"
		}
		if _, hasTarget := input["Target"]; hasTarget {
			return "edit"
		}
		if _, hasContent := input["Content"]; hasContent {
			if appendMode, ok := input["Append"].(bool); ok && appendMode {
				return "edit"
			}
			return "create"
		}
		if _, hasPath := input["Path"]; hasPath {
			return "read"
		}
	}
	switch str(tool["kind"]) {
	case "edit":
		return "edit"
	case "read":
		return "read"
	default:
		return ""
	}
}

func (t *acpTurn) answer(answer permissionAnswer) error {
	pending, ok := t.permissions[answer.id]
	if !ok || t.judging[answer.id] || t.stopped || t.ctx.Err() != nil || (answer.ctx != nil && answer.ctx.Err() != nil) {
		return domain.ErrConflict
	}
	for _, option := range pending.event["options"].([]any) {
		if object(option)["optionId"] == answer.option {
			kind := str(object(option)["kind"])
			privateID, exists := pending.optionIDs[answer.option]
			if !exists {
				return domain.ErrConflict
			}
			if answer.deviceID != "" {
				if err := answer.authorize(t.host.store, t.job.started, pending.event); err != nil {
					return err
				}
			}
			send := func() error { return t.respond(pending.id, privateID) }
			if pending.tracked {
				var err error
				if kind == "allow_once" || kind == "allow_always" {
					ctx := answer.ctx
					if ctx == nil {
						ctx = t.ctx
					}
					err = t.owner.answer(ctx, answer.id, pending.itemID, send)
				} else {
					if err = t.owner.cancel(answer.id); err == nil {
						err = send()
					}
				}
				if err != nil {
					return err
				}
				t.decide(answer.id, pending, answer.option)
				return t.flush(nil)
			}
			t.decide(answer.id, pending, answer.option)
			if err := t.flush(nil); err != nil {
				return err
			}
			return send()
		}
	}
	return domain.ErrConflict
}

func (t *acpTurn) decide(id string, pending permissionRequest, decision string) {
	event := maps.Clone(pending.event)
	event["decision"] = decision
	manualDecision(event, decision)
	t.add("permission:"+id, event)
	delete(t.permissions, id)
}

func (t *acpTurn) cancelPermissions(respond bool) error {
	var ids []json.RawMessage
	for id, pending := range t.permissions {
		if err := t.owner.cancel(id); err != nil {
			return err
		}
		if t.judging[id] {
			delete(t.judging, id)
			delete(t.permissions, id)
		} else {
			t.decide(id, pending, "cancelled")
		}
		ids = append(ids, pending.id)
	}
	if !respond || len(ids) == 0 {
		return nil
	}
	if err := t.flush(nil); err != nil {
		return err
	}
	for _, id := range ids {
		if err := t.respond(id, ""); err != nil {
			return err
		}
	}
	return nil
}

func (t *acpTurn) respond(id json.RawMessage, choice string) error {
	outcome := map[string]string{"outcome": "cancelled"}
	if choice != "" {
		outcome["outcome"], outcome["optionId"] = "selected", choice
	}
	if err := t.acp.write(map[string]any{"id": id, "result": map[string]any{"outcome": outcome}}); err != nil {
		return errors.Join(io.ErrClosedPipe, err)
	}
	return nil
}
