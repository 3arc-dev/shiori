package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func TestViewDaemon(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-view-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("SHIORI_STATE_DIR", root)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var draft domain.Thread
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		draft, _, err = tx.SaveDraft(state.DraftInput{Cwd: root, Draft: domain.Draft{Provider: "pi", Prompt: "local"}}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	call := func(t *testing.T, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := Run(context.Background(), args, nil, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	list := call(t, "list", "--json")
	show := call(t, "show", draft.ID, "--json")
	for _, title := range []string{"first", "restarted"} {
		t.Run(title, func(t *testing.T) {
			listener, cleanup, err := socketapi.ListenUI(root)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			methods := socketapi.Methods{
				"threads.list": handle(func(context.Context, struct{}) (any, error) {
					return []map[string]any{
						{"id": draft.ID, "title": title, "queuedCount": 2, "lastTurnStatus": "completed"},
						{"id": "archived", "title": "old", "archivedAt": domain.Timestamp(time.Now())},
					}, nil
				}),
				"threads.get": handle(func(_ context.Context, p struct {
					ID string `json:"id"`
				}) (any, error) {
					if p.ID == draft.ID[:8] {
						thread := domain.Thread{
							ID: draft.ID, Status: "waiting_permission",
							Turns: []domain.Turn{{
								ID: "current", Status: "running",
								Events: []domain.Event{{"type": "permission", "requestId": "pending"}},
							}},
						}
						var active map[string]string
						if title == "first" {
							active = map[string]string{draft.ID: "current"}
						}
						return threadDetails{Thread: thread, executionInfo: executionFor(thread, active, true, true)}, nil
					}
					return domain.Thread{ID: p.ID, Title: title, Turns: []domain.Turn{{Status: "completed", Events: []domain.Event{
						{"type": "usage", "used": int64(9007199254740993)},
						{"type": "tool", "output": "bulk"},
					}}}}, nil
				}),
			}
			go func() { done <- socketapi.ServeNamed(ctx, listener, methods, wire.UI) }()
			defer func() { cancel(); <-done }()
			t.Run("list", func(t *testing.T) {
				var items []listItem
				got := call(t, "list", "--json")
				if json.Unmarshal([]byte(got), &items) != nil || len(items) != 1 || items[0].Title != title || items[0].LastTurnStatus == nil || *items[0].LastTurnStatus != "completed" || strings.Contains(got, `"queuedCount"`) {
					t.Errorf("list: %s", got)
				}
				got = call(t, "list", "--archived", "--json")
				if json.Unmarshal([]byte(got), &items) != nil || len(items) != 1 || items[0].ID != "archived" || strings.Contains(got, `"archivedAt"`) {
					t.Errorf("archived: %s", got)
				}
			})
			t.Run("waiting", func(t *testing.T) {
				ref := draft.ID[:8]
				got := call(t, "show", ref, "--waiting", "--json")
				if strings.Contains(got, "pending") != (title == "first") {
					t.Errorf("waiting: %s", got)
				}
				if got := call(t, "show", ref, "--json"); got != show {
					t.Errorf("ordinary show: %s", got)
				}
			})
			t.Run("show", func(t *testing.T) {
				got := call(t, "show", draft.ID, "--json")
				var thread domain.Thread
				if json.Unmarshal([]byte(got), &thread) != nil || thread.ID != draft.ID || thread.Title != title || !strings.Contains(got, "9007199254740993") || strings.Contains(got, "bulk") {
					t.Errorf("show: %s", got)
				}
				if full := call(t, "show", draft.ID, "--json", "--with-tool-logs"); !strings.Contains(full, "bulk") {
					t.Errorf("full: %s", full)
				}
			})
		})
	}
	if got := call(t, "list", "--json"); got != list {
		t.Errorf("stopped list: %s, want %s", got, list)
	}
	if got := call(t, "show", draft.ID, "--json"); got != show {
		t.Errorf("stopped show: %s, want %s", got, show)
	}
}
