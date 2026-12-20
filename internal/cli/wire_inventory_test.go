package cli

import (
	"testing"

	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func TestRPCInventoryByListener(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := commandLine{store: store}
	warn := func(err error) { t.Error(err) }
	check := func(name string, listener wire.Listener, methods socketapi.Methods, special ...string) {
		t.Helper()
		seen := map[string]bool{}
		for op, fn := range methods {
			if fn == nil {
				t.Errorf("%s has a nil handler for %s", name, op)
			}
			seen[op] = true
		}
		for _, op := range special {
			seen[op] = true
		}
		for op := range seen {
			if wire.Routes[op].Listeners&listener == 0 {
				t.Errorf("%s exposes %s outside its contract", name, op)
			}
		}
		for op, route := range wire.Routes {
			if route.Listeners&listener != 0 && !seen[op] {
				t.Errorf("%s is missing %s", name, op)
			}
		}
	}
	read := c.readMethods(nil, warn)
	check("read", wire.ReadSocket, read)
	addNotificationMethods(t.Context(), read, nil, func() {})
	check("read alongside UI", wire.ReadSocket|wire.Notifications, read)
	ui := c.uiMethods(nil, warn)
	addChangeMethod(ui, "test", nil)
	check("inherited pair", wire.UI, ui)
	c.addRemoteProjectMethods(ui)
	https := c.httpsMethods(nil, ui)
	stop := setupRemote(t.Context(), store, "test", ui, https, warn)
	defer stop()
	// New daemon and gateway procedures are contracted before the cutover.
	check("daemon UI", wire.UI|wire.Daemon, ui, "executionProjects.get", "executionProjects.set", "remote.pending", "remote.decide", "remote.scope")
	check("HTTPS", wire.HTTPS, https, "devices.unregister", "devices.pair", "history.manifest", "history.batch")
	check("private sockets", wire.Worker, nil, "permission.answer", "hook.approve", "run.stop", "run.steer")
}
