package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/notify"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/update"
	"github.com/3arc-dev/shiori/internal/wire"
)

func (c *commandLine) serve(args []string, inherited, daemon bool) (serveErr error) {
	c.daemonMode = daemon
	if daemon {
		// LaunchAgent jobs do not inherit the interactive shell. Child provider
		// processes see this marker and can explain missing shell credentials.
		if err := os.Setenv("SHIORI_DAEMON", "1"); err != nil {
			return err
		}
		defer os.Unsetenv("SHIORI_DAEMON")
	}
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	var input *os.File
	if inherited {
		var ok bool
		input, ok = c.in.(*os.File)
		if len(args) != 0 || !ok || input.Fd() != 0 {
			return errors.New("The UI requires a socketpair on standard input")
		}
	} else {
		for _, arg := range args {
			switch strings.SplitN(arg, "=", 2)[0] {
			case "--port", "--launch-secret-stdin":
				return errors.New("HTTP startup options have been removed. Use the shiori serve Unix socket or the native UI")
			}
		}
		opts, err := parse(args, "", "exit-on-stdin-close")
		if err != nil {
			return err
		}
		if opts.help {
			_, err := io.WriteString(c.out, "Usage: shiori serve [--exit-on-stdin-close]\n")
			return err
		}
		if len(opts.args) != 0 {
			return errors.New("Unexpected arguments")
		}
		if opts.flag("exit-on-stdin-close") {
			go func() { _, _ = io.Copy(io.Discard, c.in); cancel() }()
		}
	}
	var logMu sync.Mutex
	warn := func(err error) {
		logMu.Lock()
		defer logMu.Unlock()
		fmt.Fprintln(c.stderr, err)
	}
	var uiConn *net.UnixConn
	if inherited {
		conn, err := socketapi.Inherited(input)
		if err != nil {
			return err
		}
		uiConn = conn
		defer uiConn.Close()
	}
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	admission, err := update.Enter(inherited || daemon)
	if err != nil {
		return err
	}
	if admission != nil {
		defer func() {
			if admission != nil {
				admission.Close()
			}
		}()
	}
	c.store, err = state.Open(root)
	if err != nil {
		return err
	}
	lock, err := socketapi.Lock(c.store.Root())
	if err != nil {
		return err
	}
	defer lock.Close()
	if daemon {
		c.stderr = &daemonStderr{store: c.store, out: c.stderr}
		defer func() {
			if serveErr != nil {
				warn(serveErr)
			}
		}()
	}
	if c.store.FreshlyCreated() {
		warn(fmt.Errorf("[shiori] Created a new state directory: %s", c.store.Root()))
	}
	probing := update.Probing()
	if !probing {
		if err := c.reconcile(); err != nil {
			warn(err)
		}
	}
	sweep := time.NewTicker(time.Hour)
	defer sweep.Stop()
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		var tick time.Time
		for {
			gate, ok := update.WaitReady(ctx)
			if !ok {
				return
			}
			if !tick.IsZero() {
				if err := c.store.Update(func(tx *state.Tx) error {
					return errors.Join(tx.AutoArchive(tick), tx.Sweep(tick, state.ArchiveDays()))
				}); err != nil {
					warn(err)
				}
			}
			if err := c.store.CompactPurgedHistory(ctx); err != nil && ctx.Err() == nil {
				warn(err)
			}
			if err := c.store.CompressArchivedHistory(ctx); err != nil && ctx.Err() == nil {
				warn(err)
			}
			if gate != nil {
				gate.Close()
			}
			select {
			case <-ctx.Done():
				return
			case tick = <-sweep.C:
			}
		}
	}()
	defer func() { cancel(); <-swept }()
	if inherited || daemon {
		var dispatcher *notify.Dispatcher
		var includeProject bool
		if daemon {
			dispatcher, includeProject, err = startMobileNotifications(c.store.Root())
			if err != nil {
				warn(errors.New("Could not load the mobile notification settings. Continuing with notifications disabled"))
			}
			if dispatcher != nil {
				defer dispatcher.Close()
			}
		}
		ui, err := app.NewUIWithNotifications(ctx, c.store, warn, dispatcher, includeProject)
		if err != nil {
			return err
		}
		defer ui.Close()
		var mu sync.Mutex
		var generation uint64
		changed := make(chan struct{})
		var last time.Time
		var timer *time.Timer
		closed := false
		bump := func() {
			generation++
			close(changed)
			changed = make(chan struct{})
			last = time.Now()
		}
		notify := func() {
			mu.Lock()
			defer mu.Unlock()
			if closed {
				return
			}
			if delay := time.Second - time.Since(last); delay > 0 {
				if timer == nil {
					timer = time.AfterFunc(delay, func() {
						mu.Lock()
						defer mu.Unlock()
						timer = nil
						if !closed {
							bump()
						}
					})
				}
				return
			}
			bump()
		}
		c.store.SetUpdateObserver(notify)
		defer c.store.SetUpdateObserver(nil)
		defer func() {
			mu.Lock()
			closed = true
			if timer != nil {
				timer.Stop()
			}
			mu.Unlock()
		}()
		methods := c.uiMethods(ui, warn)
		if admission != nil {
			admission.Close()
			admission = nil
		}
		started := make(chan struct{})
		defer func() { cancel(); <-started }()
		go func() {
			defer close(started)
			gate, ok := update.WaitReady(ctx)
			if !ok {
				return
			}
			if probing {
				if err := c.reconcile(); err != nil {
					warn(err)
				}
				ui.StartPending()
			}
			if gate != nil {
				gate.Close()
			}
			update.Daily(ctx)
		}()
		instance, err := domain.NewID()
		if err != nil {
			return err
		}
		if daemon {
			c.addRemoteProjectMethods(methods)
			methods["app.status"] = handle(func(ctx context.Context, _ struct{}) (any, error) {
				report, err := c.collectStatus(false)
				report.DeviceScope = string(remote.CallerScope(ctx))
				report.DaemonInstanceID = instance
				report.Capabilities = []string{"daemon", "draft-generation", "stop-turn", "host-updates-v1"}
				return report, err
			})
		}
		addChangeMethod(methods, instance, func() (uint64, <-chan struct{}) {
			mu.Lock()
			defer mu.Unlock()
			return generation, changed
		})
		if daemon {
			remoteMethods := c.httpsMethods(ui, methods)
			update.Guard(remoteMethods, false)
			if probing {
				// The mux snapshots its registry. Register the routes synchronously and
				// publish the independent handler table only once startup work is admitted.
				ready := make(chan struct{})
				handlers := socketapi.Methods{}
				for name, route := range wire.Routes {
					if route.Listeners&wire.Daemon == 0 || methods[name] != nil || !(strings.HasPrefix(name, "targets.") || strings.HasPrefix(name, "remote.") || strings.HasPrefix(name, "sync.")) {
						continue
					}
					methods[name] = func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
						select {
						case <-ready:
							if h := handlers[name]; h != nil {
								return h(ctx, raw)
							}
						default:
						}
						return nil, &socketapi.Error{Code: "unavailable", Message: "Host services are starting"}
					}
				}
				done := make(chan struct{})
				go func() {
					defer close(done)
					gate, ok := update.WaitReady(ctx)
					if !ok {
						return
					}
					stopRemote := setupRemote(ctx, c.store, instance, handlers, remoteMethods, warn)
					close(ready)
					if gate != nil {
						gate.Close()
					}
					defer stopRemote()
					<-ctx.Done()
				}()
				defer func() { cancel(); <-done }()
			} else {
				stopRemote := setupRemote(ctx, c.store, instance, methods, remoteMethods, warn)
				defer stopRemote()
			}
		}
		listener, cleanup, listenErr := socketapi.Listen(c.store.Root())
		if listenErr != nil {
			if daemon {
				return fmt.Errorf("could not start the notification socket: %w", listenErr)
			}
			warn(fmt.Errorf("could not start the notification socket: %w", listenErr))
		} else {
			done := make(chan struct{})
			go func() {
				defer close(done)
				var namedUI *app.UI
				if daemon {
					namedUI = ui
				}
				named := c.namedMethods(namedUI, warn)
				addNotificationMethods(ctx, named, ui, notify)
				update.Guard(named, false)
				if err := socketapi.ServeNamed(ctx, listener, named, wire.ReadSocket|wire.Notifications); err != nil {
					warn(err)
				}
			}()
			defer func() { cancel(); <-done; cleanup() }()
		}
		if inherited {
			update.Guard(methods, true)
			socketapi.ServeUI(ctx, uiConn, methods, cancel)
			return nil
		}
		uiListener, uiCleanup, err := socketapi.ListenUI(c.store.Root())
		if err != nil {
			return err
		}
		defer uiCleanup()
		methods["cli.run"] = handle(func(ctx context.Context, p cliRunParams) (any, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			turn, err := ui.SendCLI(p.ID, p.DraftGeneration, p.Hook, webhookNotification(p.Notify, p.Webhook)...)
			return mutationResult{ID: p.ID, TurnID: turn}, err
		})
		// Daemon clients must identify the state they intend to mutate.
		for _, name := range []string{"threads.saveDraft", "threads.stop"} {
			next := methods[name]
			method := name
			methods[name] = func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
				var params map[string]json.RawMessage
				if json.Unmarshal(raw, &params) != nil {
					return nil, &socketapi.Error{Code: "invalid_params", Message: "Invalid params"}
				}
				key := "turnId"
				if method == "threads.saveDraft" {
					key = "expectedDraftGeneration"
				}
				if value, ok := params[key]; !ok || string(value) == "null" || string(value) == `""` {
					return nil, &socketapi.Error{Code: "invalid_params", Message: key + " is required"}
				}
				return next(ctx, raw)
			}
		}
		for name, method := range methods {
			if strings.HasPrefix(name, "threads.") || strings.HasPrefix(name, "projects.") {
				next := method
				methods[name] = func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
					if ctx.Err() != nil {
						return nil, &socketapi.Error{Code: "unavailable", Message: "The daemon is shutting down"}
					}
					return next(ctx, raw)
				}
			}
		}
		update.Guard(methods, true)
		return socketapi.ServeNamed(ctx, uiListener, methods, wire.UI|wire.Daemon)
	}
	var ready []string
	if err := c.store.Read(func(tx *state.Tx) error {
		var err error
		ready, err = tx.ReadySubagentQueues()
		return err
	}); err != nil {
		warn(err)
	}
	for _, id := range ready {
		c.startQueue(id, "")
	}
	listener, cleanup, err := socketapi.Listen(c.store.Root())
	if err != nil {
		return err
	}
	defer cleanup()
	if _, err := fmt.Fprintf(c.out, "socket: %s\n", listener.Addr()); err != nil {
		return err
	}
	return socketapi.ServeNamed(ctx, listener, c.namedMethods(nil, warn), wire.ReadSocket)
}

