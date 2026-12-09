package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestRenameCommandByFullAndShortID(t *testing.T) {
	root := t.TempDir()
	cwd := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)

	s, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var created domain.Thread
	if err := s.Update(func(tx *state.Tx) error {
		var saveErr error
		created, _, saveErr = tx.SaveDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "codex", Prompt: "初期タイトル"},
			Cwd:   cwd,
		}, time.Now())
		return saveErr
	}); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) (string, string, error) {
		var out, diag bytes.Buffer
		err := Run(context.Background(), args, strings.NewReader(""), &out, &diag)
		return out.String(), diag.String(), err
	}

	// フル ID で変更
	out, diag, err := run("rename", created.ID, "フルIDで変更")
	if err != nil {
		t.Fatalf("rename by full ID failed: %v %s", err, diag)
	}
	if !strings.Contains(out, created.ID+"\tフルIDで変更") {
		t.Fatalf("unexpected stdout: %q", out)
	}

	// 短縮 ID + --json で変更
	shortRef := "#" + created.ShortID
	out, diag, err = run("rename", shortRef, "--json", "短縮IDで変更")
	if err != nil {
		t.Fatalf("rename by short ID failed: %v %s", err, diag)
	}
	var decoded domain.Thread
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("invalid json output: %v (%s)", err, out)
	}
	if decoded.ID != created.ID || decoded.Title != "短縮IDで変更" {
		t.Fatalf("decoded thread = %+v", decoded)
	}

	// 空白のみはエラー
	if _, _, err := run("rename", created.ID, "   "); err == nil {
		t.Fatal("expected error for blank title")
	}
}

func TestUIMethodThreadsSetTitle(t *testing.T) {
	root := t.TempDir()
	cwd := t.TempDir()
	s, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var created domain.Thread
	if err := s.Update(func(tx *state.Tx) error {
		var saveErr error
		created, _, saveErr = tx.SaveUIDraft(state.DraftInput{
			Draft: domain.Draft{Provider: "codex", Prompt: "元の名前"},
			Cwd:   cwd,
		}, time.Now())
		return saveErr
	}); err != nil {
		t.Fatal(err)
	}

	c := &commandLine{store: s}
	methods := c.uiMethods(nil, func(error) {})
	handler, ok := methods["threads.setTitle"]
	if !ok {
		t.Fatal("threads.setTitle method is missing")
	}

	// 正常系
	params, _ := json.Marshal(map[string]any{"id": created.ID, "title": "  新しいセッション名\nサブ  "})
	if _, rpcErr := handler(context.Background(), params); rpcErr != nil {
		t.Fatalf("threads.setTitle failed: %+v", rpcErr)
	}
	var loaded domain.Thread
	if err := s.Read(func(tx *state.Tx) error {
		var getErr error
		loaded, getErr = tx.Get(created.ID, nil)
		return getErr
	}); err != nil {
		t.Fatal(err)
	}
	if loaded.Title != "新しいセッション名 サブ" {
		t.Fatalf("loaded title = %q", loaded.Title)
	}

	// 空文字は invalid_params
	blankParams, _ := json.Marshal(map[string]any{"id": created.ID, "title": "   "})
	if _, rpcErr := handler(context.Background(), blankParams); rpcErr == nil || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for blank title, got %+v", rpcErr)
	}
}

func TestSaveDraftRejectsStaleGeneration(t *testing.T) {
	root := t.TempDir()
	s, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var thread domain.Thread
	var generation uint64
	if err := s.Update(func(tx *state.Tx) error {
		var e error
		thread, generation, e = tx.SaveUIDraft(state.DraftInput{Cwd: t.TempDir(), Draft: domain.Draft{Provider: "codex", Prompt: "initial"}}, time.Now())
		return e
	}); err != nil {
		t.Fatal(err)
	}
	c := &commandLine{store: s}
	save := c.draftMethod(nil, true)
	params, _ := json.Marshal(map[string]any{"id": thread.ID, "expectedDraftGeneration": generation, "draft": map[string]any{"provider": "codex", "prompt": "first"}})
	if _, rpcErr := save(context.Background(), params); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if _, rpcErr := save(context.Background(), params); rpcErr == nil || rpcErr.Code != "conflict" {
		t.Fatalf("stale save: %v", rpcErr)
	}
}
