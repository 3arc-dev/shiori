package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestWebhookNotificationFailedAttemptIsNotRepeated(t *testing.T) {
	got := make(chan map[string]any, 2)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
		}
		got <- p
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	old := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = old }()
	t.Setenv("SHIORI_WEBHOOK_SECRET", "synthetic")
	f := newCodexPermissionFixture(t)
	if err := os.MkdirAll(filepath.Join(f.store.Root(), "local", "webhook-turns"), 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(state.WebhookNotification{Override: server.URL})
	if err := os.WriteFile(filepath.Join(f.store.Root(), "local", "webhook-turns", f.turn.started.Run.TurnID+".json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	job := &uiRun{notificationContext: context.Background()}
	f.turn.notificationJob = job
	if err := f.turn.queuePermission(acpMessage{}, "public-request", domain.Event{"title": "hidden", "masked": true}); err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	select {
	case payload = <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("missing webhook")
	}
	permission, ok := payload["permission"].(map[string]any)
	if !ok {
		t.Fatalf("permission=%v", payload)
	}
	if permission["masked"] != true {
		t.Fatalf("masked=%v", permission["masked"])
	}
	options, ok := permission["options"].([]any)
	if !ok || len(options) != 1 || options[0].(map[string]any)["kind"] != "reject_once" {
		t.Fatalf("options=%v", permission["options"])
	}
	event := state.Event{ID: "duplicate", Value: domain.Event{"type": "permission", "requestId": "public-request", "title": "hidden"}}
	notifySavedPermissions(f.store, f.turn.started, job, []state.Event{event})
	select {
	case <-got:
		t.Fatal("duplicate webhook")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestCLINotificationStopDuringClaim(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	job := &uiRun{notificationContext: ctx}
	entered, release := make(chan struct{}), make(chan struct{})
	result := make(chan bool, 1)
	go func() {
		_, ok := job.startNotification(func() bool {
			close(entered)
			<-release
			return true
		})
		result <- ok
	}()
	<-entered
	cancel()
	close(release)
	select {
	case ok := <-result:
		if ok {
			t.Fatal("notification started after CLI cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("notification start blocked")
	}
}

func TestCLINotificationStoppedBeforeQueuedWebhook(t *testing.T) {
	f := newCodexPermissionFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.turn.notificationJob = &uiRun{notificationContext: ctx}
	data, err := json.Marshal(state.WebhookNotification{Override: "https://example.invalid/hook"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.store.Root(), "local", "webhook-turns"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.store.Root(), "local", "webhook-turns", f.turn.started.Run.TurnID+".json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := f.turn.queuePermission(acpMessage{}, "public-request", domain.Event{"title": "hidden", "masked": true}); err != nil {
		t.Fatal(err)
	}
	// The stopped owner must reject a start before it reaches the claim transaction.
	if _, ok := f.turn.notificationJob.startNotification(func() bool { t.Error("claim after stop"); return true }); ok {
		t.Fatal("started after stop")
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var n state.WebhookNotification
	if err := json.Unmarshal(data, &n); err != nil {
		t.Fatal(err)
	}
	if len(n.PermissionRequests) != 0 {
		t.Fatalf("unexpected claims: %v", n.PermissionRequests)
	}
}
