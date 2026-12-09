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
