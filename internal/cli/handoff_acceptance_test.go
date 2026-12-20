package cli

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func TestHandoffAcceptanceHTTPS(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	from, to := syncStore(t), syncStore(t)
	parentID := syncSession(t, from, "source output")
	manifest, err := from.HistoryManifest(ctx, from.MachineID(), 0, 0, 0)
	must(err)
	var lastTurnID string
	must(from.Read(func(tx *state.Tx) error {
		parent, err := tx.Get(parentID, nil)
		if err != nil {
			return err
		}
		lastTurnID = parent.Turns[0].ID
		return nil
	}))
	project, err := to.SaveProject("", domain.Project{Name: "target", Cwd: t.TempDir()})
	must(err)
	must(to.SetRemoteProjectExecution(project.ID, true))
	must(to.SetRemoteProjectInherit(project.ID, true))
	fake := filepath.Join(t.TempDir(), "codex")
	must(os.WriteFile(fake, []byte("#!/bin/sh\nexec /bin/sleep 20\n"), 0755))
	t.Setenv("SHIORI_CODEX_BIN", fake)
	ui, err := app.NewUI(ctx, to, func(error) {})
	must(err)
	defer ui.Close()
	_, source := pairSyncPeer(t, to, from, "source")
	desktop := peerDesktop(t, to)
	devices, offer := peerGateway(t, to, ui)
	pairDesktop(t, peerDesktop(t, from), devices, offer, "target")
	target, err := remote.LoadTarget(from.Root(), "target")
	must(err)
	client := remote.NewClient(target)
	defer client.Close()
	must(devices.SetScope(target.DeviceID, wire.Execute))

	const accept = "threads.acceptHandoff"
	const get = "threads.getHandoffAcceptance"
	const writes = "remote.handoffWrites"
	handoffID, err := domain.NewID()
	must(err)
	var inspected struct{ ProjectDigest string }
	must(client.RPC(ctx, "threads.inspectHandoffProject", map[string]string{"projectId": project.ID, "provider": "codex", "permissionMode": "inherit"}, &inspected))
	p := state.HandoffPackage{ProjectDigest: inspected.ProjectDigest,
		HandoffID: handoffID, TargetMachineID: to.MachineID(), ProjectID: project.ID,
		Provider: "codex", PermissionMode: "inherit",
		Parent:         domain.ThreadRef{MachineID: from.MachineID(), ThreadID: parentID},
		SourceSequence: manifest.HighWater, LastTurnID: lastTurnID,
		Context: "reviewed \"context\"\nsecond line", NextInstruction: "Continue the review.",
	}
	query := map[string]string{"handoffId": handoffID}
	check := func(method string, input any, code string) state.HandoffAcceptance {
		t.Helper()
		var result state.HandoffAcceptance
		err := client.RPC(ctx, method, input, &result)
		var failure *socketapi.Error
		if code == "" {
			must(err)
		} else if !errors.As(err, &failure) || failure.Code != code {
			t.Fatalf("%s: got %v, want %s", method, err, code)
		}
		return result
	}
	setWrites := func(action string, consent, want bool) {
		t.Helper()
		params := map[string]any{"action": action}
		if consent {
			params["allReadersUpdated"] = true
		}
		var result struct{ Enabled bool }
		err := socketapi.Call(ctx, desktop, writes, params, &result)
		if action == "enable" && !consent {
			if err == nil {
				t.Fatal("enabled writes without explicit consent")
			}
			return
		}
		must(err)
		if result.Enabled != want {
			t.Fatalf("%s: enabled = %t, want %t", action, result.Enabled, want)
		}
	}
	setWrites("status", false, false)
	if err := client.RPC(ctx, writes, map[string]any{"action": "enable", "allReadersUpdated": true}, nil); err == nil {
		t.Fatal("HTTPS enabled handoff writes")
	}
	setWrites("enable", false, false)
	check(accept, p, "forbidden")
	setWrites("enable", true, true)
	setWrites("status", false, true)
	large := p
	large.Context = strings.Repeat("x", 1<<20)
	check(accept, large, "request_too_large")
	check(get, query, "not_found")
	must(to.SetRemoteProjectExecution(project.ID, false))
	check(accept, p, "forbidden")
	must(to.SetRemoteProjectExecution(project.ID, true))
	must(to.SetRemoteProjectInherit(project.ID, false))
	check(accept, p, "forbidden")
	must(to.SetRemoteProjectInherit(project.ID, true))
	check(get, query, "not_found")

	accepted := check(accept, p, "")
	data, err := json.Marshal(p)
	must(err)
	want := state.HandoffAcceptance{HandoffID: handoffID, State: "accepted", ID: accepted.ID,
		Digest: fmt.Sprintf("%x", sha256.Sum256(data)), DraftGeneration: 1}
	if !domain.ValidID(accepted.ID) || accepted != want {
		t.Fatalf("acceptance = %+v, want %+v", accepted, want)
	}
	assertState := func() {
		t.Helper()
		if got := check(get, query, ""); got != want {
			t.Fatalf("query = %+v, want %+v", got, want)
		}
		if got := check(accept, p, ""); got != want {
			t.Fatalf("retry = %+v, want %+v", got, want)
		}
	}
	assertState()
	changed := p
	changed.NextInstruction += " Changed."
	check(accept, changed, "conflict")
	must(devices.SetScope(target.DeviceID, wire.ReadOnly))
	check(accept, p, "forbidden")
	check(get, query, "forbidden")
	must(devices.SetScope(target.DeviceID, wire.Execute))
	must(to.SetRemoteProjectExecution(project.ID, false))
	check(accept, p, "forbidden")
	check(get, query, "forbidden")
	must(to.SetRemoteProjectExecution(project.ID, true))
	assertState()

	link := domain.HandoffLink{HandoffID: handoffID, Parent: p.Parent,
		Child: domain.ThreadRef{MachineID: to.MachineID(), ThreadID: accepted.ID}}
	mobile := func(id string) mobileDetails {
		t.Helper()
		var detail mobileDetails
		must(client.RPC(ctx, "threads.getMobile", map[string]string{"id": id}, &detail))
		return detail
	}
	child := mobile(accepted.ID)
	quoted, err := json.Marshal(p.Context)
	must(err)
	if child.ParentHandoff == nil || *child.ParentHandoff != link || len(child.Turns) != 0 ||
		child.DraftGeneration != 1 || child.Draft == nil || len(child.Draft.Attachments) != 0 ||
		!strings.Contains(child.Draft.Prompt, string(quoted)) || !strings.Contains(child.Draft.Prompt, p.NextInstruction) {
		t.Fatalf("unexpected child before parent sync: %+v", child)
	}

	must(socketapi.Call(ctx, desktop, "sync.pull", map[string]string{"name": source.Name, "deviceId": source.DeviceID}, nil))
	var items []listItem
	must(client.RPC(ctx, "threads.list", nil, &items))
	if len(items) != 2 {
		t.Fatalf("expected one parent and one child, got %+v", items)
	}
	for _, item := range items {
		switch item.ID {
		case parentID:
			if len(item.ChildHandoffs) != 1 || item.ChildHandoffs[0] != link {
				t.Fatalf("parent links: %+v", item)
			}
		case accepted.ID:
			if item.ParentHandoff == nil || *item.ParentHandoff != link {
				t.Fatalf("child link: %+v", item)
			}
		default:
			t.Fatalf("unexpected session: %+v", item)
		}
	}
	if parent := mobile(parentID); len(parent.ChildHandoffs) != 1 || parent.ChildHandoffs[0] != link {
		t.Fatalf("mobile parent links: %+v", parent.ChildHandoffs)
	}

	send := map[string]any{"id": accepted.ID, "draftGeneration": accepted.DraftGeneration}
	must(to.SetRemoteProjectInherit(project.ID, false))
	check("threads.send", send, "forbidden")
	must(to.SetRemoteProjectInherit(project.ID, true))
	var started mutationResult
	must(client.RPC(ctx, "threads.send", send, &started))
	if started.ID != accepted.ID || !domain.ValidID(started.TurnID) {
		t.Fatalf("send: %+v", started)
	}
	check("threads.send", send, "conflict")
	want.State, want.DraftGeneration = "sent", 0
	assertState()
	if sent := mobile(accepted.ID); len(sent.Turns) != 1 || sent.Turns[0].ID != started.TurnID || sent.Draft != nil {
		t.Fatalf("expected exactly one sent turn: %+v", sent)
	}
	setWrites("disable", false, false)
	setWrites("status", false, false)
	p.HandoffID, err = domain.NewID()
	must(err)
	check(accept, p, "forbidden")
}
