package remote

import (
	"bytes"
	"context"
	"errors"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
	"os"
	"sync"
	"testing"
	"time"
)

func testDevices(t *testing.T, root string) *Devices {
	t.Helper()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	d, err := OpenDevices(store)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func waitForRequest(t *testing.T, d *Devices) Pending {
	t.Helper()
	limit := time.Now().Add(3 * time.Second)
	for time.Now().Before(limit) {
		if req := d.Pending(); len(req) == 1 {
			return req[0]
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no pending request")
	return Pending{}
}

func approveNext(t *testing.T, d *Devices, scope wire.Scope) string {
	t.Helper()
	p := waitForRequest(t, d)
	if err := d.Decide(p.ID, true, scope); err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func approvePair(t *testing.T, d *Devices, c *Client, code string) (Target, error) {
	t.Helper()
	var target Target
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() { var err error; target, err = c.Pair(ctx, code, "test"); done <- err }()
	id := approveNext(t, d, wire.Full)
	err := <-done
	if err == nil && (target.DeviceID != id || target.Scope != wire.Full || target.MachineID != d.store.MachineID()) {
		t.Fatal("wrong approval result")
	}
	return target, err
}

func TestIssuedHereRejectsUnreadableRegistry(t *testing.T) {
	d := testDevices(t, t.TempDir())
	token, err := randomToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.store.RemoteDevicesPath(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := IssuedHere(d.store, Target{Token: token}); ok || err == nil {
		t.Fatal("unreadable registry mistaken for a different issuer")
	}
	for _, hash := range []string{"zz", "ff"} {
		if err := d.store.SaveRemoteDevices([]state.RemoteDevice{{ID: "grant", TokenHash: hash, Scope: wire.Full}}); err != nil {
			t.Fatal(err)
		}
		if ok, err := IssuedHere(d.store, Target{DeviceID: "grant", Token: token}); ok || err == nil {
			t.Fatal("damaged token hash mistaken for a different issuer")
		}
	}
}

func TestExchangeOnceAndRevoke(t *testing.T) {
	d := testDevices(t, t.TempDir())
	path := d.store.RemoteDevicesPath()
	now := time.Now()
	code, err := d.PairCode(now)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var device Device
	var token string
	count := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, secret, err := d.Request(t.Context(), code, "test", now)
			if err == nil {
				mu.Lock()
				count++
				device, token = got, secret
				mu.Unlock()
			}
		}()
	}
	approveNext(t, d, wire.Execute)
	wg.Wait()
	if count != 1 {
		t.Fatalf("exchanges: %d", count)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(token)) || bytes.Contains(b, []byte(code)) {
		t.Fatal("plaintext secret persisted")
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("permissions: %v %v", info, err)
	}
	d, err = OpenDevices(d.store)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel, ok := d.WaitContext(context.Background(), token)
	if !ok {
		t.Fatal("authentication failed")
	}
	defer cancel()
	if err := d.Revoke(device.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("wait not canceled")
	}
	if _, ok := d.Authenticate(token); ok {
		t.Fatal("revoked token accepted")
	}
}

func TestPairCodeExpiry(t *testing.T) {
	d := testDevices(t, t.TempDir())
	now := time.Now()
	code, err := d.PairCode(now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.Request(t.Context(), "wrong", "test", now); err != ErrPairing {
		t.Fatal(err)
	}
	if _, _, err := d.Request(t.Context(), code, "test", now.Add(5*time.Minute)); err != ErrPairing {
		t.Fatal(err)
	}
}

func TestPendingIsBoundToRequesterAndOneCode(t *testing.T) {
	d := testDevices(t, t.TempDir())
	for _, mode := range []string{"cancel", "replace", "deny", "expire"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			now := time.Now()
			if mode == "expire" {
				now = now.Add(-5*time.Minute + 350*time.Millisecond)
			}
			code, err := d.PairCode(now)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { _, _, err := d.Request(ctx, code, "same name", time.Now()); done <- err }()
			req := waitForRequest(t, d)
			if devices, err := d.List(); err != nil || len(devices) > 0 {
				t.Fatalf("device issued before approval: %v", err)
			}
			if err := d.Decide(req.ID, true, ""); err == nil {
				t.Fatal("empty scope accepted")
			}
			switch mode {
			case "cancel":
				cancel()
			case "replace":
				if _, err := d.PairCode(time.Now()); err != nil {
					t.Fatal(err)
				}
			case "deny":
				if err := d.Decide(req.ID, false, ""); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if err == nil || mode == "deny" && !errors.Is(err, errDenied) {
					t.Fatalf("decision %s: %v", mode, err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("did not complete")
			}
			if err := d.Decide(req.ID, true, wire.Full); err == nil {
				t.Fatal("expired request accepted")
			}
		})
	}
}

func TestInvalidNameAuditedAndEmojiNameCanPair(t *testing.T) {
	d := testDevices(t, t.TempDir())
	now := time.Now()
	code, _ := d.PairCode(now)
	if _, _, err := d.Request(t.Context(), code, "PC\n2", now); !errors.Is(err, errDeviceName) {
		t.Fatal(err)
	}
	log, err := os.ReadFile(d.store.RemoteAudit().Path)
	if err != nil || !bytes.Contains(log, []byte("invalid_name")) || bytes.Contains(log, []byte(code)) {
		t.Fatal("unsafe or missing rejection")
	}
	done := make(chan error, 1)
	go func() { _, _, err := d.Request(t.Context(), code, "PC 👨‍💻", now); done <- err }()
	approveNext(t, d, wire.ReadOnly)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDecisionCommittingAtCancellationWins(t *testing.T) {
	d := testDevices(t, t.TempDir())
	code, err := d.PairCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan decision, 1)
	go func() {
		device, token, err := d.Request(ctx, code, "test", time.Now())
		done <- decision{device: device, token: token, err: err}
	}()
	pending := waitForRequest(t, d)
	// The same lock and completion channel resolve both expiry and cancellation.
	d.mu.Lock()
	cancel()
	d.finish(decision{device: Device{ID: pending.ID, Scope: wire.Execute}, token: "committed"})
	d.mu.Unlock()
	if result := <-done; result.err != nil || result.token != "committed" || result.device.ID != pending.ID {
		t.Fatal("lost the definitive decision", result.err)
	}
}

func TestPairCodeRequiresCurrentConfirmation(t *testing.T) {
	d := testDevices(t, t.TempDir())
	now := time.Now()
	issue := func(token string, wantCode bool) string {
		t.Helper()
		code, replacement, err := d.IssuePairCode(now, &token)
		if err != nil || (code != "") != wantCode || (replacement != "") == wantCode {
			t.Fatalf("unexpected pairing result (want code %v): %v", wantCode, err)
		}
		if wantCode {
			return code
		}
		return replacement
	}
	issue("check", true)
	stale := issue("check", false)
	code := issue(stale, true)
	current := issue(stale, false)
	if current == stale {
		t.Fatal("replacement did not rotate confirmation")
	}
	req, err := d.begin(t.Context(), code, "phone", now)
	if err != nil {
		t.Fatal(err)
	}
	pending := issue(current, false)
	if pending != req.ID || len(d.Pending()) != 1 {
		t.Fatal("pending request lost")
	}
	issue(pending, true)
	if result := <-req.done; !errors.Is(result.err, ErrPairing) {
		t.Fatal(result.err)
	}
	now = now.Add(5 * time.Minute)
	issue("check", true)
}

func TestDeviceSharingGrantIsPerRegistration(t *testing.T) {
	d := testDevices(t, t.TempDir())
	pair := func(shared bool) Device {
		t.Helper()
		code, err := d.PairCode(time.Now())
		if err != nil {
			t.Fatal(err)
		}
		req, err := d.begin(t.Context(), code, "desktop", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := d.DecideProjects(req.ID, true, wire.Full, shared); err != nil {
			t.Fatal(err)
		}
		return (<-req.done).device
	}
	old := pair(false)
	shared := pair(true)
	thread := domain.Thread{Cwd: t.TempDir(), Provider: "codex", PermissionMode: "inherit"}
	check := func(device Device, allowed bool) {
		t.Helper()
		err := d.store.Read(func(tx *state.Tx) error {
			if err := tx.ValidateRemoteExecution(thread, device.ID); err != nil {
				return err
			}
			return tx.ValidateRemoteAccess(thread, device.ID, domain.RemoteFull)
		})
		if allowed && err != nil || !allowed && !errors.Is(err, state.ErrRemoteForbidden) {
			t.Fatalf("allowed=%v: %v", allowed, err)
		}
	}
	check(shared, false)
	for range 2 {
		thread.Cwd = t.TempDir()
		if _, err := d.store.SaveProject("", domain.Project{Cwd: thread.Cwd}); err != nil {
			t.Fatal(err)
		}
		check(old, false)
		check(shared, true)
	}
	if err := d.SetScope(shared.ID, wire.ReadOnly); err != nil {
		t.Fatal(err)
	}
	check(shared, false)
	if err := d.SetScope(shared.ID, wire.Full); err != nil {
		t.Fatal(err)
	}
	check(shared, false)
	next := pair(true)
	if err := d.Revoke(next.ID); err != nil {
		t.Fatal(err)
	}
	check(next, false)
}

func TestCancelOnlyDisplayedCode(t *testing.T) {
	d := testDevices(t, t.TempDir())
	first, _ := d.PairCode(time.Now())
	second, _ := d.PairCode(time.Now())
	d.CancelCode(first)
	if _, err := d.begin(t.Context(), second, "desktop", time.Now()); err != nil {
		t.Fatal(err)
	}
	d.CancelCode("")
	if len(d.Pending()) != 0 {
		t.Fatal("request survived shutdown")
	}
	code, _ := d.PairCode(time.Now())
	d.CancelCode(code)
	if _, err := d.begin(t.Context(), code, "desktop", time.Now()); !errors.Is(err, ErrPairing) {
		t.Fatal(err)
	}
}