func (c *commandLine) httpsMethods(ui *app.UI, methods socketapi.Methods) socketapi.Methods {
	remoteMethods := socketapi.Methods{}
	hostUpdate := func(ctx context.Context, q update.Request) (any, error) {
		result, err := update.Remote(ctx, remote.CallerID(ctx), q)
		if errors.Is(err, state.ErrRemoteForbidden) {
			return nil, err
		}
		if result.Status.Installed == "" {
			result.Status.Installed = Version()
		}
		if err != nil {
			return nil, domain.Invalid("Host update unavailable. Check device access and host status.")
		}
		return result, nil
	}
	remoteMethods["updates.status"] = handle(func(ctx context.Context, _ struct{}) (any, error) {
		return hostUpdate(ctx, update.Request{Action: "status"})
	})
	remoteMethods["updates.manage"] = handle(hostUpdate)
	remoteMethods["history.preferences"] = remote.PreferenceReader(c.store.Root(), func(ctx context.Context, archive bool) ([]byte, error) {
		return readPortablePreferences(ctx, c.store.Root(), archive, macDefaultsSuite)
	})
	remoteMethods["history.manifest"] = handle(func(ctx context.Context, p struct {
		Owner                         string
		After, HighWater, MaxSequence uint64
	}) (any, error) {
		result, err := c.store.HistoryManifest(ctx, p.Owner, p.After, p.HighWater, p.MaxSequence)
		if err != nil {
			return nil, domain.Invalid("Cannot read this history page")
		}
		if p.Owner == "" && p.After == 0 {
			config, _ := readRemoteConfig(c.store.Root())
			result.MachineName = config.MachineName
			result.MachinePrefix = config.MachinePrefix
		}
		return result, nil
	})
	remoteMethods["history.batch"] = handle(func(ctx context.Context, p struct {
		Owner    string
		Sequence uint64
	}) (any, error) {
		return socketapi.BatchStream(func(send func(uint64, []byte) error) error {
			if err := c.store.StreamBatch(ctx, p.Owner, p.Sequence, send); err != nil {
				return wire.Failure("invalid_params", "Cannot read this history batch")
			}
			return nil
		}), nil
	})
	for _, name := range []string{"app.status", "judgeStatus.get", "providers.diagnostics", "threads.list", "projects.list", "ui.waitChanges", "threads.suggestNext", "threads.previewFile"} {
		remoteMethods[name] = methods[name]
	}
	remoteMethods["models.list"] = handle(func(ctx context.Context, _ struct{ Refresh bool }) (any, error) {
		return ui.Lookup.Models(ctx, false)
	})
	remoteMethods["threads.getMobile"] = func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
		result, rpcErr := methods["threads.get"](ctx, raw)
		if rpcErr != nil {
			return nil, rpcErr
		}
		detail, ok := result.(threadDetails)
		if !ok {
			return nil, &socketapi.Error{Code: "internal", Message: "invalid detail"}
		}
		scope := remote.CallerScope(ctx)
		block := "scope"
		var tip string
		if scope.Covers(domain.RemoteExecute) {
			if err := c.store.Read(func(tx *state.Tx) error {
				id := remote.CallerID(ctx)
				detail.executionInfo.restrictRemote(tx, detail.Thread, id)
				block = tx.RemoteExecutionBlock(detail.Thread, id)
				if detail.RewindTurnID != "" {
					tip = tx.LatestTurnID(detail.ID)
				}
				return nil
			}); err != nil {
				return nil, rpcError(err)
			}
		} else {
			no := false
			detail.CanStop, detail.CanAnswerPermission = &no, &no
		}
		mobile, err := makeMobileDetails(detail)
		mobile.DeviceScope, mobile.ExecutionBlock = scope, block
		mobile.SupportsContinuationSettings = true
		mobile.SupportsRewind = scope.Covers(domain.RemoteFull)
		mobile.LatestTurnID = tip
		// A clipped prompt cannot be used as the source of a replacement.
		// Keep undo available so the owner draft can still be restored.
		if detail.RewindTurnID != "" && detail.Draft != nil && len(detail.Draft.Prompt) > mobileTextLimit && block == "" {
			mobile.ExecutionBlock = "rewind"
		}
		if detail.hiddenRewind && block == "" {
			mobile.ExecutionBlock = "scope"
		}
		return mobile, rpcError(err)
	}
	remoteMethods["threads.getMobileTurns"] = func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
		var p struct {
			ID           string `json:"id"`
			BeforeTurnID string `json:"beforeTurnId"`
			Limit        int    `json:"limit,omitempty"`
		}
		if len(raw) == 0 || string(raw) == "null" {
			return nil, &socketapi.Error{Code: "invalid_params", Message: "params is required"}
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return nil, &socketapi.Error{Code: "invalid_params", Message: err.Error()}
		}
		if !domain.ValidID(p.ID) {
			return nil, &socketapi.Error{Code: "invalid_params", Message: "Invalid session ID"}
		}
		if strings.TrimSpace(p.BeforeTurnID) == "" {
			return nil, &socketapi.Error{Code: "invalid_params", Message: "beforeTurnId is required"}
		}
		rawID, err := json.Marshal(threadParams{ID: p.ID})
		if err != nil {
			return nil, rpcError(err)
		}
		result, rpcErr := methods["threads.get"](ctx, rawID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		detail, ok := result.(threadDetails)
		if !ok {
			return nil, &socketapi.Error{Code: "internal", Message: "invalid detail"}
		}
		page, err := makeMobileTurnPage(detail, p.BeforeTurnID, p.Limit)
		return page, rpcError(err)
	}
	for name, method := range c.remoteMutationMethods(ui, methods) {
		remoteMethods[name] = method
	}
	return remoteMethods
}

