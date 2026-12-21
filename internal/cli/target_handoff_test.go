package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func TestDesktopHandoffPreviewRecoveryAndSend(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	source, from, to := syncStore(t), syncStore(t), syncStore(t)
	parent := syncSession(t, source, "What remains")
	_, sourceRef := pairSyncPeer(t, from, source, "source")
	desktop := peerDesktop(t, from)
	must(socketapi.Call(ctx, desktop, "sync.pull", map[string]string{"name": sourceRef.Name, "deviceId": sourceRef.DeviceID}, nil))
	fake := filepath.Join(t.TempDir(), "codex")
	must(os.WriteFile(fake, []byte("#!/bin/sh\nexec /bin/sleep 20\n"), 0755))
	t.Setenv("SHIORI_CODEX_BIN", fake)
	ui, err := app.NewUI(ctx, to, func(error) {})
	must(err)
	defer ui.Close()
	project, err := to.SaveProject("", domain.Project{Name: "work", Cwd: t.TempDir()})
	must(err)
	must(to.SetRemoteProjectExecution(project.ID, true))
	must(to.SetHandoffWrites(true))
	devices, offer := peerGateway(t, to, ui)
	target := pairDesktop(t, desktop, devices, offer, "other")
	ref := map[string]string{"name": target.Name, "deviceId": target.DeviceID}
	args := map[string]any{"name": target.Name, "deviceId": target.DeviceID, "sourceId": parent, "sourceMachineId": source.MachineID(), "projectId": project.ID, "provider": "codex", "permissionMode": "sandbox_read_only", "turns": 3, "nextInstruction": "Check next steps"}
	preview := func(out *handoffPreview) error {
		return socketapi.Call(ctx, desktop, "targets.prepareHandoff", args, out)
	}
	var v handoffPreview
	if preview(&v) == nil {
		t.Fatal("implicitly used a replica")
	}
	args["snapshot"] = true
	must(devices.SetScope(target.DeviceID, wire.ReadOnly))
	if preview(&v) == nil {
		t.Fatal("read-only project inspection")
	}
	must(devices.SetScope(target.DeviceID, wire.Execute))
	must(preview(&v))
	if v.State != "preview" || v.Size == 0 || !strings.Contains(v.Prompt, "What remains") || !strings.Contains(v.Prompt, "Check next steps") || !v.Snapshot || v.SourceSequence != 2 || v.SourceID != parent || v.HandoffID == "" || v.Digest == "" || v.ID != "" {
		t.Fatal(v)
	}
	restored, err := state.Open(from.Root())
	must(err)
	desktop = peerDesktop(t, restored)
	var saved struct{ Items []state.SavedHandoff }
	must(socketapi.Call(ctx, desktop, "targets.listHandoffs", ref, &saved))
	if len(saved.Items) != 1 || saved.Items[0].HandoffID != v.HandoffID {
		t.Fatal(saved)
	}
	req := map[string]any{"name": target.Name, "deviceId": target.DeviceID, "handoffId": v.HandoffID}
	act := func(action, want string) handoffPreview {
		t.Helper()
		req["action"] = action
		var out handoffPreview
		must(socketapi.Call(ctx, desktop, "targets.handoff", req, &out))
		if out.State != want || out.Prompt != v.Prompt || out.Digest != v.Digest {
			t.Fatalf("%s expected %s got %+v", action, want, out)
		}
		return out
	}
	act("check", "missing")
	req["action"], req["digest"] = "accept", strings.Repeat("a", 64)
	if socketapi.Call(ctx, desktop, "targets.handoff", req, nil) == nil {
		t.Fatal("wrong confirmation digest")
	}
	req["digest"] = v.Digest
	accepted := act("accept", "accepted")
	if accepted.ID == "" || accepted.DraftGeneration != 1 {
		t.Fatal(accepted)
	}
	if act("check", "accepted").ID != accepted.ID || act("accept", "accepted").ID != accepted.ID {
		t.Fatal("changed child after lost response")
	}
	req["id"], req["draftGeneration"] = accepted.ID, 2
	if act("send", "accepted").Problem == "" {
		t.Fatal("generation mismatch was ignored")
	}
	must(to.Read(func(tx *state.Tx) error {
		child, err := tx.Get(accepted.ID, nil)
		if err != nil {
			return err
		}
		if child.Draft == nil || child.Draft.Prompt != v.Prompt || len(child.Turns) != 0 {
			t.Fatal(child)
		}
		return nil
	}))
	req["draftGeneration"] = 1
	if sent := act("send", "sent"); sent.Problem != "" || sent.DraftGeneration != 0 {
		t.Fatal(sent)
	}
	act("check", "sent")
	if act("send", "sent").Problem == "" {
		t.Fatal("allowed duplicate send")
	}
	must(devices.Revoke(target.DeviceID))
	if act("check", "unknown").Problem == "" {
		t.Fatal("revocation silently ignored")
	}
	req["deviceId"] = "other grant"
	if socketapi.Call(ctx, desktop, "targets.handoff", req, nil) == nil {
		t.Fatal("loaded package using a replacement device")
	}
}

func TestHandoffPreviewChecksEncodedSize(t *testing.T) {
	p := state.HandoffPackage{Context: strings.Repeat("a", socketapi.RequestLimit)}
	if _, err := previewPackage(state.OutgoingHandoff{Package: p}); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Fatal(err)
	}
}
