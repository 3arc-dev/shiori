package provider

import (
	"encoding/json"
	"strings"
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

func TestCodexAppServerToolAndErrorsHideProviderSecrets(t *testing.T) {
	p := NewCodexAppServerParser()
	item := appServerParams(t, `{"item":{"id":"secret-id","type":"commandExecution","command":"echo secret-command","aggregatedOutput":"secret-output","status":"secret-status"}}`)
	result := p.Parse("item/completed", item)
	encoded, err := json.Marshal(result.Events)
	if err != nil || strings.Contains(string(encoded), "secret-") {
		t.Fatalf("provider data exposed: %s (%v)", encoded, err)
	}
	failed := p.Parse("error", appServerParams(t, `{"error":{"message":"secret-error"}}`))
	encoded, _ = json.Marshal(failed)
	if strings.Contains(string(encoded), "secret-") {
		t.Fatalf("provider error exposed: %s", encoded)
	}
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
	if chunk.Events[0].Key == "codex:c1" || chunk.Events[0].Value["output"] != "[redacted]" || chunk.Events[0].Value["status"] != "running" {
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
	if event["name"] != "shiori.spawn_subsession" || event["input"] != "[redacted]" {
		t.Fatalf("shiori spawn tool: %+v", event)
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
	if failed.TurnStatus != "failed" || failed.Error != "Provider error" || failed.ErrorKind != domain.ErrorKindUsageLimit {
		t.Fatalf("turn: %+v", failed)
	}
	retry := p.Parse("error", appServerParams(t, `{"willRetry":true,"error":{"message":"temporary"}}`))
	if retry.Error != "" || len(retry.Events) != 0 {
		t.Fatalf("retry reported as failure: %+v", retry)
	}
}

func TestCodexAppServerClassifiesPrivateQuotaError(t *testing.T) {
	for _, method := range []string{"turn/completed", "error"} {
		p := NewCodexAppServerParser()
		errValue := map[string]any{"message": "usage limit synthetic-secret; retry at 2026-11-29T03:00:00Z", "codexErrorInfo": "usageLimitExceeded"}
		params := map[string]any{"error": errValue}
		if method == "turn/completed" {
			params = map[string]any{"turn": map[string]any{"status": "failed", "error": errValue}}
		}
		result := p.Parse(method, params)
		if result.Error != "Provider error" || result.ErrorKind != domain.ErrorKindUsageLimit || result.ResetAt != "2026-11-29T03:00:00Z" {
			t.Fatalf("classification: %+v", result)
		}
		encoded, _ := json.Marshal(result)
		if strings.Contains(string(encoded), "synthetic-secret") {
			t.Fatal("raw provider message exposed")
		}
	}
	if ValidatedResetAt("2026-99-99T03:00:00Z") != "" || ValidatedResetAt("tomorrow synthetic-secret") != "" {
		t.Fatal("unvalidated reset time accepted")
	}
}