func addChangeMethod(methods socketapi.Methods, instance string, snapshot func() (uint64, <-chan struct{})) {
	methods["ui.waitChanges"] = handle(func(ctx context.Context, p struct {
		Generation *uint64 `json:"generation"`
	}) (any, error) {
		current, signal := snapshot()
		if p.Generation != nil && current == *p.Generation {
			select {
			case <-signal:
			case <-time.After(25 * time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			current, _ = snapshot()
		}
		return map[string]any{"generation": current, "daemonInstanceId": instance}, nil
	})
}

func addNotificationMethods(ctx context.Context, named socketapi.Methods, ui *app.UI, notify func()) {
	named["ui.notify"] = handle(func(_ context.Context, _ struct{}) (any, error) {
		notify()
		return struct{}{}, nil
	})
	named["ui.notifySubagentQueue"] = handle(func(_ context.Context, id string) (any, error) {
		if !domain.ValidID(id) {
			return nil, domain.Invalid("Invalid parent session ID")
		}
		if ctx.Err() != nil {
			return nil, domain.ErrConflict
		}
		// CLI completions use this local notification for both ordinary
		// follow-ups and subsession results. Only drain idle sessions.
		ui.DrainQueue(id)
		notify()
		return struct{}{}, nil
	})
}

type executionInfo struct {
	ExecutionOwner      string `json:"executionOwner,omitempty"`
	CanStop             *bool  `json:"canStop,omitempty"`
	CanAnswerPermission *bool  `json:"canAnswerPermission,omitempty"`
	CanSteerQueued      *bool  `json:"canSteerQueued,omitempty"`
}

func executionFor(t domain.Thread, active map[string]string, hasUI, daemon bool) executionInfo {
	if !hasUI {
		return executionInfo{}
	}
	owned := t.Running() && !t.ReadOnly && len(t.Turns) != 0 && active[t.ID] == t.Turns[len(t.Turns)-1].ID
	canSteer := t.Running() && !t.ReadOnly && len(t.Turns) != 0 && (owned || t.Provider == "codex")
	if !daemon {
		return executionInfo{CanSteerQueued: &canSteer}
	}
	owner := "none"
	canStop, canAnswer := false, false
	if t.Running() && !t.ReadOnly && len(t.Turns) != 0 {
		if owned {
			owner, canStop = "daemon", true
		} else {
			owner = "cli"
		}
		canAnswer = t.Status == "waiting_permission" && (owner == "daemon" || domain.ValidProvider(t.Provider))
	}
	return executionInfo{ExecutionOwner: owner, CanStop: &canStop, CanAnswerPermission: &canAnswer, CanSteerQueued: &canSteer}
}

type threadDetails struct {
	hiddenRewind      bool
	FinishedTurnCount *int `json:"finishedTurnCount,omitempty"`
	domain.Thread
	executionInfo
	DraftGeneration uint64             `json:"draftGeneration,omitempty"`
	Project         *domain.ProjectRef `json:"project"`
	ThinkingSince   string             `json:"thinkingSince,omitempty"`
}

func (info *executionInfo) restrictRemote(tx *state.Tx, thread domain.Thread, deviceID string) {
	if info.CanStop != nil && *info.CanStop {
		*info.CanStop = tx.ValidateRemoteAccess(thread, deviceID, domain.RemoteExecute) == nil
	}
	if info.CanAnswerPermission != nil && *info.CanAnswerPermission {
		*info.CanAnswerPermission = tx.ValidateRemoteAccess(thread, deviceID, domain.RemoteFull) == nil
	}
}

func runningTurn(thread domain.Thread) *domain.Turn {
	if thread.Status != "running" || len(thread.Turns) == 0 {
		return nil
	}
	return &thread.Turns[len(thread.Turns)-1]
}

var critConnectionPattern = regexp.MustCompile(`Connected to crit daemon at (https?://(127\.0\.0\.1|localhost):[0-9]+)`)

func runningToolSummary(turn *domain.Turn) ([]domain.Event, string) {
	var tools []domain.Event
	for _, event := range turn.Events {
		if !domain.IsRunningTool(event) {
			continue
		}
		startedAt, _ := event["startedAt"].(string)
		if !domain.ValidTime(startedAt) {
			startedAt = turn.SentAt
		}
		tool := domain.Event{"type": "tool", "name": event["name"], "status": event["status"], "startedAt": startedAt}
		switch input := event["input"].(type) {
		case string:
			tool["input"] = input
		case map[string]any:
			fields := map[string]any{}
			for _, key := range []string{"command", "cmd", "CommandLine", "path", "Path", "file_path", "image_path", "displayName", "pattern", "Pattern", "query", "Query", "url"} {
				if value, ok := input[key].(string); ok {
					fields[key] = value
				}
			}
			tool["input"] = fields
		}
		tools = append(tools, tool)
	}
	if len(tools) > 0 {
		for i := len(turn.Events) - 1; i >= 0; i-- {
			if output, ok := turn.Events[i]["output"].(string); ok {
				if match := critConnectionPattern.FindStringSubmatch(output); match != nil {
					return tools, match[1]
				}
			}
		}
	}
	return tools, ""
}

type mutationResult struct {
	ID              string `json:"id"`
	DraftGeneration uint64 `json:"draftGeneration,omitempty"`
	TurnID          string `json:"turnId,omitempty"`
}

type threadParams struct {
	ID              string `json:"id"`
	DraftGeneration uint64 `json:"draftGeneration,omitempty"`
	TurnID          string `json:"turnId,omitempty"`
	PermissionMode  string `json:"permissionMode,omitempty"`
	RequestID       string `json:"requestId,omitempty"`
	OptionID        string `json:"optionId,omitempty"`
	Title           string `json:"title,omitempty"`
}

var errQuotaUnavailable = errors.New("could not get usage from ai-quota")

func rpcError(err error) *socketapi.Error {
	if err == nil {
		return nil
	}
	var workerError *socketapi.Error
	if errors.As(err, &workerError) {
		return workerError
	}
	code := "internal"
	switch {
	case errors.Is(err, state.ErrCursorExpired):
		code = "cursor_expired"
	case errors.Is(err, state.ErrRemoteForbidden):
		code = "forbidden"
	case errors.Is(err, domain.ErrInvalid):
		code = "invalid_params"
	case errors.Is(err, domain.ErrConflict):
		code = "conflict"
	case errors.Is(err, domain.ErrReadOnly):
		code = "read_only"
	case errors.Is(err, domain.ErrNotFound):
		code = "not_found"
	case errors.Is(err, app.ErrCapacity):
		code = "capacity"
	case errors.Is(err, app.ErrUnavailable), errors.Is(err, errQuotaUnavailable):
		code = "unavailable"
	case errors.Is(err, app.ErrQuotaExhausted):
		code = "quota_exhausted"
	case errors.Is(err, domain.ErrStorage):
		code = "internal"
	}
	return &socketapi.Error{Code: code, Message: err.Error()}
}

func handle[T any](op func(context.Context, T) (any, error)) socketapi.Handler {
	return func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
		var params T
		if len(raw) != 0 && string(raw) != "null" {
			decoder := json.NewDecoder(strings.NewReader(string(raw)))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&params); err != nil {
				return nil, &socketapi.Error{Code: "invalid_params", Message: "Invalid params fields"}
			}
		}
		result, err := op(ctx, params)
		return result, rpcError(err)
	}
}

