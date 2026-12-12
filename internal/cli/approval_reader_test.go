package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"

	"github.com/3arc-dev/shiori/internal/state"
)

func TestJudgeStatusReadOnlyAndLocalRecoveryRegistry(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), "local", "config.json")
	if err := os.WriteFile(path, []byte(`{"autoApprove":{"judge":{"enabled":true,"baseURL":"https://example.invalid","model":"canary"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	c := commandLine{store: store}
	methods := c.uiMethods(nil, func(error) {})
	result, rpcErr := methods["judgeStatus.get"](context.Background(), json.RawMessage(`{}`))
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	encoded, _ := json.Marshal(result)
	if string(encoded) != `{"enabled":true,"available":false}` {
		t.Fatalf("status: %s", encoded)
	}
	if _, rpcErr := methods["judgeStatus.get"](context.Background(), json.RawMessage(`{"secret":"canary"}`)); rpcErr == nil {
		t.Fatal("accepted extra parameters")
	}
	for _, name := range []string{"threads.approvalRecovery", "threads.resolveApprovalOutcome"} {
		if methods[name] == nil {
			t.Fatalf("missing %s", name)
		}
		if c.readMethods(nil, func(error) {})[name] != nil {
			t.Fatalf("%s on read socket", name)
		}
	}
}

func TestApprovalRecoveryRPCIndividualResolution(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var id string
	var generation uint64
	var started state.Started
	err = store.Update(func(tx *state.Tx) error {
		thread, gen, err := tx.SaveUIDraft(state.DraftInput{Cwd: store.Root(), Draft: domain.Draft{Provider: "pi", Prompt: "fixture"}}, time.Now())
		if err != nil {
			return err
		}
		id, generation = thread.ID, gen
		started, err = tx.StartCLI(id, generation, runner.Identity{PID: 2, PGID: 2, UID: 0, StartedAt: "fixture"}, time.Now())
		if err != nil {
			return err
		}
		if err = tx.BeginApproval(id, started.Run.ID, "request1", 1, "private-correlation"); err != nil {
			return err
		}
		if err = tx.PrepareApprovalResponse(id, started.Run.ID, "request1", 1); err != nil {
			return err
		}
		return tx.SaveOutput(id, started.Run.ID, nil, nil, &state.End{TurnID: started.Run.TurnID, Status: "completed"}, time.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	methods := (&commandLine{store: store}).uiMethods(nil, func(error) {})
	params, _ := json.Marshal(map[string]any{"id": id})
	result, rpcErr := methods["threads.approvalRecovery"](context.Background(), params)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), "private-correlation") || !strings.Contains(string(encoded), `"requestId":"request1"`) {
		t.Fatalf("projection: %s", encoded)
	}
	params, _ = json.Marshal(map[string]any{"id": id, "runId": started.Run.ID, "requestId": "request1", "generation": 1})
	result, rpcErr = methods["threads.resolveApprovalOutcome"](context.Background(), params)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	encoded, _ = json.Marshal(result)
	if string(encoded) != `{"ok":true}` {
		t.Fatalf("result: %s", encoded)
	}
	if _, rpcErr = methods["threads.resolveApprovalOutcome"](context.Background(), params); rpcErr == nil {
		t.Fatal("duplicate resolution accepted")
	}
}
