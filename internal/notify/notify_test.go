package notify

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPayloadAndPermissionDeduplication(t *testing.T) {
	var mu sync.Mutex
	type payload struct{ body, title, tags, click string }
	var payloads []payload
	delivered := make(chan struct{}, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		mu.Lock()
		payloads = append(payloads, payload{string(body), r.Header.Get("Title"), r.Header.Get("Tags"), r.Header.Get("Click")})
		mu.Unlock()
		delivered <- struct{}{}
	}))
	defer server.Close()
	waitForDelivery := func() {
		t.Helper()
		select {
		case <-delivered:
		case <-time.After(time.Second):
			t.Fatal("notification not received")
		}
	}
	config := Config{Endpoint: server.URL, CachePath: filepath.Join(t.TempDir(), "sent.json")}
	event := Event{Kind: WaitingPermission, Provider: "codex", Project: "demo", ThreadID: "thread-1", TurnID: "private-turn", RequestID: "private-request"}
	d, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Enqueue(event) || !d.Enqueue(event) {
		t.Fatal("enqueue failed")
	}
	waitForDelivery()
	d.Close()
	d, err = New(config)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Enqueue(event) {
		t.Fatal("enqueue failed")
	}
	event.Kind = NeedsPermission
	if !d.Enqueue(event) {
		t.Fatal("enqueue failed")
	}
	waitForDelivery()
	d.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(payloads) != 2 {
		t.Fatalf("got %d notifications, want 2", len(payloads))
	}
	s := payloads[0].body
	if strings.Contains(s, "private-turn") || strings.Contains(s, "private-request") {
		t.Fatalf("identifiers leaked: %s", s)
	}
	if payloads[0] != (payload{"codex / demo / thread-1", "Permission requested", "waiting_permission", "shiori://thread/thread-1"}) {
		t.Fatalf("unexpected payload: %#v", payloads[0])
	}
	if payloads[1].title != "Ended: permission needed" || payloads[1].tags != "needs_permission" {
		t.Fatalf("unexpected ended permission: %#v", payloads[1])
	}
}

func TestFailureAndFullQueueDoNotBlock(t *testing.T) {
	entered := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	d, err := New(Config{Endpoint: server.URL, CachePath: filepath.Join(t.TempDir(), "sent.json")})
	if err != nil {
		t.Fatal(err)
	}
	event := Event{Kind: Completed, Provider: "pi", ThreadID: "thread-1"}
	if !d.Enqueue(event) {
		t.Fatal("enqueue failed")
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}
	for i := 0; i < cap(d.queue); i++ {
		if !d.Enqueue(event) {
			t.Fatal("queue filled early")
		}
	}
	if d.Enqueue(event) {
		t.Fatal("full queue accepted event")
	}
	done := make(chan struct{})
	go func() {
		d.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown waited for notification delivery")
	}
	if d.Enqueue(event) {
		t.Fatal("closed dispatcher accepted event")
	}
	disabled, err := New(Config{})
	if err != nil || disabled.Enqueue(event) {
		t.Fatal("default must be disabled")
	}
}

func TestNotificationRevalidatesWaitingBeforeSend(t *testing.T) {
	got := make(chan string, 2)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("Tags")
	}))
	defer s.Close()
	d, err := New(Config{Endpoint: s.URL, CachePath: filepath.Join(t.TempDir(), "sent.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.Enqueue(Event{Kind: WaitingPermission, Provider: "codex", ThreadID: "thread-1", TurnID: "turn-1", RequestID: "request-1", Pending: func() bool { return false }})
	d.Enqueue(Event{Kind: Completed, Provider: "codex", ThreadID: "thread-1"})
	select {
	case kind := <-got:
		if kind != string(Completed) {
			t.Fatalf("got %q, want completion", kind)
		}
	case <-time.After(time.Second):
		t.Fatal("completion not received")
	}
}
