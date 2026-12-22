package app

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

func usesApprovalHook(provider string) bool {
	return provider == "claude" || provider == "pi" || provider == "cursor"
}

// Unlike Claude permission requests, pre-tool hooks run even on operations
// the CLI normally performs silently. Preserve unconfigured sessions.
func preToolHooksEnabled(store *state.Store, started state.Started) bool {
	o := newApprovalOwner(store, started)
	if o == nil {
		return true
	}
	defer o.stop()
	rules, ok := o.currentRules(approvalRules{})
	return !ok || len(rules.patterns) != 0 || len(rules.exclusions) != 0 || o.enabled()
}

// The provider invokes the hook outside the core. Keep all policy and pending
// decisions in the owning run. Only a successful RPC is an allow response.
func ServeApprovalHook(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	decision := map[string]string{"behavior": "deny", "message": "Shiori did not approve this request."}
	grok := len(args) == 4 && args[3] == "grok"
	if (grok || len(args) == 3) && domain.ValidID(args[1]) && domain.ValidID(args[2]) {
		path, err := permissionSocketPath(args[0], args[2])
		data, e := io.ReadAll(io.LimitReader(in, 1<<20))
		// Providers include session metadata outside the hook contract. Forward
		// only the tool, its arguments and the fields the run owner checks.
		var request hookInput
		if err == nil && e == nil && len(data) < 1<<20 && json.Unmarshal(data, &request) == nil && request.Input != nil {
			ctx, cancel := context.WithTimeout(ctx, 590*time.Second)
			defer cancel()
			if callRunSocket(ctx, path, "hook.approve", map[string]any{"threadId": args[1], "runId": args[2], "request": request}) == nil {
				decision = map[string]string{"behavior": "allow"}
			}
		}
	}
	if grok {
		return json.NewEncoder(out).Encode(map[string]string{"decision": decision["behavior"], "reason": decision["message"]})
	}
	return json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": decision}})
}

type hookInput struct {
	Truncated bool           `json:"toolInputTruncated"`
	Event     string         `json:"hook_event_name"`
	Name      string         `json:"tool_name"`
	Input     map[string]any `json:"tool_input"`
	Cwd       string         `json:"cwd"`
}

func (h hookInput) matchesProvider(provider string) bool {
	switch provider {
	case "claude":
		return h.Event == "PermissionRequest"
	case "pi":
		return h.Event == "tool_call"
	case "cursor":
		return h.Event == "PreToolUse"
	}
	return false
}

func hookEvent(owner *approvalOwner, h hookInput) domain.Event {
	event := domain.Event{"type": "permission", "options": []any{}, "title": h.Name, "approvalOutcome": "pending"}
	if approvalSecret(h.Name, h.Input) {
		markSecret(event)
		return event
	}
	if h.Truncated {
		event["approvalReason"] = manualToolReason
		return event
	}
	if h.Event == "PreToolUse" && h.Name == "use_tool" {
		// Only inline MCP calls expose the actual tool and all its arguments.
		if len(h.Input) != 2 || object(h.Input["tool_input"]) == nil || !strings.Contains(str(h.Input["tool_name"]), "__") {
			event["approvalReason"] = manualToolReason
			return event
		}
		h.Name, h.Input = str(h.Input["tool_name"]), object(h.Input["tool_input"])
	}
	if h.Event == "PreToolUse" && strings.Contains(h.Name, "__") && !strings.HasPrefix(h.Name, "mcp__") {
		h.Name = "mcp__" + h.Name
	}
	op := toolOperation("tool", "", h.Name, h.Input)
	if strings.HasPrefix(h.Name, "mcp__") {
		server, name, ok := strings.Cut(strings.TrimPrefix(h.Name, "mcp__"), "__")
		if !ok {
			return event
		}
		op = toolOperation("mcp", server, name, h.Input)
	}
	event["title"] = op
	var lines []int
	var allowed bool
	ops := []string{op}
	sameDir := h.Cwd == owner.started.Run.Cwd
	if h.Name == "Bash" || h.Event == "tool_call" && h.Name == "bash" || h.Event == "PreToolUse" && (h.Name == "run_terminal_command" || h.Name == "Shell" || h.Name == "bash") {
		command := str(h.Input["command"])
		shell := parseApprovalShell(command)
		ops = shell.operations()
		if shell.secret() {
			markSecret(event)
			return event
		}
		for k := range h.Input {
			switch k {
			case "command", "description", "timeout":
			case "cwd":
				sameDir = sameDir && h.Event == "PreToolUse" && h.Input[k] == h.Cwd
			case "explanation", "timeout_ms", "block_until_ms":
				sameDir = sameDir && h.Event == "PreToolUse"
			default:
				sameDir = false
			}
		}
		if sameDir {
			event["command"] = command
			event["commandCandidates"] = shell.candidates()
			lines, allowed = owner.staticLines(shell, approvalRules{})
			if !allowed {
				addApprovalContext(event, shell, h.Cwd, str(h.Input["description"]), str(h.Input["explanation"]))
			}
		}
	} else if rules, ok := owner.currentRules(approvalRules{}); ok && sameDir {
		lines, allowed = rules.toolMatch(op)
	}
	if allowed {
		ruleOperations(event, ops, lines)
		event["autoApproved"], event["autoApprovedReason"], event["decision"] = true, "allowed_list", "allow_once"
	} else {
		manualOperations(event, ops)
		owner.explainManual(event)
	}
	return event
}

