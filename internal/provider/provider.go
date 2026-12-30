package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/statepath"
	"golang.org/x/sys/unix"
)

// GrokBin resolves the unified Grok Build CLI executable path.
func GrokBin() string {
	if value := os.Getenv("SHIORI_GROK_BIN"); value != "" {
		return value
	}
	if _, err := exec.LookPath("grok"); err == nil {
		return "grok"
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, rel := range []string{".grok/bin/grok", ".local/bin/grok"} {
			candidate := filepath.Join(home, rel)
			if IsExecutable(candidate) {
				return candidate
			}
		}
	}
	return "grok"
}

func IsExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && unix.Access(path, unix.X_OK) == nil
}

// ConfiguredPaths reads the Mac settings on demand so a running daemon sees edits.
func ConfiguredPaths() map[string]string {
	paths, _ := readConfiguredPaths()
	return paths
}

func readConfiguredPaths() (map[string]string, error) {
	root, err := statepath.DefaultRoot()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(root, "local", "provider-paths.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths map[string]string
	if err := json.Unmarshal(data, &paths); err != nil {
		return nil, err
	}
	if paths == nil {
		return nil, errors.New("expected an object mapping providers to executable paths")
	}
	var invalid []string
	for name, path := range paths {
		if !filepath.IsAbs(path) {
			delete(paths, name)
			invalid = append(invalid, name)
		}
	}
	if len(invalid) > 0 {
		slices.Sort(invalid)
		return paths, fmt.Errorf("expected absolute executable paths for %s", strings.Join(invalid, ", "))
	}
	return paths, nil
}

var ErrAgyEditor = errors.New("agy points to the Antigravity editor; select the Antigravity CLI in settings or set SHIORI_AGY_BIN")

// Bin selects the executable using the same rules as provider launches.
func Bin(name string) string {
	return resolveBin(name, ConfiguredPaths())
}

func resolveBin(name string, paths map[string]string) string {
	bin := candidateBin(name, paths)
	if name == "agy" && IsAgyEditor(bin) {
		return ""
	}
	return bin
}

// The editor opens CLI arguments as files, even for --version.
func IsAgyEditor(bin string) bool {
	path, err := exec.LookPath(bin)
	if err != nil {
		return false
	}
	target, err := filepath.EvalSymlinks(path)
	return err == nil && strings.HasSuffix(strings.ToLower(target), "/contents/resources/app/bin/antigravity")
}

// AgyCandidate searches absolute PATH entries, retaining the first rejected path for diagnostics.
func AgyCandidate(path string) string {
	var editor string
	for _, dir := range filepath.SplitList(path) {
		bin := filepath.Join(dir, "agy")
		if !filepath.IsAbs(dir) || !IsExecutable(bin) {
			continue
		}
		if !IsAgyEditor(bin) {
			return bin
		}
		if editor == "" {
			editor = bin
		}
	}
	return editor
}

func candidateBin(name string, paths map[string]string) string {
	if bin := paths[name]; bin != "" {
		return bin
	}
	switch name {
	case "cursor":
		return GrokBin()
	case "agy":
		if value := os.Getenv("SHIORI_AGY_BIN"); value != "" {
			return value
		}
		if bin := AgyCandidate("/opt/homebrew/bin:" + os.Getenv("PATH")); bin != "" {
			return bin
		}
		return "agy"
	case "codex":
		return envBin("SHIORI_CODEX_BIN", "codex")
	case "pi":
		return envBin("SHIORI_PI_BIN", "pi")
	case "claude":
		return envBin("SHIORI_CLAUDE_BIN", "claude")
	}
	return ""
}

// Command builds CLI arguments for the CLI providers.
func Command(name, cwd string, dirs []string, model, effort, session *string, fast bool, permissionMode string, images []string) (string, []string, error) {
	if name == "agy" {
		return "", nil, domain.ErrJSONLRunnerNotAGY
	}
	if !domain.CLIProvider(name) {
		return "", nil, fmt.Errorf("unsupported provider %q for the JSONL runner", name)
	}
	if !domain.ValidModel(model) || effort != nil && !domain.ValidEffort(*effort) || !domain.ValidSession(name, session) {
		return "", nil, errors.New("Invalid model, effort, or providerSessionId")
	}
	if permissionMode == "" {
		permissionMode = "inherit"
	}
	if !domain.ValidModeForProvider(name, permissionMode) {
		return "", nil, errors.New("Invalid permission mode")
	}
	mode := domain.EffectivePermissionMode(name, permissionMode)
	switch name {
	case "pi":
		if session == nil {
			return "", nil, errors.New("Missing pi session ID")
		}
		args := []string{"--mode", "json", "-p"}
		if model != nil {
			args = append(args, "--model", *model)
		}
		if effort != nil {
			args = append(args, "--thinking", *effort)
		}
		if len(dirs) != 0 {
			args = append(args, "--append-system-prompt", "Additional workspace directories: "+strings.Join(dirs, ", "))
		}
		if mode == "tools_read_only" {
			args = append(args, "--tools", "read,grep,find,ls")
		}
		args = append(args, "--session-id", *session)
		for _, path := range images {
			args = append(args, "@"+path)
		}
		return Bin("pi"), args, nil

	case "claude":
		args := []string{"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages"}
		if len(images) > 0 {
			args = append(args, "--input-format", "stream-json")
		}
		if model != nil {
			args = append(args, "--model", *model)
		}
		if effort != nil {
			args = append(args, "--effort", *effort)
		}
		switch mode {
		case "claude_plan":
			args = append(args, "--permission-mode", "plan")
		case "claude_accept_edits":
			args = append(args, "--permission-mode", "acceptEdits")
		case "claude_auto":
			args = append(args, "--permission-mode", "auto")
		case "claude_dont_ask":
			args = append(args, "--permission-mode", "dontAsk")
		case "claude_bypass":
			args = append(args, "--permission-mode", "bypassPermissions")
		}
		for _, dir := range dirs {
			args = append(args, "--add-dir", dir)
		}
		if session != nil {
			args = append(args, "--resume", *session)
		}
		return Bin("claude"), args, nil

	case "cursor":
		args := []string{
			"-p",
			"--output-format", "streaming-messages-json",
			"--include-partial-messages",
			"--no-auto-update",
			"--trust",
			"--cwd", cwd,
		}
		if model != nil {
			args = append(args, "--model", *model)
		}
		if effort != nil {
			level := *effort
			if level == "off" {
				level = "none"
			}
			args = append(args, "--reasoning-effort", level)
		}
		switch mode {
		case "cursor_ask":
			args = append(args, "--mode", "ask")
		case "cursor_plan":
			args = append(args, "--permission-mode", "plan")
		case "cursor_sandbox":
			args = append(args, "--always-approve", "--sandbox", "enabled")
		case "cursor_force":
			args = append(args, "--always-approve")
		}
		if session != nil {
			// Unified grok rejects --add-dir with --resume; resumed sessions keep their original directories.
			args = append(args, "--resume", *session)
		} else {
			seenDirs := map[string]bool{cwd: true}
			for _, dir := range dirs {
				if !seenDirs[dir] {
					seenDirs[dir] = true
					args = append(args, "--add-dir", dir)
				}
			}
			for _, path := range images {
				if dir := filepath.Dir(path); dir != "" && dir != "." && !seenDirs[dir] {
					seenDirs[dir] = true
					args = append(args, "--add-dir", dir)
				}
			}
		}
		return Bin("cursor"), args, nil
	}

	args := []string{"exec"}
	if session != nil {
		args = append(args, "resume")
	}
	args = append(args, "--json")
	if model != nil {
		args = append(args, "-m", *model)
	}
	if effort != nil {
		args = append(args, "-c", `model_reasoning_effort="`+*effort+`"`)
	}
	if fast {
		args = append(args, "-c", `service_tier="fast"`)
	}
	args = append(args, "--skip-git-repo-check")
	switch mode {
	case "sandbox_read_only":
		args = append(args, "--sandbox", "read-only", "-c", `approval_policy="never"`)
	case "sandbox_workspace_write":
		args = append(args, "--sandbox", "workspace-write", "-c", `approval_policy="never"`)
	case "sandbox_danger_full_access":
		args = append(args, "--sandbox", "danger-full-access", "-c", `approval_policy="never"`)
	}
	if session != nil {
		args = append(args, *session)
	} else {
		args = append(args, "-C", cwd)
		for _, dir := range dirs {
			args = append(args, "--add-dir", dir)
		}
	}
	args = append(args, "-")
	for _, path := range images {
		args = append(args, "--image="+path)
	}
	return Bin("codex"), args, nil
}

func envBin(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

type ParsedEvent struct {
	Key   string
	Value domain.Event
}

type Result struct {
	Events                []ParsedEvent
	SessionID             *string
	CursorRejected        bool
	CursorOtherToolResult bool
}

type Parser struct {
	provider              string
	lastPiKey             string
	lastAgentMessageID    string
	nextTool              int
	agentText             map[string]string
	reasoningText         map[string]string
	toolNames             map[string]string
	toolInputs            map[string]any
	claudeStreamedText    bool
	claudeStreamedThought bool
	claudeEmittedText     bool
	cursorStreamed        strings.Builder
	cursorStreamedText    bool
	cursorStreamedThought bool
	cursorEmittedText     bool
	cursorMessagesFormat  bool
}

func NewParser(provider string) *Parser {
	return &Parser{provider: provider}
}

func (p *Parser) Parse(line string) Result {
	var value map[string]any
	if json.Unmarshal([]byte(line), &value) != nil || value == nil {
		return Result{Events: raw(line)}
	}
	switch p.provider {
	case "codex":
		return p.parseCodex(value, line)
	case "pi":
		return p.parsePi(value, line)
	case "claude":
		return p.parseClaude(value, line)
	case "cursor":
		return p.parseCursor(value, line)
	}
	return Result{Events: raw(line)}
}

func (p *Parser) parseCodex(value map[string]any, line string) Result {
	switch value["type"] {
	case "thread.started":
		session, ok := value["thread_id"].(string)
		if !ok {
			session, ok = record(value["thread"])["id"].(string)
		}
		if ok {
			return Result{SessionID: &session}
		}
		return Result{Events: raw(line)}
	case "error", "turn.failed":
		message := stringOr(value["message"], stringOr(record(value["error"])["message"], "Codex reported an error"))
		return Result{Events: single("error", "message", message)}
	case "turn.started":
		return Result{}
	case "turn.completed":
		return Result{Events: usageEvents(record(value["usage"]))}
	case "item.started", "item.updated", "item.completed":
		return p.parseCodexItem(value, line)
	default:
		return Result{Events: raw(line)}
	}
}

func (p *Parser) parseCodexItem(value map[string]any, line string) Result {
	item := record(value["item"])
	if item == nil {
		return Result{Events: raw(line)}
	}
	kind := itemType(item)
	switch kind {
	case "agent_message":
		id, _ := item["id"].(string)
		return Result{Events: p.textDelta(&p.agentText, id, "text", firstText(item, "text", "content"))}
	case "reasoning":
		id, _ := item["id"].(string)
		return Result{Events: p.textDelta(&p.reasoningText, id, "thought", firstText(item, "text", "summary", "summary_text", "content"))}
	case "user_message":
		return Result{}
	case "error":
		message := firstText(item, "message", "text")
		if message == "" {
			message = "Codex reported an error"
		}
		return Result{Events: single("error", "message", message)}
	case "command_execution", "file_change", "mcp_tool_call", "web_search", "todo_list", "todo", "image_view", "view_image":
		return Result{Events: p.toolEvent(item, value["type"] == "item.completed")}
	default:
		return Result{Events: raw(line)}
	}
}

func (p *Parser) toolEvent(item map[string]any, completed bool) []ParsedEvent {
	name := stringOr(item["type"], "tool")
	id, ok := item["id"].(string)
	if !ok {
		id = fmt.Sprintf("%s-%d", name, p.nextTool)
		p.nextTool++
	}
	status := "running"
	if flag, ok := item["status"].(string); ok {
		status = flag
	} else if code, ok := item["exit_code"].(float64); ok && code != 0 {
		status = "failed"
	} else if item["exit_code"] != nil || completed {
		status = "completed"
	}
	input := first(item, "command", "arguments", "input")
	paths := map[string]any{}
	for _, key := range []string{"path", "image_path", "file_path", "changes"} {
		if value := item[key]; value != nil {
			paths[key] = value
		}
	}
	if len(paths) > 0 {
		if input != nil {
			paths["input"] = input
		}
		input = paths
	}
	return tool("codex:"+id, name, input, first(item, "aggregated_output", "output", "text"), status)
}

func (p *Parser) textDelta(seen *map[string]string, id, kind, text string) []ParsedEvent {
	if text == "" {
		return nil
	}
	if *seen == nil {
		*seen = map[string]string{}
	}
	prev := (*seen)[id]
	if text == prev {
		return nil
	}
	delta := text
	if prev != "" && strings.HasPrefix(text, prev) {
		delta = text[len(prev):]
		if delta == "" {
			return nil
		}
	}
	if kind == "text" && id != "" {
		if p.lastAgentMessageID != "" && p.lastAgentMessageID != id {
			delta = "\n\n" + delta
		}
		p.lastAgentMessageID = id
	}
	(*seen)[id] = text
	return single(kind, "text", delta)
}

func itemType(item map[string]any) string {
	name := strings.ToLower(stringOr(item["type"], ""))
	switch strings.ReplaceAll(name, "_", "") {
	case "agentmessage":
		return "agent_message"
	case "usermessage":
		return "user_message"
	case "commandexecution":
		return "command_execution"
	case "filechange":
		return "file_change"
	case "mcptoolcall":
		return "mcp_tool_call"
	case "websearch":
		return "web_search"
	case "todolist":
		return "todo_list"
	case "imageview", "viewimage":
		return "image_view"
	default:
		return name
	}
}

func firstText(item map[string]any, keys ...string) string {
	for _, key := range keys {
		if parts := collectText(item[key]); len(parts) != 0 {
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func collectText(value any) []string {
	switch item := value.(type) {
	case string:
		if item != "" {
			return []string{item}
		}
	case []any:
		parts := []string{}
		for _, entry := range item {
			parts = append(parts, collectText(entry)...)
		}
		return parts
	case map[string]any:
		if text, ok := item["text"].(string); ok && text != "" {
			return []string{text}
		}
	}
	return nil
}

func usageEvents(usage map[string]any) []ParsedEvent {
	if usage == nil {
		return nil
	}
	used, ok := firstTokenCount(usage, "total_tokens", "totalTokens")
	if !ok {
		in, inOK := firstTokenCount(usage, "input_tokens", "inputTokens")
		out, outOK := firstTokenCount(usage, "output_tokens", "outputTokens")
		cacheCreate, ccOK := firstTokenCount(usage, "cache_creation_input_tokens", "cacheWriteTokens")
		cacheRead, crOK := firstTokenCount(usage, "cache_read_input_tokens", "cacheReadTokens")
		if !inOK && !outOK && !ccOK && !crOK {
			return nil
		}
		used = in + out + cacheCreate + cacheRead
	}
	return []ParsedEvent{{Value: domain.Event{"type": "usage", "used": used}}}
}

func firstTokenCount(value map[string]any, keys ...string) (int, bool) {
	for _, key := range keys {
		if n, ok := tokenCount(value, key); ok {
			return n, true
		}
	}
	return 0, false
}

func tokenCount(value map[string]any, key string) (int, bool) {
	switch n := value[key].(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		parsed, err := n.Int64()
		return int(parsed), err == nil
	default:
		return 0, false
	}
}

func (p *Parser) piToolKey(value map[string]any) string {
	if id := stringOr(first(value, "toolCallId", "id"), ""); id != "" {
		p.lastPiKey = "pi:" + id
		return p.lastPiKey
	}
	if p.lastPiKey == "" {
		p.lastPiKey = "pi:" + p.nextToolID("tool")
	}
	return p.lastPiKey
}

func piContentText(content any) string {
	if text, ok := content.(string); ok {
		return text
	}
	items, _ := content.([]any)
	parts := make([]string, 0, len(items))
	for _, part := range items {
		if text, ok := part.(string); ok {
			parts = append(parts, text)
		} else if text, ok := record(part)["text"].(string); ok {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func (p *Parser) parsePi(value map[string]any, line string) Result {
	result := Result{}
	if session, ok := first(value, "sessionId", "session_id").(string); ok {
		result.SessionID = &session
	}
	switch value["type"] {
	case "message_update":
		update := record(value["assistantMessageEvent"])
		switch update["type"] {
		case "text_delta":
			if delta, ok := update["delta"].(string); ok && delta != "" {
				result.Events = single("text", "text", delta)
			}
		case "toolcall_start":
			id, ok := update["id"].(string)
			if !ok || id == "" {
				id = p.nextToolID("tool")
			}
			p.lastPiKey = "pi:" + id
			name, input := p.rememberTool(p.lastPiKey, stringOr(update["toolName"], ""), nil)
			result.Events = tool(p.lastPiKey, name, input, nil, "running")
		case "toolcall_end":
			call := record(update["toolCall"])
			id := stringOr(call["id"], stringOr(update["id"], ""))
			if id != "" {
				p.lastPiKey = "pi:" + id
			}
			if p.lastPiKey == "" {
				p.lastPiKey = "pi:" + p.nextToolID("tool")
			}
			name, input := p.rememberTool(p.lastPiKey, stringOr(call["name"], ""), call["arguments"])
			result.Events = tool(p.lastPiKey, name, input, nil, "running")
		}
	case "tool_execution_start":
		key := p.piToolKey(value)
		name, input := p.rememberTool(key, stringOr(value["toolName"], ""), value["args"])
		result.Events = tool(key, name, input, nil, "running")
	case "tool_execution_update":
		key := p.piToolKey(value)
		name, input := p.rememberTool(key, stringOr(value["toolName"], ""), value["args"])
		var output any
		if text := piContentText(record(value["partialResult"])["content"]); text != "" {
			output = text
		}
		result.Events = tool(key, name, input, output, "running")
	case "tool_execution_end":
		key := p.piToolKey(value)
		name, input := p.rememberTool(key, stringOr(value["toolName"], ""), value["args"])
		output := piContentText(record(value["result"])["content"])
		status := "completed"
		if value["isError"] == true {
			status = "failed"
		}
		result.Events = tool(key, name, input, output, status)
	case "message_end":
		message := record(value["message"])
		switch message["role"] {
		case "toolResult":
			key := ""
			if id := stringOr(first(message, "toolCallId", "id"), ""); id != "" {
				key = "pi:" + id
				p.lastPiKey = key
			} else {
				key = p.lastPiKey
			}
			if key == "" {
				result.Events = raw(line)
				break
			}
			name, input := p.rememberTool(key, stringOr(message["toolName"], ""), nil)
			status := "completed"
			if message["isError"] == true {
				status = "failed"
			}
			result.Events = tool(key, name, input, piContentText(message["content"]), status)
		case "assistant":
			if message["stopReason"] == "error" {
				if err, ok := message["errorMessage"].(string); ok {
					result.Events = single("error", "message", err)
				}
			}
		}
	case "session", "agent_start", "turn_start", "message_start", "turn_end", "agent_end", "agent_settled":
	default:
		result.Events = raw(line)
	}
	return result
}

func (p *Parser) rememberTool(key, name string, input any) (string, any) {
	if p.toolNames == nil {
		p.toolNames = map[string]string{}
	}
	if p.toolInputs == nil {
		p.toolInputs = map[string]any{}
	}
	if name != "" {
		p.toolNames[key] = name
	} else if saved := p.toolNames[key]; saved != "" {
		name = saved
	} else {
		name = "tool"
	}
	if input != nil {
		p.toolInputs[key] = input
	} else if saved, ok := p.toolInputs[key]; ok {
		input = saved
	}
	return name, input
}

func (p *Parser) nextToolID(prefix string) string {
	id := fmt.Sprintf("%s-%d", prefix, p.nextTool)
	p.nextTool++
	return id
}

func (p *Parser) parseClaude(value map[string]any, line string) Result {
	result := Result{}
	if session, ok := first(value, "session_id", "sessionId").(string); ok && session != "" {
		result.SessionID = &session
	}
	switch value["type"] {
	case "system":
		return result
	case "stream_event":
		ev := record(value["event"])
		if ev == nil {
			return result
		}
		switch ev["type"] {
		case "message_start":
			p.claudeStreamedText = false
			p.claudeStreamedThought = false
		case "content_block_start":
			block := record(ev["content_block"])
			if block["type"] == "tool_use" {
				id := stringOr(block["id"], "")
				if id == "" {
					id = p.nextToolID("tool")
				}
				key := "claude:" + id
				name, input := p.rememberTool(key, stringOr(block["name"], ""), block["input"])
				result.Events = tool(key, name, input, nil, "running")
			}
		case "content_block_delta":
			delta := record(ev["delta"])
			switch delta["type"] {
			case "text_delta":
				if text, ok := delta["text"].(string); ok && text != "" {
					p.claudeStreamedText = true
					p.claudeEmittedText = true
					result.Events = single("text", "text", text)
				}
			case "thinking_delta":
				if thinking, ok := delta["thinking"].(string); ok && thinking != "" {
					p.claudeStreamedThought = true
					result.Events = single("thought", "text", thinking)
				}
			}
		}
		return result
	case "assistant":
		msg := record(value["message"])
		if content, ok := msg["content"].([]any); ok {
			for _, entry := range content {
				block := record(entry)
				if block == nil {
					continue
				}
				switch block["type"] {
				case "text":
					if !p.claudeStreamedText {
						if text, ok := block["text"].(string); ok && text != "" {
							p.claudeEmittedText = true
							result.Events = append(result.Events, single("text", "text", text)...)
						}
					}
				case "thinking":
					if !p.claudeStreamedThought {
						if thinking := firstText(block, "thinking", "text"); thinking != "" {
							result.Events = append(result.Events, single("thought", "text", thinking)...)
						}
					}
				case "tool_use":
					id := stringOr(block["id"], "")
					if id == "" {
						id = p.nextToolID("tool")
					}
					key := "claude:" + id
					name, input := p.rememberTool(key, stringOr(block["name"], ""), block["input"])
					result.Events = append(result.Events, tool(key, name, input, nil, "running")...)
				}
			}
		}
		if errText := firstText(value, "error"); errText != "" {
			result.Events = append(result.Events, single("error", "message", errText)...)
		}
		p.claudeStreamedText = false
		p.claudeStreamedThought = false
		return result
	case "user":
		msg := record(value["message"])
		if content, ok := msg["content"].([]any); ok {
			for _, entry := range content {
				block := record(entry)
				if block == nil || block["type"] != "tool_result" {
					continue
				}
				id := stringOr(block["tool_use_id"], stringOr(value["parent_tool_use_id"], ""))
				if id == "" {
					id = p.nextToolID("tool")
				}
				key := "claude:" + id
				name, input := p.rememberTool(key, "", nil)
				output := toolContentOutput(block["content"])
				status := "completed"
				if block["is_error"] == true {
					status = "failed"
				}
				result.Events = append(result.Events, tool(key, name, input, output, status)...)
			}
		}
		return result
	case "result":
		subtype := stringOr(value["subtype"], "")
		isError := value["is_error"] == true || strings.HasPrefix(subtype, "error")
		if isError {
			message := firstText(value, "result", "error", "errors", "message")
			if message == "" {
				message = "Claude reported an error"
			}
			result.Events = append(result.Events, single("error", "message", message)...)
		} else if !p.claudeEmittedText {
			if text, ok := value["result"].(string); ok && text != "" {
				p.claudeEmittedText = true
				result.Events = append(result.Events, single("text", "text", text)...)
			}
		}
		result.Events = append(result.Events, usageEvents(record(value["usage"]))...)
		return result
	case "error":
		message := firstText(value, "message", "error")
		if message == "" {
			message = stringOr(record(value["error"])["message"], "Claude reported an error")
		}
		result.Events = single("error", "message", message)
		return result
	default:
		result.Events = raw(line)
		return result
	}
}

func (p *Parser) parseCursor(value map[string]any, line string) Result {
	result := Result{}
	if session, ok := first(value, "session_id", "sessionId").(string); ok && session != "" {
		result.SessionID = &session
	}
	switch value["type"] {
	case "system", "retry":
		return result
	case "stream_event":
		p.cursorMessagesFormat = true
		ev := record(value["event"])
		if ev == nil {
			return result
		}
		switch ev["type"] {
		case "message_start":
			p.cursorStreamedText = false
			p.cursorStreamedThought = false
		case "content_block_start":
			block := record(ev["content_block"])
			if block["type"] == "tool_use" || block["type"] == "server_tool_use" {
				id := stringOr(block["id"], "")
				if id == "" {
					id = p.nextToolID("tool")
				}
				key := "cursor:" + id
				name, input := p.rememberTool(key, stringOr(block["name"], ""), block["input"])
				result.Events = tool(key, name, input, nil, "running")
			}
		case "content_block_delta":
			delta := record(ev["delta"])
			switch delta["type"] {
			case "text_delta":
				if text, ok := delta["text"].(string); ok && text != "" {
					p.cursorStreamedText = true
					p.cursorEmittedText = true
					result.Events = single("text", "text", text)
				}
			case "thinking_delta":
				if thinking, ok := delta["thinking"].(string); ok && thinking != "" {
					p.cursorStreamedThought = true
					result.Events = single("thought", "text", thinking)
				}
			}
		}
		return result
	case "user":
		msg := record(value["message"])
		if content, ok := msg["content"].([]any); ok {
			for _, entry := range content {
				block := record(entry)
				if block == nil || block["type"] != "tool_result" {
					continue
				}
				id := stringOr(block["tool_use_id"], stringOr(value["parent_tool_use_id"], ""))
				if id == "" {
					id = p.nextToolID("tool")
				}
				key := "cursor:" + id
				name, input := p.rememberTool(key, "", nil)
				output := toolContentOutput(block["content"])
				status := "completed"
				if block["is_error"] == true {
					status = "failed"
					if isCursorPermissionRejection(output) {
						result.CursorRejected = true
					} else {
						result.CursorOtherToolResult = true
					}
				} else {
					result.CursorOtherToolResult = true
				}
				result.Events = append(result.Events, tool(key, name, input, output, status)...)
			}
		}
		return result
	case "thinking":
		subtype := stringOr(value["subtype"], "")
		text := firstText(value, "delta", "text")
		if subtype == "completed" {
			if !p.cursorStreamedThought && text != "" {
				result.Events = single("thought", "text", text)
			}
			p.cursorStreamedThought = false
			return result
		}
		if text != "" {
			p.cursorStreamedThought = true
			result.Events = single("thought", "text", text)
		}
		return result
	case "assistant":
		msg := record(value["message"])
		if p.isCursorMessagesAssistant(value, msg) {
			p.cursorMessagesFormat = true
			if content, ok := msg["content"].([]any); ok {
				for _, entry := range content {
					block := record(entry)
					if block == nil {
						continue
					}
					switch block["type"] {
					case "text":
						if !p.cursorStreamedText {
							if text, ok := block["text"].(string); ok && text != "" {
								p.cursorEmittedText = true
								result.Events = append(result.Events, single("text", "text", text)...)
							}
						}
					case "thinking":
						if !p.cursorStreamedThought {
							if thinking := firstText(block, "thinking", "text"); thinking != "" {
								result.Events = append(result.Events, single("thought", "text", thinking)...)
							}
						}
					case "tool_use", "server_tool_use":
						id := stringOr(block["id"], "")
						if id == "" {
							id = p.nextToolID("tool")
						}
						key := "cursor:" + id
						name, input := p.rememberTool(key, stringOr(block["name"], ""), block["input"])
						result.Events = append(result.Events, tool(key, name, input, nil, "running")...)
					case "web_search_tool_result":
						id := stringOr(block["tool_use_id"], "")
						if id == "" {
							id = p.nextToolID("tool")
						}
						key := "cursor:" + id
						name, input := p.rememberTool(key, "web_search", nil)
						output := toolContentOutput(block["content"])
						status := "completed"
						if errObj := record(block["content"]); errObj != nil && errObj["type"] == "web_search_tool_result_error" {
							status = "failed"
						}
						result.CursorOtherToolResult = true
						result.Events = append(result.Events, tool(key, name, input, output, status)...)
					}
				}
			}
			if errText := firstText(value, "error"); errText != "" {
				result.Events = append(result.Events, single("error", "message", errText)...)
			}
			p.cursorStreamedText = false
			p.cursorStreamedThought = false
			return result
		}
		text := firstText(msg, "content", "text")
		if text == "" {
			text = firstText(value, "text", "delta")
		}
		isWhole := value["timestamp_ms"] == nil || value["model_call_id"] != nil ||
			(p.cursorStreamed.Len() > 0 && text == p.cursorStreamed.String())
		if !isWhole {
			if text != "" {
				p.cursorStreamed.WriteString(text)
				p.cursorEmittedText = true
				result.Events = single("text", "text", text)
			}
			return result
		}
		if p.cursorStreamed.Len() > 0 {
			streamed := p.cursorStreamed.String()
			p.cursorStreamed.Reset()
			if text == "" || text == streamed {
				return result
			}
			if strings.HasPrefix(text, streamed) {
				text = text[len(streamed):]
			}
		}
		if text != "" {
			p.cursorEmittedText = true
			result.Events = single("text", "text", text)
		}
		return result
	case "tool_call":
		p.cursorStreamed.Reset()
		tc := record(value["tool_call"])
		if tc == nil {
			result.Events = raw(line)
			return result
		}
		subtype := stringOr(value["subtype"], "")
		id := stringOr(value["call_id"], stringOr(tc["id"], ""))
		if id == "" {
			id = p.nextToolID("tool")
		}
		key := "cursor:" + id
		name, input, output := parseCursorToolPayload(tc)
		name, input = p.rememberTool(key, name, input)
		status := "running"
		switch subtype {
		case "completed":
			status = "completed"
			if res := record(output); res != nil && (res["error"] != nil || res["rejected"] != nil || res["failure"] != nil || res["spawnError"] != nil) {
				status = "failed"
			}
			if res := record(output); res != nil && res["rejected"] != nil {
				result.CursorRejected = true
			} else {
				result.CursorOtherToolResult = true
			}
		case "failed", "error":
			status = "failed"
			result.CursorOtherToolResult = true
		}
		result.Events = tool(key, name, input, output, status)
		return result
	case "result":
		p.cursorStreamed.Reset()
		subtype := stringOr(value["subtype"], "")
		isError := value["is_error"] == true || strings.HasPrefix(subtype, "error")
		if isError {
			message := firstText(value, "result", "errors", "error", "message")
			if message == "" {
				message = "Grok Build reported an error"
			}
			result.Events = append(result.Events, single("error", "message", message)...)
		} else if !p.cursorEmittedText {
			if text, ok := value["result"].(string); ok && text != "" {
				p.cursorEmittedText = true
				result.Events = append(result.Events, single("text", "text", text)...)
			}
		}
		result.Events = append(result.Events, usageEvents(record(value["usage"]))...)
		return result
	case "error":
		message := firstText(value, "message", "error")
		if message == "" {
			message = stringOr(record(value["error"])["message"], "Grok Build reported an error")
		}
		result.Events = single("error", "message", message)
		return result
	default:
		result.Events = raw(line)
		return result
	}
}

func (p *Parser) isCursorMessagesAssistant(value, msg map[string]any) bool {
	if value["timestamp_ms"] != nil {
		return false
	}
	if p.cursorMessagesFormat {
		return true
	}
	if msg == nil {
		return false
	}
	if msg["id"] != nil || msg["stop_reason"] != nil {
		return true
	}
	if content, ok := msg["content"].([]any); ok {
		for _, entry := range content {
			block := record(entry)
			if block == nil {
				continue
			}
			switch block["type"] {
			case "thinking", "tool_use", "server_tool_use", "web_search_tool_result":
				return true
			}
		}
	}
	return false
}

func isCursorPermissionRejection(output any) bool {
	text := strings.ToLower(strings.TrimSpace(fmt.Sprint(output)))
	if text == "" {
		return false
	}
	return strings.Contains(text, "permission required") ||
		strings.Contains(text, "cannot ask for approval") ||
		strings.Contains(text, "permission denied") ||
		strings.Contains(text, "rejected")
}

func parseCursorToolPayload(tc map[string]any) (string, any, any) {
	if name, ok := tc["name"].(string); ok && name != "" {
		return name, decodeCursorToolInput(first(tc, "args", "arguments", "input")), tc["result"]
	}
	keys := make([]string, 0, len(tc))
	for key := range tc {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		inner := record(tc[key])
		if inner == nil {
			continue
		}
		name := key
		if key == "function" {
			if fnName, ok := inner["name"].(string); ok && fnName != "" {
				name = fnName
			}
		}
		input := decodeCursorToolInput(first(inner, "args", "arguments", "input"))
		if input == nil {
			copied := map[string]any{}
			for k, v := range inner {
				if k != "result" && (key != "function" || k != "name") {
					copied[k] = v
				}
			}
			if len(copied) > 0 {
				input = copied
			}
		}
		return name, input, inner["result"]
	}
	return "", nil, nil
}

func decodeCursorToolInput(input any) any {
	raw, ok := input.(string)
	if !ok {
		return input
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return input
	}
	var decoded any
	if json.Unmarshal([]byte(trimmed), &decoded) == nil {
		return decoded
	}
	return input
}

func toolContentOutput(content any) any {
	if content == nil {
		return nil
	}
	if text, ok := content.(string); ok {
		return text
	}
	if parts := collectText(content); len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	return content
}

func record(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

func stringOr(value any, fallback string) string {
	if text, ok := value.(string); ok {
		return text
	}
	return fallback
}

func first(value map[string]any, keys ...string) any {
	for _, key := range keys {
		if data := value[key]; data != nil {
			return data
		}
	}
	return nil
}

func raw(line string) []ParsedEvent {
	text := []rune(line)
	if len(text) > 20000 {
		text = text[:20000]
	}
	return single("raw", "line", string(text))
}

func single(kind, field, text string) []ParsedEvent {
	return []ParsedEvent{{Value: domain.Event{"type": kind, field: text}}}
}

func tool(key, name string, input, output any, status string) []ParsedEvent {
	return []ParsedEvent{{Key: key, Value: domain.Event{"type": "tool", "name": name, "input": input, "output": output, "status": status}}}
}
