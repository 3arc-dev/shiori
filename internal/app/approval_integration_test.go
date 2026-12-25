package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

func approvalIntegrationTLS(t *testing.T, decision string) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
			return
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-key" {
			t.Error("incorrect fixture credential")
		}
		inner, _ := json.Marshal(map[string]any{"danger": map[string]int{"allow": 15, "ask": 50}[decision], "summary": "Test.", "reason": "synthetic-private-reason"})
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(inner)}, "finish_reason": "stop"}}})
	}))
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	original := http.DefaultTransport
	transport := original.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: pool, ServerName: "example.com", MinVersion: tls.VersionTLS12}
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original; transport.CloseIdleConnections(); server.Close() })
	return &calls
}

func approvalIntegrationFixture(t *testing.T) (*codexPermissionFixture, *approvalOwner, *os.File) {
	t.Helper()
	owner := approvalOwnerFixture(t)
	lifecycleHistory(t, owner.lifecycle)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	// Permission webhooks are outside this fixture. Do not let a background
	// claim race cleanup of the temporary store.
	turn := &codexTurn{notificationJob: &uiRun{notificationStopped: true}, ctx: context.Background(), store: owner.engine.store, started: owner.started, process: &runner.CodexAppServer{In: w}, parser: provider.NewCodexAppServerParser(), buffer: newEventBuffer(), pending: map[string]permissionRequest{}, owner: owner, shellApprovals: true, threadID: "session", activeTurnID: "turn"}
	return &codexPermissionFixture{turn: turn, store: owner.engine.store, thread: owner.started.Thread.ID, decoder: json.NewDecoder(r)}, owner, r
}

func approvalIntegrationRequest(command string) acpMessage {
	return acpMessage{ID: json.RawMessage(`9`), Method: codexCommandApprovalMethod, Params: map[string]any{"threadId": "session", "turnId": "turn", "itemId": "synthetic-private-item", "command": command, "availableDecisions": []any{"accept", "cancel"}}}
}

func approvalIntegrationEvents(t *testing.T, f *codexPermissionFixture) []domain.Event {
	t.Helper()
	var thread domain.Thread
	if err := f.store.Read(func(tx *state.Tx) error { var err error; thread, err = tx.Get(f.thread, nil); return err }); err != nil {
		t.Fatal(err)
	}
	return thread.Turns[0].Events
}

func approvalIntegrationWait(t *testing.T, f *codexPermissionFixture, owner *approvalOwner) {
	t.Helper()
	select {
	case result := <-owner.results:
		owner.results <- result
	case <-time.After(10 * time.Second):
		t.Fatal("judge result timed out")
	}
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	if _, err := f.turn.nextWithSteer(deadline.C, true); err == nil || !strings.Contains(err.Error(), "did not respond") {
		t.Fatalf("owner loop: %v", err)
	}
}

func TestApprovalIntegrationAllow(t *testing.T) {
	calls := approvalIntegrationTLS(t, "allow")
	f, owner, read := approvalIntegrationFixture(t)
	if err := f.turn.handle(approvalIntegrationRequest("pwd")); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.judging) != 1 {
		t.Fatal("request was not reserved for judging")
	}
	var requestID string
	for id := range f.turn.judging {
		requestID = id
	}
	for _, event := range approvalIntegrationEvents(t, f) {
		if event["type"] == "permission" {
			t.Fatal("waiting event published during judging")
		}
	}
	approvalIntegrationWait(t, f, owner)
	if calls.Load() != 1 {
		t.Fatalf("HTTP requests: %d", calls.Load())
	}
	if err := read.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	assertCommandDecision(t, f, 9, "accept")
	var extra map[string]any
	if err := f.decoder.Decode(&extra); err == nil {
		t.Fatalf("extra provider response: %v", extra)
	} else if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected response read: %v", err)
	}
	if len(f.turn.pending) != 0 || lifecycleProgress(t, owner.lifecycle, requestID).State != "response_sent" {
		t.Fatal("response not tracked as sent")
	}
	if err := f.turn.handle(acpMessage{Method: "item/completed", Params: map[string]any{"item": map[string]any{"type": "commandExecution", "id": "synthetic-private-item", "status": "completed"}}}); err != nil {
		t.Fatal(err)
	}
	if err := f.turn.flush(nil); err != nil {
		t.Fatal(err)
	}
	if lifecycleProgress(t, owner.lifecycle, requestID).State != "completed" {
		t.Fatal("matching outcome was not persisted")
	}
	found := 0
	for _, event := range approvalIntegrationEvents(t, f) {
		if event["type"] == "permission" && event["decision"] == nil {
			t.Fatal("waiting event published on allow")
		}
		if event["requestId"] == requestID {
			found++
			if event["autoApprovedReason"] != "model" || event["outcome"] != "completed" || event["command"] != "pwd" || event["reasonCode"] != "allowed" {
				t.Fatalf("audit: %v", event)
			}
		}
	}
	if found != 1 {
		t.Fatalf("audit records: %d", found)
	}
	encoded, _ := json.Marshal(approvalIntegrationEvents(t, f))
	for _, secret := range []string{"synthetic-private-item", "synthetic-key", "synthetic-private-reason"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatal("private fixture exposed")
		}
	}
}

func TestApprovalIntegrationAsk(t *testing.T) {
	calls := approvalIntegrationTLS(t, "ask")
	f, owner, _ := approvalIntegrationFixture(t)
	if err := f.turn.handle(approvalIntegrationRequest("pwd")); err != nil {
		t.Fatal(err)
	}
	approvalIntegrationWait(t, f, owner)
	if calls.Load() != 1 || len(f.turn.pending) != 1 || len(f.turn.judging) != 0 {
		t.Fatal("ask did not fall back to manual")
	}
	count := 0
	for _, event := range approvalIntegrationEvents(t, f) {
		if event["type"] == "permission" && event["decision"] == nil {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("manual events: %d", count)
	}
	f.answer(t, "cancel")
	assertCommandDecision(t, f, 9, "cancel")
}

func TestApprovalIntegrationDangerAndProductionGate(t *testing.T) {
	calls := approvalIntegrationTLS(t, "allow")
	f, owner, _ := approvalIntegrationFixture(t)
	if err := f.turn.handle(approvalIntegrationRequest("git push origin main")); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.judging) != 0 || calls.Load() != 0 || len(f.turn.pending) != 1 {
		t.Fatal("danger started judge instead of falling back to manual")
	}
	for _, p := range f.turn.pending {
		if len(p.optionIDs) != 2 {
			t.Fatalf("manual fallback must expose allow and deny options: %v", p.optionIDs)
		}
	}
	f.answer(t, "cancel")
	assertCommandDecision(t, f, 9, "cancel")
	owner.engine.observe = func(GuardRequest) GuardObservation { return GuardObservation{} }
	request := approvalIntegrationRequest("pwd")
	request.ID = json.RawMessage(`10`)
	request.Params["itemId"] = "other-item"
	if err := f.turn.handle(request); err != nil {
		t.Fatal(err)
	}
	if len(f.turn.judging) != 0 || len(f.turn.pending) != 1 || calls.Load() != 0 {
		t.Fatal("production guard started judge")
	}
	for id, p := range f.turn.pending {
		if len(p.optionIDs) != 2 {
			t.Fatalf("safe command missing options: %v", p.optionIDs)
		}
		if err := f.turn.answer(permissionAnswer{id: id, option: "accept"}); !errors.Is(err, domain.ErrConflict) {
			t.Fatal("private option accepted")
		}
	}
	f.answer(t, "cancel")
	assertCommandDecision(t, f, 10, "cancel")
}
