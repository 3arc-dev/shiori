package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestRemoteMutationHTTPBoundaries(t *testing.T) {
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.SaveProject("", domain.Project{Name: "test-project", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "local", "config.json")
	initial := `{"other":{"keep":42},"remoteProjects":{"` + project.ID + `":{"otherSetting":"keep"},"other-project":{"remoteAllowInherit":true}}}`
	if err := os.WriteFile(configPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	ui, err := app.NewUI(context.Background(), store, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	c := &commandLine{store: store}
	localMethods := c.uiMethods(ui, func(error) {})
	c.addRemoteProjectMethods(localMethods)
	if localMethods["executionProjects.set"] == nil {
		t.Fatal("local executionProjects.set is missing")
	}
	methods := c.remoteMutationMethods(ui, c.uiMethods(ui, func(error) {}))
	devices, err := remote.OpenDevices(store)
	if err != nil {
		t.Fatal(err)
	}
	device, token := pairTestDevice(t, devices)
	auditPath := filepath.Join(root, "events/remote-audit.jsonl")
	gateway := &remote.Gateway{MachineID: store.MachineID(), Devices: devices, Methods: methods, Audit: &remote.Audit{Path: auditPath}}
	call := gatewayCall(t, gateway)
	check := func(method string, params any, expected string) json.RawMessage {
		t.Helper()
		result, reason := call(token, method, params)
		if reason != expected {
			t.Fatalf("%s error %q, expected %q", method, reason, expected)
		}
		return result
	}
	draft := map[string]any{"provider": "codex", "prompt": "secret prompt"}
	check("threads.createDraft", map[string]any{"projectId": project.Name, "draft": draft}, "not_found")
	check("threads.createDraft", map[string]any{"projectId": project.ID, "cwd": "", "draft": draft}, "invalid_params")
	check("threads.createDraft", map[string]any{"projectId": project.ID, "additionalDirs": []string{}, "draft": draft}, "invalid_params")
	created := check("threads.createDraft", map[string]any{"projectId": project.ID, "draft": draft}, "")
	var result mutationResult
	if err := json.Unmarshal(created, &result); err != nil || result.ID == "" {
		t.Fatal(string(created), err)
	}
	save := map[string]any{"id": result.ID, "expectedDraftGeneration": result.DraftGeneration, "draft": draft}
	check("threads.saveDraft", map[string]any{"id": result.ID, "draft": draft}, "invalid_params")
	check("threads.saveDraft", map[string]any{"id": result.ID, "expectedDraftGeneration": result.DraftGeneration, "cwd": "", "draft": draft}, "invalid_params")
	check("threads.saveDraft", map[string]any{"id": result.ID, "expectedDraftGeneration": result.DraftGeneration, "CWD": t.TempDir(), "draft": draft}, "invalid_params")
	saved := check("threads.saveDraft", save, "")
	var next mutationResult
	if err := json.Unmarshal(saved, &next); err != nil {
		t.Fatal(err)
	}
	check("threads.saveDraft", save, "conflict")
	attached := check("threads.createDraft", map[string]any{"projectId": project.ID, "draft": map[string]any{
		"provider": "codex", "prompt": "initial", "attachments": []domain.Attachment{{Text: "existing attachment"}},
	}}, "")
	var attachedDraft mutationResult
	if err := json.Unmarshal(attached, &attachedDraft); err != nil {
		t.Fatal(err)
	}
	preserve := map[string]any{"id": attachedDraft.ID, "expectedDraftGeneration": attachedDraft.DraftGeneration,
		"preserveAttachments": true, "draft": map[string]string{"provider": "codex", "prompt": "edited"}}
	check("threads.saveDraft", preserve, "")
	check("threads.saveDraft", preserve, "conflict")
	check("threads.archive", map[string]any{"id": "not a thread ID"}, "invalid_params")
	check("threads.archive", map[string]any{"id": attachedDraft.ID, "title": "unexpected"}, "invalid_params")
	archived := check("threads.archive", map[string]any{"id": attachedDraft.ID}, "")
	var archivedResult mutationResult
	if err := json.Unmarshal(archived, &archivedResult); err != nil || archivedResult.ID != attachedDraft.ID {
		t.Fatalf("archive result: %s (%v)", archived, err)
	}
	check("threads.unarchive", map[string]any{"id": attachedDraft.ID}, "unimplemented")
	if err := store.Read(func(tx *state.Tx) error {
		thread, err := tx.Get(attachedDraft.ID, nil)
		if err != nil {
			return err
		}
		if thread.Draft == nil || thread.Draft.Prompt != "edited" || len(thread.Draft.Attachments) != 1 || thread.Draft.Attachments[0].Text != "existing attachment" {
			t.Errorf("attachment was not preserved: %+v", thread.Draft)
		}
		if domain.StringValue(thread.ArchivedAt) == nil {
			t.Error("thread was not archived")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	concurrent := map[string]any{"id": result.ID, "expectedDraftGeneration": next.DraftGeneration, "draft": draft}
	codes := make(chan string, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, reason := call(token, "threads.saveDraft", concurrent)
			codes <- reason
		}()
	}
	first, second := <-codes, <-codes
	if !((first == "" && second == "conflict") || (first == "conflict" && second == "")) {
		t.Fatalf("concurrent saves: %q, %q", first, second)
	}
	check("threads.send", map[string]any{"id": result.ID}, "invalid_params")
	check("threads.send", map[string]any{"id": result.ID, "draftGeneration": result.DraftGeneration}, "conflict")
	check("remoteProjects.get", map[string]any{}, "unimplemented")
	check("remoteProjects.set", map[string]any{"projectId": project.ID, "allow": true}, "unimplemented")
	check("executionProjects.set", map[string]any{"projectId": project.ID, "allow": true}, "unimplemented")
	check("executionProjects.get", map[string]any{}, "unimplemented")
	setLocal := func(id string, allow bool) *socketapi.Error {
		raw, _ := json.Marshal(map[string]any{"projectId": id, "allow": allow})
		_, rpcErr := localMethods["executionProjects.set"](context.Background(), raw)
		return rpcErr
	}
	if e := setLocal("missing", true); e == nil {
		t.Fatal("unregistered project accepted")
	}
	if e := setLocal(project.ID, true); e != nil {
		t.Fatal(e)
	}
	dataConfig, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(dataConfig, &config); err != nil {
		t.Fatal(err)
	}
	entries := config["remoteProjects"].(map[string]any)
	if config["other"].(map[string]any)["keep"] != float64(42) || entries[project.ID].(map[string]any)["otherSetting"] != "keep" || entries["other-project"].(map[string]any)["remoteAllowInherit"] != true {
		t.Fatalf("configuration lost: %s", dataConfig)
	}
	fakeCodex := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(fakeCodex, []byte("#!/bin/sh\nexec /bin/sleep 20\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_CODEX_BIN", fakeCodex)
	allowedDraft := check("threads.createDraft", map[string]any{"projectId": project.ID, "draft": draft}, "")
	var allowed mutationResult
	if err := json.Unmarshal(allowedDraft, &allowed); err != nil {
		t.Fatal(err)
	}
	otherProject, err := store.SaveProject("", domain.Project{Name: "other", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	check("threads.createDraft", map[string]any{"projectId": otherProject.ID, "draft": draft}, "forbidden")
	if err := store.SetRemoteProjectExecution(otherProject.ID, true); err != nil {
		t.Fatal(err)
	}
	otherDraft := check("threads.createDraft", map[string]any{"projectId": otherProject.ID, "draft": draft}, "")
	var other mutationResult
	if err := json.Unmarshal(otherDraft, &other); err != nil {
		t.Fatal(err)
	}
	if e := setLocal(otherProject.ID, false); e != nil {
		t.Fatal(e)
	}
	check("threads.send", map[string]any{"id": other.ID, "draftGeneration": other.DraftGeneration}, "forbidden")
	if e := setLocal(otherProject.ID, true); e != nil {
		t.Fatal(e)
	}
	if _, err := app.StartCLI(store, other.ID, other.DraftGeneration); err != nil {
		t.Fatal(err)
	}
	check("threads.archive", map[string]any{"id": other.ID}, "conflict")
	dangerDraft := check("threads.createDraft", map[string]any{"projectId": project.ID, "permissionMode": "sandbox_danger_full_access", "draft": draft}, "")
	var danger mutationResult
	if err := json.Unmarshal(dangerDraft, &danger); err != nil {
		t.Fatal(err)
	}
	check("threads.send", map[string]any{"id": danger.ID, "draftGeneration": danger.DraftGeneration}, "forbidden")
	startedAllowed := check("threads.send", map[string]any{"id": allowed.ID, "draftGeneration": allowed.DraftGeneration}, "")
	if err := json.Unmarshal(startedAllowed, &allowed); err != nil || !domain.ValidID(allowed.TurnID) {
		t.Fatalf("send result: %s (%v)", startedAllowed, err)
	}
	check("threads.send", map[string]any{"id": allowed.ID, "draftGeneration": allowed.DraftGeneration}, "conflict")
	if err := store.SetRemoteProjectExecution(project.ID, false); err != nil {
		t.Fatal(err)
	}
	check("threads.stop", map[string]any{"id": allowed.ID, "turnId": allowed.TurnID}, "forbidden")
	check("threads.archive", map[string]any{"id": allowed.ID}, "forbidden")
	check("threads.answerPermission", map[string]any{"id": allowed.ID, "turnId": allowed.TurnID, "requestId": "abc", "optionId": "approve"}, "forbidden")
	check("threads.enqueue", map[string]any{"id": allowed.ID, "turnId": allowed.TurnID, "prompt": "unapproved"}, "forbidden")
	check("threads.saveDraft", map[string]any{"id": result.ID, "draft": draft, "expectedDraftGeneration": next.DraftGeneration}, "forbidden")
	if err := store.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	check("threads.enqueue", map[string]any{"id": allowed.ID, "prompt": "next"}, "invalid_params")
	check("threads.enqueue", map[string]any{"id": allowed.ID, "turnId": result.ID, "prompt": "next"}, "conflict")
	if err := store.Update(func(tx *state.Tx) error { return tx.SetPermissionMode(result.ID, "sandbox_workspace_write") }); err != nil {
		t.Fatal(err)
	}
	check("threads.send", map[string]any{"id": result.ID, "draftGeneration": result.DraftGeneration}, "conflict")
	check("threads.stop", map[string]any{"id": result.ID}, "invalid_params")
	check("threads.stop", map[string]any{"id": result.ID, "turnId": result.ID}, "conflict")
	check("threads.answerPermission", map[string]any{"id": result.ID, "turnId": result.ID, "requestId": "wrong", "optionId": "allow"}, "conflict")
	check("projects.add", map[string]any{}, "unimplemented")

	fakePi := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(fakePi, []byte("#!/bin/sh\nexec /bin/sleep 20\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_PI_BIN", fakePi)
	piDraft := check("threads.createDraft", map[string]any{"projectId": project.ID, "draft": map[string]any{"provider": "pi", "prompt": "test"}}, "")
	var pi mutationResult
	if err := json.Unmarshal(piDraft, &pi); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error { return tx.SetPermissionMode(pi.ID, "tools_read_only") }); err != nil {
		t.Fatal(err)
	}
	started := check("threads.send", map[string]any{"id": pi.ID, "draftGeneration": pi.DraftGeneration}, "")
	if err := json.Unmarshal(started, &pi); err != nil || !domain.ValidID(pi.TurnID) {
		t.Fatalf("send result: %s (%v)", started, err)
	}
	check("threads.stop", map[string]any{"id": pi.ID, "turnId": result.ID}, "conflict")
	check("threads.stop", map[string]any{"id": pi.ID, "turnId": pi.TurnID}, "")

	check("devices.unregister", map[string]any{"deviceId": device.ID}, "invalid_params")
	check("devices.unregister", map[string]any{}, "")
	if _, status := call(token, "threads.saveDraft", save); status != "unauthorized" {
		t.Fatalf("revoked status %s", status)
	}
	if _, status := call(strings.Repeat("x", 43), "threads.saveDraft", save); status != "unauthorized" {
		t.Fatalf("unauthenticated status %s", status)
	}
	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("secret prompt")) || bytes.Contains(data, []byte(token)) {
		t.Fatal("sensitive data in audit")
	}
	archiveAudited := false
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record["deviceId"] != device.ID || record["at"] == "" || record["resultCode"] == "" {
			t.Fatalf("audit: %s", line)
		}
		if record["method"] == "threads.archive" && record["threadId"] == attachedDraft.ID && record["resultCode"] == "ok" {
			archiveAudited = true
		}
		for key := range record {
			switch key {
			case "at", "deviceId", "method", "threadId", "turnId", "resultCode", "scope":
			default:
				t.Fatalf("audit field %s", key)
			}
		}
	}
	if !archiveAudited {
		t.Error("archive success was not audited")
	}
}

func gatewayCall(t *testing.T, gateway *remote.Gateway) func(string, string, any) (json.RawMessage, string) {
	t.Helper()
	srv := httptest.NewTLSServer(gateway)
	t.Cleanup(srv.Close)
	client := connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL))
	return func(token, method string, params any) (json.RawMessage, string) {
		ctx, info := connect.NewClientContext(t.Context())
		if token != "" {
			info.RequestHeader().Set("Authorization", "Bearer "+token)
		}
		var raw json.RawMessage
		err := socketapi.Call(ctx, client, method, params, &raw)
		if err == nil {
			return raw, ""
		}
		var rpc *socketapi.Error
		if errors.As(err, &rpc) {
			return nil, rpc.Code
		}
		if connect.CodeOf(err) == connect.CodeUnimplemented {
			return nil, "unimplemented"
		}
		return nil, err.Error()
	}
}
