package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

// The helper withholds the MCP response after the real worker acknowledged its
// persisted first turn. Killing this process models loss of the parent MCP.
func subagentMCPGate() int {
	err := app.ServeDraftMCPWithSubagents(context.Background(), os.Args[1:], os.Stdin, os.Stdout, func(root string, r state.SubagentRecord, g uint64) (bool, error) {
		reqR, reqW, err := os.Pipe()
		if err != nil {
			return true, err
		}
		defer reqR.Close()
		defer reqW.Close()
		ackR, ackW, err := os.Pipe()
		if err != nil {
			return true, err
		}
		defer ackR.Close()
		defer ackW.Close()
		cmd := exec.Command(os.Args[0], "_run-worker")
		cmd.Env = append(os.Environ(), "SHIORI_TEST_MCP_GATE=0", "SHIORI_TEST_CLI=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.ExtraFiles = []*os.File{reqR, ackW}
		if err := cmd.Start(); err != nil {
			return true, err
		}
		go cmd.Wait()
		reqR.Close()
		ackW.Close()
		if err := json.NewEncoder(reqW).Encode(map[string]any{"id": r.ChildID, "generation": g, "root": root, "reservation": r}); err != nil {
			return false, err
		}
		reqW.Close()
		var ack struct {
			OK    bool
			Error string
		}
		if err := json.NewDecoder(ackR).Decode(&ack); err != nil {
			return false, err
		}
		if !ack.OK {
			return true, fmt.Errorf("worker: %s", ack.Error)
		}
		if err := os.WriteFile(os.Getenv("SHIORI_TEST_MCP_READY"), []byte(r.ChildID), 0600); err != nil {
			return false, err
		}
		select {}
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func TestSubagentSurvivesMCPExitAndOtherParentReadsFirstResult(t *testing.T) {
	f := newFixture(t)
	root := os.Getenv("SHIORI_STATE_DIR")
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	startParent := func() state.Started {
		t.Helper()
		var thread domain.Thread
		var gen uint64
		if err := store.Update(func(tx *state.Tx) error {
			var e error
			thread, gen, e = tx.SaveDraft(state.DraftInput{Cwd: f.root, Draft: domain.Draft{Provider: "pi", Prompt: "parent"}}, time.Now())
			return e
		}); err != nil {
			t.Fatal(err)
		}
		started, err := app.StartCLI(store, thread.ID, gen)
		if err != nil {
			t.Fatal(err)
		}
		return started
	}
	parent := startParent()
	ready := filepath.Join(f.root, "mcp-ready")
	release := filepath.Join(f.root, "release")
	cmd := f.command(root, parent.Thread.ID, parent.Run.ID)
	cmd.Env = append(cmd.Env, "SHIORI_TEST_MCP_GATE=1", "SHIORI_TEST_MCP_READY="+ready, "SHIORI_TEST_SUBAGENT_RELEASE="+release)
	cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"spawn_subsession","arguments":{"request_id":"first","prompt":"child task"}}}` + "\n")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	var childID string
	for {
		data, err := os.ReadFile(ready)
		if err == nil {
			childID = string(data)
			break
		}
		if time.Now().After(deadline) {
			cmd.Process.Kill()
			cmd.Wait()
			t.Fatalf("MCP never acknowledged worker: %s", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if out.Len() != 0 {
		t.Fatalf("MCP responded before kill: %s", out.String())
	}
	if err := store.Update(func(tx *state.Tx) error {
		return tx.SaveOutput(parent.Thread.ID, parent.Run.ID, nil, nil, &state.End{TurnID: parent.Run.TurnID, Status: "stopped"}, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitForSubagentTurn(t, store, childID)
	other := startParent()
	wait := func() string {
		t.Helper()
		req := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"wait_subsessions","arguments":{"ids":[%q],"timeout_seconds":0}}}`, childID)
		mcp := f.command("_draft-mcp", root, other.Thread.ID, other.Run.ID)
		mcp.Stdin = strings.NewReader(req + "\n")
		raw, err := mcp.CombinedOutput()
		if err != nil {
			t.Fatalf("wait: %v %s", err, raw)
		}
		var r struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		if err := json.Unmarshal(raw, &r); err != nil || r.Result.IsError || len(r.Result.Content) != 1 {
			t.Fatalf("wait response: %s %v", raw, err)
		}
		return r.Result.Content[0].Text
	}
	first := wait()
	if !strings.Contains(first, `"status":"completed"`) || !strings.Contains(first, "pi reply child task") {
		t.Fatalf("first result: %s", first)
	}
	// A manually started second child turn must not replace the delegated result.
	f.call("run", "--session", childID, "--json", "follow up")
	if got := wait(); got != first {
		t.Fatalf("first result changed after follow-up: %s vs %s", got, first)
	}
}
