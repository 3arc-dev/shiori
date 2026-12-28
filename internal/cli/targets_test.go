package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

// The desktop client only holds a local socket. Exercise that exact service
// registry against a real pinned HTTPS receiver with throwaway credentials.
func peerDesktop(t *testing.T, s *state.Store) *connect.Client {
	methods := (&commandLine{store: s}).desktopReadMethods(nil, func(err error) { t.Error(err) }, true)
	stop := setupRemote(t.Context(), s, "test", methods, nil, func(err error) { t.Error(err) })
	t.Cleanup(stop)
	server := httptest.NewServer(socketapi.NewMux(wire.Daemon|wire.UI, methods, socketapi.ResponseLimit))
	t.Cleanup(server.Close)
	return connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL))
}

func pairDesktop(t *testing.T, desktop *connect.Client, devices *remote.Devices, offer remote.Target, name string) targetInfo {
	t.Helper()
	code, err := devices.PairCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	uri := "shiori-pair://v1?" + url.Values{"url": {offer.URL}, "pin": {offer.Pin}, "code": {code}}.Encode()
	var target targetInfo
	approveTestPairing(t, devices, func(ctx context.Context) error {
		return socketapi.Call(ctx, desktop, "targets.pair", map[string]string{"name": name, "uri": uri, "deviceName": "test desktop"}, &target)
	})
	return target
}

func TestDesktopComputerManagement(t *testing.T) {
	from, to := syncStore(t), syncStore(t)
	prompt := "test"
	id := syncSession(t, to, prompt)
	devices, offer := peerGateway(t, to, nil)
	desktop := peerDesktop(t, from)
	first := pairDesktop(t, desktop, devices, offer, "desk")
	call := func(method string, input, out any) error {
		return socketapi.Call(t.Context(), desktop, method, input, out)
	}
	if first.MachineID != to.MachineID() || first.Name != "desk" || first.Scope != wire.Full {
		t.Fatal(first)
	}
	ref := map[string]any{"name": first.Name, "deviceId": first.DeviceID}
	if err := devices.SetScope(first.DeviceID, wire.ReadOnly); err != nil {
		t.Fatal(err)
	}
	var targets json.RawMessage
	if err := call("targets.list", nil, &targets); err != nil || strings.Contains(string(targets), "pin") || strings.Contains(string(targets), "token") || !strings.Contains(string(targets), first.DeviceID) {
		t.Fatal("invalid target list", err)
	}
	var overview targetOverview
	if err := call("targets.check", ref, &overview); err != nil || overview.Scope != wire.ReadOnly || len(overview.Sessions) != 1 || overview.Sessions[0].ID != id {
		t.Fatal(overview, err)
	}
	ref["id"] = id
	var detail targetDetails
	if err := call("targets.session", ref, &detail); err != nil || detail.ID != id || detail.Output != prompt {
		t.Fatal(detail, err)
	}
	ref["id"] = syncSession(t, to, strings.Repeat("a", mobileTextLimit+1))
	if err := call("targets.session", ref, &detail); err != nil || !detail.Truncated {
		t.Fatal("lost truncation flag", err)
	}
	delete(ref, "id")
	if err := call("sync.pull", ref, nil); err != nil {
		t.Fatal(err)
	}
	if err := call("targets.remove", ref, nil); err != nil {
		t.Fatal(err)
	}
	second := pairDesktop(t, desktop, devices, offer, "desk")
	if second.DeviceID == first.DeviceID {
		t.Fatal("retained registration")
	}
	for _, op := range []string{"targets.remove", "targets.check", "targets.run", "targets.answer", "sync.pull", "sync.set"} {
		if op == "sync.set" {
			ref["enabled"] = true
		}
		err := call(op, ref, nil)
		var rpc *socketapi.Error
		if !errors.As(err, &rpc) || rpc.Code != "conflict" {
			t.Fatalf("old selection %s: %v", op, err)
		}
	}
	var statuses []state.SyncStatus
	if err := call("sync.status", nil, &statuses); err != nil || len(statuses) != 1 || statuses[0].DeviceID != second.DeviceID || statuses[0].LastSuccess != "" || statuses[0].Enabled {
		t.Fatalf("stale status %v %v", statuses, err)
	}
}

