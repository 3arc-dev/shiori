package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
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
	writeApprovalRules(t, f.store.Root(), `{"autoApprove":{"mcp":[{"server":"shiori","tool":"read_session"}],"commands":[".*"]}}`)
	rules, err := loadApprovalRules(f.store.Root())
	if err != nil {
		t.Fatal(err)
	}
	f.turn.approvals = rules
	var mcp acpMessage
	if err := json.Unmarshal([]byte(`{"method":"mcpServer/elicitation/request","id":10,"params":{"threadId":"codex-session","turnId":"current-turn","serverName":"shiori","mode":"form","requestedSchema":{"type":"object","properties":{}},"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"read_session","callId":"secret-call-id"}}}`), &mcp); err != nil {
		t.Fatal(err)
	}
	if err := f.turn.handle(mcp); err != nil {
		t.Fatal(err)
	}
	f.answer(t, "decline")
	f.response(t, 10, "decline")
	for _, tc := range []struct {
		id      string
		command string
		masked  bool
	}{{"11", "pwd", false}, {"12", "git push origin main", true}, {"13", "/bin/zsh -lc 'cat xxxx | grep xxx'", true}} {
		command := acpMessage{ID: json.RawMessage(tc.id), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "codex-session", "turnId": "current-turn", "itemId": "secret-item-id", "command": tc.command, "availableDecisions": []any{"accept", "decline"}}}
		if err := f.turn.handle(command); err != nil {
			t.Fatal(err)
		}
		for id, pending := range f.turn.pending {
			if pending.masked != tc.masked {
				t.Fatalf("masked: %+v", pending.event)
			}
			if err := f.turn.answer(permissionAnswer{id: id, option: "accept"}); !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("non-opaque ID accepted: %v", err)
			}
		}
		f.answer(t, "decline")
		var response map[string]any
		if err := f.decoder.Decode(&response); err != nil || object(response["result"])["decision"] != "decline" {
			t.Fatalf("response: %v %v", response, err)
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
