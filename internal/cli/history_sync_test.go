package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/remotetls"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func syncStore(t *testing.T) *state.Store {
	t.Helper()
	s, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func syncSession(t *testing.T, s *state.Store, output string) string {
	t.Helper()
	var id string
	if err := s.Update(func(tx *state.Tx) error {
		now := time.Now()
		thread, gen, err := tx.SaveDraft(state.DraftInput{Draft: domain.Draft{Prompt: "from peer", Provider: "codex"}, Cwd: s.Root()}, now)
		if err != nil {
			return err
		}
		id = thread.ID
		run, err := tx.StartCLI(id, gen, runner.Identity{PID: 2, PGID: 2, StartedAt: "fixture"}, now)
		if err != nil {
			return err
		}
		return tx.SaveOutput(id, run.Run.ID, []state.Event{{ID: "out", Value: domain.Event{"type": "text", "text": output}}}, nil, &state.End{TurnID: run.Run.TurnID, Status: "completed"}, now)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// Exercise the actual HTTPS registry and pinned client without enabling a
// system service or using the operator's state or credentials.
func peerGateway(t *testing.T, to *state.Store, ui *app.UI) (*remote.Devices, remote.Target) {
	t.Helper()
	c := &commandLine{store: to, daemonMode: true}
	local := c.uiMethods(ui, func(err error) { t.Error(err) })
	var mu sync.Mutex
	var gen uint64
	signal := make(chan struct{})
	addChangeMethod(local, "test", func() (uint64, <-chan struct{}) { mu.Lock(); defer mu.Unlock(); return gen, signal })
	to.SetUpdateObserver(func() { mu.Lock(); defer mu.Unlock(); gen++; close(signal); signal = make(chan struct{}) })
	devices, err := remote.OpenDevices(to)
	if err != nil {
		t.Fatal(err)
	}
	gateway := newRemoteGateway(to, devices, "test", c.httpsMethods(ui, local), func(err error) { t.Error(err) })
	bundle, err := remotetls.EnsureBundle(remotetls.Options{Dir: filepath.Join(to.Root(), "tls"), IPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(gateway)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{bundle.TLSCert}}
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	return devices, remote.Target{URL: server.URL, Pin: bundle.CASPKIPin}
}

func pairSyncPeer(t *testing.T, from, to *state.Store, name string) (*remote.Devices, remote.Target) {
	t.Helper()
	devices, offer := peerGateway(t, to, nil)
	device, token := pairTestDevice(t, devices)
	if err := devices.SetScope(device.ID, wire.ReadOnly); err != nil {
		t.Fatal(err)
	}
	target := remote.Target{Version: 2, Scope: wire.ReadOnly, Name: name, MachineID: to.MachineID(), DeviceID: device.ID, Token: token, Pin: offer.Pin, URL: offer.URL}
	if err := remote.SaveTarget(from.Root(), target); err != nil {
		t.Fatal(err)
	}
	return devices, target
}

func TestHistorySyncHTTPSHub(t *testing.T) {
	a, hub, b := syncStore(t), syncStore(t), syncStore(t)
	output := strings.Repeat("X", 4<<20)
	id := syncSession(t, a, output)
	pairSyncPeer(t, hub, a, "a")
	pairSyncPeer(t, b, hub, "hub")
	pairSyncPeer(t, a, hub, "mirror")
	pull := func(s *state.Store, name string, want uint64) {
		t.Helper()
		manager := remote.StartSync(t.Context(), s, func(err error) { t.Error(err) }, applyPreferences)
		defer manager.Close()
		got, err := manager.Pull(t.Context(), name, "")
		if err != nil || got.Enabled || got.Imported != want || got.LastSuccess == "" || got.LastError != "" {
			t.Fatalf("pull %s: %+v, %v", name, got, err)
		}
	}
	pull(hub, "a", 2)
	pull(b, "hub", 2)
	pull(a, "mirror", 0)
	pull(b, "hub", 0)
	if err := b.Read(func(tx *state.Tx) error {
		session, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if !session.ReadOnly || session.OwnerMachineID != a.MachineID() || len(session.Turns) != 1 {
			return errors.New("incorrect replicated session")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.Root(), "local", "threads", id+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected local data: %v", err)
	}
}

func TestHistorySyncLifecycle(t *testing.T) {
	src, dst := syncStore(t), syncStore(t)
	devices, target := pairSyncPeer(t, dst, src, "desk")
	syncSession(t, src, "first")
	start := func() *remote.SyncManager {
		return remote.StartSync(t.Context(), dst, func(err error) { t.Error(err) }, applyPreferences)
	}
	m := start()
	if _, err := m.Set("desk", target.DeviceID, true); err != nil {
		t.Fatal(err)
	}
	wait := func(n int) {
		t.Helper()
		until := time.Now().Add(12 * time.Second)
		for time.Now().Before(until) {
			records, err := m.Status("")
			if err != nil || len(records) != 1 {
				t.Fatalf("records=%v error=%v", records, err)
			}
			if records[0].LastError != "" {
				t.Fatal(records)
			}
			if !records[0].Running && records[0].Enabled && records[0].LastSuccess != "" {
				files, _ := os.ReadDir(filepath.Join(dst.Root(), "history", src.MachineID()))
				if len(files) == n {
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("did not converge", n)
	}
	defer func() { m.Close() }()
	wait(2)
	syncSession(t, src, "changed")
	wait(4)
	m.Close()
	syncSession(t, src, "offline")
	m = start()
	wait(6)
	if err := devices.Revoke(target.DeviceID); err != nil {
		t.Fatal(err)
	}
	if status, err := m.Pull(t.Context(), "desk", target.DeviceID); err == nil || status.LastError == "" || status.Enabled {
		t.Fatalf("revoked: %+v %v", status, err)
	}
	if err := remote.RemoveTarget(dst.Root(), "desk"); err != nil {
		t.Fatal(err)
	}
	pairSyncPeer(t, dst, src, "desk")
	status, err := m.Status("desk")
	if err != nil || len(status) != 1 || status[0].Enabled || status[0].LastSuccess != "" || status[0].LastError != "" {
		t.Fatalf("reused credential state: %v %v", status, err)
	}
}

func TestHistorySyncProgress(t *testing.T) {
	src, dst := syncStore(t), syncStore(t)
	pairSyncPeer(t, dst, src, "desk")
	m := remote.StartSync(t.Context(), dst, func(err error) { t.Error(err) }, applyPreferences)
	defer m.Close()

	for _, output := range []string{"first", "second"} {
		syncSession(t, src, output)
		var updates uint64
		dst.SetUpdateObserver(func() {
			// Publication notifies the store before ReceiveBatch returns, so
			// only the preceding batches have been counted by the puller.
			status, err := m.Status("desk")
			if err != nil || len(status) != 1 || !status[0].Running || status[0].Imported != updates {
				t.Errorf("after %d batches: %+v, %v", updates, status, err)
			}
			updates++
		})
		got, err := m.Pull(t.Context(), "desk", "")
		if err != nil || updates != 2 || got.Running || got.Imported != 2 {
			t.Fatalf("completed pull: %d updates, %+v, %v", updates, got, err)
		}
	}
}

func TestHistorySyncDisableDuringPublication(t *testing.T) {
	src, dst := syncStore(t), syncStore(t)
	_, target := pairSyncPeer(t, dst, src, "desk")
	m := remote.StartSync(t.Context(), dst, func(err error) { t.Error(err) }, applyPreferences)
	defer m.Close()
	syncSession(t, src, "first")
	syncSession(t, src, "second")
	updates := 0
	dst.SetUpdateObserver(func() {
		updates++
		if updates != 2 {
			return
		}
		for _, enabled := range []bool{true, false} {
			got, err := m.Set("desk", target.DeviceID, enabled)
			if err != nil || got.Enabled != enabled || !got.Running || got.Imported != 1 {
				t.Errorf("set %t: %+v, %v", enabled, got, err)
			}
		}
	})
	if _, err := m.Pull(t.Context(), "desk", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	got, err := m.Status("desk")
	if err != nil || len(got) != 1 || got[0].Running || got[0].Enabled || got[0].Imported != 2 || got[0].LastError != "" {
		t.Fatalf("after disabling: %+v, %v", got, err)
	}
}

func TestHistorySyncPageBoundary(t *testing.T) {
	src, dst := syncStore(t), syncStore(t)
	for i := 0; i <= state.ManifestPageSize/2; i++ {
		syncSession(t, src, fmt.Sprint(i))
	}
	pairSyncPeer(t, dst, src, "pages")
	m := remote.StartSync(t.Context(), dst, func(err error) { t.Error(err) }, applyPreferences)
	defer m.Close()
	status, err := m.Pull(t.Context(), "pages", "")
	if err != nil || status.Imported != state.ManifestPageSize+2 {
		t.Fatalf("page boundary: %v %v", status, err)
	}
}
