package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

type codexTurn struct {
	ctx             context.Context
	store           *state.Store
	started         state.Started
	job             *uiRun
	notificationJob *uiRun
	process         *runner.CodexAppServer
	lines           <-chan string
	answers         chan permissionAnswer
	remoteSteers    chan steerRequest
	autoTick        <-chan time.Time
	parser          *provider.CodexAppServerParser
	buffer          *eventBuffer
	loopGuard       *commandLoopGuard
	loopErr         error
	pending         map[string]permissionRequest
	approvedApps    map[computerApp]bool
	judging         map[string]uint64
	owner           *approvalOwner
	shellApprovals  bool
	approvals       approvalRules
	session         *string
	final           domain.Thread
	tick            <-chan time.Time
	nextID          int
	needsPermission bool
	turnStatus      string
	turnError       string
	errorKind       domain.ErrorKind
	resetAt         string
	threadID        string
	activeTurnID    string
	steerImageDir   string
	steerSeq        int
	steerBlocked    bool
}

const codexCommandApprovalMethod = "item/commandExecution/requestApproval"

type computerApp struct{ server, bundleID string }

func executeCodexAppServer(ctx context.Context, store *state.Store, started state.Started, job *uiRun, beforeFinish func(), warn func(error)) (domain.Thread, error) {
	t := &codexTurn{ctx: ctx, store: store, started: started, job: job, answers: make(chan permissionAnswer), remoteSteers: make(chan steerRequest), parser: provider.NewCodexAppServerParser(), buffer: newEventBuffer(), loopGuard: newCommandLoopGuard(0), pending: map[string]permissionRequest{}, judging: map[string]uint64{}, owner: newApprovalOwner(store, started)}
	if t.owner == nil {
		return started.Thread, errors.New("approval owner unavailable")
	}
	defer t.owner.stop()
	if job == nil {
		t.notificationJob = &uiRun{notificationContext: ctx}
	}
	defer func() {
		if t.steerImageDir != "" {
			_ = os.RemoveAll(t.steerImageDir)
		}
	}()
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	t.tick = ticker.C
	autoTicker := time.NewTicker(time.Second)
	defer autoTicker.Stop()
	t.autoTick = autoTicker.C
	done := make(chan struct{})
	cleanup, err := StartPermissionSocket(ctx, store.Root(), started.Thread.ID, started.Run.TurnID, func(c context.Context, requestID, optionID, deviceID string) error {
		a := permissionAnswer{deviceID: deviceID, id: requestID, option: optionID, result: make(chan error, 1), ctx: c}
		select {
		case t.answers <- a:
		case <-done:
			return domain.ErrConflict
		case <-c.Done():
			return c.Err()
		}
		return <-a.result
	})
	steerPath, pathErr := steerSocketPath(store.Root(), started.Thread.ID)
	var steerCleanup func()
	if err == nil && pathErr == nil {
		steerCleanup, err = startRunSocket(ctx, steerPath, socketapi.Methods{"run.steer": func(c context.Context, raw json.RawMessage) (any, *socketapi.Error) {
			var p struct {
				ThreadID  string `json:"threadId"`
				RunID     string `json:"runId"`
				TurnID    string `json:"turnId"`
				MessageID string `json:"messageId"`
			}
			if json.Unmarshal(raw, &p) != nil || p.ThreadID != started.Thread.ID || p.RunID != started.Run.ID || p.TurnID != started.Run.TurnID || !domain.ValidID(p.MessageID) {
				return nil, &socketapi.Error{Code: "conflict", Message: domain.ErrConflict.Error()}
			}
			var target domain.QueuedMessage
			e := store.Read(func(tx *state.Tx) error {
				run, turn, e := tx.ActiveRunTarget(p.ThreadID)
				if e != nil || run != p.RunID || turn != p.TurnID {
					return domain.ErrConflict
				}
				target, e = tx.QueuedMessage(p.ThreadID, p.MessageID)
				return e
			})
			if e != nil {
				return nil, steerSocketRPCError(e)
			}
			req := steerRequest{messageID: target.ID, prompt: target.Prompt, attachments: target.Attachments, result: make(chan error, 1), ctx: c}
			select {
			case t.remoteSteers <- req:
			case <-done:
				return nil, &socketapi.Error{Code: "conflict", Message: domain.ErrConflict.Error()}
			case <-c.Done():
				return nil, &socketapi.Error{Code: "conflict", Message: c.Err().Error()}
			}
			if e := <-req.result; e != nil {
				return nil, steerSocketRPCError(e)
			}
			return struct{}{}, nil
		}})
	} else if err == nil {
		err = pathErr
	}
	closePermissionSocket := sync.OnceFunc(func() {
		close(done)
		if steerCleanup != nil {
			steerCleanup()
		}
		if cleanup != nil {
			cleanup()
		}
	})
	defer closePermissionSocket()
	procCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var runErr error
	if err != nil {
		runErr = err
	} else {
		thread := started.Thread
		command := runner.Command{Provider: "codex", Cwd: thread.Cwd, AdditionalDirs: thread.AdditionalDirs, Model: thread.Model, Effort: domain.StringValue(thread.Effort), SessionID: thread.ProviderSessionID, Fast: thread.Fast != nil && *thread.Fast, PermissionMode: thread.PermissionMode}
		command.Env, runErr = providerCLIEnv(store.Root())
		var images [][]byte
		for _, attachment := range started.Attachments {
			if len(attachment.Image) > 0 {
				images = append(images, attachment.Image)
			}
		}
		if runErr == nil {
			command.DraftMCP, runErr = draftMCPServer(store, thread.ID, started.Run.ID)
		}
		if runErr == nil {
			t.process, runErr = runner.StartCodexAppServer(procCtx, command, images, func(i runner.Identity) error {
				return store.Update(func(tx *state.Tx) error { return tx.Attach(thread.ID, started.Run.ID, i) })
			})
		}
		if runErr == nil {
			lines := make(chan string, 64)
			t.lines = lines
			go func() {
				defer close(lines)
				defer t.process.Out.Close()
				scanner := bufio.NewScanner(t.process.Out)
				scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
				for scanner.Scan() {
					select {
					case lines <- scanner.Text():
					case <-procCtx.Done():
						return
					}
				}
			}()
			runErr = t.run(command)
			cancel()
			<-t.process.Done
			if errors.Is(t.process.Err, runner.ErrReapUnconfirmed) {
				runErr = t.process.Err
			} else if runErr != nil && ctx.Err() == nil && t.process.Stderr != "" {
				runErr = fmt.Errorf("%w\n%s", runErr, stderrTail(t.process.Stderr))
			}
		}
	}
	if warn != nil && errors.Is(runErr, runner.ErrReapUnconfirmed) {
		warn(fmt.Errorf("Codex cleanup failed for session %s turn %s: %w", started.Thread.ID, started.Run.TurnID, runErr))
	}
	closePermissionSocket()
	beforeFinish()
	return t.finish(runErr)
}

