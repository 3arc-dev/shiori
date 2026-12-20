package state

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func incomingFixture(t *testing.T) (*Store, domain.Project, HandoffPackage) {
	t.Helper()
	s := newTestStore(t)
	project, err := s.SaveProject("", domain.Project{Name: "workspace", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetHandoffWrites(true); err != nil {
		t.Fatal(err)
	}
	if err = s.SetRemoteProjectExecution(project.ID, true); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveRemoteDevices([]RemoteDevice{{ID: "sender", Scope: domain.RemoteExecute, TokenHash: "fixture"}}); err != nil {
		t.Fatal(err)
	}
	return s, project, HandoffPackage{
		HandoffID:       "7f4bf5e7-8075-40fc-b2d2-cde62fe718b0",
		TargetMachineID: s.machine, ProjectID: project.ID, Provider: "codex", PermissionMode: "sandbox_read_only",
		Parent:         domain.ThreadRef{MachineID: "1d5acf21-34c2-43d5-be91-c563bfce301a", ThreadID: "source"},
		SourceSequence: 2, LastTurnID: "last", Context: "Private context", NextInstruction: "My next task",
	}
}

func acceptIncoming(t *testing.T, s *Store, p HandoffPackage) HandoffAcceptance {
	t.Helper()
	var a HandoffAcceptance
	update(t, s, func(tx *Tx) error {
		var err error
		a, err = tx.AcceptHandoff(p, "sender", time.Now())
		return err
	})
	return a
}

func TestHandoffRecoveryAtDurableBoundaries(t *testing.T) {
	for _, stop := range []string{"reservation", "history", "draft", "receipt"} {
		t.Run(stop, func(t *testing.T) {
			s, project, p := incomingFixture(t)
			var r incomingHandoff
			update(t, s, func(tx *Tx) error {
				var err error
				r, err = tx.prepareHandoff(p, project, time.Now())
				if err != nil {
					return err
				}
				if err = tx.reserveHandoff(r, true); err != nil || stop == "reservation" {
					return err
				}
				if err = tx.publishHandoff(r); err != nil || stop == "history" {
					return err
				}
				if err = writeJSON(tx.localFile(r.Link.Child.ThreadID), r.Prepared, true); err != nil || stop == "draft" {
					return err
				}
				_, err = tx.completeHandoff(r, "sender")
				return err
			})
			s, err := Open(s.root)
			if err != nil {
				t.Fatal(err)
			}
			id := r.Link.Child.ThreadID
			if stop != "receipt" {
				update(t, s, func(tx *Tx) error {
					got, err := tx.GetHandoffAcceptance(p.HandoffID, "sender")
					if err != nil || got.State != "pending" || got.DraftGeneration != 0 {
						t.Fatalf("query: %+v %v", got, err)
					}
					if th, err := tx.Get(id, nil); err == nil && (!th.ReadOnly || th.Draft != nil) {
						t.Fatal("exposed pending draft")
					}
					if _, _, err := tx.SaveUIDraft(DraftInput{ID: id, Draft: domain.Draft{Provider: "codex", Prompt: "other"}}, time.Now()); err == nil {
						t.Fatal("edited pending draft")
					}
					if _, err := tx.Enqueue(id, "other", nil, time.Now()); err == nil {
						t.Fatal("queued on pending draft")
					}
					if _, err := tx.StartUI(id, 1, testOwner, time.Now()); err == nil {
						t.Fatal("sent pending draft")
					}
					return nil
				})
			}
			got := acceptIncoming(t, s, p)
			if got.State != "accepted" || got.ID != id || got.DraftGeneration != 1 || got.Digest != p.Digest() {
				t.Fatal(got)
			}
			if again := acceptIncoming(t, s, p); again != got {
				t.Fatalf("lost reply changed acceptance: %+v", again)
			}
			assertThread(t, s, id, func(th domain.Thread) {
				if th.Draft == nil || th.Draft.Prompt != p.Prompt() || th.ParentHandoff == nil || *th.ParentHandoff != r.Link || len(th.Turns) != 0 || th.ReadOnly {
					t.Fatal(th)
				}
			})
			data := syncFixtureBytes(t, s, s.machine, 1)
			if bytes.Contains(data, []byte(p.Context)) || bytes.Contains(data, []byte(p.NextInstruction)) || bytes.Contains(data, []byte(project.Cwd)) {
				t.Fatal("private draft in history")
			}
			if _, err = os.Stat(filepath.Join(historyPath(s), fileName(2))); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("duplicate handoff")
			}
			startFixture(t, s, id, 1, testOwner)
			if data = syncFixtureBytes(t, s, s.machine, 2); bytes.Contains(data, []byte(`"kind":"create"`)) || !bytes.Contains(data, []byte(`"kind":"start"`)) {
				t.Fatal("unexpected first send")
			}
		})
	}
}

func TestHandoffConcurrentRetryAndEdits(t *testing.T) {
	s, _, p := incomingFixture(t)
	var wg sync.WaitGroup
	results := make([]HandoffAcceptance, 4)
	for i := range results {
		wg.Go(func() {
			err := s.Update(func(tx *Tx) error {
				var err error
				results[i], err = tx.AcceptHandoff(p, "sender", time.Now())
				return err
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	first := results[0]
	for _, got := range results {
		if got != first || got.ID == "" || got.State != "accepted" {
			t.Fatal(results)
		}
	}
	update(t, s, func(tx *Tx) error {
		if err := tx.SetPermissionMode(first.ID, "sandbox_workspace_write"); err != nil {
			return err
		}
		if _, err := tx.StartUI(first.ID, first.DraftGeneration, testOwner, time.Now()); !errors.Is(err, domain.ErrConflict) {
			t.Fatal("stale mode was sendable", err)
		}
		return nil
	})
	if got := acceptIncoming(t, s, p); got.State != "changed" || got.DraftGeneration != 0 {
		t.Fatal(got)
	}
	update(t, s, func(tx *Tx) error {
		_, _, err := tx.SaveUIDraft(DraftInput{ID: first.ID, Draft: domain.Draft{Provider: p.Provider, Prompt: "my edits"}}, time.Now())
		return err
	})
	if got := acceptIncoming(t, s, p); got.State != "changed" || got.ID != first.ID || got.DraftGeneration != 0 {
		t.Fatal(got)
	}
	assertThread(t, s, first.ID, func(th domain.Thread) {
		if th.Draft.Prompt != "my edits" {
			t.Fatal("edited draft overwritten")
		}
	})
	update(t, s, func(tx *Tx) error { return tx.Delete(first.ID, time.Now()) })
	s, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := acceptIncoming(t, s, p); got.State != "deleted" || got.ID != first.ID || got.DraftGeneration != 0 {
		t.Fatal(got)
	}
	requireMissing(t, s, first.ID)
}

func TestHandoffQueuedTurnDoesNotAcknowledgeDraft(t *testing.T) {
	s, _, p := incomingFixture(t)
	accepted := acceptIncoming(t, s, p)
	update(t, s, func(tx *Tx) error {
		if _, err := tx.Enqueue(accepted.ID, "other", nil, time.Now()); err != nil {
			return err
		}
		_, started, err := tx.StartNextQueued(accepted.ID, testOwner, time.Now())
		if !started {
			t.Fatal("queue did not start", err)
		}
		return err
	})
	s, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := acceptIncoming(t, s, p); got.State != "changed" || got.DraftGeneration != 0 {
		t.Fatal(got)
	}
	assertThread(t, s, accepted.ID, func(th domain.Thread) {
		if th.Draft == nil || th.Draft.Prompt != p.Prompt() {
			t.Fatal("lost the actual draft")
		}
	})
}

func TestHandoffProjectMovedAfterAcceptance(t *testing.T) {
	s, project, p := incomingFixture(t)
	acceptIncoming(t, s, p)
	if _, err := s.SaveProject(project.ID, domain.Project{Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error {
		if _, err := tx.GetHandoffAcceptance(p.HandoffID, "sender"); !errors.Is(err, ErrRemoteForbidden) {
			t.Fatalf("queried an old directory: %v", err)
		}
		if _, err := tx.AcceptHandoff(p, "sender", time.Now()); !errors.Is(err, ErrRemoteForbidden) {
			t.Fatalf("accepted an old directory: %v", err)
		}
		return nil
	})
}
