package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/state"
)

// TestRemoteApprovalOpaqueOptions proves through the production remote mutation
// gateway that forged request IDs and private provider option IDs are rejected
// with conflict, while opaque public options resolve the live request cleanly.
func TestRemoteApprovalOpaqueOptions(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "shiori-core")
	build := exec.Command("go", "build", "-o", bin, "../../cmd/shiori")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}

	root, err := os.MkdirTemp("/tmp", "shiori-p4-root-")
	if err != nil || root == "" {
		t.Fatalf("temp state root: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	// Per-thread permission socket paths live under local/run; an oversized
	// state path would fail the run before the fixture even starts.
	if length := len(filepath.Join(root, "local", "run", "shiori.sock")); length > 100 {
		t.Fatalf("state path too long for socket paths: %d", length)
	}
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.SaveProject("", domain.Project{Name: "test-project", Cwd: root})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	ui, err := app.NewUI(context.Background(), store, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	c := &commandLine{store: store}
	methods := c.remoteMutationMethods(ui, c.uiMethods(ui, func(error) {}))
	devices, err := remote.OpenDevices(store)
	if err != nil {
		t.Fatal(err)
	}
	_, token := pairTestDevice(t, devices)
	gateway := &remote.Gateway{MachineID: store.MachineID(), Devices: devices, Methods: methods, Audit: &remote.Audit{Path: filepath.Join(root, "events/remote-audit.jsonl")}}
	call := gatewayCall(t, gateway)
	rpcCode := func(method string, params any) string {
		t.Helper()
		_, reason := call(token, method, params)
		return reason
	}
	// The synthetic ACP agent emits a masked permission (options only, no
	// recognized toolCall) and writes an execution marker only if a private
	// allow choice ever reached it. No real provider binary is used.
	tracePath := filepath.Join(root, "agent-trace")
	executed := filepath.Join(root, "executed")
	fakeAgy := filepath.Join(root, "fake-agy")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
exec %q -test.run='^TestMaskedAgyProcess$' -- %q %q`, exe, tracePath, executed)
	if err := os.WriteFile(fakeAgy, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	// Use an isolated home and system tools only. No inherited credentials.
	childHome := filepath.Join(root, "home")
	childEnv := []string{
		"HOME=" + childHome,
		"XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
		"XDG_DATA_HOME=" + filepath.Join(root, "data"),
		"XDG_STATE_HOME=" + filepath.Join(root, "xdg-state"),
		"SHIORI_STATE_DIR=" + root,
		"SHIORI_AGY_BIN=" + fakeAgy,
		"SHIORI_DISABLED_PROVIDERS=",
		"SHIORI_CODEX_BIN=/bin/false", "SHIORI_PI_BIN=/bin/false",
		"SHIORI_CLAUDE_BIN=/bin/false", "SHIORI_GROK_BIN=/bin/false", "SHIORI_QUOTA_BIN=/bin/false",
		"PATH=/bin:/usr/bin",
	}

	// Start the run in a real binary worker process, as the CLI does.
	var started struct {
		ThreadID string `json:"sessionId"`
	}
	runCmd := exec.Command(bin, "run", "-b", "--json", "--provider", "agy", "--cwd", root, "masked fixture")
	runCmd.Env = childEnv
	var diag strings.Builder
	runCmd.Stderr = &diag
	if out, err := runCmd.Output(); err != nil {
		t.Fatalf("background run: %v %s", err, diag.String())
	} else if err := json.Unmarshal(out, &started); err != nil || started.ThreadID == "" {
		t.Fatalf("run output: %s (%v)", out, err)
	}

	if !strings.Contains(diag.String(), "running directly") {
		t.Fatalf("missing fallback diagnostic: %s", diag.String())
	}

	// Wait for the live masked permission on the stored thread.
	deadline := time.Now().Add(20 * time.Second)
	var card domain.Event
	for {
		var thread domain.Thread
		if err := store.Read(func(tx *state.Tx) error {
			var err error
			thread, err = tx.Get(started.ThreadID, nil)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if thread.Status == "waiting_permission" && len(thread.Turns) > 0 {
			for _, event := range thread.Turns[len(thread.Turns)-1].Events {
				if event["type"] == "permission" && event["decision"] == nil {
					card = event
				}
			}
			if card != nil {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("masked permission did not appear: %+v", thread)
		}
		time.Sleep(30 * time.Millisecond)
	}
	if id, _ := card["requestId"].(string); id == "" || id == "req-1" {
		t.Fatalf("private provider request ID leaked: %v", card)
	}
	options, _ := card["options"].([]any)
	var publicAllow, publicDeny string
	for _, rawOption := range options {
		option, _ := rawOption.(map[string]any)
		kind, _ := option["kind"].(string)
		id, _ := option["optionId"].(string)
		if kind == "allow_once" {
			if id == "" || id == "allow" {
				t.Fatalf("opaque public allow option missing: %v", card)
			}
			publicAllow = id
		}
		if kind == "reject_once" {
			if id == "" || id == "reject" {
				t.Fatalf("opaque public deny option missing: %v", card)
			}
			publicDeny = id
		}
	}
	if publicAllow == "" || publicDeny == "" {
		t.Fatalf("expected both allow and deny options: %v", card)
	}
	turn := ""
	var threadOnce domain.Thread
	if err := store.Read(func(tx *state.Tx) error {
		var err error
		threadOnce, err = tx.Get(started.ThreadID, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	turn = threadOnce.Turns[len(threadOnce.Turns)-1].ID

	// A forged public request ID with a private allow option must not resolve.
	if e := rpcCode("threads.answerPermission", map[string]any{"id": started.ThreadID, "turnId": turn, "requestId": "00000000-0000-4000-8000-000000000000", "optionId": "allow"}); e != "conflict" {
		t.Fatalf("forged request ID accepted: %q", e)
	}
	// The private provider option ID must not resolve either.
	if e := rpcCode("threads.answerPermission", map[string]any{"id": started.ThreadID, "turnId": turn, "requestId": card["requestId"], "optionId": "allow"}); e != "conflict" {
		t.Fatalf("private allow option accepted: %q", e)
	}
	// The card is still live and unanswered after both bypass attempts.
	var still domain.Thread
	if err := store.Read(func(tx *state.Tx) error {
		var err error
		still, err = tx.Get(started.ThreadID, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if still.Status != "waiting_permission" {
		t.Fatalf("bypass attempt changed the thread: %+v", still)
	}
	if _, err := os.Stat(executed); !os.IsNotExist(err) {
		t.Fatalf("model executed without an answer: %v", err)
	}

	// Only the real public reject choice resolves the live request.
	if e := rpcCode("threads.answerPermission", map[string]any{"id": started.ThreadID, "turnId": turn, "requestId": card["requestId"], "optionId": publicDeny}); e != "" {
		t.Fatalf("public reject choice: %q", e)
	}
	idleDeadline := time.Now().Add(20 * time.Second)
	for {
		var thread domain.Thread
		if err := store.Read(func(tx *state.Tx) error {
			var err error
			thread, err = tx.Get(started.ThreadID, nil)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if thread.Status == "idle" {
			break
		}
		if time.Now().After(idleDeadline) {
			t.Fatalf("deny did not complete the turn: %+v", thread)
		}
		time.Sleep(30 * time.Millisecond)
	}
	data, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	// The model saw exactly one deny answer and never an allow.
	if got := strings.Count(string(data), "answered reject"); got != 1 || strings.Contains(string(data), "answered allow") {
		t.Fatalf("agent trace: %s", data)
	}
	if _, err := os.Stat(executed); !os.IsNotExist(err) {
		t.Fatalf("model executed on the remote deny path: %v", err)
	}
}

func TestMaskedAgyProcess(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 {
		t.Skip("fixture process")
	}
	// Bound the detached worker's wait if the test exits before answering.
	time.AfterFunc(time.Minute, func() { os.Exit(2) })
	trace, err := os.OpenFile(args[0], os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		panic(err)
	}
	fmt.Fprintln(trace, "acp")
	in := json.NewDecoder(os.Stdin)
	var promptID json.RawMessage
	for {
		var msg struct {
			ID     json.RawMessage
			Method string
			Result struct{ Outcome struct{ OptionID string } }
		}
		if in.Decode(&msg) != nil {
			os.Exit(0)
		}

		switch msg.Method {
		case "initialize", "session/set_model":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{}}`+"\n", msg.ID)
		case "session/new", "session/load":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"remote-masked-session"}}`+"\n", msg.ID)
		case "session/prompt":
			promptID = msg.ID
			fmt.Fprintln(trace, "prompt")
			fmt.Println(`{"jsonrpc":"2.0","id":"req-1","method":"session/request_permission","params":{"requestId":"req-1","sessionId":"remote-masked-session","title":"Masked fixture request","options":[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"reject","name":"Deny","kind":"reject_once"}]}}`)
		case "":
			option := msg.Result.Outcome.OptionID
			fmt.Fprintln(trace, "answered", option)
			if option == "allow" {
				if err := os.WriteFile(args[1], []byte("model executed"), 0600); err != nil {
					panic(err)
				}
			}
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`+"\n", promptID)
		}
	}
}
