package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestListSkillsPriorityAndProviderDirs(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "repo")
	sub := filepath.Join(repo, "packages", "web")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	writeSkill := func(dir, content string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// User common skill
	writeSkill(filepath.Join(home, ".agents", "skills", "shared-skill"), `---
name: shared-skill
description: User shared description
---
body`)

	// User provider-specific skill (codex)
	writeSkill(filepath.Join(home, ".codex", "skills", "codex-only"), `---
name: codex-only
description: >-
  First line
  second line
---
body`)

	// Hidden directory should be skipped
	writeSkill(filepath.Join(home, ".codex", "skills", ".system"), `---
name: hidden
description: should be ignored
---`)

	// Project skill overriding user skill with same name
	writeSkill(filepath.Join(repo, ".agents", "skills", "shared-skill"), `---
name: shared-skill
description: "Project override description"
---
body`)

	// Fallback name when frontmatter omits name
	writeSkill(filepath.Join(sub, ".codex", "skills", "local-sub"), `---
description: Local sub skill
---
body`)

	skills := listSkillsWithHome("codex", sub, nil, home, "")
	if len(skills) != 3 {
		t.Fatalf("expected 3 skills, got %d: %+v", len(skills), skills)
	}

	// Project skills come first, sorted by name
	if skills[0].Name != "local-sub" || skills[0].Source != "project" || skills[0].Description != "Local sub skill" {
		t.Fatalf("unexpected skills[0]: %+v", skills[0])
	}
	if skills[1].Name != "shared-skill" || skills[1].Source != "project" || skills[1].Description != "Project override description" {
		t.Fatalf("unexpected skills[1]: %+v", skills[1])
	}
	// User skill comes after
	if skills[2].Name != "codex-only" || skills[2].Source != "user" || skills[2].Description != "First line second line" {
		t.Fatalf("unexpected skills[2]: %+v", skills[2])
	}

	// Claude provider should not see codex-only, but should see shared-skill
	claudeSkills := listSkillsWithHome("claude", sub, nil, home, "")
	if len(claudeSkills) != 1 || claudeSkills[0].Name != "shared-skill" {
		t.Fatalf("unexpected claude skills: %+v", claudeSkills)
	}
}
