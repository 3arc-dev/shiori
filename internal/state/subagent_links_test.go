package state

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/runner"
)

func TestSubagentLinksAreReadOnlyProjectionsAndMachineLocal(t *testing.T) {
	s := newTestStore(t)
	id, gen := makeDraft(t, s, "pi")
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var record, failed SubagentRecord
	update(t, s, func(tx *Tx) error {
		parent, err := tx.StartCLI(id, gen, owner, time.Now())
		if err != nil {
			return err
		}
		record, gen, err = tx.ReserveSubagent(id, parent.Run.ID, SubagentRequest{Prompt: "child", RequestID: "link"}, owner, time.Now())
		if err != nil {
			return err
		}
		child, err := tx.StartSubagent(record, gen, owner, time.Now())
		if err != nil {
			return err
		}
		if err := tx.SaveOutput(record.ChildID, child.Run.ID, nil, nil, &End{TurnID: child.Run.TurnID, Status: "completed"}, time.Now()); err != nil {
			return err
		}
		failed, _, err = tx.ReserveSubagent(id, parent.Run.ID, SubagentRequest{Prompt: "failed child", RequestID: "failed"}, owner, time.Now())
		if err != nil {
			return err
		}
		failed, err = tx.ResolveSubagent(failed, "worker executable missing")
		if err != nil {
			return err
		}
		return tx.SaveOutput(id, parent.Run.ID, nil, nil, &End{TurnID: parent.Run.TurnID, Status: "completed"}, time.Now())
	})
	if err := os.Mkdir(filepath.Join(s.Root(), "local/subagents/bad.json"), 0700); err != nil {
		t.Fatal(err)
	}
	check := func(tx *Tx, foreign bool) error {
		threads, err := tx.List(nil)
		if err != nil {
			return err
		}
		want := 3
		if foreign {
			want = 2
		}
		if len(threads) != want {
			t.Fatalf("threads: %+v", threads)
		}
		for _, item := range threads {
			detail, err := tx.Get(item.ID, nil)
			if err != nil {
				return err
			}
			if foreign {
				if item.SubagentFrom != "" || len(item.SubagentTo) != 0 || detail.SubagentFrom != "" || len(detail.SubagentTo) != 0 || !detail.ReadOnly {
					t.Fatalf("foreign links: %+v", detail)
				}
			} else if item.ID == id {
				if len(item.SubagentTo) != 2 || item.SubagentTo[0].ThreadID != record.ChildID || item.SubagentTo[0].RequestID != "link" || item.SubagentTo[0].LaunchStatus != "started" || item.SubagentTo[0].ParentTurnID != record.ParentTurnID || len(detail.SubagentTo) != 2 {
					t.Fatalf("parent links: %+v", item)
				}
				if item.SubagentTo[1].LaunchStatus != "failed" || item.SubagentTo[1].Error != "worker executable missing" {
					t.Fatalf("failed link: %+v", item.SubagentTo[1])
				}
			} else if item.ID == failed.ChildID {
				if item.Status != "error" || item.Error != "worker executable missing" || detail.Status != "error" || detail.Error != item.Error {
					t.Fatalf("failed projection: %+v", item)
				}
			} else if item.SubagentFrom != id || detail.SubagentFrom != id {
				t.Fatalf("child links: %+v", item)
			}
		}
		return nil
	}
	if err := s.Read(func(tx *Tx) error {
		if err := check(tx, false); err != nil {
			return err
		}
		if len(tx.Diagnostics) == 0 {
			t.Fatal("missing corruption diagnostic")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	other := newTestStore(t)
	for _, dir := range []string{"history", "local/threads"} {
		if err := filepath.WalkDir(filepath.Join(s.Root(), dir), func(path string, e os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if bytes.Contains(data, []byte("subagentFrom")) || bytes.Contains(data, []byte("subagentTo")) {
				t.Fatalf("projection persisted in %s", path)
			}
			if dir == "history" {
				rel, _ := filepath.Rel(s.Root(), path)
				dest := filepath.Join(other.Root(), rel)
				if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
					return err
				}
				return os.WriteFile(dest, data, 0600)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := other.Read(func(tx *Tx) error { return check(tx, true) }); err != nil {
		t.Fatal(err)
	}
}

func TestSubagentDiagnosticsOncePerTransaction(t *testing.T) {
	s := newTestStore(t)
	id, _ := makeDraft(t, s, "codex")
	if err := os.MkdirAll(filepath.Join(s.Root(), "local/subagents/bad.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Read(func(tx *Tx) error {
		for i := 0; i < 2; i++ {
			if _, err := tx.Get(id, nil); err != nil {
				return err
			}
		}
		if len(tx.Diagnostics) != 1 {
			t.Fatalf("diagnostics: %+v", tx.Diagnostics)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
