package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

const (
	draftToolDescription       = "Create a new unsent shiori draft with the current session's settings. Call only when the user explicitly asks to move or copy work to a new shiori session. Write a self-contained initial prompt with the task and the relevant context."
	readSessionToolDescription = "Read a shiori session by short number (e.g. 'a3', '#:a3' or 'm#:a3') or full session ID. Set approvals to true to inspect approval history and suggest full-match RE2 rules for user review. This tool cannot change settings."
	defaultReadSessionTurns    = 10
	maxReadSessionTurns        = 50
	maxReadSessionBytes        = 64 * 1024
)

func draftMCPServer(store *state.Store, threadID, instance string) (*runner.DraftMCPServer, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return &runner.DraftMCPServer{Command: exe, Args: []string{"_draft-mcp", store.Root(), threadID, instance}}, nil
}

type draftMCPRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// SubagentLauncher reports whether an error confirms that the worker failed to start.
type SubagentLauncher func(root string, reservation state.SubagentRecord, generation uint64) (failureConfirmed bool, err error)

// ServeDraftMCP serves shiori's local MCP tools over stdio transport.
func ServeDraftMCP(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	return ServeDraftMCPWithSubagents(ctx, args, in, out, nil)
}

func ServeDraftMCPWithSubagents(ctx context.Context, args []string, in io.Reader, out io.Writer, launch SubagentLauncher) error {
	if len(args) != 3 || !filepath.IsAbs(args[0]) || !domain.ValidID(args[1]) || !domain.ValidID(args[2]) {
		return domain.Invalid("Invalid shiori MCP startup arguments")
	}
	store, err := state.Open(args[0])
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(out)
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var request draftMCPRequest
		response := map[string]any{"jsonrpc": "2.0", "id": nil}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			response["error"] = map[string]any{"code": -32700, "message": "Parse error"}
		} else if request.Version != "2.0" || request.Method == "" {
			response["error"] = map[string]any{"code": -32600, "message": "Invalid request"}
		} else if len(request.ID) == 0 {
			continue
		} else {
			response["id"] = request.ID
			result, rpcErr := draftMCPResult(ctx, request, store, args[1], args[2], launch)
			if rpcErr != nil {
				response["error"] = rpcErr
			} else {
				response["result"] = result
			}
		}
		if err := encoder.Encode(response); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func draftMCPResult(ctx context.Context, request draftMCPRequest, store *state.Store, threadID, instance string, launch SubagentLauncher) (any, *acpError) {
	switch request.Method {
	case "initialize":
		var params struct {
			Version string `json:"protocolVersion"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			return nil, &acpError{Code: -32602, Message: "Invalid initialize params"}
		}
		switch params.Version {
		case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
		default:
			params.Version = "2025-11-25"
		}
		result := map[string]any{
			"protocolVersion": params.Version,
			"capabilities":    map[string]any{"tools": struct{}{}},
			"serverInfo":      map[string]string{"name": "shiori", "version": "1.0.0"},
		}
		if launch != nil {
			result["instructions"] = "When the user asks to start a subsession or delegate work in Shiori, use spawn_subsession when available so the work appears under the current session in the Shiori sidebar. Use the provider's built-in subagents if the user explicitly requests them."
		}
		return result, nil
	case "ping":
		return struct{}{}, nil
	case "tools/list":
		canCreateDraft := false
		canSpawn := false
		if allowed, err := store.LocalThreadCanCreateDraft(threadID); err == nil {
			canCreateDraft = allowed
		}
		if launch != nil {
			canSpawn, _ = store.CanSpawnSubagent(threadID)
		}
		tools := make([]any, 0, 3)
		if canCreateDraft {
			tools = append(tools, map[string]any{
				"name": "create_draft", "description": draftToolDescription,
				"inputSchema": map[string]any{
					"type": "object", "required": []string{"prompt"}, "additionalProperties": false,
					"properties": map[string]any{
						"prompt":       map[string]string{"type": "string"},
						"suggest_next": map[string]string{"type": "boolean", "description": "Override next prompt suggestions for the new session."},
					},
				},
			})
		}
		tools = append(tools, map[string]any{
			"name": "wait_subsessions", "description": "Check subsessions by full session ID or briefly wait for a first turn to finish or need permission. Shiori delivers subsession results asynchronously. Do not poll for completion.",
			"annotations": map[string]bool{"readOnlyHint": true},
			"inputSchema": map[string]any{
				"type": "object", "required": []string{"ids"}, "additionalProperties": false,
				"properties": map[string]any{
					"ids":             map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "minItems": 1, "maxItems": 4},
					"timeout_seconds": map[string]any{"type": "integer", "minimum": 0, "maximum": 30, "default": 20},
				},
			},
		})
		tools = append(tools, map[string]any{
			"name": "read_session", "description": readSessionToolDescription,
			"inputSchema": map[string]any{
				"type": "object", "required": []string{"session"}, "additionalProperties": false,
				"properties": map[string]any{
					"session": map[string]string{
						"type":        "string",
						"description": "Short session number (e.g. a3, #:a3, m#:a3) or full session ID.",
					},
					"approvals": map[string]any{
						"type":        "boolean",
						"description": "Return only approval history for the selected turns, including rule suggestions for manually allowed requests.",
					},
					"turns": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"maximum":     maxReadSessionTurns,
						"description": "Number of most recent turns to return (default 10).",
					},
				},
			},
		})
		if canSpawn {
			tools = append(tools, map[string]any{
				"name": "spawn_subsession", "description": "Delegate work to a subsession under the current session in the Shiori sidebar. Shiori queues results back to this session, so you can continue your work or finish the turn. Provide a self-contained prompt and reuse the request ID if retrying the same delegation in this turn.",
				"inputSchema": map[string]any{
					"type": "object", "required": []string{"prompt", "request_id"}, "additionalProperties": false,
					"properties": map[string]any{
						"prompt": map[string]string{"type": "string"}, "request_id": map[string]string{"type": "string"},
						"provider": map[string]string{"type": "string"}, "model": map[string]string{"type": "string"},
						"effort": map[string]string{"type": "string"}, "title": map[string]string{"type": "string"},
						"suggest_next": map[string]string{"type": "boolean", "description": "Override next prompt suggestions for the new session."},
					},
				},
			})
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var params struct {
			Name      string                     `json:"name"`
			Arguments map[string]json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			return nil, &acpError{Code: -32602, Message: "Invalid tools/call params"}
		}
		switch params.Name {
		case "create_draft":
			return handleCreateDraftMCP(params.Arguments, store, threadID, instance)
		case "read_session":
			return handleReadSessionMCP(params.Arguments, store, threadID, instance)
		case "wait_subsessions":
			return handleWaitSubagentsMCP(ctx, params.Arguments, store, threadID, instance)
		case "spawn_subsession":
			if launch != nil {
				return handleSpawnSubagentMCP(params.Arguments, store, threadID, instance, launch)
			}
		}
		return nil, &acpError{Code: -32602, Message: "Unknown tool: " + params.Name}
	default:
		return nil, &acpError{Code: -32601, Message: "Method not found"}
	}
}

func parseSuggestNext(raw json.RawMessage) (*bool, *acpError) {
	var value *bool
	if raw != nil && (json.Unmarshal(raw, &value) != nil || value == nil) {
		return nil, &acpError{Code: -32602, Message: "suggest_next must be a boolean"}
	}
	return value, nil
}

func handleSpawnSubagentMCP(arguments map[string]json.RawMessage, store *state.Store, threadID, instance string, launch SubagentLauncher) (any, *acpError) {
	suggestNext, rpcErr := parseSuggestNext(arguments["suggest_next"])
	if rpcErr != nil {
		return nil, rpcErr
	}
	request := state.SubagentRequest{SuggestNext: suggestNext}
	fields := map[string]*string{
		"prompt": &request.Prompt, "request_id": &request.RequestID, "provider": &request.Provider,
		"model": &request.Model, "effort": &request.Effort, "title": &request.Title,
	}
	for key, raw := range arguments {
		if key == "suggest_next" {
			continue
		}
		field, ok := fields[key]
		if !ok {
			return nil, &acpError{Code: -32602, Message: "spawn_subsession received an unknown argument: " + key}
		}
		var value *string
		if json.Unmarshal(raw, &value) != nil || value == nil {
			return nil, &acpError{Code: -32602, Message: "spawn_subsession requires a string for " + key}
		}
		*field = *value
	}
	if strings.TrimSpace(request.Prompt) == "" || len(request.Prompt) > 128<<10 || strings.TrimSpace(request.RequestID) == "" {
		return nil, &acpError{Code: -32602, Message: "spawn_subsession requires request_id and a nonempty prompt (at most 128 KiB)"}
	}
	result, err := SpawnSubsession(store, launch, func(tx *state.Tx, reserver runner.Identity) (state.SubagentRecord, uint64, error) {
		return tx.ReserveSubagent(threadID, instance, request, reserver, time.Now())
	})
	if err != nil {
		return draftMCPContent(err.Error(), true), nil
	}
	encoded, _ := json.Marshal(result)
	return draftMCPContent(string(encoded), result.Error != ""), nil
}

type SubsessionStart struct {
	ThreadID string `json:"sessionId"`
	ShortID  string `json:"shortId,omitempty"`
	Status   string `json:"status"`
	Error    string `json:"error,omitempty"`
}

// SpawnSubsession starts the worker only if this invocation acquired a new reservation.
func SpawnSubsession(store *state.Store, launch SubagentLauncher, reserve func(*state.Tx, runner.Identity) (state.SubagentRecord, uint64, error)) (SubsessionStart, error) {
	reserver, err := runner.Identify(os.Getpid())
	if err != nil {
		return SubsessionStart{}, fmt.Errorf("could not identify the shiori process: %w", err)
	}
	var reservation state.SubagentRecord
	var generation uint64
	err = store.Update(func(tx *state.Tx) error {
		var err error
		reservation, generation, err = reserve(tx, reserver)
		return err
	})
	if err != nil {
		return SubsessionStart{}, err
	}
	if generation != 0 {
		childID := reservation.ChildID
		confirmed, launchErr := launch(store.Root(), reservation, generation)
		failure := ""
		if confirmed && launchErr != nil {
			failure = launchErr.Error()
		}
		err = store.Update(func(tx *state.Tx) error {
			var err error
			reservation, err = tx.ResolveSubagent(reservation, failure)
			return err
		})
		socketapi.Notify(store.Root())
		if err != nil {
			return SubsessionStart{}, fmt.Errorf("could not resolve the launch of Shiori subsession %s: %w", childID, err)
		}
	}
	result := SubsessionStart{ThreadID: reservation.ChildID, Status: "starting"}
	_ = store.Read(func(tx *state.Tx) error {
		child, err := tx.Get(reservation.ChildID, nil)
		if err == nil {
			result.ShortID = child.ShortID
			if len(child.Turns) != 0 && child.Turns[0].ID == reservation.FirstTurnID {
				result.Status = child.Turns[0].Status
			}
		}
		return nil
	})
	if reservation.Status == "failed" {
		result.Status, result.Error = "error", reservation.Failure
	}
	return result, nil
}

func handleCreateDraftMCP(arguments map[string]json.RawMessage, store *state.Store, threadID, instance string) (any, *acpError) {
	suggestNext, rpcErr := parseSuggestNext(arguments["suggest_next"])
	if rpcErr != nil {
		return nil, rpcErr
	}
	for key := range arguments {
		if key != "prompt" && key != "suggest_next" {
			return nil, &acpError{Code: -32602, Message: "create_draft received an unknown argument: " + key}
		}
	}
	var prompt string
	if json.Unmarshal(arguments["prompt"], &prompt) != nil ||
		strings.TrimSpace(prompt) == "" || len(prompt) > 128*1024 {
		return nil, &acpError{Code: -32602, Message: "create_draft requires a nonempty prompt (at most 128 KiB)"}
	}
	var draft domain.Thread
	err := store.Update(func(tx *state.Tx) error {
		var err error
		draft, err = tx.SaveRunDraft(threadID, instance, prompt, suggestNext, time.Now())
		return err
	})
	if errors.Is(err, domain.ErrConflict) {
		return draftMCPContent("The source shiori run is no longer active.", true), nil
	}
	if errors.Is(err, domain.ErrReadOnly) {
		return draftMCPContent("The source shiori run is read-only.", true), nil
	}
	if err != nil {
		return draftMCPContent("Could not save the new shiori draft.", true), nil
	}
	socketapi.Notify(store.Root())
	if draft.ShortID != "" {
		return draftMCPContent(fmt.Sprintf("Created shiori draft %s (%s).", draft.ShortID, draft.ID), false), nil
	}
	return draftMCPContent("Created shiori draft "+draft.ID+".", false), nil
}

func handleReadSessionMCP(arguments map[string]json.RawMessage, store *state.Store, threadID, instance string) (any, *acpError) {
	for key := range arguments {
		if key != "session" && key != "turns" && key != "approvals" {
			return nil, &acpError{Code: -32602, Message: "read_session received an unknown argument: " + key}
		}
	}
	var session string
	if raw, ok := arguments["session"]; !ok || json.Unmarshal(raw, &session) != nil || !domain.ValidThreadRef(session) {
		return nil, &acpError{Code: -32602, Message: "read_session requires a valid session number or session ID"}
	}
	var approvals bool
	if raw, ok := arguments["approvals"]; ok {
		if string(raw) == "null" || json.Unmarshal(raw, &approvals) != nil {
			return nil, &acpError{Code: -32602, Message: "approvals must be a boolean"}
		}
	}
	turns := defaultReadSessionTurns
	if raw, ok := arguments["turns"]; ok {
		if err := json.Unmarshal(raw, &turns); err != nil || turns < 1 || turns > maxReadSessionTurns {
			return nil, &acpError{Code: -32602, Message: fmt.Sprintf("turns must be an integer between 1 and %d", maxReadSessionTurns)}
		}
	}
	var target domain.Thread
	var callerErr error
	err := store.Read(func(tx *state.Tx) error {
		if err := tx.ValidateActiveRunInstance(threadID, instance); err != nil {
			callerErr = err
			return err
		}
		resolvedID, err := tx.ResolveThreadID(session)
		if err != nil {
			return err
		}
		target, err = tx.Get(resolvedID, nil)
		return err
	})
	if callerErr != nil {
		if errors.Is(callerErr, domain.ErrReadOnly) {
			return draftMCPContent("The source shiori run is read-only.", true), nil
		}
		if errors.Is(callerErr, domain.ErrConflict) || errors.Is(callerErr, domain.ErrNotFound) {
			return draftMCPContent("The source shiori run is no longer active.", true), nil
		}
		return draftMCPContent("Could not verify the source shiori run.", true), nil
	}
	if errors.Is(err, domain.ErrNotFound) {
		return draftMCPContent("Session not found: "+session, true), nil
	}
	if errors.Is(err, domain.ErrInvalid) {
		return draftMCPContent(err.Error(), true), nil
	}
	if err != nil {
		return draftMCPContent("Could not read the requested shiori session.", true), nil
	}
	if approvals {
		target.Turns = target.Turns[max(0, len(target.Turns)-turns):]
		entries, err := ReadApprovalHistory(store.Root(), target)
		if err != nil {
			return draftMCPContent("Could not load approval rules.", true), nil
		}
		var result strings.Builder
		result.WriteString("Approval history (newest first):\n")
		for i := len(entries) - 1; i >= 0; i-- {
			line, _ := json.Marshal(entries[i])
			if result.Len()+len(line)+1 > maxReadSessionBytes-len("[truncated]") {
				result.WriteString("[truncated]")
				break
			}
			result.Write(line)
			result.WriteByte('\n')
		}
		return draftMCPContent(result.String(), false), nil
	}
	return draftMCPContent(formatSessionForMCP(target, turns, maxReadSessionBytes), false), nil
}

func formatSessionForMCP(thread domain.Thread, maxTurns, maxBytes int) string {
	var header strings.Builder
	if thread.ShortID != "" {
		fmt.Fprintf(&header, "Session: %s (%s)\n", thread.OwnerPrefix+"#:"+thread.ShortID, thread.ID)
	} else {
		fmt.Fprintf(&header, "Session: %s\n", thread.ID)
	}
	fmt.Fprintf(&header, "Title: %s\n", thread.Title)
	fmt.Fprintf(&header, "Provider: %s\n", thread.Provider)
	fmt.Fprintf(&header, "Status: %s\n", thread.Status)
	if thread.Cwd != "" {
		fmt.Fprintf(&header, "Cwd: %s\n", thread.Cwd)
	}
	if thread.UpdatedAt != "" {
		fmt.Fprintf(&header, "UpdatedAt: %s\n", thread.UpdatedAt)
	}

	if len(thread.Turns) == 0 {
		if thread.Draft != nil && domain.HasPrompt(thread.Draft.Prompt, thread.Draft.Attachments) {
			header.WriteString("\nDraft:\n")
			header.WriteString(domain.PromptText(thread.Draft.Prompt, thread.Draft.Attachments))
		} else {
			header.WriteString("\n(no turns yet)")
		}
		return truncateUTF8(header.String(), maxBytes)
	}

	start := len(thread.Turns) - maxTurns
	if start < 0 {
		start = 0
	}
	blocks := make([]string, 0, len(thread.Turns)-start)
	for i := start; i < len(thread.Turns); i++ {
		turn := thread.Turns[i]
		var block strings.Builder
		fmt.Fprintf(&block, "--- Turn %d (%s) ---\n", i+1, turn.Status)
		if prompt := domain.PromptText(turn.Prompt, turn.Attachments); prompt != "" {
			block.WriteString("User:\n")
			block.WriteString(prompt)
			block.WriteString("\n\n")
		}
		if body := strings.TrimSpace(domain.FormatTurnBody(turn)); body != "" {
			block.WriteString("Assistant:\n")
			block.WriteString(body)
		}
		blocks = append(blocks, strings.TrimRight(block.String(), "\n"))
	}

	// Prefer keeping the most recent turns within the byte budget.
	metaReserve := 128
	budget := maxBytes - header.Len() - metaReserve
	if budget < 256 {
		budget = 256
	}
	kept := make([]string, 0, len(blocks))
	used := 0
	for i := len(blocks) - 1; i >= 0; i-- {
		sep := 0
		if len(kept) > 0 {
			sep = 2
		}
		if used+sep+len(blocks[i]) <= budget {
			kept = append(kept, blocks[i])
			used += sep + len(blocks[i])
			continue
		}
		if len(kept) == 0 {
			kept = append(kept, truncateUTF8(blocks[i], budget))
		}
		break
	}
	// Reverse kept back into chronological order.
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}

	omitted := len(thread.Turns) - len(kept)
	if omitted > 0 {
		fmt.Fprintf(&header, "Turns: showing last %d of %d (%d older turns omitted)\n", len(kept), len(thread.Turns), omitted)
	} else {
		fmt.Fprintf(&header, "Turns: %d\n", len(thread.Turns))
	}
	header.WriteByte('\n')
	header.WriteString(strings.Join(kept, "\n\n"))
	return header.String()
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const suffix = "\n[truncated]"
	if maxBytes <= len(suffix) {
		return suffix[:maxBytes]
	}
	limit := maxBytes - len(suffix)
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + suffix
}

func draftMCPContent(text string, isError bool) map[string]any {
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": isError}
}
