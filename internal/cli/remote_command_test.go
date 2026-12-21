package cli

import (
	"maps"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/wire"
)

func TestRemoteCommandRequest(t *testing.T) {
	for _, tt := range []struct {
		command string
		method  string
		params  map[string]any
	}{
		{"pair", "remote.pair", nil},
		{"devices", "remote.devices", nil},
		{"revoke d", "remote.revoke", map[string]any{"id": "d"}},
		{"pending", "remote.pending", nil},
		{"approve p read-only", "remote.decide", map[string]any{"id": "p", "approve": true, "scope": "read-only"}},
		{"approve p execute", "remote.decide", map[string]any{"id": "p", "approve": true, "scope": "execute"}},
		{"deny p", "remote.decide", map[string]any{"id": "p", "approve": false}},
		{"scope d full", "remote.scope", map[string]any{"id": "d", "scope": "full"}},
		{"allow-project a on", "executionProjects.set", map[string]any{"projectId": "a", "allow": true}},
		{"allow-project a off", "executionProjects.set", map[string]any{"projectId": "a", "allow": false}},
		{"allowed-projects", "executionProjects.get", nil},
		{"handoff-writes status", "remote.handoffWrites", map[string]any{"action": "status"}},
		{"handoff-writes disable", "remote.handoffWrites", map[string]any{"action": "disable"}},
		{"handoff-writes enable --all-readers-updated", "remote.handoffWrites", map[string]any{"action": "enable", "allReadersUpdated": true}},
		{"enable-and-pair", "remote.enableAndPair", nil},
		{"sync", "sync.status", nil},
		{"sync laptop", "sync.status", map[string]any{"name": "laptop"}},
		{"sync laptop status", "sync.status", map[string]any{"name": "laptop"}},
		{"sync laptop on", "sync.set", map[string]any{"name": "laptop", "enabled": true}},
		{"sync laptop off", "sync.set", map[string]any{"name": "laptop", "enabled": false}},
		{"sync laptop now", "sync.pull", map[string]any{"name": "laptop"}},
	} {
		t.Run(tt.command, func(t *testing.T) {
			method, params, err := remoteCommandRequest(strings.Fields(tt.command))
			if err != nil {
				t.Fatal(err)
			}
			if method != tt.method || !maps.Equal(params, tt.params) {
				t.Fatalf("got %s %v, want %s %v", method, params, tt.method, tt.params)
			}
			if err := wire.Encode(params, wire.ByName(method).Input.New().Interface()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRemoteCommandInvalidArgs(t *testing.T) {
	for _, args := range [][]string{
		nil, {"unknown"}, {"pair", "extra"}, {"devices", "extra"}, {"revoke"},
		{"pending", "extra"}, {"approve", "p"}, {"approve", "p", "admin"},
		{"approve", "", "full"}, {"deny"}, {"deny", "p", "full"},
		{"scope", "d", "unknown"}, {"scope", "d", "full", "extra"},
		{"allow-project", "a"}, {"allow-project", "a", "true"}, {"allow-project", " ", "on"},
		{"allowed-projects", "extra"}, {"enable-and-pair", "extra"},
		{"handoff-writes", "enable"}, {"handoff-writes", "enable", "--force"},
		{"sync", ""}, {"sync", " ", "on"}, {"sync", "laptop", "unknown"},
		{"sync", "laptop", "status", "extra"}, {"sync", "laptop", "now", "extra"},
	} {
		if _, _, err := remoteCommandRequest(args); err == nil {
			t.Errorf("accepted invalid arguments %q", args)
		}
	}
}
