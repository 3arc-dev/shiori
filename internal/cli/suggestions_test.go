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

func TestSuggestNext(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	bin := filepath.Join(t.TempDir(), "pi")
	t.Setenv("SHIORI_PI_BIN", bin)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ncat >> '"+root+"/input'\necho 'Run the tests'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var id, turn string
	now := time.Now()
	cwd := t.TempDir()
	err = store.Update(func(tx *state.Tx) error {
		d, g, err := tx.SaveDraft(state.DraftInput{Cwd: cwd, Draft: domain.Draft{Provider: "pi", Prompt: "Fix the parser"}}, now)
		if err != nil {
			return err
		}
		id = d.ID
		run, err := tx.StartCLI(id, g, owner, now)
		if err != nil {
			return err
		}
		turn = run.Run.TurnID
		return tx.SaveOutput(id, run.Run.ID, []state.Event{{ID: "tool", Value: domain.Event{"type": "tool", "name": "read", "status": "completed", "text": "hidden-log"}}, {ID: "answer", Value: domain.Event{"type": "text", "text": "Parser fixed"}}}, nil, &state.End{TurnID: turn, Status: "completed"}, now.Add(time.Second))
	})
	if err != nil {
		t.Fatal(err)
	}
	c := commandLine{store: store}
	method := c.uiMethods(nil, func(error) {})["threads.suggestNext"]
	request := func(turnID, want string) {
		t.Helper()
		params, _ := json.Marshal(map[string]string{"id": id, "turnId": turnID})
		result, e := method(context.Background(), params)
		if e != nil || result.(map[string]string)["text"] != want {
			t.Fatalf("suggestion: %v %v", result, e)
		}
	}
	if _, err = updateJudgeSettings(store, json.RawMessage(`{"provider":"pi","model":"fixture","consentProvider":"pi","suggestNext":true}`), nil, nil); err == nil {
		t.Fatal("approval consent used for conversation")
	}
	if err = c.assistantSettings([]string{"--provider", "pi", "--model", "fixture", "--allow-suggestions", "pi"}); err != nil {
		t.Fatal(err)
	}
	request(turn, "")
	if err = c.assistantSettings([]string{"--suggestions", "on", "--allow-suggestions", "pi"}); err != nil {
		t.Fatal(err)
	}
	request(id, "")
	request(turn, "Run the tests")
	request(turn, "Run the tests")
	if err = c.assistantSettings([]string{"--suggestions", "off"}); err != nil {
		t.Fatal(err)
	}
	request(turn, "")
	input, err := os.ReadFile(filepath.Join(root, "input"))
	if err != nil || strings.Count(string(input), "Fix the parser") != 1 || !strings.Contains(string(input), "Parser fixed") || strings.Contains(string(input), "hidden-log") {
		t.Fatalf("unexpected model input %q: %v", input, err)
	}
}