func (c *commandLine) namedMethods(ui *app.UI, warn func(error)) socketapi.Methods {
	methods := c.readMethods(ui, warn)
	watcher := state.NewWatcher(c.store)
	methods["events.watch"] = handle(func(ctx context.Context, q state.WatchQuery) (any, error) {
		return watcher.Watch(ctx, q)
	})
	return methods
}

func (c *commandLine) readMethods(ui *app.UI, warn func(error)) socketapi.Methods {
	return c.desktopReadMethods(ui, warn, false)
}

func (c *commandLine) desktopReadMethods(ui *app.UI, warn func(error), desktop bool) socketapi.Methods {
	read := func(op func(*state.Tx) error) error {
		return c.store.Read(func(tx *state.Tx) error {
			err := op(tx)
			for _, diagnostic := range tx.Diagnostics {
				warn(diagnostic)
			}
			return err
		})
	}
	return socketapi.Methods{
		"providers.diagnostics": handle(func(ctx context.Context, _ struct{}) (any, error) {
			report := provider.Diagnostics(ctx)
			if c.daemonMode {
				report.Source = "daemon"
			} else {
				report.Source = "local"
			}
			return report, nil
		}),
		"app.status": handle(func(ctx context.Context, _ struct{}) (any, error) {
			report, err := c.collectStatus(false)
			report.DeviceScope = string(remote.CallerScope(ctx))
			return report, err
		}),
		"threads.list": handle(func(ctx context.Context, _ struct{}) (any, error) {
			type summary struct {
				listItem
				executionInfo
				ArchivedAt        json.RawMessage `json:"archivedAt,omitempty"`
				CurrentTurnID     string          `json:"currentTurnId,omitempty"`
				ThinkingSince     string          `json:"thinkingSince,omitempty"`
				RunningTools      []domain.Event  `json:"runningTools,omitempty"`
				CritConnection    string          `json:"critConnection,omitempty"`
				DraftGeneration   uint64          `json:"draftGeneration"`
				HasDraft          bool            `json:"hasDraft"`
				FinishedTurnCount int             `json:"finishedTurnCount"`
			}
			items := []summary{}
			active := map[string]string{}
			if ui != nil {
				active = ui.ActiveTurns()
			}
			err := read(func(tx *state.Tx) error {
				projects, err := tx.Projects()
				if err != nil {
					return err
				}
				threads, err := tx.List(projects)
				if err != nil {
					return err
				}
				var labels map[string]ownerLabel
				if desktop && remote.CallerID(ctx) == "" {
					targets, _ := remote.DisplayTargets(c.store.Root())
					for i, t := range targets {
						targets[i].Name = targetDisplayName(c.store, t)
					}
					labels = ownerLabels(c.store.MachineID(), threads, targets)
					config, _ := readRemoteConfig(c.store.Root())
					labels[c.store.MachineID()] = ownerLabel{Name: config.MachineName}
				}
				matcher := state.NewProjectMatcher(projects)
				for _, t := range threads {
					if deviceID := remote.CallerID(ctx); deviceID != "" {
						tx.RestrictRemoteRewind(&t, deviceID, remote.CallerScope(ctx))
					}
					item := listItem{ID: t.ID, ShortID: t.ShortID, Status: t.Status, Provider: t.Provider, Title: t.Title, Cwd: t.Cwd, UpdatedAt: t.UpdatedAt,
						ErrorKind: t.ErrorKind, Error: t.Error, ErrorResetAt: t.ErrorResetAt,
						OwnerMachineID: t.OwnerMachineID, ReadOnly: t.ReadOnly, ArchiveExpired: t.ArchiveExpired, Project: matcher.Find(t.Cwd),
						Ref: t.Ref, ParentHandoff: t.ParentHandoff, ChildHandoffs: t.ChildHandoffs,
						RewindTurnID: t.RewindTurnID, ForkFrom: t.ForkFrom, ForkTurnID: t.ForkTurnID, HandoffFrom: t.HandoffFrom, HandoffTo: t.HandoffTo, SubagentFrom: t.SubagentFrom, SubagentTo: t.SubagentTo, QueuedCount: len(t.QueuedMessages),
						CrashRecovery: t.CrashRecovery}
					item.ownerLabel = ownerLabel{Name: labels[t.OwnerMachineID].Name, Prefix: t.OwnerPrefix}
					entry := summary{listItem: item, executionInfo: executionFor(t, active, ui != nil, c.daemonMode), ArchivedAt: t.ArchivedAt}
					if deviceID := remote.CallerID(ctx); deviceID != "" {
						entry.restrictRemote(tx, t, deviceID)
					}
					entry.FinishedTurnCount = len(t.Turns)
					if len(t.Turns) > 0 {
						last := &t.Turns[len(t.Turns)-1]
						entry.LastTurnStatus = &last.Status
						if last.Status == "running" {
							entry.FinishedTurnCount--
						}
					}
					entry.DraftGeneration = t.DraftGeneration
					entry.HasDraft = !t.ReadOnly && t.Draft != nil && (strings.TrimSpace(t.Draft.Prompt) != "" || len(t.Draft.Attachments) > 0)
					if t.Running() && len(t.Turns) > 0 {
						entry.CurrentTurnID = t.Turns[len(t.Turns)-1].ID
					}
					if turn := runningTurn(t); turn != nil {
						entry.ThinkingSince = turn.ThinkingSince
						entry.RunningTools, entry.CritConnection = runningToolSummary(turn)
					}
					items = append(items, entry)
				}
				return nil
			})
			return items, err
		}),
		"threads.get": handle(func(ctx context.Context, p struct {
			ID        string `json:"id"`
			TurnLimit uint   `json:"turnLimit,omitempty"`
		}) (any, error) {
			if !domain.ValidThreadRef(p.ID) {
				return nil, domain.Invalid("Invalid session ID")
			}
			var detail threadDetails
			var projects []domain.Project
			var err error
			if ui != nil {
				detail.Thread, detail.DraftGeneration, projects, err = ui.ReadThread(p.ID)
				if err != nil {
					return nil, err
				}
			} else {
				err = read(func(tx *state.Tx) error {
					resolvedID, resolveErr := tx.ResolveThreadID(p.ID)
					if resolveErr != nil {
						return resolveErr
					}
					projects, err = tx.Projects()
					if err != nil {
						return err
					}
					detail.Thread, err = tx.Get(resolvedID, projects)
					detail.DraftGeneration = detail.Thread.DraftGeneration
					return err
				})
			}
			if deviceID := remote.CallerID(ctx); deviceID != "" && detail.RewindTurnID != "" {
				if err := read(func(tx *state.Tx) error {
					detail.hiddenRewind = tx.RestrictRemoteRewind(&detail.Thread, deviceID, remote.CallerScope(ctx))
					detail.DraftGeneration = detail.Thread.DraftGeneration
					return nil
				}); err != nil {
					return nil, err
				}
			}
			active := map[string]string{}
			if ui != nil {
				active = ui.ActiveTurns()
			}
			detail.executionInfo = executionFor(detail.Thread, active, ui != nil, c.daemonMode)
			detail.Project = state.NewProjectMatcher(projects).Find(detail.Cwd)
			if turn := runningTurn(detail.Thread); turn != nil {
				detail.ThinkingSince = turn.ThinkingSince
			}
			if p.TurnLimit > 0 && p.TurnLimit < uint(len(detail.Turns)) {
				finished := len(detail.Turns)
				if detail.Turns[finished-1].Status == "running" {
					finished--
				}
				detail.FinishedTurnCount = &finished
				detail.Turns = detail.Turns[len(detail.Turns)-int(p.TurnLimit):]
			}
			return detail, err
		}),
		"projects.list": handle(func(ctx context.Context, _ struct{}) (any, error) {
			projects, err := c.store.Projects()
			if err != nil || remote.CallerID(ctx) == "" {
				return projects, err
			}
			type projectWithBranch struct {
				domain.Project
				Branch string `json:"branch,omitempty"`
			}
			result := make([]projectWithBranch, 0, len(projects))
			for _, project := range projects {
				branch, _ := exec.CommandContext(ctx, "git", "-C", project.Cwd, "symbolic-ref", "--quiet", "--short", "HEAD").Output()
				result = append(result, projectWithBranch{project, strings.TrimSpace(string(branch))})
			}
			return result, nil
		}),
		"skills.list": handle(func(_ context.Context, p struct {
			Provider       string   `json:"provider"`
			Cwd            string   `json:"cwd"`
			AdditionalDirs []string `json:"additionalDirs,omitempty"`
		}) (any, error) {
			if p.Provider != "" && !domain.ValidProvider(p.Provider) {
				return nil, domain.Invalid("Invalid provider")
			}
			return app.ListSkills(p.Provider, p.Cwd, p.AdditionalDirs), nil
		}),
	}
}