func (t *codexTurn) finish(runErr error) (domain.Thread, error) {
	for id, pending := range t.pending {
		if err := t.withdraw(id, pending); err != nil {
			return t.started.Thread, err
		}
		if pending.event["serverName"] != "shiori" || t.ctx.Err() == nil {
			t.needsPermission = true
		}
	}
	t.owner.stop()
	end := state.End{TurnID: t.started.Run.TurnID, Status: "completed"}
	status := "idle"
	switch {
	case errors.Is(runErr, runner.ErrReapUnconfirmed):
		message := "Shiori could not confirm that the Codex process exited."
		if t.turnStatus == "completed" {
			message = "Codex completed the turn, but Shiori could not confirm that the Codex process exited."
		}
		end.Status, status, end.ExitCode = "error", "error", 1
		end.ErrorKind, end.Error = domain.ErrorKindInternal, &message
		end.ReapUnconfirmed = true
		t.add("codex-error", buildErrorEvent(domain.RunError{Kind: end.ErrorKind, Message: message}))
	case t.ctx.Err() != nil:
		end.Status, status, end.ExitCode = "stopped", "stopped", 1
		end.ErrorKind = domain.ErrorKindCanceled
	case t.needsPermission:
		end.Status, status = "needs_permission", "needs_permission"
		end.ExitCode = 1
	case t.loopErr != nil:
		end.Status, status, end.ExitCode = "error", "error", 1
		end.ErrorKind = domain.ErrorKindProviderError
		msg := t.loopErr.Error()
		end.Error = &msg
		t.add("codex-error", buildErrorEvent(domain.RunError{Kind: domain.ErrorKindProviderError, Message: msg}))
	case t.turnStatus == "interrupted":
		end.Status, status = "stopped", "stopped"
		end.ExitCode = 1
		end.ErrorKind = domain.ErrorKindCanceled
	case runErr != nil || t.turnStatus == "failed" || t.turnError != "":
		message := t.turnError
		if message == "" && runErr != nil {
			message = runErr.Error()
		}
		classified := provider.ClassifyError(provider.ClassifyInput{Provider: "codex", ExitCode: 1, EventError: message, CommandErr: runErr})
		classified.ResetAt = provider.ValidatedResetAt(classified.ResetAt)
		if t.errorKind != "" {
			classified.Kind = t.errorKind
		}
		if classified.Kind == domain.ErrorKindUsageLimit && t.resetAt != "" {
			classified.ResetAt = t.resetAt
		}
		end.Status, status, end.ExitCode = "error", "error", 1
		end.ErrorKind, end.ResetAt = classified.Kind, classified.ResetAt
		end.Error = &classified.Message
		t.add("codex-error", buildErrorEvent(classified))
	}
	t.add("", domain.Event{"type": "status", "status": status})
	end.CodexTurnID = t.activeTurnID
	if err := t.flush(&end); err != nil {
		return t.started.Thread, errors.Join(domain.ErrStorage, err)
	}
	return t.final, nil
}

