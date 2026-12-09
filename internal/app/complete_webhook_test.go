package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestCompleteWebhookOptInAndSubagent(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
	t.Setenv("SHIORI_WEBHOOK_SECRET", "test")
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	config, _ := json.Marshal(map[string]any{"webhook": map[string]string{"url": server.URL}})
	if err := os.WriteFile(filepath.Join(root, "local", "config.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	makeRun := func(notify bool) (domain.Thread, state.Started) {
		t.Helper()
		var thread domain.Thread
		var gen uint64
		if err := store.Update(func(tx *state.Tx) error {
			var e error
			thread, gen, e = tx.SaveDraft(state.DraftInput{Cwd: root, Draft: domain.Draft{Provider: "pi", Prompt: "test"}}, time.Now())
			return e
		}); err != nil {
			t.Fatal(err)
		}
		var started state.Started
		if notify {
			started, err = StartCLI(store, thread.ID, gen, state.WebhookNotification{})
		} else {
			started, err = StartCLI(store, thread.ID, gen)
		}
		if err != nil {
			t.Fatal(err)
		}
		return thread, started
	}
	finish := func(id string, started state.Started) domain.Thread {
		t.Helper()
		var thread domain.Thread
		if err := store.Update(func(tx *state.Tx) error {
			if e := tx.SaveOutput(id, started.Run.ID, nil, nil, &state.End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now()); e != nil {
				return e
			}
			var e error
			thread, e = tx.Get(id, nil)
			return e
		}); err != nil {
			t.Fatal(err)
		}
		return thread
	}
	warn := func(err error) { t.Errorf("completion: %v", err) }
	unmarked, run := makeRun(false)
	// UI calls this same completion function with an empty hook.
	Complete(store, finish(unmarked.ID, run), "", warn)
	if hits.Load() != 0 {
		t.Fatal("unmarked turn notified")
	}
	parent, parentRun := makeRun(true)
	var child state.Started
	var reservation state.SubagentRecord
	if err := store.Update(func(tx *state.Tx) error {
		var gen uint64
		var e error
		reservation, gen, e = tx.ReserveSubagent(parent.ID, parentRun.Run.ID, state.SubagentRequest{Prompt: "child", RequestID: "one"}, owner, time.Now())
		if e != nil {
			return e
		}
		child, e = tx.StartSubagent(reservation, gen, owner, time.Now())
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "local", "webhook-turns"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "local", "webhook-turns", child.Run.TurnID+".json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	Complete(store, finish(reservation.ChildID, child), "", warn)
	if hits.Load() != 0 {
		t.Fatal("child completion notified")
	}
	completed := finish(parent.ID, parentRun)
	Complete(store, completed, "", warn)
	Complete(store, completed, "", warn)
	if hits.Load() != 1 {
		t.Fatalf("parent notifications = %d", hits.Load())
	}
}

func TestUIUnmarkedTurnDoesNotNotify(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
	t.Setenv("SHIORI_WEBHOOK_SECRET", "test")
	setupFakePi(t, "")
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	config, _ := json.Marshal(map[string]any{"webhook": map[string]string{"url": server.URL}})
	if err := os.WriteFile(filepath.Join(root, "local", "config.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	ui, err := NewUI(context.Background(), store, func(err error) { t.Errorf("UI: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	var thread domain.Thread
	var gen uint64
	if err := store.Update(func(tx *state.Tx) error {
		var e error
		thread, gen, e = tx.SaveUIDraft(state.DraftInput{Cwd: root, Draft: domain.Draft{Provider: "pi", Prompt: "test"}}, time.Now())
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ui.Send(thread.ID, gen); err != nil {
		t.Fatal(err)
	}
	waitForThread(t, store, thread.ID, func(th domain.Thread) bool { return th.Status == "idle" && len(th.Turns) == 1 })
	ui.Close()
	if hits.Load() != 0 {
		t.Fatal("GUI turn notified")
	}
}
