package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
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

// TestRemoteMaskedApprovalBypass proves through the production remote mutation
// gateway that a live masked permission cannot be accepted remotely: forged or
// private provider option IDs are rejected with conflict, only the opaque
// public deny choice resolves the request, and the synthetic model never
// executes anything. The run itself is owned by a real shiori binary worker
// process (the go test binary cannot host gated provider children), while the
// remote handler runs in this process and routes the answers through the
// per-thread permission socket exactly as the desktop does. The authenticated
// read boundary is covered by TestRPCReadBoundary; no daemon is started.
func TestRemoteMaskedApprovalBypass(t *testing.T) {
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
	if _, err := store.SaveProject("", domain.Project{Name: "test-project", Cwd: root}); err != nil {
		t.Fatal(err)
	}
	ui, err := app.NewUI(context.Background(), store, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	c := &commandLine{store: store}
	methods := c.remoteMutationMethods(ui, c.uiMethods(ui, func(error) {}))
	devices, err := remote.OpenDevices(filepath.Join(root, "local/devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, err := devices.PairCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := devices.Exchange(code, "dummy", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	gateway := &remote.Gateway{Devices: devices, Methods: methods, Audit: &remote.Audit{Path: filepath.Join(root, "events/remote-audit.jsonl")}}
	call := func(method string, params any) (int, map[string]json.RawMessage) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"v": 1, "id": 1, "method": method, "params": params})
		req := httptest.NewRequest("POST", "/rpc", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, req)
		var result map[string]json.RawMessage
		if w.Code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, result
	}
	rpcCode := func(method string, params any) string {
		t.Helper()
		status, r := call(method, params)
		if status != 200 {
			t.Fatalf("%s status %d", method, status)
		}
		var e struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(r["error"], &e)
		return e.Code
	}

	// The synthetic ACP agent emits a masked permission (options only, no
	// recognized toolCall) and writes an execution marker only if a private
	// allow choice ever reached it. No real provider binary is used.
	tracePath := filepath.Join(root, "agent-trace")
	executed := filepath.Join(root, "executed")
	fakeAgy := filepath.Join(root, "fake-agy")
	// Resolve the fixture's Ruby interpreter up front; the fixture shebang
	// points directly at it so the child needs no interpreter on PATH.
	rubyPath, err := exec.LookPath("ruby")
	if err != nil || rubyPath == "" {
		t.Fatalf("fixture ruby interpreter: %v", err)
	}
	script := fmt.Sprintf("#!"+rubyPath+"\n"+`require "json"
$stdout.sync = true
trace = File.open(%q, "a")
trace.sync = true
trace.puts("acp")
prompt_id = nil
$stdin.each_line do |line|
  msg = JSON.parse(line) rescue next
  case msg["method"]
  when "initialize", "session/set_model"
    puts JSON.generate({ jsonrpc: "2.0", id: msg["id"], result: {} })
  when "session/new", "session/load"
    puts JSON.generate({ jsonrpc: "2.0", id: msg["id"], result: { sessionId: "remote-masked-session" } })
  when "session/prompt"
    prompt_id = msg["id"]
    trace.puts("prompt")
    puts JSON.generate({
      jsonrpc: "2.0",
      id: "req-1",
      method: "session/request_permission",
      params: {
        requestId: "req-1",
        sessionId: "remote-masked-session",
        title: "Masked fixture request",
        options: [
          { optionId: "allow", name: "Allow", kind: "allow_once" },
          { optionId: "reject", name: "Deny", kind: "reject_once" }
        ]
      }
    })
  when nil
    option = msg.dig("result", "outcome", "optionId")
    trace.puts("answered #{option}")
    if option == "allow"
      File.write(%q, "model executed")
    end
    puts JSON.generate({ jsonrpc: "2.0", id: prompt_id, result: { stopReason: "end_turn" } })
  end
end
`, tracePath, executed)
	if err := os.WriteFile(fakeAgy, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	// The worker child runs under a sanitized minimal environment: temporary
	// HOME and XDG state/config/data directories, the synthetic ACP fixture
	// as agy, every other provider disabled, and a tool PATH that only
	// reaches the fixture's Ruby interpreter. No inherited credentials.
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
		"SHIORI_CLAUDE_BIN=/bin/false", "SHIORI_CURSOR_BIN=/bin/false", "SHIORI_QUOTA_BIN=/bin/false",
		"PATH=" + strings.Join([]string{filepath.Dir(rubyPath), "/bin", "/usr/bin"}, string(os.PathListSeparator)),
	}

	// Start the run in a real binary worker process, as the CLI does.
	var started struct {
		ThreadID string `json:"threadId"`
	}
	runCmd := exec.Command(bin, "run", "-b", "--json", "--provider", "agy", "--cwd", root, "masked fixture")
	runCmd.Env = childEnv
	if out, err := runCmd.CombinedOutput(); err != nil {
		t.Fatalf("background run: %v %s", err, out)
	} else if err := json.Unmarshal(out, &started); err != nil || started.ThreadID == "" {
		t.Fatalf("run output: %s (%v)", out, err)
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
	if card["masked"] != true {
		t.Fatalf("fixture request must stay masked: %v", card)
	}
	if id, _ := card["requestId"].(string); id == "" || id == "req-1" {
		t.Fatalf("private provider request ID leaked: %v", card)
	}
	options, _ := card["options"].([]any)
	var publicDeny string
	for _, rawOption := range options {
		option, _ := rawOption.(map[string]any)
		kind, _ := option["kind"].(string)
		id, _ := option["optionId"].(string)
		if kind == "allow_once" || kind == "allow_always" {
			t.Fatalf("masked card must not expose allow options: %v", card)
		}
		if kind == "reject_once" {
			if id == "" || id == "reject" {
				t.Fatalf("opaque public deny option missing: %v", card)
			}
			publicDeny = id
		}
	}
	if publicDeny == "" {
		t.Fatalf("deny option missing: %v", card)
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