func (t *codexTurn) add(key string, value domain.Event) {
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
func (t *codexTurn) flush(end *state.End) error {
	if len(t.buffer.pending) == 0 && t.session == nil && end == nil {
		return nil
	}
	t.buffer.sealText()
	if err := saveOutput(t.store, t.started, t.job, t.buffer, t.session, nil, nil, end, &t.final, t.notificationJob); err != nil {
		return err
	}
	t.buffer.clear()
	t.session = nil
	return nil
}
func (t *codexTurn) write(v map[string]any) error {
	v["jsonrpc"] = "2.0"
	_ = t.process.In.SetWriteDeadline(time.Now().Add(time.Second))
	return json.NewEncoder(t.process.In).Encode(v)
}
func (t *codexTurn) request(method string, params map[string]any) (map[string]any, error) {
	t.nextID++
	id := t.nextID
	if err := t.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		message, err := t.next(timer.C)
		if err != nil {
			return nil, err
		}
		if message.Method == "" && string(message.ID) == fmt.Sprint(id) {
			if message.Error != nil {
				return nil, message.Error
			}
			return message.Result, nil
		}
		if err := t.handle(message); err != nil {
			return nil, err
		}
	}
}
func (t *codexTurn) next(deadline <-chan time.Time) (acpMessage, error) {
	return t.nextWithSteer(deadline, false)
}
func (t *codexTurn) nextWithSteer(deadline <-chan time.Time, acceptSteer bool) (acpMessage, error) {
	for {
		var results <-chan approvalJudgeCompletion
		if t.owner != nil {
			results = t.owner.results
		}
		var gui <-chan permissionAnswer
		var steers <-chan steerRequest
		var remoteSteers <-chan steerRequest
		if acceptSteer {
			remoteSteers = t.remoteSteers
		}
		if t.job != nil {
			gui = t.job.permissions
			if acceptSteer {
				steers = t.job.steers
			}
		}
		select {
		case result := <-results:
			if err := t.finishJudging(result); err != nil {
				return acpMessage{}, err
			}
		case <-t.ctx.Done():
			return acpMessage{}, t.ctx.Err()
		case <-deadline:
			return acpMessage{}, errors.New("Codex app-server did not respond")
		case <-t.autoTick:
			if acceptSteer {
				if err := t.steerSubagentResults(); err != nil {
					return acpMessage{}, err
				}
			}
		case <-t.tick:
			if err := t.flush(nil); err != nil {
				return acpMessage{}, err
			}
		case a := <-t.answers:
			err := t.answer(a)
			a.result <- err
			if err == nil {
				t.steerBlocked = false
			} else if !errors.Is(err, domain.ErrConflict) && !errors.Is(err, state.ErrRemoteForbidden) {
				return acpMessage{}, err
			}
		case a := <-gui:
			err := t.answer(a)
			a.result <- err
			if err == nil {
				t.steerBlocked = false
			} else if !errors.Is(err, domain.ErrConflict) && !errors.Is(err, state.ErrRemoteForbidden) {
				return acpMessage{}, err
			}
		case req := <-remoteSteers:
			err, fatal := t.steer(req)
			req.result <- err
			if fatal {
				return acpMessage{}, err
			}
			if t.turnStatus != "" {
				return acpMessage{}, nil
			}
		case req := <-steers:
			err, fatal := t.steer(req)
			req.result <- err
			if fatal {
				return acpMessage{}, err
			}
			if t.turnStatus != "" {
				return acpMessage{}, nil
			}
		case line, ok := <-t.lines:
			if !ok {
				return acpMessage{}, errors.New("Codex app-server connection closed")
			}
			t.steerBlocked = false
			var m acpMessage
			if json.Unmarshal([]byte(line), &m) != nil {
				return acpMessage{}, errors.New("Codex app-server returned invalid JSON")
			}
			return m, nil
		}
	}
}
func (t *codexTurn) run(command runner.Command) error {
	rules, err := loadApprovalRules(t.store.Root())
	if err != nil {
		t.add("", domain.Event{"type": "error", "message": err.Error()})
	}
	t.approvals = rules
	t.shellApprovals = codexShellApprovals(rules.hasShell, t.owner.enabled())
	if _, err := t.request("initialize", map[string]any{"clientInfo": map[string]any{"name": "shiori", "version": "0.1.0"}, "capabilities": map[string]any{"experimentalApi": true, "mcpServerOpenaiFormElicitation": true}}); err != nil {
		return err
	}
	if err := t.write(map[string]any{"method": "initialized"}); err != nil {
		return err
	}
	params := codexThreadParams(command, t.shellApprovals)
	method := "thread/start"
	if command.SessionID != nil {
		method = "thread/resume"
		params["threadId"] = *command.SessionID
	}
	native := false
	var result map[string]any
	if point := t.started.CodexFork; point != nil && command.SessionID == nil {
		params["threadId"] = point.ThreadID
		params["lastTurnId"] = point.TurnID
		result, err = t.request("thread/fork", params)
		var rpc *acpError
		if err != nil && (!errors.As(err, &rpc) || (rpc.Code != -32601 && rpc.Code != -32602)) {
			return err
		}
		thread := object(result["thread"])
		turns, _ := thread["turns"].([]any)
		native = err == nil && str(thread["id"]) != point.ThreadID && str(thread["id"]) != "" && len(turns) > 0 && str(object(turns[len(turns)-1])["id"]) == point.TurnID
		delete(params, "threadId")
		delete(params, "lastTurnId")
	}
	if !native {
		result, err = t.request(method, params)
	}
	if err != nil {
		return err
	}
	session := str(object(result["thread"])["id"])
	if !domain.ValidSession("codex", &session) {
		return errors.New("Codex returned an invalid session ID")
	}
	t.session = &session
	t.threadID = session
	if err := t.flush(nil); err != nil {
		return err
	}
	prompt := command.Prompt
	if native {
		prompt = domain.PromptText(t.started.Prompt, t.started.Attachments)
	} else if prompt == "" {
		prompt = startedPrompt(t.started)
	}
	if prompt == "" && len(t.process.ImagePaths) > 0 {
		prompt = "Review the attached images."
	}
	input := []any{}
	if prompt != "" {
		input = append(input, map[string]any{"type": "text", "text": prompt, "text_elements": []any{}})
	}
	for _, path := range t.process.ImagePaths {
		input = append(input, map[string]any{"type": "localImage", "path": path})
	}
	turn := codexTurnParams(command, session, input)
	turnResult, err := t.request("turn/start", turn)
	if err != nil {
		return err
	}
	if id := str(object(turnResult["turn"])["id"]); id != "" {
		t.activeTurnID = id
	}
	if err := t.steerSubagentResults(); err != nil {
		return err
	}
	for t.turnStatus == "" {
		m, err := t.nextWithSteer(nil, true)
		if err != nil {
			return err
		}
		if err := t.handle(m); err != nil {
			return err
		}
	}
	return nil
}