func TestDesktopRunAndLostSendHandle(t *testing.T) {
	from, to := syncStore(t), syncStore(t)
	fake := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexec /bin/sleep 20\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CODEX_BIN", fake)
	project, err := to.SaveProject("", domain.Project{Name: "desk", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ui, err := app.NewUI(t.Context(), to, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ui.Close)
	devices, offer := peerGateway(t, to, ui)
	client := peerDesktop(t, from)
	target := pairDesktop(t, client, devices, offer, "lab")
	input := map[string]any{"name": target.Name, "deviceId": target.DeviceID, "projectId": project.ID, "prompt": "hello", "permissionMode": "sandbox_workspace_write", "provider": "codex"}
	run := func(out *targetSent) error { return socketapi.Call(t.Context(), client, "targets.run", input, out) }
	var sent targetSent
	if err := run(&sent); err == nil {
		t.Fatal("disallowed project started")
	}
	if err := to.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	input["permissionMode"] = "inherit"
	if err := run(&sent); err != nil || sent.ID == "" || !sent.Sent || sent.Problem != "" {
		t.Fatalf("inherited run failed %+v %v", sent, err)
	}
	input["permissionMode"] = "sandbox_workspace_write"
	delete(input, "provider")
	delete(input, "prompt")
	input["draft"] = map[string]any{"provider": "codex", "prompt": "new composer", "model": "fixture-model", "effort": "high", "fast": true}
	var accepted targetSent
	if err := run(&accepted); err != nil || accepted.ID == sent.ID || !accepted.Sent {
		t.Fatalf("remote run %+v %v", accepted, err)
	}
	if err := to.Read(func(tx *state.Tx) error {
		thread, err := tx.Get(accepted.ID, nil)
		if err != nil {
			return err
		}
		if thread.Model == nil || *thread.Model != "fixture-model" || string(thread.Effort) != "\"high\"" || thread.Fast == nil || !*thread.Fast {
			t.Fatal("remote model settings were lost")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	delete(input, "draft")
	input["prompt"] = "hello"
	// A rejected send must preserve the session ID for inspection.
	registration, err := remote.LoadTarget(from.Root(), target.Name)
	if err != nil {
		t.Fatal(err)
	}
	owner := remote.NewClient(registration)
	defer owner.Close()
	var draft mutationResult
	if err := owner.RPC(t.Context(), "threads.createDraft", map[string]any{"projectId": project.ID, "draft": map[string]string{"provider": "codex", "prompt": "draft"}}, &draft); err != nil {
		t.Fatal(err)
	}
	if err := to.SetRemoteProjectExecution(project.ID, false); err != nil {
		t.Fatal(err)
	}
	if rejected := sendTargetDraft(t.Context(), owner, draft.ID, draft.DraftGeneration); rejected.Sent || rejected.ID != draft.ID || rejected.Problem == "" {
		t.Fatalf("lost draft id on send rejection %+v", rejected)
	}
	if err := to.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	input["provider"] = "claude"
	input["permissionMode"] = "claude_dont_ask"
	if err := run(&accepted); err == nil {
		t.Fatal("allowed local-only mode")
	}
}

func TestPairingChecksPrefixesBeforeSavingLocalIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, peerName, peerPrefix string
		registered                 bool
	}{
		{"announced prefix", "Studio", "d", false},
		{"legacy peer", "◆開発Desk", "", false},
		{"legacy peer and existing registration", "Studio", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, to := syncStore(t), syncStore(t)
			if tc.registered {
				_, existing := pairSyncPeer(t, from, syncStore(t), "existing")
				if err := from.SaveSyncStatus(existing.DeviceID, state.SyncStatus{
					Name: existing.Name, MachineID: existing.MachineID, MachinePrefix: "s",
				}); err != nil {
					t.Fatal(err)
				}
			}
			if err := saveRemoteConfig(to, remoteConfig{}, remoteConfig{MachineName: tc.peerName, MachinePrefix: tc.peerPrefix}); err != nil {
				t.Fatal(err)
			}
			devices, offer := peerGateway(t, to, nil)
			code, err := devices.PairCode(time.Now())
			if err != nil {
				t.Fatal(err)
			}
			uri := "shiori-pair://v1?" + url.Values{"url": {offer.URL}, "pin": {offer.Pin}, "code": {code}}.Encode()
			var pairErr error
			approveTestPairing(t, devices, func(ctx context.Context) error {
				_, pairErr = pairTarget(ctx, from, pairTargetRequest{"peer", uri, "Desktop"})
				return nil
			})
			if pairErr == nil || !strings.Contains(pairErr.Error(), "prefix already in use") {
				t.Errorf("expected a prefix conflict, got %v", pairErr)
			}
			if config, err := readRemoteConfig(from.Root()); err != nil || config != (remoteConfig{}) {
				t.Errorf("local config changed after rejection: %+v, %v", config, err)
			}
			if _, err := remote.LoadTarget(from.Root(), "peer"); !errors.Is(err, remote.ErrUnknownTarget) {
				t.Error("saved target with conflicting prefix")
			}
		})
	}
}

func TestRefuseSelfPairingBeforeSavingTarget(t *testing.T) {
	store := syncStore(t)
	devices, offer := peerGateway(t, store, nil)
	code, err := devices.PairCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	uri := "shiori-pair://v1?" + url.Values{"url": {offer.URL}, "pin": {offer.Pin}, "code": {code}}.Encode()
	var pairErr error
	approveTestPairing(t, devices, func(ctx context.Context) error {
		_, pairErr = pairTarget(ctx, store, pairTargetRequest{"self", uri, "local"})
		return nil
	})
	grants, err := devices.List()
	if err != nil || len(grants) != 1 || pairErr == nil || !strings.Contains(pairErr.Error(), grants[0].ID) {
		t.Fatalf("no revocation guidance: %v %v", pairErr, err)
	}
	if _, err := remote.LoadTarget(store.Root(), "self"); !errors.Is(err, remote.ErrUnknownTarget) {
		t.Fatal("self target saved")
	}
	if err := store.Update(func(*state.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	// Reusing the same machine identity on a separate installation has a
	// different outcome than scanning this installation's own code.
	other := syncStore(t)
	path := filepath.Join(other.Root(), "local", "machine.json")
	if err := os.WriteFile(path, []byte(`{"id":"`+store.MachineID()+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	other, err = state.Open(other.Root())
	if err != nil {
		t.Fatal(err)
	}
	code, err = devices.PairCode(time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	uri = "shiori-pair://v1?" + url.Values{"url": {offer.URL}, "pin": {offer.Pin}, "code": {code}}.Encode()
	approveTestPairing(t, devices, func(ctx context.Context) error {
		_, pairErr = pairTarget(ctx, other, pairTargetRequest{"duplicate", uri, "duplicate"})
		return nil
	})
	if pairErr == nil || !strings.Contains(pairErr.Error(), "Duplicate machine ID") {
		t.Fatal(pairErr)
	}
	other, err = state.Open(other.Root())
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Update(func(*state.Tx) error { t.Fatal("wrote with duplicate ID"); return nil }); err == nil {
		t.Fatal("missing persistent writer stop")
	}
}

func TestMobileActionPermissions(t *testing.T) {
	store := syncStore(t)
	project, err := store.SaveProject("", domain.Project{Name: "desk", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	devices, err := remote.OpenDevices(store)
	if err != nil {
		t.Fatal(err)
	}
	device, token := pairTestDevice(t, devices)
	c := &commandLine{store: store, daemonMode: true}
	methods := c.uiMethods(nil, func(err error) { t.Error(err) })
	methods["threads.get"] = func(context.Context, json.RawMessage) (any, *socketapi.Error) {
		stop, answer := true, true
		return threadDetails{Thread: domain.Thread{Cwd: project.Cwd, Status: "waiting_permission"}, executionInfo: executionInfo{CanStop: &stop, CanAnswerPermission: &answer}}, nil
	}
	call := gatewayCall(t, newRemoteGateway(store, devices, "test", c.httpsMethods(nil, methods), func(err error) { t.Error(err) }))
	check := func(scope wire.Scope, stop, answer bool) {
		t.Helper()
		if err := devices.SetScope(device.ID, scope); err != nil {
			t.Fatal(err)
		}
		result, reason := call(token, "threads.getMobile", map[string]string{"id": "test"})
		var info executionInfo
		if reason != "" || json.Unmarshal(result, &info) != nil || info.CanStop == nil || *info.CanStop != stop || info.CanAnswerPermission == nil || *info.CanAnswerPermission != answer {
			t.Fatalf("scope %s: %s %s", scope, reason, result)
		}
	}
	check(wire.Full, false, false)
	if err := store.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	check(wire.ReadOnly, false, false)
	check(wire.Execute, true, false)
	check(wire.Full, true, true)
}

func TestDesktopSyncGrantFile(t *testing.T) {
	store := syncStore(t)
	dir := filepath.Join(store.Root(), "local", "sync")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "grant.json"), []byte(`{"name":"desk","machineId":"peer","enabled":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.ReadSyncStatus("grant", "desk", "peer")
	if err != nil || !s.Enabled || s.DeviceID != "grant" {
		t.Fatal(s, err)
	}
	s, err = store.ReadSyncStatus("grant", "desk", "another")
	if err != nil || s.Enabled {
		t.Fatal("reused old grant", err)
	}
}

func TestDeviceSharingNameAndAutomaticSync(t *testing.T) {
	from, to := syncStore(t), syncStore(t)
	syncSession(t, to, "shared")
	owner := peerDesktop(t, to)
	var status struct {
		Enabled, HandoffWrites bool
		MachineName            string
	}
	rename := func(name string) {
		t.Helper()
		if err := socketapi.Call(t.Context(), owner, "remote.sharing", map[string]string{"action": "rename", "machineName": name}, &status); err != nil || status.Enabled || status.MachineName != name || status.HandoffWrites {
			t.Fatal("renaming must not start sharing or enable writes", status, err)
		}
	}
	rename("Office Mac")
	var localRows []listItem
	if err := socketapi.Call(t.Context(), owner, "threads.list", nil, &localRows); err != nil || len(localRows) != 1 || localRows[0].Name != "Office Mac" || localRows[0].Prefix != "" {
		t.Fatal(localRows, err)
	}
	devices, offer := peerGateway(t, to, nil)
	desktop := peerDesktop(t, from)
	target := pairDesktop(t, desktop, devices, offer, "")
	if target.Name == "" || target.MachineName != "Office Mac" || target.MachineID != to.MachineID() {
		t.Fatal(target)
	}
	var syncState state.SyncStatus
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var err error
		syncState, err = from.ReadSyncStatus(target.DeviceID, target.Name, target.MachineID)
		if err != nil {
			t.Fatal(err)
		}
		if syncState.LastSuccess != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !syncState.Enabled || syncState.Imported == 0 || syncState.MachineName != "Office Mac" {
		t.Fatal(syncState)
	}
	rename("開発機")
	ref := map[string]string{"name": target.Name, "deviceId": target.DeviceID}
	if err := socketapi.Call(t.Context(), desktop, "sync.pull", ref, nil); err != nil {
		t.Fatal(err)
	}
	var list []targetInfo
	if err := socketapi.Call(t.Context(), desktop, "targets.list", nil, &list); err != nil || len(list) != 1 || list[0].MachineName != "開発機" || list[0].Name != target.Name || list[0].DeviceID != target.DeviceID {
		t.Fatal(list, err)
	}
	if target.MachinePrefix != "o" || syncState.MachinePrefix != "o" || list[0].MachinePrefix != "o" {
		t.Fatal(target, syncState, list)
	}
	renameWithPrefix := func(client *connect.Client, name, prefix string) error {
		return socketapi.Call(t.Context(), client, "remote.sharing", map[string]string{"action": "rename", "machineName": name, "machinePrefix": prefix}, &status)
	}
	if err := renameWithPrefix(desktop, "Desk", "O"); err == nil {
		t.Fatal("accepted duplicate prefix")
	}
	for _, invalid := range []string{"", "開", "x3a", "_", "k "} {
		if err := renameWithPrefix(owner, "開発機", invalid); err == nil {
			t.Fatalf("accepted invalid prefix %q", invalid)
		}
	}
	if err := renameWithPrefix(owner, "開発機", "M2"); err != nil {
		t.Fatal(err)
	}
	if err := socketapi.Call(t.Context(), desktop, "sync.pull", ref, nil); err != nil {
		t.Fatal(err)
	}
	var rows []listItem
	if err := socketapi.Call(t.Context(), desktop, "threads.list", nil, &rows); err != nil || len(rows) != 1 || rows[0].Prefix != "m2" {
		t.Fatal(rows, err)
	}
	var detail domain.Thread
	if err := socketapi.Call(t.Context(), desktop, "threads.get", map[string]string{"id": "M2#:" + rows[0].ShortID}, &detail); err != nil || detail.ID != rows[0].ID || detail.OwnerPrefix != "m2" {
		t.Fatal(detail, err)
	}
	if err := socketapi.Call(t.Context(), desktop, "threads.get", map[string]string{"id": "o#:" + rows[0].ShortID}, &detail); err == nil {
		t.Fatal("resolved stale prefix")
	}
	if err := socketapi.Call(t.Context(), desktop, "targets.remove", ref, nil); err != nil {
		t.Fatal(err)
	}
}
