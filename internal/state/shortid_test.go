package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestResolveThreadIDAndShortIDs(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	now := time.Now()

	// Seed deterministic IDs directly in local/threads so prefix collision behavior is deterministic.
	seed := func(id, title string, archived bool) {
		t.Helper()
		at := domain.Timestamp(now)
		local := &localThread{
			Metadata:       metadata{Title: title, Provider: "codex", CreatedAt: at},
			UpdatedAt:      at,
			Cwd:            cwd,
			PermissionMode: "inherit",
			Draft:          &domain.Draft{Provider: "codex", Prompt: title},
			Generation:     1,
		}
		if archived {
			local.ArchivedAt = domain.StringJSON(at)
		}
		if err := store.Update(func(tx *Tx) error {
			return writeJSON(tx.localFile(id), local, false)
		}); err != nil {
			t.Fatal(err)
		}
	}

	idA := "a3f90000-1111-4111-8111-111111111111"
	idB := "a3120000-1111-4111-8111-111111111111"
	idC := "b4000000-1111-4111-8111-111111111111"
	seed(idA, "Thread A", false)
	seed(idB, "Archived B", true)
	seed(idC, "Thread C", false)
	if _, err := NewWatcher(store).Watch(t.Context(), WatchQuery{Session: "a3"}); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "a3f") || !strings.Contains(err.Error(), "a31") {
		t.Fatalf("ambiguous watch prefix: %v", err)
	}

	if err := store.Read(func(tx *Tx) error {
		threads, err := tx.List(nil)
		if err != nil {
			return err
		}
		byID := map[string]domain.Thread{}
		for _, th := range threads {
			byID[th.ID] = th
		}
		if byID[idA].ShortID != "a3f" || byID[idB].ShortID != "a31" || byID[idC].ShortID != "b4" {
			t.Fatalf("unexpected short IDs: A=%q B=%q C=%q", byID[idA].ShortID, byID[idB].ShortID, byID[idC].ShortID)
		}

		// Get populates the same ShortID.
		gotA, err := tx.Get(idA, nil)
		if err != nil {
			return err
		}
		if gotA.ShortID != "a3f" {
			t.Fatalf("Get(%s).ShortID = %q, want a3f", idA, gotA.ShortID)
		}

		// Resolve full ID, short prefix, # prefix, and uppercase.
		for _, ref := range []string{idA, "a3f", "#a3f", "A3F", "a3f9"} {
			resolved, err := tx.ResolveThreadID(ref)
			if err != nil || resolved != idA {
				t.Fatalf("ResolveThreadID(%q) = (%q, %v), want %q", ref, resolved, err, idA)
			}
		}
		// Archived thread is still resolvable.
		if resolved, err := tx.ResolveThreadID("#a31"); err != nil || resolved != idB {
			t.Fatalf("ResolveThreadID(#a31) = (%q, %v), want %q", resolved, err, idB)
		}
		// Unique 2-char prefix resolves.
		if resolved, err := tx.ResolveThreadID("b4"); err != nil || resolved != idC {
			t.Fatalf("ResolveThreadID(b4) = (%q, %v), want %q", resolved, err, idC)
		}
		// Ambiguous prefix returns candidate list.
		if _, err := tx.ResolveThreadID("a3"); !errors.Is(err, domain.ErrInvalid) ||
			!strings.Contains(err.Error(), "a3f") || !strings.Contains(err.Error(), "a31") {
			t.Fatalf("expected ambiguous error with candidates, got %v", err)
		}
		// Unknown prefix returns ErrNotFound.
		if _, err := tx.ResolveThreadID("ff"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Deleting archived idB drops the collision so idA shrinks back to 2 chars.
	if err := store.Update(func(tx *Tx) error {
		return tx.Delete(idB, now.Add(time.Second))
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Read(func(tx *Tx) error {
		gotA, err := tx.Get(idA, nil)
		if err != nil {
			return err
		}
		if gotA.ShortID != "a3" {
			t.Fatalf("after deleting colliding thread, ShortID = %q, want a3", gotA.ShortID)
		}
		if resolved, err := tx.ResolveThreadID("a3"); err != nil || resolved != idA {
			t.Fatalf("ResolveThreadID(a3) after delete = (%q, %v), want %q", resolved, err, idA)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A corrupted local draft file must not cause List and Get to disagree on ShortID.
	corruptID := "a3000000-1111-4111-8111-111111111111"
	if err := store.Update(func(tx *Tx) error {
		return os.WriteFile(tx.localFile(corruptID), []byte("{corrupt"), 0600)
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Read(func(tx *Tx) error {
		threads, err := tx.List(nil)
		if err != nil {
			return err
		}
		gotA, err := tx.Get(idA, nil)
		if err != nil {
			return err
		}
		var listShortA string
		for _, th := range threads {
			if th.ID == idA {
				listShortA = th.ShortID
			}
		}
		if listShortA != gotA.ShortID || gotA.ShortID != "a3f" {
			t.Fatalf("List and Get disagreed on ShortID: list=%q get=%q (want a3f)", listShortA, gotA.ShortID)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestResolveThreadIDAmbiguousCaseInsensitiveExact(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Seed directly in tx.history so the test does not depend on case-sensitive filesystems.
	tx := &Tx{
		store: store,
		history: map[string]historyThread{
			"Ab12": {thread: domain.Thread{ID: "Ab12", Title: "Upper"}},
			"ab12": {thread: domain.Thread{ID: "ab12", Title: "Lower"}},
		},
	}
	if _, err := tx.ResolveThreadID("AB12"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("expected ambiguous error for AB12 when both Ab12 and ab12 exist, got %v", err)
	}
	if got, err := tx.ResolveThreadID("Ab12"); err != nil || got != "Ab12" {
		t.Fatalf("exact case match should still resolve: (%q, %v)", got, err)
	}
}

func TestMachineScopedShortIDs(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const other = "aaaaaaaa-1111-4111-8111-111111111111"
	tx := &Tx{store: s, history: map[string]historyThread{
		"ab01": {thread: domain.Thread{ID: "ab01", OwnerMachineID: s.MachineID()}},
		"ab02": {thread: domain.Thread{ID: "ab02", OwnerMachineID: other}},
		"cd03": {thread: domain.Thread{ID: "cd03", OwnerMachineID: other}},
	}}
	if shorts, err := tx.ShortIDs(); err != nil || shorts["ab01"] != "ab01" {
		t.Fatal(shorts, err)
	}
	if err := writeJSON(filepath.Join(s.Root(), "local", "config.json"), map[string]any{"remote": map[string]any{"machinePrefix": "m"}}, false); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(s.Root(), "local", "targets", "desk.json"), map[string]any{"version": 2, "machineId": other, "deviceId": "grant", "machinePrefix": "d2", "name": "desk"}, false); err != nil {
		t.Fatal(err)
	}
	if shorts, err := tx.ShortIDs(); err != nil || shorts["ab01"] != "ab" || shorts["ab02"] != "ab" {
		t.Fatal(shorts, err)
	}
	for ref, want := range map[string]string{"M#:AB": "ab01", "d2#:ab": "ab02", "ab02": "ab02", "cd": "cd03"} {
		if got, err := tx.ResolveThreadID(ref); err != nil || got != want {
			t.Fatalf("%s: %q %v", ref, got, err)
		}
	}
	for _, ref := range []string{"#:ab", "x#:ab", "x#:ab01", "m#:cd", "m#:ab02", "開#:ab", "abc#:ab", "m#:"} {
		if got, err := tx.ResolveThreadID(ref); err == nil {
			t.Fatalf("%s incorrectly resolved to %s", ref, got)
		}
	}
	if err := s.SaveSyncStatus("grant", SyncStatus{Name: "desk", MachineID: other, MachinePrefix: "m"}); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"m#:cd", "m#:ab01", "d2#:ab"} {
		if got, err := tx.ResolveThreadID(ref); err == nil {
			t.Fatalf("conflicting or stale %s resolved to %s", ref, got)
		}
	}
	if shorts, err := tx.ShortIDs(); err != nil || shorts["cd03"] != "cd03" {
		t.Fatal(shorts, err)
	}
}
