package provider

import (
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

// AppServerResult contains the display events and turn lifecycle information
// from a Codex app-server notification.
type AppServerResult struct {
	Events     []ParsedEvent
	SessionID  *string
	TurnStatus string
	Error      string
	ErrorKind  domain.ErrorKind
	ResetAt    string
}

type CodexAppServerParser struct {
	parser    *Parser
	tools     map[string]map[string]any
	publicIDs map[string]string
	outputs   map[string]string
	reasoning map[string]bool
	usageBase *int
}

func NewCodexAppServerParser() *CodexAppServerParser {
	return &CodexAppServerParser{parser: NewParser("codex"), tools: map[string]map[string]any{}, publicIDs: map[string]string{}, outputs: map[string]string{}, reasoning: map[string]bool{}}
}

// CommandDisplay returns the command from a tool notification for display.
func (p *CodexAppServerParser) CommandDisplay(id string) string {
	if item := p.tools[id]; itemType(item) == "command_execution" {
		return stringOr(item["command"], "")
	}
	return ""
}

// Parse accepts only notifications; JSON-RPC responses and server-initiated
// requests are handled by the app-server client that owns the connection.
func (p *CodexAppServerParser) Parse(method string, params map[string]any) AppServerResult {
	switch method {
	case "thread/started":
		if id, ok := record(params["thread"])["id"].(string); ok && id != "" {
			return AppServerResult{SessionID: &id}
		}
	case "item/agentMessage/delta":
		return AppServerResult{Events: p.delta(params, false)}
	case "item/reasoning/summaryTextDelta":
		id, _ := params["itemId"].(string)
		p.reasoning[id] = true
		return AppServerResult{Events: p.delta(params, true)}
	case "item/reasoning/textDelta":
		id, _ := params["itemId"].(string)
		if !p.reasoning[id] {
			return AppServerResult{Events: p.delta(params, true)}
		}
	case "item/commandExecution/outputDelta", "item/fileChange/outputDelta":
		id, _ := params["itemId"].(string)
		if item := p.tools[id]; item != nil {
			return AppServerResult{Events: p.toolItem(item, false)}
		}
	case "item/started", "item/completed":
		return AppServerResult{Events: p.item(record(params["item"]), method == "item/completed")}
	case "thread/tokenUsage/updated":
		usage := record(params["tokenUsage"])
		last, lastOK := tokenCount(record(usage["last"]), "totalTokens")
		total, totalOK := tokenCount(record(usage["total"]), "totalTokens")
		if totalOK && lastOK && p.usageBase == nil {
			base := max(total-last, 0)
			p.usageBase = &base
		}
		used := last
		if !lastOK {
			used = total
		}
		if totalOK && p.usageBase != nil {
			used = max(total-*p.usageBase, 0)
		}
		if lastOK || totalOK {
			return AppServerResult{Events: []ParsedEvent{{Value: domain.Event{"type": "usage", "used": used}}}}
		}
	case "turn/completed":
		turn := record(params["turn"])
		status, _ := turn["status"].(string)
		err := record(turn["error"])
		message, kind, reset := appServerError(err)
		return AppServerResult{TurnStatus: status, Error: message, ErrorKind: kind, ResetAt: reset}
	case "error":
		if params["willRetry"] != true {
			err := record(params["error"])
			message, kind, reset := appServerError(err)
			if message != "" {
				return AppServerResult{Error: message, ErrorKind: kind, ResetAt: reset, Events: single("error", "message", message)}
			}
		}
	}
	return AppServerResult{}
}

func (p *CodexAppServerParser) delta(params map[string]any, thought bool) []ParsedEvent {
	id, _ := params["itemId"].(string)
	delta, _ := params["delta"].(string)
	if delta == "" {
		return nil
	}
	seen := &p.parser.agentText
	kind := "text"
	if thought {
		seen, kind = &p.parser.reasoningText, "thought"
	}
	if *seen == nil {
		*seen = map[string]string{}
	}
	return p.parser.textDelta(seen, id, kind, (*seen)[id]+delta)
}

func (p *CodexAppServerParser) item(item map[string]any, completed bool) []ParsedEvent {
	if item == nil {
		return nil
	}
	id, _ := item["id"].(string)
	switch itemType(item) {
	case "agent_message":
		if completed {
			return p.parser.textDelta(&p.parser.agentText, id, "text", firstText(item, "text"))
		}
	case "reasoning":
		if completed && p.parser.reasoningText[id] == "" {
			return p.parser.textDelta(&p.parser.reasoningText, id, "thought", firstText(item, "summary", "content"))
		}
	case "command_execution", "file_change", "mcp_tool_call", "web_search", "image_view":
		p.tools[id] = item
		return p.toolItem(item, completed)
	}
	return nil
}

func (p *CodexAppServerParser) toolItem(item map[string]any, completed bool) []ParsedEvent {
	id, _ := item["id"].(string)
	publicID := p.publicIDs[id]
	if publicID == "" {
		var err error
		publicID, err = domain.NewID()
		if err != nil {
			return nil
		}
		p.publicIDs[id] = publicID
	}
	name := itemType(item)
	if name == "mcp_tool_call" && item["server"] == "shiori" {
		switch tool := stringOr(item["tool"], ""); tool {
		case "spawn_subsession", "wait_subsessions":
			name = "shiori." + tool
		}
	}
	status := stringOr(item["status"], "")
	switch status {
	case "inProgress", "running", "":
		status = "running"
		if completed {
			status = "completed"
		}
	case "declined", "interrupted":
		status = "failed"
	case "completed", "failed":
	default:
		status = "running"
	}
	var input any = "[redacted]"
	if name == "command_execution" {
		switch command := stringOr(item["command"], ""); command {
		case "pwd", "git status --short", "git diff --no-ext-diff --no-textconv", "go test ./...", "go build ./...", "git commit --no-edit":
			input = command
		}
	}
	return tool("codex:"+publicID, name, input, "[redacted]", status)
}

// ValidatedResetAt only exposes a fully parsed timestamp, never free-form hints.
func ValidatedResetAt(value string) string {
	if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
		return ""
	}
	return value
}

func appServerError(value map[string]any) (string, domain.ErrorKind, string) {
	if len(value) == 0 {
		return "", "", ""
	}
	raw, _ := value["message"].(string)
	classified := ClassifyError(ClassifyInput{Provider: "codex", ExitCode: 1, EventError: raw})
	kind := appServerErrorKind(value)
	if kind == "" {
		kind = classified.Kind
	}
	reset := ""
	if kind == domain.ErrorKindUsageLimit {
		reset = ValidatedResetAt(ExtractResetAt(raw))
	}
	return "Provider error", kind, reset
}

func appServerErrorKind(value map[string]any) domain.ErrorKind {
	switch value["codexErrorInfo"] {
	case "usageLimitExceeded", "rateLimitExceeded", "sessionBudgetExceeded", "serverOverloaded":
		return domain.ErrorKindUsageLimit
	case "unauthorized":
		return domain.ErrorKindAuth
	case "sandboxError":
		return domain.ErrorKindSandbox
	case "modelNotFound", "contextWindowExceeded", "badRequest", "internalServerError":
		return domain.ErrorKindProviderError
	}
	return ""
}
