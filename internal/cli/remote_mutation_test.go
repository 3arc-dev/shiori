package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	ui, err := app.NewUI(context.Background(), store, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	c := &commandLine{store: store}
	localMethods := c.uiMethods(ui, func(error) {})
	c.addRemoteProjectMethods(localMethods)
	if localMethods["remoteProjects.set"] == nil {
		t.Fatal("local remoteProjects.set is missing")
	}
	methods := c.remoteMutationMethods(ui, c.uiMethods(ui, func(error) {}))
	devices, err := remote.OpenDevices(filepath.Join(root, "local/devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, err := devices.PairCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	device, token, err := devices.Exchange(code, "dummy", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(root, "events/remote-audit.jsonl")
	gateway := &remote.Gateway{Devices: devices, Methods: methods, Audit: &remote.Audit{Path: auditPath}}
	call := func(token, method string, params any) (int, map[string]json.RawMessage) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"v": 1, "id": 1, "method": method, "params": params})
		req := httptest.NewRequest("POST", "/rpc", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, req)
		var result map[string]json.RawMessage
		if w.Code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, result
	}
	check := func(method string, params any, expected string) map[string]json.RawMessage {
		t.Helper()
		status, r := call(token, method, params)
		if status != 200 {
			t.Fatalf("%s status %d", method, status)
		}
		var e struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(r["error"], &e)
		if e.Code != expected {
			t.Fatalf("%s error %s expected %s", method, e.Code, expected)
		}
		return r
	}
	draft := map[string]any{"provider": "codex", "prompt": "secret prompt"}
	check("threads.createDraft", map[string]any{"projectId": project.Name, "draft": draft}, "not_found")
	check("threads.createDraft", map[string]any{"projectId": project.ID, "cwd": "", "draft": draft}, "invalid_params")
	check("threads.createDraft", map[string]any{"projectId": project.ID, "additionalDirs": []string{}, "draft": draft}, "invalid_params")
	created := check("threads.createDraft", map[string]any{"projectId": project.ID, "draft": draft}, "")
	var result mutationResult
	if err := json.Unmarshal(created["result"], &result); err != nil || result.ID == "" {
		t.Fatal(string(created["result"]), err)
	}
	save := map[string]any{"id": result.ID, "expectedDraftGeneration": result.DraftGeneration, "draft": draft}
	check("threads.saveDraft", map[string]any{"id": result.ID, "draft": draft}, "invalid_params")
	check("threads.saveDraft", map[string]any{"id": result.ID, "expectedDraftGeneration": result.DraftGeneration, "cwd": "", "draft": draft}, "invalid_params")
	check("threads.saveDraft", map[string]any{"id": result.ID, "expectedDraftGeneration": result.DraftGeneration, "CWD": t.TempDir(), "draft": draft}, "invalid_params")
	saved := check("threads.saveDraft", save, "")
	var next mutationResult
	if err := json.Unmarshal(saved["result"], &next); err != nil {
		t.Fatal(err)
	}
	check("threads.saveDraft", save, "conflict")
	attached := check("threads.createDraft", map[string]any{"projectId": project.ID, "draft": map[string]any{
		"provider": "codex", "prompt": "initial", "attachments": []domain.Attachment{{Text: "existing attachment"}},
	}}, "")
	var attachedDraft mutationResult
	if err := json.Unmarshal(attached["result"], &attachedDraft); err != nil {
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
	if err := json.Unmarshal(archived["result"], &archivedResult); err != nil || archivedResult.ID != attachedDraft.ID {
		t.Fatalf("archive result: %s (%v)", archived["result"], err)
	}
	check("threads.unarchive", map[string]any{"id": attachedDraft.ID}, "forbidden")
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
			_, response := call(token, "threads.saveDraft", concurrent)
			var rpcError struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(response["error"], &rpcError)
			codes <- rpcError.Code
		}()
	}
	first, second := <-codes, <-codes
	if !((first == "" && second == "conflict") || (first == "conflict" && second == "")) {
		t.Fatalf("concurrent saves: %q, %q", first, second)
	}
	check("threads.send", map[string]any{"id": result.ID}, "invalid_params")
	check("threads.send", map[string]any{"id": result.ID, "draftGeneration": result.DraftGeneration}, "forbidden")
	check("remoteProjects.set", map[string]any{"projectId": project.ID, "allow": true}, "forbidden")
	check("remoteProjects.get", map[string]any{}, "forbidden")
	configPath := filepath.Join(root, "local", "config.json")
	initial := `{"other":{"keep":42},"remoteProjects":{"` + project.ID + `":{"otherSetting":"keep"},"other-project":{"remoteAllowInherit":true}}}`
	if err := os.WriteFile(configPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	setLocal := func(id string, allow bool) *socketapi.Error {
		raw, _ := json.Marshal(map[string]any{"projectId": id, "allow": allow})
		_, rpcErr := localMethods["remoteProjects.set"](context.Background(), raw)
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
	if err := json.Unmarshal(allowedDraft["result"], &allowed); err != nil {
		t.Fatal(err)
	}
	otherProject, err := store.SaveProject("", domain.Project{Name: "other", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	otherDraft := check("threads.createDraft", map[string]any{"projectId": otherProject.ID, "draft": draft}, "")
	var other mutationResult
	if err := json.Unmarshal(otherDraft["result"], &other); err != nil {
		t.Fatal(err)
	}
	check("threads.send", map[string]any{"id": other.ID, "draftGeneration": other.DraftGeneration}, "forbidden")
	if _, err := app.StartCLI(store, other.ID, other.DraftGeneration); err != nil {
		t.Fatal(err)
	}
	check("threads.archive", map[string]any{"id": other.ID}, "conflict")
	dangerDraft := check("threads.createDraft", map[string]any{"projectId": project.ID, "permissionMode": "sandbox_danger_full_access", "draft": draft}, "")
	var danger mutationResult
	if err := json.Unmarshal(dangerDraft["result"], &danger); err != nil {
		t.Fatal(err)
	}
	check("threads.send", map[string]any{"id": danger.ID, "draftGeneration": danger.DraftGeneration}, "forbidden")
	startedAllowed := check("threads.send", map[string]any{"id": allowed.ID, "draftGeneration": allowed.DraftGeneration}, "")
	if err := json.Unmarshal(startedAllowed["result"], &allowed); err != nil || !domain.ValidID(allowed.TurnID) {
		t.Fatalf("send result: %s (%v)", startedAllowed["result"], err)
	}
	check("threads.send", map[string]any{"id": allowed.ID, "draftGeneration": allowed.DraftGeneration}, "conflict")
	check("threads.enqueue", map[string]any{"id": allowed.ID, "prompt": "next"}, "invalid_params")
	check("threads.enqueue", map[string]any{"id": allowed.ID, "turnId": result.ID, "prompt": "next"}, "conflict")
	if err := store.Update(func(tx *state.Tx) error { return tx.SetPermissionMode(result.ID, "sandbox_workspace_write") }); err != nil {
		t.Fatal(err)
	}
	check("threads.send", map[string]any{"id": result.ID, "draftGeneration": result.DraftGeneration}, "conflict")
	check("threads.stop", map[string]any{"id": result.ID}, "invalid_params")
	check("threads.stop", map[string]any{"id": result.ID, "turnId": result.ID}, "conflict")
	check("threads.answerPermission", map[string]any{"id": result.ID, "turnId": result.ID, "requestId": "wrong", "optionId": "allow"}, "conflict")
	check("projects.add", map[string]any{}, "forbidden")

	fakePi := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(fakePi, []byte("#!/bin/sh\nexec /bin/sleep 20\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_PI_BIN", fakePi)
	piDraft := check("threads.createDraft", map[string]any{"projectId": project.ID, "draft": map[string]any{"provider": "pi", "prompt": "test"}}, "")
	var pi mutationResult
	if err := json.Unmarshal(piDraft["result"], &pi); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error { return tx.SetPermissionMode(pi.ID, "tools_read_only") }); err != nil {
		t.Fatal(err)
	}
	started := check("threads.send", map[string]any{"id": pi.ID, "draftGeneration": pi.DraftGeneration}, "")
	if err := json.Unmarshal(started["result"], &pi); err != nil || !domain.ValidID(pi.TurnID) {
		t.Fatalf("send result: %s (%v)", started["result"], err)
	}
	check("threads.stop", map[string]any{"id": pi.ID, "turnId": result.ID}, "conflict")
	check("threads.stop", map[string]any{"id": pi.ID, "turnId": pi.TurnID}, "")

	check("devices.unregister", map[string]any{"deviceId": device.ID}, "invalid_params")
	check("devices.unregister", map[string]any{}, "")
	if status, _ := call(token, "threads.saveDraft", save); status != 401 {
		t.Fatalf("revoked status %d", status)
	}
	if status, _ := call(strings.Repeat("x", 43), "threads.saveDraft", save); status != 401 {
		t.Fatalf("unauthenticated status %d", status)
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
			case "at", "deviceId", "method", "threadId", "turnId", "resultCode":
			default:
				t.Fatalf("audit field %s", key)
			}
		}
	}
	if !archiveAudited {
		t.Error("archive success was not audited")
	}
}
