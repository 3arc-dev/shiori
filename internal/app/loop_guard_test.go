package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestCommandLoopGuardTriggersOnRepeatedCommand(t *testing.T) {
	b := newEventBuffer()
	g := newCommandLoopGuard(10)

	cmd := "xcodebuild -scheme Shiori build 2>&1 | tail -4"
	for i := 1; i <= 10; i++ {
		key := fmt.Sprintf("pi:call-%d", i)
		// 引数がまだ空の toolcall_start は保留され、カウントもリセットもされない。
		id := b.add(key, domain.Event{"type": "tool", "name": "bash", "status": "running"})
		if err := g.observe(id, domain.Event{"type": "tool", "name": "bash", "status": "running"}); err != nil {
			t.Fatalf("unexpected trip at empty start %d: %v", i, err)
		}

		// 引数確定（toolcall_end）で初めてカウントされる。
		ev := domain.Event{
			"type":   "tool",
			"name":   "bash",
			"input":  map[string]any{"command": cmd},
			"status": "running",
		}
		id = b.add(key, ev)
		err := g.observe(id, ev)
		if i < 10 && err != nil {
			t.Fatalf("tripped too early at %d: %v", i, err)
		}
		if i == 10 {
			if err == nil {
				t.Fatal("expected loop error on 10th identical command")
			}
			if !strings.Contains(err.Error(), "10 回") || !strings.Contains(err.Error(), cmd) {
				t.Fatalf("unexpected error message: %q", err.Error())
			}
			return
		}

		// 同一ツール ID の後続更新（execution_end）は二重カウントされない。
		done := domain.Event{
			"type":   "tool",
			"name":   "bash",
			"input":  map[string]any{"command": cmd},
			"output": "error",
			"status": "completed",
		}
		id = b.add(key, done)
		if err := g.observe(id, done); err != nil {
			t.Fatalf("duplicate event for same tool id must not re-count at %d: %v", i, err)
		}

		// 間に思考やテキストが出ても、別ツール実行がなければ連続カウントは維持される。
		thought := domain.Event{"type": "thought", "text": "retry"}
		if err := g.observe(b.add("", thought), thought); err != nil {
			t.Fatalf("thought must not trip: %v", err)
		}
	}
}

func TestCommandLoopGuardResetsOnProgressAndAllowsSleepPolling(t *testing.T) {
	b := newEventBuffer()
	g := newCommandLoopGuard(10)

	runCmd := func(key, cmd string) error {
		ev := domain.Event{"type": "tool", "name": "bash", "input": map[string]any{"command": cmd}, "status": "running"}
		return g.observe(b.add(key, ev), ev)
	}

	for i := 0; i < 9; i++ {
		if err := runCmd(fmt.Sprintf("c1-%d", i), "go test ./..."); err != nil {
			t.Fatalf("unexpected trip at %d: %v", i, err)
		}
	}
	// ファイル編集などの別ツールを挟めばリセット。
	edit := domain.Event{"type": "tool", "name": "edit", "input": map[string]any{"path": "a.go"}, "status": "completed"}
	if err := g.observe(b.add("edit-1", edit), edit); err != nil {
		t.Fatalf("edit must not trip: %v", err)
	}
	for i := 0; i < 9; i++ {
		if err := runCmd(fmt.Sprintf("c2-%d", i), "go test ./..."); err != nil {
			t.Fatalf("unexpected trip after edit reset at %d: %v", i, err)
		}
	}
	// 別コマンドを挟んでもリセット。
	if err := runCmd("other-1", "git status"); err != nil {
		t.Fatalf("different command must not trip: %v", err)
	}
	for i := 0; i < 9; i++ {
		if err := runCmd(fmt.Sprintf("c3-%d", i), "go test ./..."); err != nil {
			t.Fatalf("unexpected trip after command change at %d: %v", i, err)
		}
	}

	// sleep を含む待機ポーリング（crit 監視等）は連打検知の対象外。
	for i := 0; i < 25; i++ {
		if err := runCmd(fmt.Sprintf("poll-%d", i), "sleep 10 && cat /tmp/crit.log"); err != nil {
			t.Fatalf("sleep polling must not trip at %d: %v", i, err)
		}
	}
}

func TestCommandLoopGuardSupportsProviderInputShapes(t *testing.T) {
	cases := []struct {
		name  string
		input any
	}{
		{name: "codex string", input: "swift test"},
		{name: "agy CommandLine", input: map[string]any{"CommandLine": "swift test"}},
		{name: "cmd key", input: map[string]any{"cmd": "swift test"}},
		{name: "claude empty then filled", input: map[string]any{"command": "swift   test"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := newEventBuffer()
			g := newCommandLoopGuard(3)
			var lastErr error
			for i := 1; i <= 3; i++ {
				key := fmt.Sprintf("k-%d", i)
				// 空 map (claude content_block_start 相当) を先に流しても壊れないこと。
				emptyEv := domain.Event{"type": "tool", "name": "Bash", "input": map[string]any{}, "status": "running"}
				if err := g.observe(b.add(key, emptyEv), emptyEv); err != nil {
					t.Fatalf("empty map must not trip: %v", err)
				}
				ev := domain.Event{"type": "tool", "name": "Bash", "input": tc.input, "status": "running"}
				lastErr = g.observe(b.add(key, ev), ev)
			}
			if lastErr == nil {
				t.Fatal("expected loop guard to trip on 3rd identical command")
			}
		})
	}
}

