package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func webhookTestServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("SHIORI_TEST_WEBHOOK_CERT", base64.StdEncoding.EncodeToString(server.Certificate().Raw))
	return server
}

func TestBackgroundWebhookOptIn(t *testing.T) {
	f := newFixture(t)
	var hits atomic.Int32
	server := webhookTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(http.StatusNoContent) }))
	f.call("status", "--json")
	config, _ := json.Marshal(map[string]any{"webhook": map[string]string{"url": server.URL}})
	configPath := filepath.Join(os.Getenv("SHIORI_STATE_DIR"), "local", "config.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, config, 0600); err != nil {
		t.Fatal(err)
	}
	f.call("run", "--provider", "pi", "no notification")
	if hits.Load() != 0 {
		t.Fatal("unmarked foreground turn notified")
	}
	var started struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--notify", "--provider", "pi", "background"), &started); err != nil {
		t.Fatal(err)
	}
	f.call("wait", started.ThreadID, "--timeout", "10")
	deadline := time.Now().Add(5 * time.Second)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if hits.Load() != 1 {
		t.Fatalf("notifications = %d", hits.Load())
	}
	thread := readThreadJSON(t, f, started.ThreadID)
	marker := filepath.Join(os.Getenv("SHIORI_STATE_DIR"), "local", "webhook-turns", thread.Turns[0].ID+".json")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("notification marker should be gone: %v", err)
	}
}

func TestPermissionWebhookOptIn(t *testing.T) {
	f := newFixture(t)
	received := make(chan map[string]any, 8)
	server := webhookTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if json.NewDecoder(r.Body).Decode(&payload) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received <- payload
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, enabled := range []bool{false, true} {
		args := []string{"run", "-b", "--json", "--provider", "agy", "--cwd", f.root}
		if enabled {
			args = append(args, "--notify", "--notify-webhook", server.URL)
		}
		args = append(args, "read-only probe")
		var started struct {
			ThreadID string `json:"threadId"`
		}
		if err := json.Unmarshal(f.call(args...), &started); err != nil {
			t.Fatal(err)
		}
		waiting := waitForThreadStatus(t, f, started.ThreadID, "waiting_permission")
		var event map[string]any
		var requestID, optionID string
		for _, e := range waiting.Turns[len(waiting.Turns)-1].Events {
			if e["type"] == "permission" && e["decision"] == nil {
				event = e
				requestID, _ = e["requestId"].(string)
			}
		}
		if event == nil || requestID == "" || requestID == "p-readonly" {
			t.Fatalf("permission card: %v", event)
		}
		// "ls" is not guard-recognized: masked card with a single opaque deny option.
		if event["masked"] != true {
			t.Fatalf("unrecognized command must stay masked: %v", event)
		}
		for _, raw := range event["options"].([]any) {
			option, _ := raw.(map[string]any)
			if option["kind"] == "reject_once" {
				optionID, _ = option["optionId"].(string)
			}
			if option["kind"] == "allow_once" || option["kind"] == "allow_always" {
				t.Fatalf("masked card must not expose allow options: %v", event)
			}
		}
		if optionID == "" || optionID == "reject" {
			t.Fatalf("opaque deny option missing: %v", event)
		}
		if enabled {
			select {
			case p := <-received:
				perm, ok := p["permission"].(map[string]any)
				if !ok || p["status"] != "waiting_permission" || perm["requestId"] != requestID {
					t.Fatalf("permission payload: %v", p)
				}
				if _, leaks := perm["command"]; leaks {
					t.Fatalf("masked payload leaked the command: %v", p)
				}
				if perm["masked"] != true {
					t.Fatalf("webhook payload must carry masked explicitly: %v", p)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("permission webhook missing")
			}
		}
		f.call("answer", started.ThreadID, requestID, optionID)
		f.call("wait", started.ThreadID, "--timeout", "10")
		if enabled {
			select {
			case p := <-received:
				if p["status"] != "completed" {
					t.Fatalf("completion payload: %v", p)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("completion webhook missing")
			}
		} else {
			select {
			case p := <-received:
				t.Fatalf("unmarked run notified: %v", p)
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	select {
	case p := <-received:
		t.Fatalf("duplicate notification: %v", p)
	case <-time.After(250 * time.Millisecond):
	}
}
