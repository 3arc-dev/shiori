package provider

import (
	"encoding/json"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func appServerParams(t *testing.T, input string) map[string]any {
	t.Helper()
	var params map[string]any
	if err := json.Unmarshal([]byte(input), &params); err != nil {
		t.Fatal(err)
	}
	return params
}

func TestCodexAppServerStreamingAndTools(t *testing.T) {
	p := NewCodexAppServerParser()
	start := p.Parse("thread/started", appServerParams(t, `{"thread":{"id":"session-1"}}`))
	if start.SessionID == nil || *start.SessionID != "session-1" {
		t.Fatalf("session: %+v", start)
	}
	first := p.Parse("item/agentMessage/delta", appServerParams(t, `{"itemId":"m1","delta":"hello"}`))
	last := p.Parse("item/completed", appServerParams(t, `{"item":{"id":"m1","type":"agentMessage","text":"hello world"}}`))
	if first.Events[0].Value["text"] != "hello" || last.Events[0].Value["text"] != " world" {
		t.Fatalf("text events: %+v, %+v", first.Events, last.Events)
	}
	thought := p.Parse("item/reasoning/summaryTextDelta", appServerParams(t, `{"itemId":"r1","delta":"consider"}`))
	finishedThought := p.Parse("item/completed", appServerParams(t, `{"item":{"id":"r1","type":"reasoning","summary":["consider"]}}`))
	if thought.Events[0].Value["type"] != "thought" || len(finishedThought.Events) != 0 {
		t.Fatalf("thought events: %+v, %+v", thought.Events, finishedThought.Events)
	}
	p.Parse("item/started", appServerParams(t, `{"item":{"id":"c1","type":"commandExecution","command":"pwd","status":"inProgress"}}`))
	chunk := p.Parse("item/commandExecution/outputDelta", appServerParams(t, `{"itemId":"c1","delta":"/tmp\n"}`))
	if chunk.Events[0].Key != "codex:c1" || chunk.Events[0].Value["output"] != "/tmp\n" || chunk.Events[0].Value["status"] != "running" {
		t.Fatalf("tool delta: %+v", chunk.Events)
	}
	finished := p.Parse("item/completed", appServerParams(t, `{"item":{"id":"c1","type":"commandExecution","command":"pwd","aggregatedOutput":"/tmp\n","status":"completed"}}`))
	if finished.Events[0].Value["name"] != "command_execution" || finished.Events[0].Value["status"] != "completed" {
		t.Fatalf("tool completed: %+v", finished.Events)
	}
	mcp := p.Parse("item/completed", appServerParams(t, `{"item":{"id":"mcp1","type":"mcpToolCall","arguments":{"x":1},"result":{"content":[{"type":"text","text":"ok"}]},"status":"completed"}}`))
	if mcp.Events[0].Value["name"] != "mcp_tool_call" || mcp.Events[0].Value["output"] == nil {
		t.Fatalf("mcp tool: %+v", mcp.Events)
	}
	spawn := p.Parse("item/completed", appServerParams(t, `{"item":{"id":"spawn","type":"mcpToolCall","server":"shiori","tool":"spawn_subsession","arguments":{"request_id":"delegate-1"},"status":"completed"}}`))
	event := spawn.Events[0].Value
	if event["name"] != "shiori.spawn_subsession" || event["input"].(map[string]any)["request_id"] != "delegate-1" {
		t.Fatalf("shiori spawn tool: %+v", event)
	}
}

func TestCodexAppServerSeparatesMessagesButKeepsDeltasContinuous(t *testing.T) {
	p := NewCodexAppServerParser()
	first := p.Parse("item/agentMessage/delta", appServerParams(t, `{"itemId":"m1","delta":"First"}`))
	continued := p.Parse("item/agentMessage/delta", appServerParams(t, `{"itemId":"m1","delta":" update."}`))
	second := p.Parse("item/agentMessage/delta", appServerParams(t, `{"itemId":"m2","delta":"Second update."}`))

	if got := first.Events[0].Value["text"]; got != "First" {
		t.Fatalf("first message = %q", got)
	}
	if got := continued.Events[0].Value["text"]; got != " update." {
		t.Fatalf("same-message delta was separated: got %q", got)
	}
	if got := second.Events[0].Value["text"]; got != "\n\nSecond update." {
		t.Fatalf("new message was not separated: got %q", got)
	}
}

func TestCodexAppServerUsageAndFailure(t *testing.T) {
	p := NewCodexAppServerParser()
	p.Parse("thread/tokenUsage/updated", appServerParams(t, `{"tokenUsage":{"last":{"totalTokens":5},"total":{"totalTokens":105}}}`))
	usage := p.Parse("thread/tokenUsage/updated", appServerParams(t, `{"tokenUsage":{"last":{"totalTokens":7},"total":{"totalTokens":112}}}`))
	if got := usage.Events[0].Value["used"]; got != 12 {
		t.Fatalf("turn usage = %v", got)
	}
	failed := p.Parse("turn/completed", appServerParams(t, `{"turn":{"status":"failed","error":{"message":"try later","codexErrorInfo":"usageLimitExceeded"}}}`))
	if failed.TurnStatus != "failed" || failed.Error != "try later" || failed.ErrorKind != domain.ErrorKindUsageLimit {
		t.Fatalf("turn: %+v", failed)
	}
	retry := p.Parse("error", appServerParams(t, `{"willRetry":true,"error":{"message":"temporary"}}`))
	if retry.Error != "" || len(retry.Events) != 0 {
		t.Fatalf("retry reported as failure: %+v", retry)
	}
}

func TestCodexAppServerClassifiesQuotaError(t *testing.T) {
	for _, method := range []string{"turn/completed", "error"} {
		p := NewCodexAppServerParser()
		msg := "usage limit reached; retry at 2026-11-29T03:00:00Z"
		errValue := map[string]any{"message": msg, "codexErrorInfo": "usageLimitExceeded"}
		params := map[string]any{"error": errValue}
		if method == "turn/completed" {
			params = map[string]any{"turn": map[string]any{"status": "failed", "error": errValue}}
		}
		result := p.Parse(method, params)
		if result.Error != msg || result.ErrorKind != domain.ErrorKindUsageLimit || result.ResetAt != "2026-11-29T03:00:00Z" {
			t.Fatalf("classification: %+v", result)
		}
	}
	if ValidatedResetAt("2026-99-99T03:00:00Z") != "" || ValidatedResetAt("tomorrow") != "" {
		t.Fatal("unvalidated reset time accepted")
	}
}
