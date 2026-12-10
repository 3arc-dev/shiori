package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func writeFixture(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

func migrationThread(id, cwd string, turns []domain.Turn, status string) domain.Thread {
	return domain.Thread{ID: id, Title: "Migration test", Provider: "codex", Cwd: cwd,
		CreatedAt: "2026-01-01T00:00:00.000Z", UpdatedAt: "2026-01-01T00:05:00.000Z",
		Status: status, PermissionMode: "ask", Turns: turns, Model: nil, ProviderSessionID: nil,
		Draft: nil, AvailableCommands: []domain.AvailableCommand{{Name: "compact", Description: "compact"}}}
}

func TestMigratePreservesLegacyStateAndQuarantinesPartialLog(t *testing.T) {
	from := t.TempDir()
	to := filepath.Join(t.TempDir(), "new")
	cwd := t.TempDir()
	completed := domain.Turn{ID: "turn-complete", Prompt: "Completed", SentAt: "2026-01-01T00:01:00.000Z", Status: "completed", Events: []domain.Event{
		{"type": "raw", "line": "legacy"}, {"type": "tool", "name": "shell", "status": "completed", "input": "x"},
	}}
	waiting := domain.Turn{ID: "turn-waiting", Prompt: "Allow", SentAt: "2026-01-01T00:02:00.000Z", Status: "running", Events: []domain.Event{
		{"type": "permission", "requestId": "req-1", "title": "Run", "options": []any{map[string]any{"optionId": "allow", "name": "Allow"}}},
	}}
	archivedAt := domain.StringJSON("2026-01-02T00:00:00.000Z")
	archived := migrationThread("thread-complete", cwd, []domain.Turn{completed}, "idle")
	archived.ArchivedAt = archivedAt
	archived.AvailableCommands = []domain.AvailableCommand{{Name: "compact", Description: "compact"}}
	active := migrationThread("thread-active", cwd, []domain.Turn{waiting}, "waiting_permission")
	active.RunnerPID = 999999
	draft := migrationThread("thread-draft", cwd, []domain.Turn{}, "draft")
	draft.Draft = &domain.Draft{Prompt: "Draft", Provider: "codex", Model: nil}
	writeFixture(t, filepath.Join(from, "threads", archived.ID+".json"), archived)
	writeFixture(t, filepath.Join(from, "threads", active.ID+".json"), active)
	writeFixture(t, filepath.Join(from, "threads", draft.ID+".json"), draft)
	writeFixture(t, filepath.Join(from, "projects.json"), projectsFile{Projects: []domain.Project{{ID: "project-1", Name: "Test", Cwd: cwd, CreatedAt: "2026-01-01T00:00:00.000Z"}}})
	writeFixture(t, filepath.Join(from, "config.json"), map[string]any{"webhook": "http://127.0.0.1:1"})
	completeLine := domain.Completion{Event: "turn.finished", Timestamp: "2026-01-01T00:05:00.000Z", ThreadID: archived.ID, TurnID: completed.ID, Provider: "codex", Status: "completed", ThreadStatus: "idle", Cwd: cwd, ExitCode: 0}
	data, _ := json.Marshal(completeLine)
	if err := os.MkdirAll(filepath.Join(from, "events"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "events", "completions.jsonl"), append(append(data, '\n'), []byte(`{"partial":true}`)...), 0600); err != nil {
		t.Fatal(err)
	}

	report, err := Migrate(from, to)
	if err != nil {
		t.Fatal(err)
	}
	if report.Threads != 3 || report.Projects != 1 || report.Completions != 1 || report.Stopped != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if _, err := os.Stat(filepath.Join(from, "threads", archived.ID+".json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(to, "layout.json")); err != nil {
		t.Fatal(err)
	}
	store, err := Open(to)
	if err != nil {
		t.Fatal(err)
	}
	err = store.Read(func(tx *Tx) error {
		projects, err := tx.Projects()
		if err != nil {
			return err
		}
		if len(projects) != 1 || projects[0].ID != "project-1" {
			t.Fatalf("projects not preserved: %+v", projects)
		}
		for _, id := range []string{archived.ID, active.ID, draft.ID} {
			thread, err := tx.Get(id, projects)
			if err != nil {
				return err
			}
			if id == archived.ID && (thread.ArchivedAt == nil || len(thread.Turns) != 1 || len(thread.AvailableCommands) != 1) {
				t.Fatalf("archived data lost: %+v", thread)
			}
			if id == active.ID {
				if thread.RunnerPID != 0 || thread.Status != "stopped" {
					t.Fatalf("runner was retained: %+v", thread)
				}
				if got := thread.Turns[0].Events[0]["decision"]; got != "cancelled" {
					t.Fatalf("permission was not cancelled: %#v", got)
				}
			}
			if id == draft.ID && (thread.Draft == nil || thread.Draft.Prompt != "Draft") {
				t.Fatalf("draft lost: %+v", thread)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	partial, err := os.ReadFile(filepath.Join(to, "events", "completions.jsonl.partial-migration"))
	if err != nil || !strings.Contains(string(partial), "partial") {
		t.Fatalf("partial log not quarantined: %q %v", partial, err)
	}
	if _, err := os.Stat(filepath.Join(to, "local", "config.json")); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateRejectsCorruptLegacyWithoutPublishing(t *testing.T) {
	from := t.TempDir()
	to := filepath.Join(t.TempDir(), "new")
	if err := os.MkdirAll(filepath.Join(from, "threads"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "threads", "broken.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Migrate(from, to)
	if err == nil {
		t.Fatal("corrupt migration unexpectedly succeeded")
	}
	if _, statErr := os.Stat(to); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("destination was published: %v", statErr)
	}
	if _, readErr := os.ReadFile(filepath.Join(from, "threads", "broken.json")); readErr != nil {
		t.Fatal(readErr)
	}
}

func TestMigrateDestinationDirectories(t *testing.T) {
	for _, populated := range []bool{false, true} {
		t.Run(fmt.Sprintf("populated=%t", populated), func(t *testing.T) {
			from := t.TempDir()
			if err := os.Mkdir(filepath.Join(from, "threads"), 0700); err != nil {
				t.Fatal(err)
			}
			to := t.TempDir()
			if populated {
				if err := os.WriteFile(filepath.Join(to, "existing"), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Migrate(from, to)
			if populated {
				if err == nil {
					t.Fatal("populated destination accepted")
				}
				data, readErr := os.ReadFile(filepath.Join(to, "existing"))
				if readErr != nil || string(data) != "keep" {
					t.Fatal("existing data changed")
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMigrateKeepsVerifiedStagingWhenRenameFails(t *testing.T) {
	from := t.TempDir()
	if err := os.Mkdir(filepath.Join(from, "threads"), 0700); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(t.TempDir(), "new")
	var staging string
	var renameErr error
	_, err := migrate(from, to, func(source, destination string) error {
		staging = source
		// A competing writer creates a nonempty destination between the
		// removal of the empty directory and the final publication.
		if err := os.Mkdir(destination, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(destination, "keep"), []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
		renameErr = os.Rename(source, destination)
		return renameErr
	})
	if renameErr == nil || !errors.Is(err, renameErr) || !strings.Contains(err.Error(), staging) {
		t.Fatalf("rename failure and retained path were not returned: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(to, "layout.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("destination was unexpectedly published: %v", statErr)
	}
	if data, err := os.ReadFile(filepath.Join(to, "keep")); err != nil || string(data) != "existing" {
		t.Fatalf("destination data was changed: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(staging, "layout.json")); statErr != nil {
		t.Fatalf("verified staging was removed: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(from, "threads")); statErr != nil {
		t.Fatalf("source backup was changed: %v", statErr)
	}
}
