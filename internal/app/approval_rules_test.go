package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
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
	if err := json.Unmarshal([]byte(`{"method":"mcpServer/elicitation/request","id":10,"params":{"threadId":"codex-session","turnId":"current-turn","serverName":"shiori","mode":"form","requestedSchema":{"type":"object","properties":{}},"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"read_session","callId":"call-id"}}}`), &mcp); err != nil {
		t.Fatal(err)
	}
	if err := f.turn.handle(mcp); err != nil {
		t.Fatal(err)
	}
	f.response(t, 10, "accept")
	if len(f.turn.pending) != 0 {
		t.Fatalf("allowed MCP rule stayed pending: %+v", f.turn.pending)
	}
	autoCmd := acpMessage{ID: json.RawMessage("11"), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "codex-session", "turnId": "current-turn", "itemId": "item-auto", "command": "/bin/zsh -lc 'cat xxxx | grep xxx'", "availableDecisions": []any{"accept", "decline"}}}
	if err := f.turn.handle(autoCmd); err != nil {
		t.Fatal(err)
	}
	assertCommandDecision(t, f, 11, "accept")
	if len(f.turn.pending) != 0 {
		t.Fatalf("allowed command rule stayed pending: %+v", f.turn.pending)
	}
	manualCmd := acpMessage{ID: json.RawMessage("12"), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "codex-session", "turnId": "current-turn", "itemId": "item-manual", "command": "git push origin main", "availableDecisions": []any{"accept", "decline"}}}
	if err := f.turn.handle(manualCmd); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.pending) != 1 {
		t.Fatalf("unmatched command should be pending: %+v", f.turn.pending)
	}
	for id, pending := range f.turn.pending {
		if len(pending.optionIDs) != 2 {
			t.Fatalf("manual card must expose allow and deny options: %+v", pending.event)
		}
		if err := f.turn.answer(permissionAnswer{id: id, option: "accept"}); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("non-opaque ID accepted: %v", err)
		}
	}
	f.answer(t, "decline")
	assertCommandDecision(t, f, 12, "decline")
}

func TestCodexShellNegotiationCombinations(t *testing.T) {
	for _, tc := range []struct{ static, judge, want bool }{{false, false, false}, {true, false, true}, {false, true, true}, {true, true, true}} {
		f := newCodexPermissionFixture(t)
		f.turn.threadID, f.turn.activeTurnID = "session", "turn"
		f.turn.shellApprovals = codexShellApprovals(tc.static, tc.judge)
		params := codexThreadParams(runner.Command{}, f.turn.shellApprovals)
		if object(params["approvalPolicy"])["granular"].(map[string]bool)["sandbox_approval"] != tc.want {
			t.Fatal("wrong negotiation")
		}
		request := acpMessage{ID: json.RawMessage(`1`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "item", "command": "pwd"}}
		if err := f.turn.handle(request); err != nil {
			t.Fatal(err)
		}
		if (len(f.turn.pending) == 1) != tc.want {
			t.Fatalf("handler differs from negotiation: %+v", tc)
		}
		if tc.want {
			f.answer(t, "decline")
			assertCommandDecision(t, f, 1, "decline")
		} else {
			var response map[string]any
			if err := f.decoder.Decode(&response); err != nil || object(response["error"])["code"] != float64(-32601) {
				t.Fatal("request was not rejected")
			}
		}
	}
}

func TestCodexAmbiguousAvailableDecisions(t *testing.T) {
	for _, decisions := range []any{[]any{"accept", "accept", "decline"}, []any{"accept", map[string]any{"accept": true}, "decline"}, []any{"accept"}, "invalid"} {
		f := newCodexPermissionFixture(t)
		f.turn.threadID, f.turn.activeTurnID = "session", "turn"
		request := acpMessage{ID: json.RawMessage(`1`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "item", "command": "pwd", "availableDecisions": decisions}}
		if err := f.turn.handle(request); err != nil {
			t.Fatal(err)
		}
		var response map[string]any
		if err := f.decoder.Decode(&response); err != nil || object(response["error"])["code"] != float64(-32601) || len(f.turn.pending) != 0 {
			t.Fatalf("ambiguous decisions accepted: %v %v", response, err)
		}
	}
}

func assertCommandDecision(t *testing.T, f *codexPermissionFixture, id float64, decision string) {
	t.Helper()
	var response map[string]any
	if err := f.decoder.Decode(&response); err != nil || response["id"] != id || object(response["result"])["decision"] != decision {
		t.Fatalf("unexpected command approval response: %#v, %v", response, err)
	}
}

func TestExclusionPrecedesStaticApproval(t *testing.T) {
	f, _, _ := approvalIntegrationFixture(t)
	writeApprovalRules(t, f.store.Root(), `{"autoApprove":{"commands":[".*"],"judge":{"exclusions":["^git status$"]}}}`)
	rules, err := loadApprovalRules(f.store.Root())
	if err != nil {
		t.Fatal(err)
	}
	f.turn.approvals = rules
	if err := f.turn.handle(approvalIntegrationRequest("/bin/zsh -lc 'pwd && git status'")); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.pending) != 1 || len(f.turn.judging) != 0 {
		t.Fatal("excluded command bypassed manual approval")
	}
}
