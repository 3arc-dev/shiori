package socketclient

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestParseThreadURL(t *testing.T) {
	if id, ok := ParseThreadURL("shiori://thread/11111111-1111-4111-8111-111111111111"); !ok || id != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("valid URL rejected: %q %v", id, ok)
	}
	if id, ok := ParseThreadURL("shiori://session/7a"); !ok || id != "7a" {
		t.Fatalf("valid session prefix rejected: %q %v", id, ok)
	}
	for _, bad := range []string{
		"shiori://session/7a?send=1",
		"shiori://session/7a#extra",
		"shiori://user@thread/7a",
		"shiori://session/%2Ftmp",
		"http://127.0.0.1:43170/#/thread/11111111-1111-4111-8111-111111111111",
		"shiori://other/11111111-1111-4111-8111-111111111111",
		"shiori://thread/",
		"shiori://thread/a/b",
		"shiori://thread/bad id",
	} {
		if id, ok := ParseThreadURL(bad); ok {
			t.Errorf("invalid URL %q accepted as %q", bad, id)
		}
	}
}

func TestLaunchCoreAndEndToEndFlow(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "shiori-client-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	bin := filepath.Join(root, "shiori")
	build := exec.Command("go", "build", "-o", bin, "../../cmd/shiori")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	stateDir := filepath.Join(root, "state")
	workDir := filepath.Join(root, "work")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	trace := filepath.Join(root, "agy.trace")
	fakeAgy := filepath.Join(root, "fake-agy")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
exec %q -test.run='^TestSocketAgyProcess$' -- "$1"`, exe)
	if err := os.WriteFile(fakeAgy, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	env := append(os.Environ(),
		"SHIORI_STATE_DIR="+stateDir,
		"SHIORI_AGY_BIN="+fakeAgy,
		"SHIORI_TEST_TRACE="+trace,
		"SHIORI_DISABLED_PROVIDERS=",
	)

	// CLI draft does not start agy.
	draftCmd := exec.Command(bin, "draft", "--provider", "agy", "--cwd", workDir, "need-permission")
	draftCmd.Env = env
	linkOut, err := draftCmd.Output()
	if err != nil {
		t.Fatalf("cli draft failed: %v", err)
	}
	id, ok := ParseThreadURL(string(linkOut))
	if !ok {
		t.Fatalf("bad draft link: %q", linkOut)
	}
	if _, err := os.Stat(trace); !os.IsNotExist(err) {
		t.Fatalf("draft started agy: %v", err)
	}

	client, err := LaunchCore(bin, env)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	list, err := client.ListThreads(ctx)
	if err != nil || len(list) != 1 || list[0].ID != id {
		t.Fatalf("unexpected list: %+v %v", list, err)
	}
	detail, err := client.GetThread(ctx, id)
	if err != nil || detail.DraftGeneration == 0 {
		t.Fatalf("unexpected detail: %+v %v", detail, err)
	}
	if err := client.SetPermissionMode(ctx, id, "ask"); err != nil {
		t.Fatal(err)
	}
	sent, err := client.SendThread(ctx, id, detail.DraftGeneration)
	if err != nil || sent.TurnID == "" {
		t.Fatalf("send failed: %+v %v", sent, err)
	}
	// Duplicate send must fail with conflict.
	var rpcErr *RPCError
	if _, err := client.SendThread(ctx, id, detail.DraftGeneration); !errors.As(err, &rpcErr) || !rpcErr.IsConflict() {
		t.Fatalf("expected conflict on duplicate send, got %v", err)
	}

	waitStatus := func(want string) ThreadDetails {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			d, err := client.GetThread(ctx, id)
			if err == nil && d.Status == want {
				return d
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("thread did not reach status %s", want)
		return ThreadDetails{}
	}

	waitStatus("waiting_permission")
	// The core issues opaque public request and option IDs; the fixture's
	// private ACP IDs must never appear in the returned permission card.
	pending, err := client.GetThread(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending.Turns) == 0 {
		t.Fatal("missing sent turn")
	}
	var card domain.Event
	for _, e := range pending.Turns[len(pending.Turns)-1].Events {
		if e["type"] == "permission" && e["decision"] == nil {
			card = e
		}
	}
	if card == nil {
		t.Fatal("no pending permission card")
	}
	requestID, _ := card["requestId"].(string)
	var allowID, denyID string
	for _, raw := range card["options"].([]any) {
		option, _ := raw.(map[string]any)
		switch option["kind"] {
		case "allow_once":
			allowID, _ = option["optionId"].(string)
		case "reject_once":
			denyID, _ = option["optionId"].(string)
		}
	}
	if requestID == "" || allowID == "" || denyID == "" ||
		requestID == "p1" || allowID == "allow" || denyID == "deny" ||
		requestID == allowID || requestID == denyID || allowID == denyID {
		t.Fatalf("private IDs exposed or opaque IDs missing: request %q allow %q deny %q", requestID, allowID, denyID)
	}
	encoded, err := json.Marshal(pending)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{`"p1"`, `"tc-pwd"`} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("private ACP ID %s exposed in thread detail", secret)
		}
	}
	if err := client.AnswerPermission(ctx, id, sent.TurnID, requestID, allowID); err != nil {
		t.Fatal(err)
	}
	waitStatus("idle")

	saved2, err := client.SaveDraft(ctx, id, "", DraftPayload{Provider: "agy", Prompt: "second"})
	if err != nil || saved2.DraftGeneration <= detail.DraftGeneration {
		t.Fatalf("saveDraft failed: %+v %v", saved2, err)
	}
	if _, err := client.SendThread(ctx, id, saved2.DraftGeneration); err != nil {
		t.Fatal(err)
	}
	waitStatus("idle")

	traceBytes, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(traceBytes), "acp\n") != 1 || strings.Count(string(traceBytes), "session/prompt\n") != 2 || strings.Count(string(traceBytes), "session/new\n") != 1 {
		t.Fatalf("unexpected agy trace:\n%s", traceBytes)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close core: %v", err)
	}
}

func TestSocketAgyProcess(t *testing.T) {
	args := flag.Args()
	if len(args) != 1 {
		t.Skip("fixture process")
	}
	trace, err := os.OpenFile(os.Getenv("SHIORI_TEST_TRACE"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		panic(err)
	}
	fmt.Fprintln(trace, args[0])
	if args[0] != "acp" {
		os.Exit(0)
	}
	in := json.NewDecoder(os.Stdin)
	var promptID json.RawMessage
	for {
		var msg struct {
			ID     json.RawMessage
			Method string
			Params struct{ Prompt []struct{ Text string } }
		}
		if in.Decode(&msg) != nil {
			os.Exit(0)
		}
		if msg.Method != "" {
			fmt.Fprintln(trace, msg.Method)
		}
		switch msg.Method {
		case "initialize", "session/set_model":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{}}`+"\n", msg.ID)
		case "session/new", "session/load":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"go-client-acp"}}`+"\n", msg.ID)
		case "session/prompt":
			promptID = msg.ID
			if len(msg.Params.Prompt) > 0 && msg.Params.Prompt[0].Text == "need-permission" {
				fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call","toolCallId":"tc-pwd","kind":"execute","title":"pwd","rawInput":{"command":"pwd"},"status":"running"}}}`)
				fmt.Println(`{"jsonrpc":"2.0","id":"p1","method":"session/request_permission","params":{"requestId":"p1","sessionId":"go-client-acp","title":"Confirm","toolCall":{"toolCallId":"tc-pwd","kind":"execute","rawInput":{"command":"pwd"}},"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"deny","name":"Deny","kind":"reject_once"}]}}`)
				continue
			}
		case "session/cancel":
			if promptID != nil {
				fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"cancelled"}}`+"\n", promptID)
			}
			continue
		case "":
			if string(msg.ID) != `"p1"` {
				continue
			}
			fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-pwd","kind":"execute","title":"pwd","rawInput":{"command":"pwd"},"status":"completed"}}}`)
		default:
			continue
		}
		if msg.Method == "session/prompt" || msg.Method == "" {
			fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}`)
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`+"\n", promptID)
		}
	}
}