type handoffParams struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
	Fast     bool   `json:"fast"`
	NoMemo   bool   `json:"noMemo"`
	Turns    int    `json:"turns"`
	NewChild bool   `json:"newChild"`
	Cancel   bool   `json:"cancel"`
	Prompt   string `json:"prompt"`
}

type draftParams struct {
	ExpectedDraftGeneration *uint64      `json:"expectedDraftGeneration,omitempty"`
	PreserveAttachments     bool         `json:"preserveAttachments,omitempty"`
	ID                      string       `json:"id"`
	ProjectID               string       `json:"projectId"`
	PermissionMode          string       `json:"permissionMode,omitempty"`
	Cwd                     string       `json:"cwd"`
	Draft                   *socketDraft `json:"draft"`
}

type socketDraft struct {
	Attachments []domain.Attachment `json:"attachments,omitempty"`
	Provider    string              `json:"provider"`
	Prompt      string              `json:"prompt"`
	Model       json.RawMessage     `json:"model"`
	Effort      json.RawMessage     `json:"effort"`
	Fast        *bool               `json:"fast"`
}

func (c *commandLine) draftMethod(ui *app.UI, existing bool, remoteOnly ...bool) socketapi.Handler {
	return handle(func(ctx context.Context, p draftParams) (any, error) {
		if p.Draft == nil || !domain.ValidProvider(p.Draft.Provider) || (existing && !domain.ValidID(p.ID)) || (!existing && p.ID != "") {
			return nil, domain.Invalid("Invalid draft")
		}
		if p.PreserveAttachments && (!existing || p.ExpectedDraftGeneration == nil) {
			return nil, domain.Invalid("An existing session and draft generation are required to keep attachments")
		}
		if !domain.ValidModelJSON(p.Draft.Model) || !domain.ValidEffortJSON(p.Draft.Effort) {
			return nil, domain.Invalid("Invalid model or effort")
		}
		baseInput := state.DraftInput{ID: p.ID, Cwd: p.Cwd, Fast: p.Draft.Fast, PermissionMode: p.PermissionMode,
			Draft: domain.Draft{Provider: p.Draft.Provider, Prompt: p.Draft.Prompt, Attachments: p.Draft.Attachments, Model: domain.StringValue(p.Draft.Model), Effort: p.Draft.Effort}}
		if existing && baseInput.Fast == nil {
			fast := false
			baseInput.Fast = &fast
		}
		var result mutationResult
		var forgetIdle bool
		err := c.store.Update(func(tx *state.Tx) error {
			input := baseInput
			isRemote := len(remoteOnly) > 0 && remoteOnly[0]
			deviceID := remote.CallerID(ctx)
			if isRemote && deviceID == "" {
				return state.ErrRemoteForbidden
			}
			var prevProvider string
			if existing {
				if prev, getErr := tx.Get(p.ID, nil); getErr == nil {
					if isRemote {
						if prev.RewindTurnID != "" {
							return state.ErrRemoteForbidden
						}
						if err := tx.ValidateRemoteAccess(prev, deviceID, domain.RemoteExecute); err != nil {
							return err
						}
					}
					prevProvider = prev.Provider
					if p.PreserveAttachments && prev.Draft != nil && len(prev.Draft.Attachments) > 0 {
						merged := make([]domain.Attachment, 0, len(prev.Draft.Attachments)+len(input.Draft.Attachments))
						merged = append(merged, prev.Draft.Attachments...)
						merged = append(merged, input.Draft.Attachments...)
						input.Draft.Attachments = merged
					}
				} else if isRemote || p.PreserveAttachments {
					return getErr
				}
			}
			if existing && p.ExpectedDraftGeneration != nil {
				current, err := tx.DraftGeneration(p.ID)
				if err != nil {
					return err
				}
				if current != *p.ExpectedDraftGeneration {
					return domain.ErrConflict
				}
			}
			if p.ProjectID != "" {
				if existing {
					return domain.Invalid("A project cannot be specified for an existing session")
				}
				listProjects := tx.Projects
				if isRemote {
					listProjects = tx.RemoteProjects
				}
				projects, err := listProjects()
				if err != nil {
					return err
				}
				if isRemote {
					found := false
					for _, project := range projects {
						if project.ID == p.ProjectID {
							found = true
							break
						}
					}
					if !found {
						return domain.NotFound("Project not found")
					}
				}
				project, err := state.ResolveProject(projects, p.ProjectID)
				if err != nil {
					return err
				}
				input.Cwd, input.RepoKey = project.Cwd, project.RepoKey
				if project.AdditionalDirs != nil {
					input.AdditionalDirs = *project.AdditionalDirs
				}
			}
			if isRemote && !existing {
				if input.Cwd == "" {
					return state.ErrRemoteForbidden
				}
				if err := tx.ValidateRemoteAccess(domain.Thread{Cwd: input.Cwd, AdditionalDirs: input.AdditionalDirs}, deviceID, domain.RemoteExecute); err != nil {
					return err
				}
			}
			t, generation, err := tx.SaveUIDraft(input, time.Now())
			if err == nil && existing && prevProvider != "" && prevProvider != t.Provider {
				forgetIdle = true
			}
			result = mutationResult{ID: t.ID, DraftGeneration: generation}
			return err
		})
		if err == nil && forgetIdle && ui != nil {
			ui.ForgetIdle(p.ID)
		}
		return result, err
	})
}

