package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

const flushInterval = 15 * time.Second

func startedPrompt(started state.Started) string {
	prompt := domain.PromptText(started.Prompt, started.Attachments)
	if started.ForkContext != "" {
		if prompt == "" {
			prompt = "Review the attached images."
		}
		return started.ForkContext + "## Current instructions\n\n" + prompt
	}
	if len(started.PriorTurns) == 0 {
		return prompt
	}
	limits := handoffBaseLimits
	limits.promptBytes = 8 << 10
	limits.answerBytes = 16 << 10
	history := renderTurnsBody(started.PriorTurns, limits)
	if prompt == "" {
		prompt = "Review the attached images."
	}
	return "## Recent conversation in this session\n\n" + history + "## Current instructions\n\n" + prompt
}

// StartCLI commits the saved draft before a foreground or worker launch.
func StartCLI(store *state.Store, id string, generation uint64, notification ...state.WebhookNotification) (state.Started, error) {
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		return state.Started{}, fmt.Errorf("Could not determine when the calling process started: %w", err)
	}
	var started state.Started
	if err := store.Update(func(tx *state.Tx) error {
		var startErr error
		if len(notification) > 0 {
			started, startErr = tx.StartCLIWithWebhook(id, generation, owner, time.Now(), notification[0])
		} else {
			started, startErr = tx.StartCLI(id, generation, owner, time.Now())
		}
		return startErr
	}); err != nil {
		return state.Started{}, err
	}

	return started, nil
}

func ExecuteCLI(ctx context.Context, store *state.Store, id string, generation uint64, warn func(error)) (domain.Thread, error) {
	started, err := StartCLI(store, id, generation)
	if err != nil {
		return domain.Thread{}, err
	}
	return ExecuteStartedCLI(ctx, store, started, nil, warn)
}

func ExecuteStartedCLI(ctx context.Context, store *state.Store, started state.Started, beforeFinish func(), warn func(error)) (domain.Thread, error) {
	return executeJSONL(ctx, store, started, nil, beforeFinish, warn)
}

