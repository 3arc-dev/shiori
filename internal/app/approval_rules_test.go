package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func writeApprovalRules(t *testing.T, root, body string) {
	t.Helper()
	path := filepath.Join(root, "local", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidApprovalRulesDisableTheWholeAllowlist(t *testing.T) {
	root := t.TempDir()
	writeApprovalRules(t, root, `{"autoApprove":{"mcp":[{"server":"shiori","tool":"read_session"}],"commands":["cat xxxx","cat)|.*(?:grep"]}}`)
	rules, err := loadApprovalRules(root)
	if err == nil || len(rules.commands) != 0 || len(rules.mcp) != 0 {
		t.Fatalf("malformed pattern was accepted: %+v, %v", rules, err)
	}
}

func TestCodexApprovalRulesInActiveTurn(t *testing.T) {
	f := newCodexPermissionFixture(t)
	f.turn.threadID, f.turn.activeTurnID = "codex-session", "current-turn"
	writeApprovalRules(t, f.store.Root(), `{"autoApprove":{"mcp":[{"server":"shiori","tool":"read_session"}],"commands":["cat xxxx","grep xxx"]}}`)
	rules, err := loadApprovalRules(f.store.Root())
	if err != nil {
		t.Fatal(err)
	}
	f.turn.approvals = rules

	var mcp acpMessage
	if err := json.Unmarshal([]byte(`{"method":"mcpServer/elicitation/request","id":10,"params":{"threadId":"codex-session","turnId":"current-turn","serverName":"shiori","mode":"form","requestedSchema":{"type":"object","properties":{}},"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"read_session"}}}`), &mcp); err != nil {
		t.Fatal(err)
	}
	if err := f.turn.handle(mcp); err != nil {
		t.Fatal(err)
	}
	f.response(t, 10, "accept")
	mcp.ID = json.RawMessage("11")
	object(mcp.Params["_meta"])["codex_requires_user_input"] = true
	if err := f.turn.handle(mcp); err != nil {
		t.Fatal(err)
	}
	f.answer(t, "accept")
	f.response(t, 11, "accept")

	command := acpMessage{ID: json.RawMessage("12"), Method: codexCommandApprovalMethod, Params: map[string]any{
		"threadId": "codex-session", "turnId": "current-turn", "itemId": "cmd-1",
		"command": "/bin/zsh -lc 'cat xxxx | grep xxx'", "availableDecisions": []any{"accept", "decline"},
	}}
	if err := f.turn.handle(command); err != nil {
		t.Fatal(err)
	}
	assertCommandDecision(t, f, 12, "accept")
	command.ID = json.RawMessage("13")
	command.Params["command"] = "/bin/zsh -lc 'cat xxxx | grep yyy'"
	if err := f.turn.handle(command); err != nil {
		t.Fatal(err)
	}
	for _, pending := range f.turn.pending {
		want := []string{"cat xxxx", "grep yyy"}
		got, ok := pending.event["commandCandidates"].([]string)
		if !ok || !slices.Equal(got, want) {
			t.Fatalf("pending command candidates = %q, want %q", got, want)
		}
	}
	f.answer(t, "decline")
	assertCommandDecision(t, f, 13, "decline")
	command.ID = json.RawMessage("14")
	command.Params["command"] = "/bin/zsh -lc 'cat xxxx | grep xxx'"
	command.Params["additionalPermissions"] = map[string]any{"network": map[string]any{"enabled": true}}
	if err := f.turn.handle(command); err != nil {
		t.Fatal(err)
	}
	assertCommandDecision(t, f, 14, "decline")

	var thread domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error {
		var err error
		thread, err = tx.Get(f.thread, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var approved []string
	for _, event := range thread.Turns[0].Events {
		if event["type"] == "permission" && event["autoApproved"] == true && event["autoApprovedReason"] == "allowed_list" {
			approved = append(approved, str(event["title"]))
		}
	}
	if len(approved) != 2 || approved[0] != "shiori: read_session" || approved[1] != "Shell command" {
		t.Fatalf("automatically approved events: %v", approved)
	}
}

func assertCommandDecision(t *testing.T, f *codexPermissionFixture, id float64, decision string) {
	t.Helper()
	var response map[string]any
	if err := f.decoder.Decode(&response); err != nil || response["id"] != id || object(response["result"])["decision"] != decision {
		t.Fatalf("unexpected command approval response: %#v, %v", response, err)
	}
}