func codexShellApprovals(static, judge bool) bool { return static || judge }
func codexTurnParams(command runner.Command, session string, input []any) map[string]any {
	turn := map[string]any{"threadId": session, "input": input}
	if command.Model != nil {
		turn["model"] = *command.Model
	}
	if command.Effort != nil {
		turn["effort"] = *command.Effort
	}
	if command.Fast {
		turn["serviceTier"] = "fast"
	}
	if len(command.AdditionalDirs) > 0 {
		turn["runtimeWorkspaceRoots"] = append([]string{command.Cwd}, command.AdditionalDirs...)
	}
	return turn
}
func codexThreadParams(command runner.Command, shellApprovals bool) map[string]any {
	params := map[string]any{"cwd": command.Cwd, "approvalPolicy": map[string]any{"granular": map[string]bool{"sandbox_approval": shellApprovals, "rules": false, "skill_approval": false, "request_permissions": false, "mcp_elicitations": true}}, "approvalsReviewer": "user"}
	config := map[string]any{}
	// Codex 0.169 exposes all eligible third-party MCP tools through code mode
	// with this feature, so use it only when the caller explicitly opts in.
	if slices.Contains(command.Env, "SHIORI_CODEX_COMPUTER_USE=1") {
		config["features.code_mode_only_strict_3p_tools"] = true
	}
	if command.DraftMCP != nil {
		config["mcp_servers.shiori"] = command.DraftMCP
	}
	if len(config) != 0 {
		params["config"] = config
	}
	if command.Model != nil {
		params["model"] = *command.Model
	}
	if command.Fast {
		params["serviceTier"] = "fast"
	}
	switch domain.EffectivePermissionMode("codex", command.PermissionMode) {
	case "sandbox_read_only":
		params["sandbox"] = "read-only"
	case "sandbox_workspace_write":
		params["sandbox"] = "workspace-write"
	case "sandbox_danger_full_access":
		params["sandbox"] = "danger-full-access"
	}
	return params
}
func (t *codexTurn) handle(m acpMessage) error {
	if m.Method == "" {
		return nil
	}
	if len(m.ID) > 0 && string(m.ID) != "null" {
		if m.Method == codexCommandApprovalMethod && t.shellApprovals && t.currentApprovalTurn(m.Params) {
			return t.commandPermission(m)
		}
		if m.Method == "mcpServer/elicitation/request" && t.threadID != "" && str(m.Params["threadId"]) == t.threadID {
			if t.currentApprovalTurn(m.Params) && t.isComputerPermission(m.Params) {
				return t.permission(m)
			}
			if tool := t.shioriApprovalTool(m.Params); tool != "" {
				return t.shioriPermission(m, tool)
			}
			server := str(m.Params["serverName"])
			tool := str(object(m.Params["_meta"])["tool_name"])
			if server != "" && server != "shiori" && t.currentApprovalTurn(m.Params) && isEmptyToolApproval(m.Params) && object(m.Params["_meta"])["connector_id"] == nil && object(m.Params["_meta"])["codex_requires_user_input"] != true {
				title := server
				if tool != "" {
					title += ": " + tool
				}
				return t.mcpPermission(m, server, tool, title)
			}
		}
		if m.Method == "mcpServer/elicitation/request" && object(m.Params["_meta"])["connector_id"] == "computer-use" {
			t.needsPermission = true
			t.add("", domain.Event{"type": "error", "message": "Computer Use approval failed because the requester or the app's bundle ID could not be verified"})
			return t.write(map[string]any{"id": m.ID, "result": map[string]any{"action": "cancel", "content": nil}})
		}
		return t.write(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "Request is not supported by shiori"}})
	}
	if session := str(m.Params["threadId"]); session != "" && t.threadID != "" && session != t.threadID {
		return nil
	}
	if m.Method == "turn/started" {
		if id := str(object(m.Params["turn"])["id"]); id != "" {
			t.activeTurnID = id
		}
	}
	if m.Method == "serverRequest/resolved" {
		requestID, err := json.Marshal(m.Params["requestId"])
		if err != nil {
			return err
		}
		for id, pending := range t.pending {
			if string(pending.id) == string(requestID) {
				t.needsPermission = true
				if err := t.withdraw(id, pending); err != nil {
					return err
				}
				return t.flush(nil)
			}
		}
		return nil
	}
	if m.Method == "item/completed" {
		item := object(m.Params["item"])
		if item["type"] == "commandExecution" {
			itemID := str(item["id"])
			if itemID != "" && (item["status"] == "completed" || item["status"] == "failed") {
				if err := t.owner.completed(itemID); err != nil {
					return err
				}
			}
			for id, pending := range t.pending {
				if itemID != "" && pending.method == codexCommandApprovalMethod && pending.itemID == itemID {
					t.needsPermission = true
					if err := t.withdraw(id, pending); err != nil {
						return err
					}
					if err := t.flush(nil); err != nil {
						return err
					}
					if err := t.respondPermission(pending.id, pending.method, codexDenyDecision(pending)); err != nil {
						return err
					}
				}
			}
		}
		if item["type"] == "mcpToolCall" {
			callID := str(item["id"])
			if callID != "" && (item["status"] == "completed" || item["status"] == "failed") {
				if err := t.owner.completed("mcp:" + callID); err != nil {
					return err
				}
			}
			for id, pending := range t.pending {
				if callID != "" && pending.callID == callID {
					t.needsPermission = true
					if err := t.withdraw(id, pending); err != nil {
						return err
					}
					if err := t.flush(nil); err != nil {
						return err
					}
					if err := t.write(map[string]any{"id": pending.id, "result": map[string]any{"action": "cancel", "content": nil}}); err != nil {
						return err
					}
				}
			}
		}
	}
	result := t.parser.Parse(m.Method, m.Params)
	for _, e := range result.Events {
		t.add(e.Key, e.Value)
		if t.loopErr != nil {
			return t.loopErr
		}
	}
	if result.SessionID != nil && domain.ValidSession("codex", result.SessionID) {
		t.session = result.SessionID
	}
	if result.TurnStatus != "" {
		t.turnStatus = result.TurnStatus
	}
	if result.Error != "" {
		t.turnError = result.Error
	}
	if result.ErrorKind != "" {
		t.errorKind = result.ErrorKind
	}
	if result.Error != "" {
		t.resetAt = result.ResetAt
	}
	return nil
}