func executeJSONL(ctx context.Context, store *state.Store, started state.Started, job *uiRun, beforeFinish func(), warn func(error)) (domain.Thread, error) {
	if beforeFinish == nil {
		beforeFinish = func() {}
	}
	switch started.Thread.Provider {
	case "codex":
		return executeCodexAppServer(ctx, store, started, job, beforeFinish, warn)
	case "agy":
		if job != nil {
			// The UI dispatches agy through executeACP. Reaching this branch indicates a dispatch error.
			return started.Thread, domain.Invalid("Invalid execution path for agy in the UI")
		}
		// Run the same ACP session path as the UI using the CLI alone.
		return ExecuteACPCLI(ctx, store, started, beforeFinish, warn)
	}
	id := started.Thread.ID
	t := started.Thread
	command := runner.Command{
		Provider: t.Provider, Cwd: t.Cwd, AdditionalDirs: t.AdditionalDirs, Model: t.Model,
		Effort: domain.StringValue(t.Effort), SessionID: t.ProviderSessionID,
		Fast: t.Fast != nil && *t.Fast, PermissionMode: t.PermissionMode,
		Prompt: startedPrompt(started),
	}
	cliEnv, cliEnvErr := providerCLIEnv(store.Root())
	command.Env = cliEnv
	if cliEnvErr == nil && usesApprovalHook(t.Provider) && (t.Provider == "claude" || preToolHooksEnabled(store, started)) {
		stop, err := startApprovalHooks(ctx, store, started, job)
		if err != nil {
			cliEnvErr = err
		} else {
			defer stop()
			command.ApprovalHook = &runner.ApprovalHook{StateRoot: store.Root(), ThreadID: id, RunID: started.Run.ID}
		}
	}
	var images [][]byte
	for _, attachment := range started.Attachments {
		if len(attachment.Image) > 0 {
			images = append(images, attachment.Image)
		}
	}
	if command.Prompt == "" && len(images) > 0 {
		command.Prompt = "Review the attached images."
	}
	buffer := newEventBuffer()
	loopGuard := newCommandLoopGuard(0)
	var loopErr error
	var lastError string
	var lastErrorKey string
	var hasTurnError bool
	var cursorRejected, cursorOtherToolResult, cursorText bool
	var pendingSession *string
	var saveErr error
	flush := func(end *state.End) error {
		if len(buffer.pending) == 0 && pendingSession == nil && end == nil {
			return nil
		}
		buffer.sealText()
		if err := saveOutput(store, started, job, buffer, pendingSession, nil, nil, end, &t); err != nil {
			return err
		}
		buffer.clear()
		pendingSession = nil
		return nil
	}

	var commandErr error
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stderr string
	lines := make(chan string, 32)
	if ctx.Err() != nil || cliEnvErr != nil {
		if cliEnvErr != nil {
			commandErr = cliEnvErr
		}
		close(lines)
	} else {
		go func() {
			defer close(lines)
			command.DraftMCP, commandErr = draftMCPServer(store, id, started.Run.ID)
			if commandErr != nil {
				return
			}
			stderr, commandErr = runner.Run(ctx, command, images, func(identity runner.Identity) error {
				return store.Update(func(tx *state.Tx) error { return tx.Attach(id, started.Run.ID, identity) })
			}, func(reader io.Reader) error {
				scanner := bufio.NewScanner(reader)
				scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
				for scanner.Scan() {
					select {
					case lines <- scanner.Text():
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return scanner.Err()
			})
		}()
	}
	parser := provider.NewParser(t.Provider)
	ticker := time.NewTicker(flushInterval)
readOutput:
	for {
		select {
		case <-ticker.C:
			if saveErr == nil {
				saveErr = flush(nil)
				if saveErr != nil {
					cancel()
				}
			}
		case line, ok := <-lines:
			if !ok {
				break readOutput
			}
			if line == "" || saveErr != nil || loopErr != nil {
				continue
			}
			result := parser.Parse(line)
			cursorRejected = cursorRejected || result.CursorRejected
			cursorOtherToolResult = cursorOtherToolResult || result.CursorOtherToolResult
			for _, item := range result.Events {
				if item.Value["type"] == "text" && strings.TrimSpace(fmt.Sprint(item.Value["text"])) != "" {
					cursorText = true
				}
				key := item.Key
				if message, ok := item.Value["message"].(string); ok && item.Value["type"] == "error" {
					if key == "" {
						key = "provider-error"
					}
					lastError = message
					lastErrorKey = key
					hasTurnError = true
				}
				eventID := buffer.add(key, item.Value)
				if loopErr == nil {
					if err := loopGuard.observe(eventID, item.Value); err != nil {
						loopErr = err
					}
				}
			}
			if job != nil {
				job.publish(buffer)
			}
			if loopErr != nil {
				cancel()
			}
			if result.SessionID != nil && domain.ValidSession(t.Provider, result.SessionID) {
				firstSession := t.ProviderSessionID == nil && pendingSession == nil
				pendingSession = result.SessionID
				if firstSession && saveErr == nil {
					saveErr = flush(nil)
					if saveErr != nil {
						cancel()
					} else {
						saved := *result.SessionID
						t.ProviderSessionID = &saved
					}
				}
			}
		}
	}
	ticker.Stop()
	if errors.Is(commandErr, runner.ErrReapUnconfirmed) {
		return t, runner.ErrReapUnconfirmed
	}
	end := state.End{TurnID: started.Run.TurnID, Status: "completed"}
	threadStatus := "idle"
	switch {
	case saveErr != nil:
		classified := provider.ClassifyError(provider.ClassifyInput{
			Provider:    t.Provider,
			EventError:  "Failed to save output",
			InternalErr: true,
		})
		end.Status, threadStatus = "error", "error"
		end.ExitCode = 1
		end.ErrorKind = classified.Kind
		msg := classified.Message
		end.Error = &msg
		buffer.add("", buildErrorEvent(classified))
	case loopErr != nil:
		end.Status, threadStatus = "error", "error"
		end.ExitCode = 1
		end.ErrorKind = domain.ErrorKindProviderError
		msg := loopErr.Error()
		end.Error = &msg
		buffer.add("", buildErrorEvent(domain.RunError{Kind: domain.ErrorKindProviderError, Message: msg}))
	case ctx.Err() != nil:
		end.Status, threadStatus = "stopped", "stopped"
		end.ExitCode = 1
		end.ErrorKind = domain.ErrorKindCanceled
	case t.Provider == "cursor" && cursorRejected && !cursorOtherToolResult && !cursorText && commandErr == nil && !hasTurnError:
		msg := "Grok Build tool permission denied; no tool completed and no answer was produced"
		classified := provider.ClassifyError(provider.ClassifyInput{Provider: t.Provider, ExitCode: 1, EventError: msg})
		end.Status, threadStatus, end.ExitCode = "error", "error", 1
		end.ErrorKind, end.Error = classified.Kind, &msg
		buffer.add("", buildErrorEvent(classified))
	case commandErr != nil || hasTurnError:
		exitCode := provider.ExtractExitCode(commandErr)
		if exitCode == 0 {
			exitCode = 1
		}
		classified := provider.ClassifyError(provider.ClassifyInput{
			Provider:   t.Provider,
			ExitCode:   exitCode,
			EventError: lastError,
			Stderr:     stderr,
			CommandErr: commandErr,
		})
		if classified.Message == "" {
			classified.Message = fmt.Sprintf("%s encountered an error", t.Provider)
		}
		end.Status, threadStatus = "error", "error"
		end.ExitCode = exitCode
		end.ErrorKind = classified.Kind
		end.ResetAt = classified.ResetAt
		msg := classified.Message
		end.Error = &msg
		buffer.add(lastErrorKey, buildErrorEvent(classified))
	}
	buffer.add("", domain.Event{"type": "status", "status": threadStatus})
	beforeFinish()
	if err := flush(&end); err != nil {
		return t, errors.Join(domain.ErrStorage, err)
	}
	return t, nil
}

func buildErrorEvent(e domain.RunError) domain.Event {
	ev := domain.Event{
		"type":    "error",
		"kind":    string(e.Kind),
		"message": e.Message,
	}
	if e.ResetAt != "" {
		ev["resetAt"] = e.ResetAt
	}
	return ev
}

func providerEnv() []string {
	env := []string{}
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "SHIORI_WEBHOOK_SECRET=") {
			env = append(env, variable)
		}
	}
	return env
}

