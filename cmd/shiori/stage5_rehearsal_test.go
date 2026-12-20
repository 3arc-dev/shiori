package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func snapshotDirHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		out[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestStage5SyntheticMigrationVerificationAndRollbackRehearsal(t *testing.T) {
	f := newFixture(t)
	var webhookHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	legacy := filepath.Join(f.root, "legacy")
	backup := filepath.Join(f.root, "backup")
	migrated := filepath.Join(f.root, "migrated")
	work := filepath.Join(f.root, "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}

	writeJSONFile := func(path string, v any) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Build synthetic legacy TS state (completed, archived, active+permission, draft).
	tCompleted := map[string]any{
		"id": "11111111-1111-4111-8111-111111111111", "title": "Completed thread", "provider": "codex", "cwd": work,
		"createdAt": "2026-01-01T00:00:00.000Z", "updatedAt": "2026-01-01T00:05:00.000Z",
		"status": "idle", "permissionMode": "read_only",
		"turns": []any{map[string]any{
			"id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "prompt": "Test prompt", "sentAt": "2026-01-01T00:01:00.000Z", "status": "completed",
			"events": []any{
				map[string]any{"type": "tool", "name": "shell", "status": "completed", "input": "ls", "output": "ok"},
				map[string]any{"type": "text", "text": "Final response"},
			},
		}},
	}
	// Keep the fixture within the retention window when the CLI sweeps archives.
	t.Setenv("SHIORI_ARCHIVE_RETENTION_DAYS", "30")
	tArchived := map[string]any{
		"id": "22222222-2222-4222-8222-222222222222", "title": "Archived", "provider": "pi", "cwd": work,
		"createdAt": "2026-01-02T00:00:00.000Z", "updatedAt": "2026-01-02T00:05:00.000Z",
		"archivedAt": domain.Timestamp(time.Now().Add(-24 * time.Hour)), "status": "idle", "permissionMode": "read_only", "turns": []any{},
	}
	tWaiting := map[string]any{
		"id": "33333333-3333-4333-8333-333333333333", "title": "Awaiting approval", "provider": "agy", "cwd": work,
		"createdAt": "2026-01-03T00:00:00.000Z", "updatedAt": "2026-01-03T00:05:00.000Z",
		"status": "waiting_permission", "permissionMode": "ask", "runnerPid": 999999,
		"turns": []any{map[string]any{
			"id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "prompt": "Please verify", "sentAt": "2026-01-03T00:01:00.000Z", "status": "running",
			"events": []any{map[string]any{
				"type": "permission", "requestId": "req-1", "title": "Run",
				"options": []any{map[string]any{"optionId": "allow", "name": "Allow"}},
			}},
		}},
	}
	tDraft := map[string]any{
		"id": "44444444-4444-4444-8444-444444444444", "title": "Draft", "provider": "agy", "cwd": work,
		"createdAt": "2026-01-04T00:00:00.000Z", "updatedAt": "2026-01-04T00:05:00.000Z",
		"status": "draft", "permissionMode": "read_only", "turns": []any{},
		"draft": map[string]any{"prompt": "Draft prompt", "provider": "agy", "model": nil},
	}
	for _, item := range []map[string]any{tCompleted, tArchived, tWaiting, tDraft} {
		writeJSONFile(filepath.Join(legacy, "threads", item["id"].(string)+".json"), item)
	}
	writeJSONFile(filepath.Join(legacy, "projects.json"), map[string]any{
		"projects": []any{map[string]any{
			"id": "55555555-5555-4555-8555-555555555555", "name": "rehearsal", "cwd": work,
			"defaultPermissionMode": "read_only", "createdAt": "2026-01-01T00:00:00.000Z",
		}},
	})
	writeJSONFile(filepath.Join(legacy, "config.json"), map[string]any{
		"webhook": map[string]any{"url": srv.URL},
	})
	existingCompletion, _ := json.Marshal(domain.Completion{
		Event: "turn.finished", Timestamp: "2026-01-01T00:05:00.000Z",
		ThreadID: "11111111-1111-4111-8111-111111111111", TurnID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		Provider: "codex", Status: "completed", ThreadStatus: "idle", Cwd: work, ExitCode: 0,
	})
	if err := os.MkdirAll(filepath.Join(legacy, "events"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "events", "completions.jsonl"),
		append(append(existingCompletion, '\n'), []byte(`{"broken":`)...), 0600); err != nil {
		t.Fatal(err)
	}

	// 2. Copy legacy -> backup and verify hashes match.
	legacyHashes := snapshotDirHashes(t, legacy)
	for rel := range legacyHashes {
		src := filepath.Join(legacy, rel)
		dst := filepath.Join(backup, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	backupHashes := snapshotDirHashes(t, backup)
	if len(backupHashes) != len(legacyHashes) {
		t.Fatalf("backup file count mismatch: %d vs %d", len(backupHashes), len(legacyHashes))
	}
	for k, v := range legacyHashes {
		if backupHashes[k] != v {
			t.Fatalf("backup hash mismatch for %s", k)
		}
	}

	// 3. Migrate backup -> migrated and verify criteria.
	t.Setenv("SHIORI_STATE_DIR", migrated)
	var report struct {
		Sessions, Turns, Projects, Completions, Stopped int
	}
	if err := json.Unmarshal(f.call("migrate", "--from", backup, "--to", migrated, "--json"), &report); err != nil {
		t.Fatal(err)
	}
	if report.Sessions != 4 || report.Projects != 1 || report.Completions != 1 || report.Stopped != 1 {
		t.Fatalf("unexpected migration report: %+v", report)
	}

	var list []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(f.call("list", "--json"), &list); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(list))
	for _, item := range list {
		ids = append(ids, item.ID)
	}
	sort.Strings(ids)
	// The archived thread (2222...) appears only with --archived.
	wantIDs := []string{
		"11111111-1111-4111-8111-111111111111",
		"33333333-3333-4333-8333-333333333333",
		"44444444-4444-4444-8444-444444444444",
	}
	if strings.Join(ids, ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("migrated IDs mismatch: got %v want %v", ids, wantIDs)
	}
	var archivedList []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(f.call("list", "--json", "--archived"), &archivedList); err != nil {
		t.Fatal(err)
	}
	if len(archivedList) != 1 || archivedList[0].ID != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("archived list mismatch: %+v", archivedList)
	}

	// Verify permission cancellation and tool output preservation.
	var waiting domain.Thread
	if err := json.Unmarshal(f.call("show", "33333333-3333-4333-8333-333333333333", "--json"), &waiting); err != nil {
		t.Fatal(err)
	}
	if waiting.Status != "stopped" || waiting.Turns[0].Events[0]["decision"] != "cancelled" {
		t.Fatalf("waiting thread not reconciled properly: %+v", waiting)
	}
	var completed domain.Thread
	if err := json.Unmarshal(f.call("show", "11111111-1111-4111-8111-111111111111", "--json", "--with-tool-logs"), &completed); err != nil {
		t.Fatal(err)
	}
	if completed.Turns[0].Events[0]["output"] != "ok" {
		t.Fatalf("tool output lost: %+v", completed.Turns[0].Events[0])
	}
	// Migration and reads must never fire webhooks.
	if webhookHits.Load() != 0 {
		t.Fatalf("webhook fired during migration/read: %d", webhookHits.Load())
	}

	// 4. UI edits CLI draft, CLI reads it back, then delete test draft.
	link := strings.TrimSpace(string(f.call("draft", "--provider", "agy", "--cwd", work, "cli initial")))
	testDraftID := strings.TrimPrefix(link, "shiori://thread/")
	socket, cmd, _ := f.ui()
	socket.call("threads.saveDraft", map[string]any{
		"id":    testDraftID,
		"draft": map[string]any{"provider": "agy", "prompt": "ui edited"},
	}, "", nil)
	var edited domain.Thread
	if err := json.Unmarshal(f.call("show", testDraftID, "--json"), &edited); err != nil || edited.Draft == nil || edited.Draft.Prompt != "ui edited" {
		t.Fatalf("CLI did not see UI draft edit: %+v %v", edited, err)
	}
	socket.call("threads.delete", map[string]string{"id": testDraftID}, "", nil)
	_ = socket.conn.Close()
	if err := waitForExit(t, cmd); err != nil {
		t.Fatal(err)
	}

	// 5. One synthetic completion appends exactly 1 line to completions.jsonl.
	_ = f.call("run", "--provider", "codex", "--cwd", work, "synthetic completion")
	compBytes, err := os.ReadFile(filepath.Join(migrated, "events", "completions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(compBytes)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 completion lines (1 migrated + 1 new), got %d:\n%s", len(lines), compBytes)
	}

	// 6. Rollback rehearsal: move migrated aside and verify backup matches original legacy byte-for-byte.
	stashed := filepath.Join(f.root, "migrated-rollback")
	if err := os.Rename(migrated, stashed); err != nil {
		t.Fatal(err)
	}
	afterRollback := snapshotDirHashes(t, backup)
	for k, v := range legacyHashes {
		if afterRollback[k] != v {
			t.Fatalf("backup changed during migration/rollback: %s", k)
		}
	}
}