var codexBundleID = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)+$`)

func appKey(server, bundleID string) computerApp {
	return computerApp{server, strings.ToLower(bundleID)}
}

func (t *codexTurn) isComputerPermission(params map[string]any) bool {
	meta := object(params["_meta"])
	app := str(object(meta["tool_params"])["app"])
	server := str(params["serverName"])
	return (server == "node_repl" || server == "cua_repl") && isEmptyToolApproval(params) && meta["connector_id"] == "computer-use" && meta["codex_requires_user_input"] != true && len(app) <= 256 && codexBundleID.MatchString(app)
}

func isEmptyToolApproval(params map[string]any) bool {
	schema := object(params["requestedSchema"])
	properties := object(schema["properties"])
	required, hasArray := schema["required"].([]any)
	return params["mode"] == "form" && schema["type"] == "object" && properties != nil && len(properties) == 0 &&
		(schema["required"] == nil || hasArray && len(required) == 0) && object(params["_meta"])["codex_approval_kind"] == "mcp_tool_call"
}

func (t *codexTurn) shioriApprovalTool(params map[string]any) string {
	meta := object(params["_meta"])
	if params["serverName"] != "shiori" || !t.currentApprovalTurn(params) ||
		meta["connector_id"] != nil || meta["codex_requires_user_input"] == true || !isEmptyToolApproval(params) {
		return ""
	}
	return str(meta["tool_name"])
}

func (t *codexTurn) currentApprovalTurn(params map[string]any) bool {
	return t.threadID != "" && params["threadId"] == t.threadID && t.activeTurnID != "" && params["turnId"] == t.activeTurnID
}

func (t *codexTurn) mcpPermission(m acpMessage, server, tool, title string) error {
	meta := object(m.Params["_meta"])
	event := domain.Event{"title": title, "serverName": server, "options": codexApprovalOptions("Allow")}
	op := toolOperation("mcp", server, tool, meta["tool_params"])
	if approvalSecret(title, meta["tool_params"], op) {
		markSecret(event)
		event["approvalOutcome"] = "pending"
	} else if op != "" {
		manualOperations(event, []string{op})
		if m.Params["environmentId"] == nil && (meta["codex_sensitive_action"] == nil || meta["codex_sensitive_action"] == false) && (meta["codex_requires_user_input"] == nil || meta["codex_requires_user_input"] == false) {
			if rules, ok := t.owner.currentRules(t.approvals); ok {
				if lines, match := rules.toolMatch(op); match {
					ruleOperations(event, []string{op}, lines)
					return t.autoApprove(m, event)
				}
			}
			if str(meta["callId"]) != "" && object(meta["tool_params"]) != nil {
				return t.queuePermissionWithOptions(m, "", event, "decline", true, true)
			}
		}
	}
	return t.queuePermission(m, "", event)
}

func (t *codexTurn) shioriPermission(m acpMessage, tool string) error {
	meta := object(m.Params["_meta"])
	args := object(meta["tool_params"])
	title := "shiori: " + tool
	if prompt := str(args["prompt"]); tool == "spawn_subsession" && prompt != "" {
		title += " — " + domain.Title(prompt)
	}
	if session := strings.TrimSpace(str(args["session"])); tool == "read_session" && domain.ValidThreadRef(session) {
		title += " — " + session
	}
	return t.mcpPermission(m, "shiori", tool, title)
}

func (t *codexTurn) autoApprove(m acpMessage, event domain.Event) error {
	if err := t.ctx.Err(); err != nil {
		return err
	}
	id, err := domain.NewID()
	if err != nil {
		return err
	}
	event["type"], event["requestId"], event["decision"] = "permission", id, "accept"
	event["options"] = []any{}
	event["autoApproved"], event["autoApprovedReason"] = true, "allowed_list"
	t.add("permission:"+id, event)
	if err := t.flush(nil); err != nil {
		return err
	}
	if err := t.ctx.Err(); err != nil {
		return err
	}
	return t.respondPermission(m.ID, m.Method, "accept")
}

func codexApprovalOptions(allowName string) []any {
	return []any{map[string]any{"optionId": "accept", "name": allowName, "kind": "allow_once"}, map[string]any{"optionId": "decline", "name": "Deny", "kind": "reject_once"}}
}

// Codex can offer a persistent policy amendment alongside accept-once.
// Recognize its wire shape, but never select or apply it.
func codexApprovalDecisionName(value any) string {
	if name, ok := value.(string); ok {
		return name
	}
	option := object(value)
	amendment := object(option["acceptWithExecpolicyAmendment"])
	words, ok := amendment["execpolicy_amendment"].([]any)
	if len(option) != 1 || len(amendment) != 1 || !ok || len(words) == 0 {
		return ""
	}
	for _, word := range words {
		if _, ok := word.(string); !ok {
			return ""
		}
	}
	return "acceptWithExecpolicyAmendment"
}

const (
	codexMetadataReason    = "The Codex approval request contains unsupported metadata."
	codexEnvironmentReason = "The command targets an unverified Codex environment."
	codexDirectoryReason   = "The command directory is outside the session's approved worktrees."
	codexReplacementReason = "Codex replaced a command while its approval was under review."
)

func codexApprovalScope(params map[string]any, runCwd string) (worktree, reason string) {
	if env := params["environmentId"]; env != nil && env != "local" {
		return "", codexEnvironmentReason
	}
	for key, value := range params {
		switch key {
		case "threadId", "turnId", "itemId", "command", "cwd", "kind", "availableDecisions", "reason", "commandActions", "approvalId", "proposedExecpolicyAmendment", "environmentId":
		case "startedAtMs":
			// JSON-RPC numbers arrive through json.Unmarshal as float64.
			if ms, ok := value.(float64); !ok || ms < 0 || ms != float64(int64(ms)) {
				return "", codexMetadataReason
			}
		default:
			if value != nil {
				return "", codexMetadataReason
			}
		}
	}
	raw, supplied := params["cwd"]
	if !supplied {
		return "", ""
	}
	cwd, ok := raw.(string)
	if !ok || !filepath.IsAbs(cwd) || !filepath.IsAbs(runCwd) {
		return "", codexDirectoryReason
	}
	actual, e1 := filepath.EvalSymlinks(cwd)
	expected, e2 := filepath.EvalSymlinks(runCwd)
	if e1 != nil || e2 != nil {
		return "", codexDirectoryReason
	}
	if actual == expected {
		return "", ""
	}
	if !state.IsLinkedWorktree(expected, actual) {
		return "", codexDirectoryReason
	}
	return cwd, ""
}

func (t *codexTurn) commandPermission(m acpMessage) error {
	params := m.Params
	kind := params["kind"]
	command := str(params["command"])
	itemID := str(params["itemId"])
	deny := "decline"
	if raw := params["availableDecisions"]; raw != nil {
		decisions, ok := raw.([]any)
		if !ok {
			return t.write(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "Request is not supported by shiori"}})
		}
		counts := map[string]int{}
		for _, value := range decisions {
			name := codexApprovalDecisionName(value)
			if name != "accept" && name != "decline" && name != "cancel" && name != "acceptForSession" && name != "acceptWithExecpolicyAmendment" {
				return t.write(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "Request is not supported by shiori"}})
			}
			counts[name]++
			if counts[name] > 1 {
				return t.write(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "Request is not supported by shiori"}})
			}
		}
		if counts["accept"] != 1 || counts["decline"]+counts["cancel"] != 1 {
			return t.write(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "Request is not supported by shiori"}})
		}
		if counts["decline"] == 0 {
			deny = "cancel"
		}
	}
	if (kind != nil && kind != "command") || params["networkApprovalContext"] != nil ||
		params["additionalPermissions"] != nil || command == "" || itemID == "" {
		return t.respondPermission(m.ID, m.Method, deny)
	}
	worktree, manualReason := codexApprovalScope(params, t.started.Run.Cwd)
	if worktree != "" && t.owner == nil {
		manualReason = codexDirectoryReason
	}
	supersededJudging := false
	for id, pending := range t.pending {
		if pending.method == codexCommandApprovalMethod && pending.itemID == itemID {
			supersededJudging = supersededJudging || t.judging[id] != 0
			if err := t.withdraw(id, pending); err != nil {
				return err
			}
			if err := t.flush(nil); err != nil {
				return err
			}
			if err := t.respondPermission(pending.id, pending.method, codexDenyDecision(pending)); err != nil {
				return err
			}
		}
	}
	display := t.parser.CommandDisplay(itemID)
	shell := parseApprovalShell(command)
	if shell.secret(display) {
		event := domain.Event{"options": codexApprovalOptions("Allow"), "approvalOutcome": "pending"}
		markSecret(event)
		return t.queuePermissionWithOptions(m, "", event, deny, false, false)
	}
	if manualReason == "" && !supersededJudging {
		if lines, ok := t.owner.staticLinesAt(shell, t.approvals, worktree); ok {
			title := display
			if title == "" {
				title = "Shell command"
			}
			event := domain.Event{"title": title, "command": command}
			ruleOperations(event, shell.operations(), lines)
			return t.autoApprove(m, event)
		}
	}
	if display == "" || params["approvalId"] != nil {
		display = shell.display
	}
	if cwd := str(params["cwd"]); cwd != "" {
		display += "\nWorking directory: " + cwd
	}
	event := domain.Event{"title": display, "command": command, "options": codexApprovalOptions("Allow")}
	manualOperations(event, shell.operations())
	cwd := t.started.Run.Cwd
	if manualReason != "" {
		cwd = ""
	} else if worktree != "" {
		cwd = worktree
	}
	addApprovalContext(event, shell, cwd, str(params["reason"]))
	if candidates := shell.candidates(); len(candidates) > 0 {
		event["commandCandidates"] = candidates
	}
	if worktree != "" {
		event["commandCwd"] = worktree
	}
	if manualReason != "" {
		event["approvalReason"] = manualReason
	} else if supersededJudging {
		event["approvalReason"] = codexReplacementReason
	}
	return t.queuePermissionWithOptions(m, "", event, deny, !supersededJudging, manualReason == "")
}

func (t *codexTurn) permission(m acpMessage) error {
	id, err := domain.NewID()
	if err != nil {
		return err
	}
	meta := object(m.Params["_meta"])
	app := str(object(meta["tool_params"])["app"])
	server := str(m.Params["serverName"])
	// An MCP server can cancel its elicitation without app-server emitting
	// serverRequest/resolved. A later request for the same app supersedes the
	// stale card; requests for other apps remain independent.
	var superseded []json.RawMessage
	for pendingID, pending := range t.pending {
		oldCall, newCall := pending.callID, str(meta["callId"])
		if pending.itemID == server+"\x00"+strings.ToLower(app) && (oldCall == "" || newCall == "" || oldCall == newCall) {
			superseded = append(superseded, pending.id)
			if err := t.withdraw(pendingID, pending); err != nil {
				return err
			}
		}
	}
	name := app
	if display, ok := meta["tool_params_display"].([]any); ok {
		for _, entry := range display {
			v := object(entry)
			if v["name"] == "app" && str(v["value"]) != "" {
				name = str(v["value"])
				break
			}
		}
	}
	allowName := "Allow for this turn"
	if meta["codex_sensitive_action"] == true || meta["codex_requires_user_input"] == true {
		allowName = "Allow"
	}
	title := fmt.Sprintf("Computer Use: %s (%s)", name, app)
	if tool := str(meta["tool_name"]); tool != "" && len(tool) <= 128 && !strings.ContainsAny(tool, "\r\n") {
		title += " — " + tool
	}
	event := domain.Event{"type": "permission", "requestId": id, "title": title, "appName": name, "bundleId": app, "serverName": server, "options": codexApprovalOptions(allowName)}
	sensitive := meta["codex_sensitive_action"] == true || meta["codex_requires_user_input"] == true
	if sensitive {
		event["sensitive"] = true
	}
	if !sensitive && t.approvedApps[appKey(server, app)] {
		event["decision"], event["autoApproved"], event["autoApprovedReason"] = "accept", true, "turn"
		t.add("permission:"+id, event)
		if err := t.flush(nil); err != nil {
			return err
		}
		for _, oldID := range superseded {
			if err := t.write(map[string]any{"id": oldID, "result": map[string]any{"action": "cancel", "content": nil}}); err != nil {
				return err
			}
		}
		return t.respondPermission(m.ID, m.Method, "accept")
	}
	if err := t.queuePermission(m, id, event); err != nil {
		return err
	}
	for _, oldID := range superseded {
		if err := t.write(map[string]any{"id": oldID, "result": map[string]any{"action": "cancel", "content": nil}}); err != nil {
			return err
		}
	}
	return nil
}

func (t *codexTurn) queuePermission(m acpMessage, id string, event domain.Event) error {
	return t.queuePermissionWithOptions(m, id, event, "decline", true, false)
}

func (t *codexTurn) queuePermissionWithOptions(m acpMessage, id string, event domain.Event, deny string, unique, trackOwner bool) error {
	if id == "" {
		var err error
		id, err = domain.NewID()
		if err != nil {
			return err
		}
	}
	allowName := "Allow"
	if rawOptions, ok := event["options"].([]any); ok {
		for _, entry := range rawOptions {
			if option := object(entry); str(option["optionId"]) == "accept" && str(option["name"]) != "" {
				allowName = str(option["name"])
				break
			}
		}
	}
	optionIDs := make(map[string]string)
	options := []any{}
	for _, entry := range codexApprovalOptions(allowName) {
		option := object(entry)
		privateID := str(option["optionId"])
		if privateID == "decline" {
			privateID = deny
			if deny == "cancel" {
				option["name"] = "Cancel"
			}
		}
		publicID, err := domain.NewID()
		if err != nil {
			return err
		}
		optionIDs[publicID] = privateID
		option["optionId"] = publicID
		options = append(options, option)
	}
	event["type"], event["requestId"], event["options"] = "permission", id, options
	meta := object(m.Params["_meta"])
	itemID := str(m.Params["itemId"])
	if object(meta["tool_params"])["app"] != nil {
		itemID = str(m.Params["serverName"]) + "\x00" + strings.ToLower(str(object(meta["tool_params"])["app"]))
	}
	if trackOwner && m.Method == "mcpServer/elicitation/request" {
		itemID = "mcp:" + str(meta["callId"])
	}
	tracked := trackOwner && itemID != "" && t.owner != nil
	t.pending[id] = permissionRequest{id: m.ID, event: event, method: m.Method, optionIDs: optionIDs, tracked: tracked, callID: str(meta["callId"]), itemID: itemID}
	if tracked {
		waiting, err := t.owner.begin(t.ctx, id, itemID, event, unique)
		if err != nil {
			delete(t.pending, id)
			return err
		}
		if waiting {
			if t.judging == nil {
				t.judging = make(map[string]uint64)
			}
			t.owner.mu.Lock()
			t.judging[id] = t.owner.pending[id].generation
			t.owner.mu.Unlock()
			return nil
		}
	}
	t.owner.explainManual(event)
	t.add("permission:"+id, event)
	return t.flush(nil)
}

func (t *codexTurn) finishJudging(result approvalJudgeCompletion) error {
	pending, ok := t.pending[result.RequestID]
	if !ok || t.judging[result.RequestID] == 0 || t.judging[result.RequestID] != result.Generation {
		return nil
	}
	approved, err := t.owner.finish(t.ctx, &result, func() error {
		return t.respondPermission(pending.id, pending.method, "accept")
	})
	if err != nil {
		return err
	}
	delete(t.judging, result.RequestID)
	if approved {
		delete(t.pending, result.RequestID)
		return nil
	}
	result.explainManual(pending.event)
	t.add("permission:"+result.RequestID, pending.event)
	return t.flush(nil)
}

func (t *codexTurn) withdraw(id string, pending permissionRequest) error {
	if err := t.owner.cancel(id); err != nil {
		return err
	}
	if t.judging[id] != 0 {
		delete(t.judging, id)
		delete(t.pending, id)
		return nil
	}
	t.decide(id, pending, "cancelled")
	return nil
}

func codexDenyDecision(pending permissionRequest) string {
	for _, value := range pending.optionIDs {
		if value == "decline" || value == "cancel" {
			return value
		}
	}
	return "cancel"
}

func (t *codexTurn) answer(answer permissionAnswer) error {
	pending, ok := t.pending[answer.id]
	decision, found := pending.optionIDs[answer.option]
	if !ok || t.judging[answer.id] != 0 || !found || t.ctx.Err() != nil || answer.ctx != nil && answer.ctx.Err() != nil {
		return domain.ErrConflict
	}
	if err := answer.authorize(t.store, t.started, pending.event); err != nil {
		return err
	}
	if decision == "accept" {
		if pending.tracked {
			ctx, cancel := context.WithCancel(t.ctx)
			defer cancel()
			if answer.ctx != nil {
				stop := context.AfterFunc(answer.ctx, cancel)
				defer stop()
			}
			if err := t.owner.answer(ctx, answer.id, pending.itemID, func() error { return t.respondPermission(pending.id, pending.method, decision) }); err != nil {
				return err
			}
			t.decide(answer.id, pending, answer.option)
			if err := t.flush(nil); err != nil {
				return err
			}
		} else {
			t.decide(answer.id, pending, answer.option)
			if err := t.flush(nil); err != nil {
				return err
			}
			if answer.ctx != nil && answer.ctx.Err() != nil {
				t.decide(answer.id, pending, "cancelled")
				t.needsPermission = true
				if err := t.flush(nil); err != nil {
					return err
				}
				if err := t.respondPermission(pending.id, pending.method, "cancel"); err != nil {
					return err
				}
				return domain.ErrConflict
			}
			if err := t.respondPermission(pending.id, pending.method, decision); err != nil {
				return err
			}
		}
		if str(pending.event["bundleId"]) != "" && pending.event["sensitive"] != true {
			if t.approvedApps == nil {
				t.approvedApps = make(map[computerApp]bool)
			}
			t.approvedApps[appKey(str(pending.event["serverName"]), str(pending.event["bundleId"]))] = true
		}
		return nil
	}
	if pending.tracked {
		if err := t.owner.cancel(answer.id); err != nil {
			return err
		}
	}
	t.needsPermission = true
	t.decide(answer.id, pending, answer.option)
	if err := t.flush(nil); err != nil {
		return err
	}
	return t.respondPermission(pending.id, pending.method, decision)
}

func (t *codexTurn) respondPermission(id json.RawMessage, method, decision string) error {
	var result map[string]any
	if method == codexCommandApprovalMethod {
		result = map[string]any{"decision": decision}
	} else {
		var content any
		if decision == "accept" {
			content = map[string]any{}
		}
		result = map[string]any{"action": decision, "content": content}
	}
	return t.write(map[string]any{"id": id, "result": result})
}

func (t *codexTurn) decide(id string, pending permissionRequest, decision string) {
	event := maps.Clone(pending.event)
	event["decision"] = decision
	manualDecision(event, decision)
	t.add("permission:"+id, event)
	delete(t.pending, id)
}

func (t *codexTurn) writeSteerImages(attachments []domain.Attachment) ([]string, error) {
	var paths []string
	for _, attachment := range attachments {
		if len(attachment.Image) == 0 {
			continue
		}
		if t.steerImageDir == "" {
			dir, err := os.MkdirTemp("", "shiori-steer-images-*")
			if err != nil {
				return nil, err
			}
			t.steerImageDir = dir
		}
		t.steerSeq++
		path := filepath.Join(t.steerImageDir, "steer-"+strconv.Itoa(t.steerSeq)+".jpg")
		if err := os.WriteFile(path, attachment.Image, 0600); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func buildSteerEvent(prompt string, attachments []domain.Attachment, now time.Time) domain.Event {
	summary := domain.Title(domain.PromptText(prompt, attachments))
	if summary == domain.UntitledDraftTitle && len(attachments) > 0 {
		summary = fmt.Sprintf("Attachments: %d", len(attachments))
	}
	event := domain.Event{
		"type":    "raw",
		"line":    "Follow-up instructions: " + summary,
		"subtype": "steer",
		"prompt":  prompt,
		"sentAt":  domain.Timestamp(now),
	}
	if len(attachments) > 0 {
		if data, err := json.Marshal(attachments); err == nil {
			event["attachments"] = string(data)
		}
	}
	return event
}

func (t *codexTurn) flushAndDequeue(messageID string) error {
	if t.job != nil {
		t.job.mu.Lock()
		defer t.job.mu.Unlock()
	}
	t.buffer.sealText()
	err := t.store.Update(func(tx *state.Tx) error {
		if err := tx.SaveRunOutput(t.started.Thread.ID, t.started.Run.ID, t.buffer.pending, t.session, nil, nil, nil, time.Now()); err != nil {
			return err
		}
		if messageID != "" {
			if _, err := tx.Dequeue(t.started.Thread.ID, messageID); err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if t.job != nil {
		t.job.pending = nil
	}
	t.buffer.clear()
	t.session = nil
	return nil
}

// steer sends an active-turn steering instruction to Codex app-server.
// The second return value reports whether the error is fatal to the turn itself.
func (t *codexTurn) steer(req steerRequest) (error, bool) {
	if t.ctx.Err() != nil || (req.ctx != nil && req.ctx.Err() != nil) || t.turnStatus != "" || t.threadID == "" || t.activeTurnID == "" {
		return domain.ErrConflict, false
	}
	imagePaths, err := t.writeSteerImages(req.attachments)
	if err != nil {
		return err, false
	}
	prompt := domain.PromptText(req.prompt, req.attachments)
	if prompt == "" && len(imagePaths) > 0 {
		prompt = "Review the attached images."
	}
	input := []any{}
	if prompt != "" {
		input = append(input, map[string]any{"type": "text", "text": prompt, "text_elements": []any{}})
	}
	for _, path := range imagePaths {
		input = append(input, map[string]any{"type": "localImage", "path": path})
	}
	if len(input) == 0 {
		return domain.Invalid("Prompt is empty"), false
	}
	params := map[string]any{
		"threadId":       t.threadID,
		"expectedTurnId": t.activeTurnID,
		"input":          input,
	}
	// Commit the queued instruction for dispatch after preparing its input.
	if req.messageID != "" {
		err := t.store.Read(func(tx *state.Tx) error {
			if t.ctx.Err() != nil || req.ctx != nil && req.ctx.Err() != nil {
				return domain.ErrConflict
			}
			msg, err := tx.QueuedMessage(t.started.Thread.ID, req.messageID)
			if err != nil || !msg.Remote {
				return err
			}
			thread, err := tx.Get(t.started.Thread.ID, nil)
			if err != nil {
				return err
			}
			return tx.ValidateQueuedRemote(thread, msg, "queue.steer")
		})
		if err != nil {
			return err, false
		}
	}
	if _, err := t.request("turn/steer", params); err != nil {
		if t.turnStatus != "" {
			return domain.ErrConflict, false
		}
		var rpc *acpError
		if errors.As(err, &rpc) {
			return err, false
		}
		return err, true
	}
	key := ""
	if req.messageID != "" {
		key = "steer:" + req.messageID
	}
	event := buildSteerEvent(req.prompt, req.attachments, time.Now())
	if req.messageID != "" {
		event["queueMessageId"] = req.messageID
	}
	t.add(key, event)
	if err := t.flushAndDequeue(req.messageID); err != nil {
		return err, true
	}
	return nil, false
}

func steerSocketRPCError(err error) *socketapi.Error {
	code := "internal"
	switch {
	case errors.Is(err, domain.ErrConflict):
		code = "conflict"
	case errors.Is(err, domain.ErrNotFound):
		code = "not_found"
	case errors.Is(err, domain.ErrInvalid):
		code = "invalid_params"
	case errors.Is(err, domain.ErrReadOnly):
		code = "read_only"
	}
	return &socketapi.Error{Code: code, Message: err.Error()}
}

// steerSubagentResults runs on the Codex event loop, serializing automatic
// delivery with manual steering and retaining rejected items for a later try.
func (t *codexTurn) steerSubagentResults() error {
	if t.activeTurnID == "" || t.turnStatus != "" || t.steerBlocked {
		return nil
	}
	queuePath := filepath.Join(t.store.Root(), "local", "queues", t.started.Thread.ID+".json")
	if _, err := os.Stat(queuePath); err != nil {
		return nil
	}
	var messages []domain.QueuedMessage
	if err := t.store.Read(func(tx *state.Tx) error {
		var readErr error
		messages, readErr = tx.PendingSubagentResults(t.started.Thread.ID)
		return readErr
	}); err != nil {
		// Damaged queue files must not terminate the running parent turn.
		return nil
	}
	for _, m := range messages {
		err, fatal := t.steer(steerRequest{messageID: m.ID, prompt: m.Prompt, attachments: m.Attachments, ctx: t.ctx})
		if fatal {
			return err
		}
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			if !errors.Is(err, domain.ErrConflict) {
				t.steerBlocked = true
			}
			return nil
		}
	}
	return nil
}
