package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/notify"
	"github.com/3arc-dev/shiori/internal/state"
)

type mobilePayload struct{ kind, body string }

func mobileTestDispatcher(t *testing.T, root string) (*notify.Dispatcher, <-chan mobilePayload) {
	t.Helper()
	received := make(chan mobilePayload, 8)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- mobilePayload{r.Header.Get("Tags"), string(body)}
	}))
	t.Cleanup(s.Close)
	d, err := notify.New(notify.Config{Endpoint: s.URL, CachePath: filepath.Join(root, "cache.json")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d, received
}
func mobileReceive(t *testing.T, ch <-chan mobilePayload, kind string) mobilePayload {
	t.Helper()
	select {
	case p := <-ch:
		if p.kind != kind {
			t.Fatalf("kind = %q, want %q", p.kind, kind)
		}
		return p
	case <-time.After(3 * time.Second):
		t.Fatal("notification timeout")
	}
	return mobilePayload{}
}

func TestMobilePermissionAfterSaveAndCompletion(t *testing.T) {
	f := newCodexPermissionFixture(t)
	d, ch := mobileTestDispatcher(t, f.store.Root())
	f.turn.job = &uiRun{mobile: &mobileNotifications{dispatcher: d}}
	if err := f.turn.queuePermission(acpMessage{}, "request-secret", domain.Event{"title": "private command", "options": codexApprovalOptions("allow")}); err != nil {
		t.Fatal(err)
	}
	p := mobileReceive(t, ch, "waiting_permission")
	if strings.Contains(p.body, "private") || strings.Contains(p.body, "request-secret") || !strings.Contains(p.body, f.thread) {
		t.Fatalf("payload %q", p.body)
	}
	f.turn.decide("request-secret", f.turn.pending["request-secret"], "accept")
	if _, err := f.turn.finish(nil); err != nil {
		t.Fatal(err)
	}
	mobileReceive(t, ch, "completed")
}

func TestMobileFakeProviderCompletion(t *testing.T) {
	setupFakePi(t, "")
	root := t.TempDir()
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveProject("", domain.Project{Cwd: root, Name: "Demo"}); err != nil {
		t.Fatal(err)
	}
	d, ch := mobileTestDispatcher(t, root)
	ui, err := NewUIWithNotifications(context.Background(), store, func(err error) { t.Errorf("UI: %v", err) }, d, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	var thread domain.Thread
	var gen uint64
	err = store.Update(func(tx *state.Tx) error {
		var e error
		thread, gen, e = tx.SaveUIDraft(state.DraftInput{Cwd: root, Draft: domain.Draft{Provider: "pi", Prompt: "private prompt"}}, time.Now())
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ui.Send(thread.ID, gen); err != nil {
		t.Fatal(err)
	}
	p := mobileReceive(t, ch, "completed")
	if p.body != "pi / Demo / "+thread.ID {
		t.Fatalf("payload %q", p.body)
	}
}

func TestMobileDoesNotNotifyFailedSave(t *testing.T) {
	f := newCodexPermissionFixture(t)
	d, ch := mobileTestDispatcher(t, f.store.Root())
	f.turn.job = &uiRun{mobile: &mobileNotifications{dispatcher: d}}
	f.turn.started.Run.ID = "invalid-run"
	if err := f.turn.queuePermission(acpMessage{}, "request", domain.Event{"title": "test", "options": codexApprovalOptions("allow")}); err == nil {
		t.Fatal("expected save failure")
	}
	select {
	case p := <-ch:
		t.Fatalf("notified after failed save: %+v", p)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestNotificationQueuedStopAndCompletion(t *testing.T) {
	f := newCodexPermissionFixture(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	got := make(chan string, 4)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := r.Header.Get("Tags")
		got <- kind
		if kind == string(notify.Error) {
			close(entered)
			<-release
		}
	}))
	defer s.Close()
	d, err := notify.New(notify.Config{Endpoint: s.URL, CachePath: filepath.Join(t.TempDir(), "cache")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	job := &uiRun{mobile: &mobileNotifications{dispatcher: d}}
	f.turn.job = job
	if !d.Enqueue(notify.Event{Kind: notify.Error, ThreadID: f.thread, Provider: "codex"}) {
		t.Fatal("enqueue")
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("worker blocked")
	}
	if err := f.turn.queuePermission(acpMessage{}, "private", domain.Event{"title": "hidden", "masked": true, "options": codexApprovalOptions("allow")}); err != nil {
		t.Fatal(err)
	}
	job.stopNotifications()
	if !d.Enqueue(notify.Event{Kind: notify.Completed, ThreadID: f.thread, Provider: "codex"}) {
		t.Fatal("enqueue completion")
	}
	close(release)
	for _, want := range []string{"error", "completed"} {
		select {
		case kind := <-got:
			if kind != want {
				t.Fatalf("got %s want %s", kind, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timeout")
		}
	}
}

func TestNotificationStopSerializesWithStart(t *testing.T) {
	job := &uiRun{}
	entered := make(chan struct{})
	release := make(chan struct{})
	started := make(chan context.Context, 1)
	go func() {
		ctx, ok := job.startNotification(func() bool { close(entered); <-release; return true })
		if ok {
			started <- ctx
		}
	}()
	<-entered
	stopped := make(chan struct{})
	go func() { job.stopNotifications(); close(stopped) }()
	close(release)
	ctx := <-started
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("stop blocked")
	}
	if ctx.Err() == nil {
		t.Fatal("stop did not cancel started context")
	}
	if _, ok := job.startNotification(func() bool { t.Error("checked after stop"); return true }); ok {
		t.Fatal("started after stop")
	}
}

func TestNotificationAutoApprovalSuppressesWaiting(t *testing.T) {
	f := newCodexPermissionFixture(t)
	d, got := mobileTestDispatcher(t, f.store.Root())
	job := &uiRun{mobile: &mobileNotifications{dispatcher: d}}
	events := []state.Event{{ID: "auto", Value: domain.Event{"type": "permission", "requestId": "opaque", "decision": "accept", "autoApproved": true}}}
	job.mobile.enqueueSaved(f.store, f.turn.started, job, events, nil)
	job.mobile.enqueueSaved(f.store, f.turn.started, job, nil, &state.End{Status: "completed"})
	mobileReceive(t, got, "completed")
}
