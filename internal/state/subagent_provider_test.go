package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func TestReserveSubagentProviderSettings(t *testing.T) {
	providers := []struct {
		name     string
		readOnly string
	}{
		{name: "codex", readOnly: "sandbox_read_only"},
		{name: "pi", readOnly: "tools_read_only"},
		{name: "agy", readOnly: "agy_plan"},
		{name: "claude", readOnly: "claude_plan"},
		{name: "cursor", readOnly: "cursor_ask"},
	}

	for _, parentProvider := range providers {
		for _, childProvider := range providers {
			name := parentProvider.name + " to " + childProvider.name
			for _, mode := range []string{parentProvider.readOnly, "inherit"} {
				t.Run(name+"/"+mode, func(t *testing.T) {
					root := t.TempDir()
					additional := filepath.Join(root, "additional")
					if err := os.Mkdir(additional, 0o755); err != nil {
						t.Fatal(err)
					}
					s := newTestStore(t)
					var parentID, parentInstance string
					model := parentProvider.name + "-parent-model"
					fast := true
					owner, err := runner.Identify(os.Getpid())
					if err != nil {
						t.Fatal(err)
					}
					now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
					update(t, s, func(tx *Tx) error {
						parent, generation, err := tx.SaveDraft(DraftInput{
							Cwd: root, AdditionalDirs: []string{additional}, RepoKey: "org/repo",
							PermissionMode: mode,
							Fast:           &fast,
							Draft:          domain.Draft{Provider: parentProvider.name, Prompt: "parent", Model: &model, Effort: domain.StringJSON("high"), Fast: true},
						}, now)
						if err != nil {
							return err
						}
						started, err := tx.StartCLI(parent.ID, generation, testOwner, now.Add(time.Second))
						if err != nil {
							return err
						}
						parentID, parentInstance = parent.ID, started.Run.ID
						return nil
					})

					if parentProvider.name == childProvider.name {
						update(t, s, func(tx *Tx) error {
							r, _, err := tx.ReserveSubagent(parentID, parentInstance, SubagentRequest{Prompt: "inherit", RequestID: "inherit"}, owner, now.Add(time.Second))
							if err != nil {
								return err
							}
							child, err := tx.Get(r.ChildID, nil)
							if err != nil {
								return err
							}
							if child.Provider != parentProvider.name || child.Model == nil || *child.Model != model || string(child.Effort) != `"high"` || child.Fast == nil || !*child.Fast {
								t.Fatalf("missing same-provider inheritance: %+v", child)
							}
							return nil
						})
					}

					request := SubagentRequest{Prompt: "child", RequestID: "provider-settings", Provider: childProvider.name}
					if parentProvider.name == childProvider.name {
						request.Model = "child-model"
						if mode == "inherit" {
							request.Effort = "low"
						}
					}
					var childID string
					update(t, s, func(tx *Tx) error {
						reservation, _, err := tx.ReserveSubagent(parentID, parentInstance, request, owner, now.Add(2*time.Second))
						childID = reservation.ChildID
						return err
					})

					if err := s.Read(func(tx *Tx) error {
						child, err := tx.Get(childID, nil)
						if err != nil {
							return err
						}
						if child.Cwd != root || len(child.AdditionalDirs) != 1 || child.AdditionalDirs[0] != additional || tx.ThreadRepoKey(childID) != "org/repo" {
							t.Fatalf("workspace settings = cwd %q, dirs %v, repo %q", child.Cwd, child.AdditionalDirs, tx.ThreadRepoKey(childID))
						}
						expectedMode := childProvider.readOnly
						if mode == "inherit" {
							expectedMode = "inherit"
						}
						if child.PermissionMode != expectedMode {
							t.Fatalf("permission mode = %q, want %q", child.PermissionMode, expectedMode)
						}
						if parentProvider.name == childProvider.name {
							wantEffort := ""
							if mode == "inherit" {
								wantEffort = `"low"`
							}
							if child.Model == nil || *child.Model != "child-model" || string(child.Effort) != wantEffort || child.Fast == nil || !*child.Fast {
								t.Fatalf("same-provider overrides/inheritance = model %v effort %s fast %v", child.Model, child.Effort, child.Fast)
							}
						} else if child.Model != nil || child.Effort != nil || child.Fast != nil {
							t.Fatalf("cross-provider defaults = model %v effort %s fast %v", child.Model, child.Effort, child.Fast)
						}
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
}

func TestDefaultPermissionModesApplyToSubagentDraftAndProviderSwitch(t *testing.T) {
	root := t.TempDir()
	s := newTestStore(t)
	if _, err := s.SaveDefaultPermissionModes(map[string]string{"agy": "allow_all"}); err != nil {
		t.Fatal(err)
	}
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC)

	// New agy drafts use the default permissionMode, allow_all.
	var newAgy domain.Thread
	update(t, s, func(tx *Tx) error {
		var err error
		newAgy, _, err = tx.SaveDraft(DraftInput{
			Cwd:   root,
			Draft: domain.Draft{Provider: "agy", Prompt: "new agy"},
		}, now)
		return err
	})
	if newAgy.PermissionMode != "allow_all" {
		t.Fatalf("new agy draft permissionMode = %q, want allow_all", newAgy.PermissionMode)
	}

	// A codex parent in inherit mode starts its agy subsession in allow_all mode.
	var codexParentID, codexInstance string
	update(t, s, func(tx *Tx) error {
		parent, gen, err := tx.SaveDraft(DraftInput{
			Cwd:            root,
			PermissionMode: "inherit",
			Draft:          domain.Draft{Provider: "codex", Prompt: "parent"},
		}, now)
		if err != nil {
			return err
		}
		started, err := tx.StartCLI(parent.ID, gen, testOwner, now.Add(time.Second))
		if err != nil {
			return err
		}
		codexParentID, codexInstance = parent.ID, started.Run.ID
		return nil
	})
	update(t, s, func(tx *Tx) error {
		rec, _, err := tx.ReserveSubagent(codexParentID, codexInstance, SubagentRequest{
			Prompt: "delegate to agy", RequestID: "r1", Provider: "agy",
		}, owner, now.Add(2*time.Second))
		if err != nil {
			return err
		}
		child, err := tx.Get(rec.ChildID, nil)
		if err != nil {
			return err
		}
		if child.PermissionMode != "allow_all" {
			t.Fatalf("codex(inherit)->agy subsession permissionMode = %q, want allow_all", child.PermissionMode)
		}
		return nil
	})

	// A codex parent in sandbox_read_only mode starts its agy subsession in agy_plan mode.
	var roParentID, roInstance string
	update(t, s, func(tx *Tx) error {
		parent, gen, err := tx.SaveDraft(DraftInput{
			Cwd:            root,
			PermissionMode: "sandbox_read_only",
			Draft:          domain.Draft{Provider: "codex", Prompt: "ro parent"},
		}, now)
		if err != nil {
			return err
		}
		started, err := tx.StartCLI(parent.ID, gen, testOwner, now.Add(time.Second))
		if err != nil {
			return err
		}
		roParentID, roInstance = parent.ID, started.Run.ID
		return nil
	})
	update(t, s, func(tx *Tx) error {
		rec, _, err := tx.ReserveSubagent(roParentID, roInstance, SubagentRequest{
			Prompt: "ro delegate", RequestID: "r2", Provider: "agy",
		}, owner, now.Add(2*time.Second))
		if err != nil {
			return err
		}
		child, err := tx.Get(rec.ChildID, nil)
		if err != nil {
			return err
		}
		if child.PermissionMode != "agy_plan" {
			t.Fatalf("codex(sandbox_read_only)->agy subsession permissionMode = %q, want agy_plan", child.PermissionMode)
		}
		return nil
	})

	// Switching a codex draft from inherit mode to agy uses allow_all mode.
	update(t, s, func(tx *Tx) error {
		draft, _, err := tx.SaveDraft(DraftInput{
			Cwd:            root,
			PermissionMode: "inherit",
			Draft:          domain.Draft{Provider: "codex", Prompt: "switch me"},
		}, now)
		if err != nil {
			return err
		}
		switched, _, err := tx.SaveDraft(DraftInput{
			ID:    draft.ID,
			Draft: domain.Draft{Provider: "agy", Prompt: "switch me"},
		}, now.Add(time.Second))
		if err != nil {
			return err
		}
		if switched.PermissionMode != "allow_all" {
			t.Fatalf("switched codex->agy permissionMode = %q, want allow_all", switched.PermissionMode)
		}
		return nil
	})

	// An unrestricted value in local/config.json falls back to inherit.
	configPath := filepath.Join(s.Root(), "local", "config.json")
	if err := os.WriteFile(configPath, []byte(`{"defaultPermissionModes":{"agy":"agy_turbo"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx *Tx) error {
		draft, _, err := tx.SaveDraft(DraftInput{
			Cwd:   root,
			Draft: domain.Draft{Provider: "agy", Prompt: "dangerous config ignored"},
		}, now)
		if err != nil {
			return err
		}
		if draft.PermissionMode != "inherit" {
			t.Fatalf("dangerous default mode should fall back to inherit, got %q", draft.PermissionMode)
		}
		return nil
	})
}