func startApprovalHooks(ctx context.Context, store *state.Store, started state.Started, job *uiRun) (func(), error) {
	path, err := permissionSocketPath(store.Root(), started.Run.ID)
	if err != nil {
		return nil, err
	}
	var pending sync.Map
	cleanup, err := StartPermissionSocket(ctx, store.Root(), started.Thread.ID, started.Run.TurnID, func(c context.Context, id, option, deviceID string) error {
		v, ok := pending.Load(id)
		if !ok {
			return domain.ErrConflict
		}
		a := permissionAnswer{deviceID: deviceID, id: id, option: option, ctx: c, result: make(chan error, 1)}
		select {
		case v.(chan permissionAnswer) <- a:
		case <-c.Done():
			return c.Err()
		case <-ctx.Done():
			return domain.ErrConflict
		}
		select {
		case err := <-a.result:
			return err
		case <-c.Done():
			return c.Err()
		case <-ctx.Done():
			return domain.ErrConflict
		}
	})
	if err != nil {
		return nil, err
	}
	stop, err := startRunSocket(ctx, path, socketapi.Methods{"hook.approve": func(c context.Context, raw json.RawMessage) (any, *socketapi.Error) {
		denied := &socketapi.Error{Code: "denied", Message: "Permission denied"}
		var req struct {
			ThreadID, RunID string
			Request         hookInput
		}
		if json.Unmarshal(raw, &req) != nil || req.ThreadID != started.Thread.ID || req.RunID != started.Run.ID || !req.Request.matchesProvider(started.Thread.Provider) || !validToolName(req.Request.Name) || req.Request.Input == nil {
			return nil, denied
		}
		// A separate owner keeps concurrent hooks from consuming each other's results.
		owner := newApprovalOwner(store, started)
		if owner == nil {
			return nil, denied
		}
		defer owner.stop()
		event := hookEvent(owner, req.Request)
		id, e := domain.NewID()
		if e != nil {
			return nil, denied
		}
		event["requestId"] = id
		save := func() error {
			item := state.Event{ID: id, Value: event}
			return saveOutput(store, started, job, &eventBuffer{pending: []state.Event{item}}, nil, nil, nil, nil, nil)
		}
		if event["autoApproved"] == true {
			if save() != nil {
				return nil, denied
			}
			return struct{}{}, nil
		}
		tracked := str(event["command"]) != "" || (req.Request.Cwd == started.Run.Cwd && reviewToolOperation(event) != "")
		if tracked {
			waiting, err := owner.begin(c, id, id, event, true)
			if err != nil {
				return nil, denied
			}
			if waiting {
				select {
				case result := <-owner.results:
					sent := false
					approved, err := owner.finish(c, result, func() error { sent = true; return c.Err() })
					if err != nil {
						return nil, denied
					}
					if approved {
						if !sent {
							return nil, denied
						}
						return struct{}{}, nil
					}
					result.explainManual(event)
				case <-c.Done():
					return nil, denied
				}
			}
		}
		allow, e := domain.NewID()
		if e != nil {
			return nil, denied
		}
		deny, e := domain.NewID()
		if e != nil {
			return nil, denied
		}
		event["options"] = []any{map[string]any{"optionId": allow, "kind": "allow_once", "name": "Allow"}, map[string]any{"optionId": deny, "kind": "reject_once", "name": "Deny"}}
		answers := make(chan permissionAnswer)
		pending.Store(id, answers)
		defer pending.Delete(id)
		if save() != nil {
			return nil, denied
		}
		for {
			select {
			case a := <-answers:
				if a.ctx.Err() != nil || a.option != allow && a.option != deny {
					a.result <- domain.ErrConflict
					continue
				}
				if err := a.authorize(store, started, event); err != nil {
					a.result <- err
					continue
				}
				event = maps.Clone(event)
				event["decision"] = a.option
				manualDecision(event, a.option)
				var err error
				if tracked && a.option == allow {
					err = owner.answer(c, id, id, save)
				} else {
					err = save()
				}
				a.result <- err
				if err != nil || a.option != allow {
					return nil, denied
				}
				return struct{}{}, nil
			case <-c.Done():
				event = maps.Clone(event)
				event["decision"] = "cancelled"
				manualDecision(event, "cancelled")
				_ = save()
				return nil, denied
			}
		}
	}})
	if err != nil {
		cleanup()
		return nil, err
	}
	return func() { stop(); cleanup() }, nil
}