func (c *commandLine) uiMethods(ui *app.UI, warn func(error)) socketapi.Methods {
	methods := c.desktopReadMethods(ui, warn, true)
	suggestions := &suggestionCache{entries: make(map[string]*suggestionEntry)}
	methods["threads.suggestNext"] = handle(func(ctx context.Context, p struct{ ID, TurnID string }) (any, error) {
		if !domain.ValidID(p.ID) || !domain.ValidID(p.TurnID) {
			return nil, domain.Invalid("Invalid session or turn ID")
		}
		text, err := suggestions.suggest(ctx, c.store, p.ID, p.TurnID)
		return map[string]string{"text": text}, err
	})
	methods["threads.previewFile"] = c.mobileFilePreviewMethod()
	judgeStatus := handle(func(_ context.Context, _ struct{}) (any, error) {
		settings, err := readJudgeSettings(c.store)
		if err != nil {
			return nil, errors.New("Could not read judge status")
		}
		available := settings.Settings.Enabled &&
			settings.Settings.Preset == "session" &&
			state.JudgeSessionProviderSupported(settings.Settings.Provider) &&
			!domain.ProviderDisabled(settings.Settings.Provider)
		return struct {
			Enabled   bool `json:"enabled"`
			Available bool `json:"available"`
		}{settings.Settings.Enabled, available}, nil
	})
	methods["judgeStatus.get"] = func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
		var params map[string]json.RawMessage
		if err := json.Unmarshal(raw, &params); err != nil || params == nil || len(params) != 0 {
			return nil, &socketapi.Error{Code: "invalid_params", Message: "Invalid params fields"}
		}
		return judgeStatus(ctx, raw)
	}
	methods["threads.approvalRecovery"] = handle(func(_ context.Context, p struct {
		ID string `json:"id"`
	}) (any, error) {
		var result state.ApprovalRecovery
		err := c.store.Read(func(tx *state.Tx) error { var err error; result, err = tx.ApprovalRecoveryForThread(p.ID); return err })
		return result, err
	})
	methods["threads.resolveApprovalOutcome"] = handle(func(_ context.Context, p struct {
		ID         string `json:"id"`
		RunID      string `json:"runId"`
		RequestID  string `json:"requestId"`
		Generation uint64 `json:"generation"`
	}) (any, error) {
		err := c.store.Update(func(tx *state.Tx) error {
			return tx.ResolveApprovalOutcome(p.ID, p.RunID, p.RequestID, p.Generation, time.Now())
		})
		return struct {
			OK bool `json:"ok"`
		}{err == nil}, err
	})
	methods["threads.createDraft"] = c.draftMethod(ui, false, false)
	methods["threads.saveDraft"] = c.draftMethod(ui, true, false)
	methods["threads.rewind"] = handle(func(_ context.Context, p struct {
		ID         string  `json:"id"`
		TurnID     string  `json:"turnId"`
		LastTurnID string  `json:"lastTurnId"`
		Expected   *uint64 `json:"expectedDraftGeneration"`
	}) (any, error) {
		if !domain.ValidID(p.ID) || !domain.ValidID(p.TurnID) || !domain.ValidID(p.LastTurnID) || p.Expected == nil {
			return nil, domain.Invalid("Invalid rewind target or draft generation")
		}
		result := mutationResult{ID: p.ID}
		err := c.store.Update(func(tx *state.Tx) error {
			var err error
			result.DraftGeneration, err = tx.Rewind(p.ID, p.TurnID, p.LastTurnID, *p.Expected, time.Now())
			return err
		})
		if err == nil && ui != nil {
			ui.ForgetIdle(p.ID)
		}
		return result, err
	})
	methods["threads.undoRewind"] = handle(func(_ context.Context, p struct {
		ID       string `json:"id"`
		Expected uint64 `json:"expectedDraftGeneration"`
	}) (any, error) {
		if !domain.ValidID(p.ID) || p.Expected == 0 {
			return nil, domain.Invalid("Invalid session or draft generation")
		}
		result := mutationResult{ID: p.ID}
		err := c.store.Update(func(tx *state.Tx) error {
			var err error
			result.DraftGeneration, err = tx.UndoRewind(p.ID, p.Expected, time.Now())
			return err
		})
		return result, err
	})
	methods["threads.fork"] = handle(func(_ context.Context, p struct {
		ID     string `json:"id"`
		TurnID string `json:"turnId"`
	}) (any, error) {
		var result mutationResult
		err := c.store.Update(func(tx *state.Tx) error {
			child, generation, err := tx.Fork(p.ID, p.TurnID, time.Now())
			result = mutationResult{ID: child.ID, DraftGeneration: generation}
			return err
		})
		return result, err
	})
	methods["threads.send"] = handle(func(_ context.Context, p threadParams) (any, error) {
		turn, err := ui.Send(p.ID, p.DraftGeneration)
		return mutationResult{ID: p.ID, TurnID: turn}, err
	})
	methods["threads.retryComputerUse"] = handle(func(_ context.Context, p struct {
		ID     string `json:"id"`
		TurnID string `json:"turnId"`
	}) (any, error) {
		if !domain.ValidID(p.ID) || !domain.ValidID(p.TurnID) {
			return nil, domain.Invalid("Invalid session ID or turn ID")
		}
		turn, err := ui.RetryComputerUse(p.ID, p.TurnID)
		return mutationResult{ID: p.ID, TurnID: turn}, err
	})
	methods["threads.resumeInterrupted"] = handle(func(_ context.Context, p struct {
		ID     string `json:"id"`
		TurnID string `json:"turnId"`
	}) (any, error) {
		if !domain.ValidID(p.ID) || !domain.ValidID(p.TurnID) {
			return nil, domain.Invalid("Invalid session ID or turn ID")
		}
		turn, err := ui.ResumeInterrupted(p.ID, p.TurnID)
		return mutationResult{ID: p.ID, TurnID: turn}, err
	})
	methods["threads.dismissCrashRecovery"] = handle(func(_ context.Context, p struct {
		ID string `json:"id"`
	}) (any, error) {
		if !domain.ValidID(p.ID) {
			return nil, domain.Invalid("Invalid session ID")
		}
		err := ui.DismissCrashRecovery(p.ID)
		return mutationResult{ID: p.ID}, err
	})
	methods["threads.enqueue"] = handle(func(_ context.Context, p struct {
		ID          string              `json:"id"`
		Prompt      string              `json:"prompt"`
		Attachments []domain.Attachment `json:"attachments,omitempty"`
	}) (any, error) {
		if !domain.ValidID(p.ID) {
			return nil, domain.Invalid("Invalid session ID")
		}
		msg, turn, err := ui.Enqueue(p.ID, p.Prompt, p.Attachments)
		if err != nil && msg.ID == "" {
			return nil, err
		}
		// Once persisted, the message must not be resubmitted if auto-start fails.
		result := struct {
			ID         string `json:"id"`
			MessageID  string `json:"messageId"`
			TurnID     string `json:"turnId,omitempty"`
			StartError string `json:"startError,omitempty"`
		}{ID: p.ID, MessageID: msg.ID, TurnID: turn}
		if err != nil {
			result.StartError = err.Error()
		}
		return result, nil
	})
	methods["threads.dequeue"] = handle(func(_ context.Context, p struct {
		ID        string `json:"id"`
		MessageID string `json:"messageId"`
	}) (any, error) {
		if !domain.ValidID(p.ID) {
			return nil, domain.Invalid("Invalid session ID")
		}
		msg, err := ui.Dequeue(p.ID, p.MessageID)
		return struct {
			ID      string               `json:"id"`
			Message domain.QueuedMessage `json:"message"`
		}{ID: p.ID, Message: msg}, err
	})
	methods["threads.sendQueued"] = handle(func(_ context.Context, p threadParams) (any, error) {
		if !domain.ValidID(p.ID) {
			return nil, domain.Invalid("Invalid session ID")
		}
		turn, err := ui.SendQueued(p.ID)
		return mutationResult{ID: p.ID, TurnID: turn}, err
	})
	methods["threads.steerQueued"] = handle(func(ctx context.Context, p struct {
		ID        string `json:"id"`
		MessageID string `json:"messageId,omitempty"`
	}) (any, error) {
		if !domain.ValidID(p.ID) {
			return nil, domain.Invalid("Invalid session ID")
		}
		if p.MessageID != "" && !domain.ValidID(p.MessageID) {
			return nil, domain.Invalid("Invalid queue item ID")
		}
		res, err := ui.SteerQueued(ctx, p.ID, p.MessageID)
		return struct {
			ID     string `json:"id"`
			Mode   string `json:"mode,omitempty"`
			TurnID string `json:"turnId,omitempty"`
		}{ID: p.ID, Mode: res.Mode, TurnID: res.TurnID}, err
	})
	methods["threads.stop"] = handle(func(_ context.Context, p threadParams) (any, error) {
		if p.TurnID != "" {
			return mutationResult{ID: p.ID, TurnID: p.TurnID}, ui.StopTurn(p.ID, p.TurnID)
		}
		return mutationResult{ID: p.ID}, ui.Stop(p.ID)
	})
	// threads.handoff is for the UI. It automatically runs the parent's memo turn only for Codex and Pi.
	// It returns a child draft that the GUI sends automatically with threads.send (docs/go-ui-contract.md).
	methods["threads.handoff"] = handle(func(ctx context.Context, p handoffParams) (any, error) {
		if !domain.ValidID(p.ID) {
			return nil, domain.Invalid("Invalid session ID")
		}
		return ui.Handoff(ctx, app.UIHandoffParams{
			ID: p.ID, Provider: p.Provider, Model: p.Model, Effort: p.Effort,
			Fast: p.Fast, NoMemo: p.NoMemo, Turns: p.Turns,
			NewChild: p.NewChild, Cancel: p.Cancel, Prompt: p.Prompt,
		})
	})
	methods["threads.answerPermission"] = handle(func(ctx context.Context, p threadParams) (any, error) {
		if !domain.ValidID(p.TurnID) || p.RequestID == "" || len(p.RequestID) > 256 || p.OptionID == "" {
			return nil, domain.Invalid("Invalid permission option")
		}
		return mutationResult{ID: p.ID}, ui.AnswerFrom(ctx, p.ID, p.TurnID, p.RequestID, p.OptionID, remote.CallerID(ctx))
	})
	threadMutation := func(name string, forget bool, op func(*state.Tx, threadParams) error) {
		methods[name] = handle(func(_ context.Context, p threadParams) (any, error) {
			err := c.store.Update(func(tx *state.Tx) error { return op(tx, p) })
			if err == nil && forget {
				ui.ForgetIdle(p.ID)
			}
			return mutationResult{ID: p.ID}, err
		})
	}
	methods["threads.setPermissionMode"] = handle(func(_ context.Context, p threadParams) (any, error) {
		var forget bool
		err := c.store.Update(func(tx *state.Tx) error {
			prev, err := tx.Get(p.ID, nil)
			if err != nil {
				return err
			}
			if err := tx.SetPermissionMode(p.ID, p.PermissionMode); err != nil {
				return err
			}
			forget = prev.Provider == "agy" && (domain.AgyACPLaunchProfile(prev.PermissionMode) != domain.AgyACPLaunchProfile(p.PermissionMode) ||
				domain.CanCreateRunDraft(prev.PermissionMode) != domain.CanCreateRunDraft(p.PermissionMode))
			return nil
		})
		if err == nil && forget {
			ui.ForgetIdle(p.ID)
		}
		return mutationResult{ID: p.ID}, err
	})
	threadMutation("threads.setTitle", false, func(tx *state.Tx, p threadParams) error {
		return tx.SetTitle(p.ID, p.Title, time.Now())
	})
	methods["threads.archive"] = handle(func(ctx context.Context, p struct {
		ID string `json:"id"`
	}) (any, error) {
		if !domain.ValidID(p.ID) {
			return nil, domain.Invalid("Invalid session ID")
		}
		err := c.store.Update(func(tx *state.Tx) error {
			if deviceID := remote.CallerID(ctx); deviceID != "" {
				t, err := tx.Get(p.ID, nil)
				if err != nil {
					return err
				}
				if t.RewindTurnID != "" {
					return state.ErrRemoteForbidden
				}
				if err = tx.ValidateRemoteAccess(t, deviceID, domain.RemoteExecute); err != nil {
					return err
				}
			}
			return tx.SetArchive(p.ID, true, time.Now())
		})
		if err == nil {
			ui.ForgetIdle(p.ID)
		}
		return mutationResult{ID: p.ID}, err
	})
	threadMutation("threads.unarchive", false, func(tx *state.Tx, p threadParams) error {
		return tx.SetArchive(p.ID, false, time.Now())
	})
	threadMutation("threads.delete", true, func(tx *state.Tx, p threadParams) error {
		return tx.Delete(p.ID, time.Now())
	})
	methods["projects.add"] = handle(func(_ context.Context, p domain.Project) (any, error) {
		if strings.TrimSpace(p.Cwd) == "" {
			return nil, domain.Invalid("cwd is required")
		}
		project, err := c.store.SaveProject("", p)
		return mutationResult{ID: project.ID}, err
	})
	methods["projects.update"] = handle(func(_ context.Context, p domain.Project) (any, error) {
		if !domain.ValidID(p.ID) {
			return nil, domain.Invalid("Invalid project ID")
		}
		project, err := c.store.SaveProject(p.ID, p)
		return mutationResult{ID: project.ID}, err
	})
	methods["projects.remove"] = handle(func(_ context.Context, p threadParams) (any, error) {
		if !domain.ValidID(p.ID) {
			return nil, domain.Invalid("Invalid project ID")
		}
		_, err := c.store.RemoveProject(p.ID)
		return mutationResult{ID: p.ID}, err
	})
	methods["models.list"] = handle(func(ctx context.Context, p struct{ Refresh bool }) (any, error) {
		return ui.Lookup.Models(ctx, p.Refresh)
	})
	methods["opencodeGo.key.get"] = handle(func(_ context.Context, _ struct{}) (any, error) {
		return map[string]any{"configured": opencodeGoKeyConfigured(c.store.Root())}, nil
	})
	methods["opencodeGo.key.set"] = handle(func(_ context.Context, p struct {
		APIKey string `json:"apiKey"`
	}) (any, error) {
		if len(p.APIKey) > 4096 {
			return nil, domain.Invalid("API key is too long")
		}
		if err := setOpencodeGoKey(c.store, p.APIKey); err != nil {
			return nil, err
		}
		return map[string]any{"configured": opencodeGoKeyConfigured(c.store.Root())}, nil
	})
	methods["judgeSettings.get"] = handle(func(_ context.Context, _ struct{}) (any, error) {
		return readJudgeSettings(c.store)
	})
	methods["judgeSettings.set"] = handle(func(_ context.Context, p struct {
		ExpectedRevision *string         `json:"expectedRevision"`
		Settings         json.RawMessage `json:"settings"`
	}) (any, error) {
		return updateJudgeSettings(c.store, p.Settings, nil, p.ExpectedRevision)
	})
	methods["judgeKey.set"] = handle(func(_ context.Context, p struct {
		Key     string `json:"key"`
		BaseURL string `json:"baseURL"`
		Preset  string `json:"preset"`
	}) (any, error) {
		return setJudgeKey(c.store, p.Key, p.BaseURL, p.Preset)
	})
	methods["judgeKey.clear"] = handle(func(_ context.Context, _ struct{}) (any, error) {
		return clearJudgeKey(c.store)
	})
	methods["approvalSettings.get"] = handle(func(_ context.Context, _ struct{}) (any, error) {
		settings, err := app.ReadApprovalSettings(c.store.Root())
		settings.Patterns = settings.UnifiedPatterns()
		return settings, err
	})
	approvalThread := func(id string) (domain.Thread, error) {
		var thread domain.Thread
		if id == "" {
			err := c.store.Read(func(tx *state.Tx) error {
				thread.Turns = []domain.Turn{{Events: tx.RecentApprovalEvents(100)}}
				return nil
			})
			return thread, err
		}
		if !domain.ValidID(id) {
			return thread, domain.Invalid("Invalid session ID")
		}
		err := c.store.Read(func(tx *state.Tx) error { var err error; thread, err = tx.Get(id, nil); return err })
		return thread, err
	}
	methods["autoApproval.history"] = handle(func(_ context.Context, p struct {
		ThreadID string `json:"threadId"`
	}) (any, error) {
		thread, err := approvalThread(p.ThreadID)
		if err != nil {
			return nil, err
		}
		entries, err := app.ReadApprovalHistory(c.store.Root(), thread)
		return map[string]any{"entries": entries}, err
	})
	methods["autoApproval.organize"] = handle(func(ctx context.Context, p struct {
		Provider  string   `json:"provider"`
		Model     string   `json:"model"`
		ProjectID string   `json:"projectID"`
		Patterns  []string `json:"patterns"`
		Existing  []string `json:"existing"`
	}) (any, error) {
		thread, err := approvalThread("")
		if err != nil {
			return nil, err
		}
		entries := app.ApprovalHistory(thread)
		saved, err := readJudgeSettings(c.store)
		if err != nil {
			return nil, err
		}
		settings := saved.Settings
		if p.ProjectID != "" {
			settings, err = settings.Effective(p.ProjectID)
			if err != nil {
				return nil, err
			}
		}
		if settings.Provider != p.Provider || settings.Model != p.Model {
			return nil, domain.Invalid("Review model changed. Reload settings.")
		}
		// The recent list spans projects, so respect exclusions from every scope.
		settings.Exclusions = slices.Clone(saved.Settings.Exclusions)
		for _, override := range saved.Settings.Projects {
			if override.Exclusions != nil {
				settings.Exclusions = append(settings.Exclusions, *override.Exclusions...)
			}
		}
		patterns, err := app.OrganizeApprovals(ctx, settings, entries, p.Patterns, p.Existing)
		if err != nil {
			return nil, domain.Invalid(err.Error())
		}
		return map[string]any{"patterns": patterns}, nil
	})
	methods["autoApproval.matches"] = handle(func(_ context.Context, p struct {
		ThreadID string                     `json:"threadId"`
		Patterns []string                   `json:"patterns"`
		Entries  []app.ApprovalHistoryEntry `json:"entries"`
	}) (any, error) {
		if p.Entries == nil {
			thread, err := approvalThread(p.ThreadID)
			if err != nil {
				return nil, err
			}
			p.Entries = app.ApprovalHistory(thread)
		}
		matched, denied, err := app.MatchApprovalEntries(p.Entries, p.Patterns)
		if err != nil {
			return nil, domain.Invalid(err.Error())
		}
		return map[string]any{"matchedIds": matched, "deniedIds": denied}, nil
	})
	methods["autoApproval.test"] = handle(func(ctx context.Context, p struct {
		Settings  app.ApprovalSettings `json:"settings"`
		Judge     state.JudgeSettings  `json:"judge"`
		ProjectID string               `json:"projectID"`
		Command   string               `json:"command"`
	}) (any, error) {
		return app.PreviewApproval(ctx, c.store, app.GuardRequest{Static: p.Settings, Settings: p.Judge, ProjectID: p.ProjectID, Command: p.Command})
	})
	methods["autoApproval.set"] = handle(func(_ context.Context, p struct {
		ExpectedRevision *string `json:"expectedRevision"`
		approvalSettingsUpdate
		Judge json.RawMessage `json:"judge"`
	}) (any, error) {
		if p.PreviousExactCommands == nil {
			return nil, domain.Invalid("Previous exact-match rules are required")
		}
		return updateJudgeSettings(c.store, p.Judge, &p.approvalSettingsUpdate, p.ExpectedRevision)
	})
	methods["approvalSettings.set"] = handle(func(_ context.Context, p approvalSettingsUpdate) (any, error) {
		return struct{}{}, updateApprovalSettings(c.store, p.replace)
	})
	methods["approvalSettings.addExactCommands"] = handle(func(_ context.Context, p struct {
		Commands []string `json:"commands"`
	}) (any, error) {
		if len(p.Commands) == 0 {
			return nil, domain.Invalid("Specify the commands to add")
		}
		err := updateApprovalSettings(c.store, func(settings *app.ApprovalSettings) error {
			for _, raw := range p.Commands {
				command, ok := app.NormalizeApprovalCommand(raw)
				if !ok {
					return domain.Invalid("Only a single, non-sensitive literal command can be added to the allowlist")
				}
				if settings.Patterns != nil {
					pattern := "shell " + regexp.QuoteMeta(command)
					if !slices.Contains(settings.Patterns, pattern) {
						settings.Patterns = append(settings.Patterns, pattern)
					}
				} else if !slices.Contains(settings.ExactCommands, command) {
					settings.ExactCommands = append(settings.ExactCommands, command)
				}
			}
			return nil
		})
		return struct{}{}, err
	})
	methods["defaultPermissionModes.get"] = handle(func(_ context.Context, _ struct{}) (any, error) {
		modes, err := state.ReadDefaultPermissionModes(c.store.Root())
		if err != nil {
			return nil, err
		}
		return map[string]any{"modes": modes}, nil
	})
	methods["defaultPermissionModes.set"] = handle(func(_ context.Context, p struct {
		Modes map[string]string `json:"modes"`
	}) (any, error) {
		if p.Modes == nil {
			return nil, domain.Invalid("modes is required")
		}
		modes, err := c.store.SaveDefaultPermissionModes(p.Modes)
		if err != nil {
			return nil, err
		}
		return map[string]any{"modes": modes}, nil
	})
	methods["quota.get"] = handle(func(ctx context.Context, p struct {
		Tool string `json:"tool"`
	}) (any, error) {
		rows, err := ui.Lookup.Quota(ctx, p.Tool)
		if err != nil {
			if errors.Is(err, domain.ErrInvalid) {
				return nil, err
			}
			return nil, errQuotaUnavailable
		}
		return map[string]any{"rows": rows}, nil
	})
	return methods
}

// addRemoteProjectMethods is installed only on the daemon UI socket.
func (c *commandLine) addRemoteProjectMethods(methods socketapi.Methods) {
	methods["executionProjects.get"] = handle(func(_ context.Context, _ struct{}) (any, error) {
		return state.RemoteProjectExecution(c.store.Root())
	})
	methods["executionProjects.set"] = handle(func(_ context.Context, p struct {
		ProjectID string `json:"projectId"`
		Allow     *bool  `json:"allow"`
	}) (any, error) {
		if !domain.ValidID(p.ProjectID) || p.Allow == nil {
			return nil, domain.Invalid("Project ID and permission settings are required")
		}
		return struct{}{}, c.store.SetRemoteProjectExecution(p.ProjectID, *p.Allow)
	})
	methods["mobileNotifications.get"] = handle(func(_ context.Context, _ struct{}) (any, error) {
		return readMobileNotificationsConfig(c.store.Root())
	})
	methods["mobileNotifications.set"] = handle(func(_ context.Context, p mobileNotificationsConfig) (any, error) {
		return saveMobileNotificationsConfig(c.store, p)
	})
}
