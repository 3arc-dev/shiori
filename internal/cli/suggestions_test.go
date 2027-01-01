package cli

import (
	"context"
	"encoding/json"
	"errors"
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
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ncat >> '"+root+"/input'\nif [ \"$3\" != empty ]; then echo 'Run the tests'; fi\n"), 0700); err != nil {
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
	if _, _, err := suggestionInput(store, "unpaired", id, turn); !errors.Is(err, state.ErrRemoteForbidden) {
		t.Fatalf("remote denial while suggestions disabled: %v", err)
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
	// A successful empty response means there is no useful follow-up.
	if err = c.assistantSettings([]string{"--model", "empty", "--suggestions", "on", "--allow-suggestions", "pi"}); err != nil {
		t.Fatal(err)
	}
	request(turn, "")
	request(turn, "")
	input, err = os.ReadFile(filepath.Join(root, "input"))
	if err != nil || strings.Count(string(input), "Fix the parser") != 2 {
		t.Fatalf("expected only one additional model call for the empty result: %q, %v", input, err)
	}
}

func TestSuggestionCacheCancellationAndRetry(t *testing.T) {
	cache := suggestionCache{entries: make(map[string]*suggestionEntry)}
	key := suggestionKey{turn: "first"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := cache.get(ctx, "s", key, func() (string, error) {
			close(started)
			<-release
			return "shared", nil
		})
		done <- err
	}()
	<-started
	cancel()
	err := <-done
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	fail := func() (string, error) { return "", errors.New("unavailable") }
	if got, err := cache.get(t.Context(), "s", key, fail); err != nil || got != "shared" {
		t.Fatal(got, err)
	}
	key.turn = "second"
	if _, err := cache.get(t.Context(), "s", key, fail); err == nil {
		t.Fatal("expected generation error")
	}
	got, err := cache.get(t.Context(), "s", key, func() (string, error) { return "retry", nil })
	if err != nil || got != "retry" {
		t.Fatal(got, err)
	}
}