func TestExecuteCLIStopsRepeatedCommandLoop(t *testing.T) {
	root := t.TempDir()
	binDir := t.TempDir()
	script := `#!/bin/sh
cat >/dev/null
i=1
while [ "$i" -le 50 ]; do
  printf '{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","id":"call_%d","toolName":"bash"}}\n' "$i"
  printf '{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","id":"call_%d","toolCall":{"id":"call_%d","name":"bash","arguments":{"command":"xcodebuild -scheme Shiori build 2>&1 | tail -4"}}}}\n' "$i" "$i"
  printf '{"type":"tool_execution_start","toolCallId":"call_%d","toolName":"bash","args":{"command":"xcodebuild -scheme Shiori build 2>&1 | tail -4"}}\n' "$i"
  printf '{"type":"tool_execution_end","toolCallId":"call_%d","toolName":"bash","result":{"content":[{"type":"text","text":"xcodebuild: error"}]},"isError":false}\n' "$i"
  i=$((i + 1))
  sleep 0.01
done
`
	if err := os.WriteFile(filepath.Join(binDir, "pi"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var thread domain.Thread
	var gen uint64
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		thread, gen, err = tx.SaveUIDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "pi", Prompt: "loop test"},
			Cwd:   root,
		}, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	final, err := ExecuteCLI(context.Background(), store, thread.ID, gen, func(err error) { t.Logf("warn: %v", err) })
	if err != nil {
		t.Fatalf("ExecuteCLI failed: %v", err)
	}
	if final.Status != "error" {
		t.Fatalf("expected thread status error, got %q", final.Status)
	}
	if len(final.Turns) != 1 {
		t.Fatalf("expected 1 turn, got %d", len(final.Turns))
	}
	turn := final.Turns[0]
	if turn.Status != "error" || turn.ErrorKind != domain.ErrorKindProviderError {
		t.Fatalf("expected error/provider_error, got %q/%q", turn.Status, turn.ErrorKind)
	}
	if !strings.Contains(turn.Error, "同じコマンドが連続で 10 回実行されたため、無限ループと判断して自動停止しました") {
		t.Fatalf("unexpected turn error: %q", turn.Error)
	}
	toolCount := 0
	for _, ev := range turn.Events {
		if ev["type"] == "tool" {
			toolCount++
		}
	}
	if toolCount != 10 {
		t.Fatalf("expected execution to stop at 10 tool calls, got %d", toolCount)
	}
}

func TestACPTurnHandleStopsRepeatedCommandLoop(t *testing.T) {
	turn := &acpTurn{
		job:       &uiRun{},
		buffer:    newEventBuffer(),
		loopGuard: newCommandLoopGuard(3),
	}
	var err error
	for i := 1; i <= 3; i++ {
		msg := acpMessage{
			Method: "session/update",
			Params: map[string]any{
				"update": map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    fmt.Sprintf("call-%d", i),
					"title":         "run_command",
					"rawInput":      map[string]any{"CommandLine": "xcodebuild -scheme Shiori build"},
				},
			},
		}
		err = turn.handle(msg, "", true)
	}
	if err == nil || turn.loopErr == nil {
		t.Fatalf("expected acpTurn to return loop error, got err=%v loopErr=%v", err, turn.loopErr)
	}
	end, status := acpFinish(turn, err)
	if status != "error" || end.Status != "error" || end.ErrorKind != domain.ErrorKindProviderError || end.Error == nil || !strings.Contains(*end.Error, "3 回") {
		t.Fatalf("unexpected acpFinish result: status=%q end=%+v", status, end)
	}
}

func TestCodexTurnHandleStopsRepeatedCommandLoop(t *testing.T) {
	turn := &codexTurn{
		parser:    provider.NewCodexAppServerParser(),
		buffer:    newEventBuffer(),
		loopGuard: newCommandLoopGuard(3),
	}
	var err error
	for i := 1; i <= 3; i++ {
		msg := acpMessage{
			Method: "item/started",
			Params: map[string]any{
				"item": map[string]any{
					"id":      fmt.Sprintf("cmd-%d", i),
					"type":    "commandExecution",
					"command": "xcodebuild -scheme Shiori build",
					"status":  "inProgress",
				},
			},
		}
		err = turn.handle(msg)
	}
	if err == nil || turn.loopErr == nil {
		t.Fatalf("expected codexTurn to return loop error, got err=%v loopErr=%v", err, turn.loopErr)
	}
	if !strings.Contains(turn.loopErr.Error(), "3 回") {
		t.Fatalf("unexpected codex loopErr: %q", turn.loopErr.Error())
	}
}