func stderrTail(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) > 2000 {
		runes = runes[len(runes)-2000:]
	}
	return string(runes)
}

type eventBuffer struct {
	pending   []state.Event
	ids       map[string]string
	startedAt map[string]string
	index     map[string]int
	next      int
	lastText  string
	text      strings.Builder
}

func newEventBuffer() *eventBuffer {
	return &eventBuffer{
		ids:       map[string]string{},
		startedAt: map[string]string{},
		index:     map[string]int{},
	}
}

func (b *eventBuffer) add(key string, event domain.Event) string {
	id := ""
	if event["type"] == "tool" && toolInputSecret(event) {
		event = domain.Event{"type": "tool", "name": "Sensitive operation", "status": event["status"], "masked": true}
	}
	if event["type"] == "text" {
		text, _ := event["text"].(string)
		b.text.WriteString(text)
		if b.lastText != "" {
			return b.lastText
		}
	} else {
		b.sealText()
	}
	if key != "" {
		id = b.ids[key]
	}
	if id == "" {
		b.next++
		id = fmt.Sprintf("e%d", b.next)
		if key != "" {
			b.ids[key] = id
		}
	}
	if event["type"] == "tool" {
		if existing, ok := event["startedAt"].(string); ok && existing != "" {
			if _, saved := b.startedAt[id]; !saved {
				b.startedAt[id] = existing
			}
		} else {
			started, ok := b.startedAt[id]
			if !ok {
				started = time.Now().UTC().Format(time.RFC3339)
				b.startedAt[id] = started
			}
			event["startedAt"] = started
		}
	}
	if event["type"] == "text" {
		b.lastText = id
	}
	item := state.Event{ID: id, Value: event}
	if index, ok := b.index[id]; ok {
		b.pending[index] = item
	} else {
		b.index[id] = len(b.pending)
		b.pending = append(b.pending, item)
	}
	return id
}

func (b *eventBuffer) sealText() {
	if b.lastText != "" {
		b.pending[b.index[b.lastText]].Value["text"] = b.text.String()
		b.lastText = ""
		b.text.Reset()
	}
}

func (b *eventBuffer) clear() {
	b.pending = nil
	clear(b.index)
}
