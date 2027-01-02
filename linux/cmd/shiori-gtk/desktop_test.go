package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
)

func TestArchiveAndProviderSettings(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	if k, h, err := archivePreferences(root); err != nil || k != 5 || h != 24 {
		t.Fatalf("defaults: %d %d %v", k, h, err)
	}
	if err := saveArchivePreferences(root, 9, 72); err != nil {
		t.Fatal(err)
	}
	if err := saveArchivePreferences(root, 0, 8761); err == nil {
		t.Fatal("invalid archive limits accepted")
	}
	if k, h, err := archivePreferences(root); err != nil || k != 9 || h != 72 {
		t.Fatalf("saved limits: %d %d %v", k, h, err)
	}
	if err := saveFile(filepath.Join(root, "local", "auto-archive.json"), []byte(`{"hours":0}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := archivePreferences(root); err == nil {
		t.Fatal("invalid archive settings must not default silently")
	}
	bin := filepath.Join(root, "fake cli")
	if err := os.WriteFile(bin, nil, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{root, "relative", bin + " --arg"} {
		if err := saveProviderPaths(root, map[string]string{"codex": path}); err == nil {
			t.Fatalf("unexpectedly saved %q", path)
		}
	}
	if err := saveProviderPaths(root, map[string]string{"codex": bin, "pi": bin}); err != nil || provider.ConfiguredPaths()["codex"] != bin {
		t.Fatalf("provider lookup failed: %v", err)
	}
	if err := saveProviderPaths(root, map[string]string{"codex": ""}); err != nil {
		t.Fatal(err)
	}
	if paths := provider.ConfiguredPaths(); len(paths) != 1 || paths["pi"] != bin {
		t.Fatal(paths)
	}
	if err := saveFile(filepath.Join(root, "local", "provider-paths.json"), []byte("null")); err != nil {
		t.Fatal(err)
	}
	if err := saveProviderPaths(root, map[string]string{"pi": bin}); err == nil {
		t.Fatal("malformed provider file overwritten")
	}
}

func TestQuotaPercent(t *testing.T) {
	for n, want := range map[float64]string{0: "0.0%", 0.01: "<1%", 0.99: "<1%", 1: "1.0%", 10.5: "10.5%"} {
		if got := quotaPercent(n); got != want {
			t.Errorf("%g: %s", n, got)
		}
	}
}

func TestRecentTurnsKeepLiveDetailAndReadingBoundary(t *testing.T) {
	s := session{Thread: domain.Thread{ID: "abc"}, FinishedTurnCount: 6}
	if _, ok := s.detailArgs(-1)["turnLimit"]; ok {
		t.Fatal("short session requested a partial read")
	}
	s.LastTurnStatus = "running"
	if limit := s.detailArgs(-1)["turnLimit"]; limit != 6 {
		t.Fatal(limit)
	}
	s.Turns = []domain.Turn{{ID: "2"}, {ID: "3"}, {ID: "4"}, {ID: "5"}, {ID: "6"}, {ID: "7", Status: "running", Prompt: "live"}}
	if s.earlierCount() != 1 || s.finishedCount() != 6 {
		t.Fatalf("unexpected counts: %d %d", s.earlierCount(), s.finishedCount())
	}
	list := s
	list.FinishedTurnCount++
	if limit := list.detailArgs(s.earlierCount())["turnLimit"]; limit != 7 {
		t.Fatal("a new turn displaced the first visible prompt")
	}
	full := session{Thread: domain.Thread{ID: s.ID, Turns: []domain.Turn{{ID: "1"}, {ID: "2"}, {ID: "7", Prompt: "old"}}}}
	merged, n := prependHistory(s, full)
	if n != 1 || merged.earlierCount() != 0 || merged.finishedCount() != 6 || merged.last().Prompt != "live" || merged.Turns[0].ID != "1" {
		t.Fatalf("bad history merge: %+v", merged)
	}
	full.ID = "abcd"
	if _, n := prependHistory(s, full); n != 0 {
		t.Fatal("merged a different session")
	}
}

func TestRefreshRestoresOnlyOverlappingHistory(t *testing.T) {
	previous := session{Thread: domain.Thread{ID: "abc", OwnerMachineID: "source"}}
	for i := range 100 {
		previous.Turns = append(previous.Turns, domain.Turn{ID: fmt.Sprint(i), Status: "completed"})
	}
	previous.Turns[99].Status = "running"
	recent := session{Thread: domain.Thread{ID: "abc", OwnerMachineID: "source"}, FinishedTurnCount: 100}
	recent.Turns = slices.Clone(previous.Turns[95:])
	recent.Turns[4].Status = "completed"
	recent.Turns = append(recent.Turns, domain.Turn{ID: "100", Status: "running"})
	merged := recent
	if !merged.restoreHistory(previous) || len(merged.Turns) != 101 || merged.earlierCount() != 0 ||
		merged.Turns[99].Status != "completed" || merged.last().ID != "100" || previous.last().Status != "running" {
		t.Fatal("refresh lost the expanded prefix or kept stale output")
	}
	partial := previous
	partial.FinishedTurnCount = previous.finishedCount()
	partial.Turns = previous.Turns[94:]
	merged = recent
	if !merged.restoreHistory(partial) || merged.earlierCount() != 94 || merged.Turns[0].ID != "94" {
		t.Fatal("refresh displaced the reading position")
	}
	for _, change := range []func(*session){
		func(s *session) { s.OwnerMachineID = "other" },
		func(s *session) { s.ID = "other" },
		func(s *session) { s.FinishedTurnCount = 98 },
		func(s *session) { s.FinishedTurnCount = 105 },
		func(s *session) { s.Turns[2].ID = "replaced" },
	} {
		changed := recent
		changed.Turns = slices.Clone(recent.Turns)
		change(&changed)
		if changed.restoreHistory(previous) {
			t.Fatal("reused incompatible history")
		}
	}
}

func TestPinsProtectSessionsFromStartupArchiving(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHIORI_STATE_DIR", root)
	store, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var ids []string
	if err := store.Update(func(tx *state.Tx) error {
		for i := range state.AutoArchiveKeep + 2 {
			s, _, err := tx.SaveUIDraft(state.DraftInput{Cwd: root, Draft: domain.Draft{Provider: "codex", Prompt: fmt.Sprintf("test %d", i)}}, now.Add(-time.Duration(30+i)*time.Hour))
			if err != nil {
				return err
			}
			ids = append(ids, s.ID)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	oldest := ids[len(ids)-1]
	if _, err := setPinned(oldest, true); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error { return tx.AutoArchive(now) }); err != nil {
		t.Fatal(err)
	}
	if err := store.Read(func(tx *state.Tx) error {
		for _, id := range ids[len(ids)-2:] {
			got, err := tx.Get(id, nil)
			if err != nil {
				return err
			}
			if (domain.StringValue(got.ArchivedAt) != nil) != (id != oldest) {
				t.Errorf("archive state for %s: %s", id, got.ArchivedAt)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error { return tx.SetArchive(oldest, true, now) }); err != nil {
		t.Fatal(err)
	}
	path, pins, err := sessionPins()
	if err != nil || len(pins) != 0 {
		t.Fatalf("manual archive: %v, %v", pins, err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = setPinned(ids[0], true); err == nil {
		t.Fatal("overwrote unreadable pins")
	}
}

func TestThemeAndPreferences(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var yaml strings.Builder
	for i := range 16 {
		fmt.Fprintf(&yaml, "  base0%X: \"#%06x\"\n", i, i)
	}
	custom, err := parseTheme("Local", []byte(yaml.String()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseTheme("Bad", []byte(strings.ReplaceAll(yaml.String(), "#000001", "bad css"))); err == nil {
		t.Fatal("accepted invalid palette")
	}
	p := loadPrefs()
	p.Fixed = custom.ID
	p.Custom = []theme{custom}
	p.Pinned = []string{"session"}
	if err = p.write(); err != nil {
		t.Fatal(err)
	}
	got := loadPrefs()
	if got.Fixed != p.Fixed || !slices.Equal(p.Custom, got.Custom) || len(got.Pinned) != 0 {
		t.Fatal(got)
	}
	path, _ := state.GTKPreferencesPath()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 || filepath.Base(path) != "desktop.json" {
		t.Fatal(info, err)
	}
}

func TestFailedDisplaySaveDoesNotLeakIntoQuotaSave(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	w := window{prefs: loadPrefs()}
	w.prefs.Language = "en"
	if err := w.prefs.write(); err != nil {
		t.Fatal(err)
	}
	var status string
	setStatus := func(s string) { status = s }
	display := w.prefs
	display.Language = "ja"
	path, _ := state.GTKPreferencesPath()
	t.Setenv("XDG_CONFIG_HOME", path) // A regular file cannot contain the settings directory.
	if w.saveSettings(display, setStatus) || status == "" || w.prefs.Language != "en" {
		t.Fatalf("failed save: %q, language %q", status, w.prefs.Language)
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
	quota := w.prefs
	quota.HiddenQuotas = map[string]bool{"codex": true}
	if !w.saveSettings(quota, setStatus) || !w.prefs.HiddenQuotas["codex"] {
		t.Fatalf("quota save: %q", status)
	}
	if got := loadPrefs(); got.Language != "en" || !got.HiddenQuotas["codex"] {
		t.Fatalf("reloaded preferences: %+v", got)
	}
}

func TestDesktopFontSize(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := loadPrefs()
	if p.FontSize != 13 {
		t.Fatal(p.FontSize)
	}
	p.Fixed, p.Language, p.FontFamily = "nightfox", "ja", "Noto Sans"
	for _, size := range []fontSize{11, 20} {
		p.FontSize = size
		if err := p.write(); err != nil {
			t.Fatal(err)
		}
		if got := loadPrefs(); got.FontSize != size || got.FontFamily != p.FontFamily || got.Language != p.Language || got.Fixed != p.Fixed {
			t.Fatal(got)
		}
	}
	path, _ := state.GTKPreferencesPath()
	for _, field := range []string{"", `,"FontSize":10`, `,"FontSize":21`, `,"FontSize":13.5`, `,"FontSize":"bad"`, `,"FontSize":null`} {
		if err := os.WriteFile(path, []byte(`{"Fixed":"nightfox","Language":"ja"`+field+`}`), 0600); err != nil {
			t.Fatal(err)
		}
		if got := loadPrefs(); got.FontSize != 13 || got.Language != p.Language || got.Fixed != p.Fixed {
			t.Errorf("%s: %+v", field, got)
		}
	}
}

func TestWorkspaceContrast(t *testing.T) {
	data, err := os.ReadFile("../../../macos/Sources/ShioriApp/Base16/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var themes []theme
	if err := json.Unmarshal(data, &themes); err != nil || len(themes) == 0 {
		t.Fatal("invalid theme catalog", err)
	}
	themes = append(themes, theme{ID: "flat", Value: strings.Repeat("777777 ", 16)})
	for _, palette := range themes {
		c := strings.Fields(palette.Value)
		colors := workspaceColors(c)
		check := func(bg string, names ...string) {
			t.Helper()
			for _, name := range names {
				if fg := colors[name]; fg == "" || bg == "" || contrast(fg, bg) < 4.5 {
					t.Fatalf("%s: unreadable %s on %s", palette.ID, name, bg)
				}
			}
		}
		check(c[0], "bodyText", "subtle", "accentText", "alertText")
		check(c[13], "actionText")
		check(c[8], "deleteText")
		check(colors["side"], "sideText", "sideMuted", "sideAccent", "sideAlert")
		check(colors["selected"], "selectedText", "selectedAccent", "selectedAlert")
		check(colors["wash"], "washText", "washMuted", "washAccent")
		check(colors["tool"], "toolText", "toolMuted", "toolAlert", "toolAccent")
		check(colors["request"], "requestText")
		check(colors["danger"], "dangerText")
		if contrast(colors["dangerEdge"], c[0]) < 3 {
			t.Fatal("low contrast danger indicator", palette.ID)
		}
	}
}

func TestThemeContrastAndRecentChoices(t *testing.T) {
	if contrast("ffffff", "000000") != 21 || blend("ffffff", "000000", .5) != "808080" {
		t.Fatal("incorrect sRGB conversion")
	}
	for _, bg := range []string{"eeeeee", "171717", "999999", "717171"} {
		fg := readable(bg, bg)
		if contrast(fg, bg) < 4.5 || readable(fg, bg) != fg {
			t.Fatal(bg, fg)
		}
	}
	p := themePreferences{Light: "a", Dark: "b", Recent: []string{"c", "b", "a", "d", "e", "f", "g", "h", "i", "j", "k"}}
	if got := p.recentThemes(); strings.Join(got, "") != "abcdefghij" || p.Recent[0] != "c" {
		t.Fatal(got)
	}
	p.Dark = p.Light
	if got := p.recentThemes(); strings.Join(got, "") != "acbdefghij" {
		t.Fatal(got)
	}
}

func TestSplitNotificationPreferences(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := loadPrefs()
	if !p.NotifyPermission || !p.NotifyCompletion || !p.NotifyDraft {
		t.Fatal("new profiles should notify by default")
	}
	path, _ := state.GTKPreferencesPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"Notify":%t,"Prefix":"q"}`, enabled)), 0600); err != nil {
			t.Fatal(err)
		}
		p = loadPrefs()
		if p.NotifyPermission != enabled || p.NotifyCompletion != enabled || p.NotifyDraft != enabled {
			t.Fatal(p)
		}
		p.NotifyCompletion = !enabled
		if err := p.write(); err != nil {
			t.Fatal(err)
		}
		if got := loadPrefs(); got.NotifyPermission != enabled || got.NotifyCompletion == enabled || got.NotifyDraft != enabled {
			t.Fatal(got)
		}
	}
}

func TestDesktopNotificationKinds(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		finished      int
		label         string
	}{
		{"running", "waiting_permission", 0, "Approval required"},
		{"waiting_permission", "needs_permission", 1, "Approval required"},
		{"running", "needs_permission", 0, ""},
		{"", "needs_permission", 1, ""},
		{"needs_permission", "needs_permission", 2, "Approval required"},
		{"needs_permission", "needs_permission", 1, ""},
		{"running", "idle", 1, "Reply ready"},
		{"running", "error", 1, "Run failed"},
		{"", "draft", 0, "New draft"},
		{"draft", "draft", 0, ""},
	} {
		w := window{seen: map[string]session{}}
		if tc.before != "" {
			prev := session{Thread: domain.Thread{ID: "a", Status: tc.before}}
			if prev.Status == "needs_permission" {
				prev.FinishedTurnCount = 1
			}
			w.seen["a"] = prev
		}
		s := session{Thread: domain.Thread{ID: "a", Status: tc.after}, FinishedTurnCount: tc.finished}
		for _, p := range []displayPreferences{{NotifyPermission: true}, {NotifyCompletion: true}, {NotifyDraft: true}} {
			w.prefs.displayPreferences = p
			want := map[string]bool{"Approval required": p.NotifyPermission, "Reply ready": p.NotifyCompletion, "Run failed": p.NotifyCompletion, "New draft": p.NotifyDraft}
			if title, enabled := w.notification(s); title != tc.label || enabled != want[tc.label] {
				t.Fatalf("%+v: got %q, %v with %+v", tc, title, enabled, p)
			}
		}
	}
	w := window{unread: map[string]bool{}}
	s := session{Thread: domain.Thread{ID: "a", Status: "running"}}
	w.trackChanges([]session{s})
	s.Status = "needs_permission"
	w.trackChanges([]session{s})
	if w.unread["a"] {
		t.Fatal("changed permission status without a new finished turn marked the session unread")
	}
	s.Status = "waiting_permission"
	w.trackChanges([]session{s})
	if !w.unread["a"] {
		t.Fatal("muting notifications hid an unread approval")
	}
}

func TestAttachmentLimits(t *testing.T) {
	d := domain.Draft{Prompt: "context", Attachments: []domain.Attachment{{Text: "existing"}}}
	if _, err := withAttachments(d, []domain.Attachment{{Text: strings.Repeat("&", 200000)}}); err == nil {
		t.Fatal("accepted a draft larger than the encoded request limit")
	}
	next, err := withAttachments(d, []domain.Attachment{{Text: "first"}, {Text: "second"}})
	if err != nil || len(next.Attachments) != 3 || len(d.Attachments) != 1 {
		t.Fatalf("unexpected draft: %+v %v", next, err)
	}
	// Native image conversion is exercised with an actual clipboard in the GTK smoke test.
	for _, data := range [][]byte{nil, {0, 1, 2}, {0xff}, bytes.Repeat([]byte("x"), 1<<20)} {
		if _, err := prepareAttachment(data); err == nil {
			t.Fatal("accepted binary, empty or oversized text")
		}
	}
	if got, err := prepareAttachment([]byte("notes")); err != nil || got.Text != "notes" {
		t.Fatal(got, err)
	}
}

func TestApprovalOperationCode(t *testing.T) {
	const op = `mcp shiori spawn_subsession {"prompt":"if a \u003c b {\n\tprint(\"line\\n\")\n}","provider":"agy"}`
	const shell = `shell printf '\n'`
	event := domain.Event{"approvalOperations": []any{op, shell}}
	want := strings.Join([]string{
		"mcp shiori spawn_subsession",
		`  "prompt":`,
		"    if a < b {",
		"    \t" + `print("line\n")`,
		"    }",
		`  "provider": "agy"`,
		shell,
	}, "\n")
	if got := approvalText(event); got != want {
		t.Fatalf("approval text:\n%s\nwant:\n%s", got, want)
	}
	const malformed = `tool Edit {"text":"incomplete"`
	if got := approvalText(domain.Event{"approvalOperations": []string{malformed}}); got != malformed {
		t.Fatal(got)
	}
}

func TestApprovalOperationBoundaries(t *testing.T) {
	const op = `tool Edit {"file_path":"a\u0026b ","new_string":"one\ntwo","old_string":"\"safe\""}`
	const want = "tool Edit\n" + `  "file_path": "a\u0026b "
  "new_string":
    one
    two
  "old_string": "\"safe\""`
	for _, ops := range []any{[]string{op}, []any{op}} {
		event := domain.Event{"title": op, "approvalOperations": ops}
		if got := approvalHeading(event); got != "" {
			t.Fatalf("duplicate hook heading: %q", got)
		}
		if got := approvalText(event); got != want {
			t.Fatalf("hook approval: %q", got)
		}
	}
	for _, control := range []string{`\r`, `\u0000`, `\u000b`, `\f`, `\u001b`, `\u0085`, `\u2028`, `\u2029`, `\u202e`} {
		raw := `tool Edit {"text":"one\ntwo` + control + `Decision"}`
		if got := approvalOperation(raw); got != raw {
			t.Errorf("expanded %s: %q", control, got)
		}
	}
	if got := approvalOperation("tool Edit {\"text\":\"one\\ntwo\u202eDecision\"}"); got != `tool Edit {"text":"one\ntwo\u202eDecision"}` {
		t.Errorf("literal bidi control: %q", got)
	}
	for _, raw := range []string{`tool Edit {}`, `tool Edit null`, `tool Edit []`, `mcp shiori read_session {"session":"#152"}`} {
		if got := approvalOperation(raw); got != raw {
			t.Errorf("changed %q to %q", raw, got)
		}
	}
	if got := approvalText(domain.Event{"title": "Review", "approvalOperations": []any{}}); got != "Review" {
		t.Fatal(got)
	}
}

func TestApprovalContextIsExplanatoryOnly(t *testing.T) {
	ctx := map[string]any{
		"justification": "Verify the change.", "steps": []any{"script", "tail:19"},
		"script": "check.sh", "scriptNote": "Local checks", "scriptSteps": []any{"test", "partial"},
	}
	e := domain.Event{"command": "sh check.sh", "approvalContext": ctx}
	text := approvalText(e)
	for _, want := range []string{"sh check.sh", "Check test results", "Verify the change.", "Run a script → Show the last 19 lines", "Local checks", "Run tests → Only partially analyzed"} {
		if !strings.Contains(text, want) || len(exactCandidates(e)) != 0 {
			t.Fatalf("missing %q or unsafe rule candidate: %s", want, text)
		}
	}
	for _, hidden := range []domain.Event{{"masked": true, "approvalSource": "model"}, {"approvalSource": "secret"}} {
		hidden["approvalContext"] = ctx
		if strings.Contains(approvalText(hidden), "Local checks") {
			t.Fatal("masked script context visible")
		}
	}
}

func TestMaskedApprovalAndQuota(t *testing.T) {
	audit := domain.Event{"masked": true, "approvalSource": "model", "command": "private-value",
		"approvalOperations": []string{"private-value"}, "approvalSummary": "shell go test …",
		"approvalReason": "Local tests", "decision": "allow_once"}
	if got := approvalText(audit); got != "shell go test …\nLocal tests\nDecision  ·  Allow once" {
		t.Fatal(got)
	}
	for _, key := range []domain.Event{
		{"masked": true, "command": "private-value"},
		{"approvalSource": "secret", "title": "private-value", "approvalOperations": []string{"private-value"}},
	} {
		key["commandCandidates"] = []any{"private-value"}
		if strings.Contains(approvalText(key), "private-value") || len(exactCandidates(key)) != 0 {
			t.Fatal("sensitive arguments visible")
		}
	}
	candidates := exactCandidates(domain.Event{"title": "another command", "commandCandidates": []any{"go test ./...", 5, nil}})
	if !slices.Equal(candidates, []string{"go test ./..."}) {
		t.Fatal(candidates)
	}
	zero, low := 0.0, 8.0
	w := window{}
	w.recordQuota([]quotaRow{
		{Tool: "codex", Remaining: &zero, Note: "stale, cached"},
		{Tool: "codex", Remaining: &zero, Reset: time.Now().Add(-time.Hour).Format(time.RFC3339)},
		{Tool: "codex", Remaining: &low}, {Tool: "opencode", Remaining: &zero},
	}, "", nil, time.Now())
	if got, ok := w.lowQuota(domain.Draft{Provider: "codex"}); !ok || got != low {
		t.Fatal(got, ok)
	}
	if _, ok := w.lowQuota(domain.Draft{Provider: "pi"}); ok {
		t.Fatal("blocked an unrelated model")
	}
	model := "opencode-go/example"
	if got, ok := w.lowQuota(domain.Draft{Provider: "pi", Model: &model}); !ok || got != 0 {
		t.Fatal(got, ok)
	}
}

func TestSandboxPermissionIsCanonicalOnlyForAgy(t *testing.T) {
	for _, p := range providers {
		for _, defaults := range []bool{true, false} {
			if slices.Contains(permissionModes(p, defaults), "allow_all") != (p == "agy") {
				t.Fatalf("%s defaults=%v", p, defaults)
			}
		}
	}
	if modeName("allow_all") != "Sandbox" {
		t.Fatal("missing sandbox label")
	}
}

func TestSidebarHandoffRequiresFinishedTurns(t *testing.T) {
	s := session{Thread: domain.Thread{ID: "abc", Status: "idle"}, FinishedTurnCount: 1}
	w := &window{}
	hasHandoff := func() bool {
		return slices.ContainsFunc(w.sessionActions(s), func(a action) bool { return strings.HasPrefix(a.label, "Hand off") })
	}
	if !hasHandoff() {
		t.Fatal("missing sidebar action for a summary without turns")
	}
	s.RewindTurnID = "turn"
	if hasHandoff() {
		t.Fatal("handoff during rewind")
	}
	s.RewindTurnID, s.FinishedTurnCount = "", 0
	if hasHandoff() {
		t.Fatal("handoff without history")
	}
}

func TestSkillTokenLeavesPathsIntact(t *testing.T) {
	if skillToken("read /etc/hosts", "codex") != "" || skillToken("$HOME/file", "codex") != "" ||
		skillToken("use　/review", "pi") != "/review" || skillToken("$review", "codex") != "$review" {
		t.Fatal("unexpected skill replacement range")
	}
}

func TestSessionTreeAndForkDraft(t *testing.T) {
	list := []session{
		{Thread: domain.Thread{ID: "b", SubagentFrom: "p"}},
		{Thread: domain.Thread{ID: "a", SubagentFrom: "p"}},
		{Thread: domain.Thread{ID: "f", ForkFrom: "a", ForkTurnID: "t", Turns: []domain.Turn{{ID: "t"}}}},
		{Thread: domain.Thread{ID: "p", SubagentTo: []domain.SubagentLink{{ThreadID: "a"}, {ThreadID: "b"}}}},
		{Thread: domain.Thread{ID: "only", ForkFrom: "other-project"}},
		{Thread: domain.Thread{ID: "cycle", SubagentFrom: "cycle"}},
	}
	var got []string
	for _, r := range sessionTree(list, nil) {
		got = append(got, strings.Repeat(">", r.depth)+r.ID)
	}
	if !slices.Equal(got, []string{"p", ">a", ">>f", ">b", "only", "cycle"}) {
		t.Fatal(got)
	}
	f := list[2]
	if f.canRewind() || !f.matches("#f") || !f.matches("#:f") || f.matches("#") {
		t.Fatal("incorrect fork draft actions or search")
	}
	f.Turns = append(f.Turns, domain.Turn{ID: "own"})
	if !f.canRewind() {
		t.Fatal("cannot rewind after first prompt")
	}
}

func TestSidebarPinsStayInTheirGroup(t *testing.T) {
	p := &domain.ProjectRef{ID: "app"}
	list := []session{
		{Thread: domain.Thread{ID: "new"}, Project: p},
		{Thread: domain.Thread{ID: "fork", ForkFrom: "parent"}, Project: p},
		{Thread: domain.Thread{ID: "recent"}, Project: p},
		{Thread: domain.Thread{ID: "older"}, Project: p},
		{Thread: domain.Thread{ID: "parent"}, Project: p},
		{Thread: domain.Thread{ID: "first"}, Project: p},
	}
	dir := session{Thread: domain.Thread{ID: "elsewhere", Cwd: "/work"}}
	pins := []string{"first", "elsewhere", "parent"}
	tree := sessionTree(list, pins)
	var ids []string
	for _, row := range sidebarPreview(tree, "", nil) {
		if row.sidebarGroup() != "project:app" {
			t.Fatal("pin changed the project", row.ID)
		}
		ids = append(ids, strings.Repeat(">", row.depth)+row.ID)
	}
	if !slices.Equal(ids, []string{"first", "parent", ">fork", "new", "recent"}) || len(tree) != 6 || tree[5].ID != "older" {
		t.Fatal("expected pinned families and two recent sessions", ids)
	}
	if rows := sessionTree([]session{dir}, pins); len(rows) != 1 || !rows[0].pinned || rows[0].sidebarGroup() != "cwd:/work" {
		t.Fatal("directory pin moved out of its group", rows)
	}
	if rows := sessionTree(list, pins[1:]); rows[0].ID != "parent" || rows[5].ID != "first" || rows[5].pinned {
		t.Fatal("unpin must restore recency order")
	}
}

func TestSidebarPinActionsFollowFamilyRoots(t *testing.T) {
	parent := session{Thread: domain.Thread{ID: "parent", Cwd: "/work"}}
	child := session{Thread: domain.Thread{ID: "child", Cwd: "/work", SubagentFrom: parent.ID}}
	w := &window{seen: map[string]session{parent.ID: parent}}
	has := func(s session, label string) bool {
		return slices.ContainsFunc(w.sessionActions(s), func(a action) bool { return a.label == label })
	}
	if !has(parent, "Pin session") || has(child, "Pin session") {
		t.Fatal("only a family root can be pinned")
	}
	w.prefs.Pinned = []string{child.ID}
	if !has(child, "Unpin session") {
		t.Fatal("existing child pin cannot be removed")
	}
	w.prefs.Pinned = nil
	child.Cwd = "/another"
	if !has(child, "Pin session") {
		t.Fatal("a session whose parent is in a different group is a root")
	}
}

func TestSidebarFamilyPreviewAndStatus(t *testing.T) {
	var list []session
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		list = append(list, session{Thread: domain.Thread{ID: id, Status: "idle"}})
	}
	list[4].SubagentFrom = "d"
	list[5].Status = "waiting_permission"
	list[6].Status = "needs_permission"
	preview := sidebarPreview(sessionTree(list, nil), "e", map[string]bool{"h": true})
	var ids []string
	for _, r := range preview {
		ids = append(ids, r.ID)
	}
	if strings.Join(ids, "") != "abdefgh" || hiddenCounts(preview, map[string]bool{"h": true}) != "7  !1  ⊘1  ●1" {
		t.Fatal(ids)
	}
	for _, tc := range []struct {
		index int
		want  string
	}{{5, "Approval required"}, {6, "Ended without approval"}, {0, "Idle"}} {
		if _, label, _, _ := list[tc.index].displayStatus(); label != tc.want {
			t.Fatal(label)
		}
	}
	list[0].LastTurnStatus = "completed"
	if _, status, _, _ := list[0].displayStatus(); status != "Completed" {
		t.Fatal(status)
	}
	list[0].Status = "running"
	if _, _, _, spin := list[0].displayStatus(); !spin {
		t.Fatal("missing running indicator")
	}
	list[0].CrashRecovery = &domain.CrashRecovery{Reason: "approval_outcome_unknown"}
	if symbol, status, _, spin := list[0].displayStatus(); status != "Approval outcome unknown" || symbol != "⚠" || spin {
		t.Fatal(status)
	}
}

func TestBareSessionUUIDSearchPrefersIDThenTitle(t *testing.T) {
	const id = "abcdef01-1234-4abc-8abc-0123456789ab"
	list := []session{{Thread: domain.Thread{ID: "a", Title: id}}, {Thread: domain.Thread{ID: id}}}
	q := sessionQuery(strings.ToUpper(id), list)
	if list[0].matches(q) || !list[1].matches(q) || !list[0].matches(sessionQuery(id, list[:1])) {
		t.Fatal(q)
	}
}

func TestHandoffInstruction(t *testing.T) {
	s := session{Thread: domain.Thread{Status: "idle"}}
	if handoffInstruction(s, "  ", true) != "" || handoffInstruction(s, "  ", false) != "Continue the work from the most recent turns." {
		t.Fatal("only quick handoffs may supply a default instruction")
	}
	s.Turns = []domain.Turn{{Status: "stopped"}}
	if !strings.Contains(handoffInstruction(s, "", false), "interrupted") || handoffInstruction(s, "review", false) != "review" {
		t.Fatal("lost interrupted or explicit instruction")
	}
}

func TestSharedHandoffRelationships(t *testing.T) {
	parent := domain.ThreadRef{MachineID: "source", ThreadID: "abc"}
	child := domain.ThreadRef{MachineID: "destination", ThreadID: "def"}
	other := domain.ThreadRef{MachineID: "other", ThreadID: "abc"}
	link := domain.HandoffLink{HandoffID: "first", Parent: parent, Child: child}
	s := session{Thread: domain.Thread{ID: child.ThreadID, Ref: &child, Status: "draft", ParentHandoff: &link}}
	if s.reusableDraft("") {
		t.Fatal("reused a shared child before its first turn")
	}
	w := &window{}
	checkParent := func(openable bool) {
		t.Helper()
		items := w.sharedHandoffs(s)
		if len(items) != 1 || !strings.Contains(items[0].label, "source / abc") ||
			(items[0].run != nil) != openable || strings.Contains(items[0].label, "unresolved") == openable {
			t.Fatalf("parent openable = %v, got %+v", openable, items)
		}
	}
	checkParent(false)
	p := session{Thread: domain.Thread{ID: parent.ThreadID, Ref: &parent}}
	if !matchesSession(p, "abc", &parent) || matchesSession(p, "ab", &parent) || matchesSession(p, "abc", &other) {
		t.Fatal("detail must match the original session ID and owner")
	}
	w.sessions = []session{p}
	checkParent(true)
	w.sessions[0].Ref = &other
	checkParent(false)
	w.sessions = append(w.sessions, p)
	checkParent(false)
	w.sessions = []session{s}
	checkParent(false)

	p.ChildHandoffs = []domain.HandoffLink{link, {HandoffID: "second", Parent: parent, Child: other}}
	items := w.sharedHandoffs(p)
	if len(items) != 2 || items[0].run == nil || items[1].run != nil ||
		!strings.Contains(items[1].label, "other / abc  (unresolved)") {
		t.Fatalf("expected both children with only the first available: %+v", items)
	}
	s.ParentHandoff = nil
	if !s.reusableDraft("") {
		t.Fatal("ordinary empty draft should still be reusable")
	}
}

func TestSidebarLevel(t *testing.T) {
	rows := []sideControl{
		{key: "group:p", group: "p", foldKey: "p"},
		{key: "session:a", group: "p", depth: 1, parent: "group:p", foldKey: "children:a"},
		{key: "session:b", group: "p", depth: 2, parent: "session:a"},
		{key: "group:archive", group: "archive", foldKey: "archive"},
	}
	folded := map[string]bool{}
	focus, _ := sidebarLevel(rows, folded, false, "session:b")
	if focus != "session:a" || !folded["children:a"] || folded["p"] {
		t.Fatal(focus, folded)
	}
	rows[1].folded = true
	focus, _ = sidebarLevel(rows[:2], folded, false, focus)
	if focus != "group:p" || !folded["p"] {
		t.Fatal(focus, folded)
	}
	rows[0].folded = true
	rows[0].hidden = []sidebarItem{
		{session: &session{Thread: domain.Thread{ID: "a"}}},
		{session: &session{Thread: domain.Thread{ID: "b"}}, depth: 1},
	}
	delete(folded, "children:a")
	sidebarLevel(rows[:1], folded, true, focus)
	if folded["p"] || !folded["children:a"] {
		t.Fatal(folded)
	}
	rows[0].folded = false
	sidebarLevel(rows, folded, true, focus)
	if folded["children:a"] || folded["archive"] {
		t.Fatal(folded)
	}
}

func TestNestedSidebarLevel(t *testing.T) {
	rows := []sideControl{
		{key: "session:a", group: "p", foldKey: "children:a", depth: 1},
		{key: "session:b", group: "p", parent: "session:a", foldKey: "children:b", depth: 2},
		{key: "session:c", group: "p", parent: "session:b", depth: 3},
	}
	folded := map[string]bool{}
	focus, _ := sidebarLevel(rows, folded, false, "session:c")
	if focus != "session:b" || !folded["children:b"] || folded["children:a"] {
		t.Fatal(focus, folded)
	}
}

func TestSessionShortcutTarget(t *testing.T) {
	open := session{Thread: domain.Thread{ID: "open"}}
	child := session{Thread: domain.Thread{ID: "abcd", ShortID: "ab", OwnerPrefix: "M", ForkFrom: open.ID}}
	w := window{
		sel: open.ID, detail: &open,
		seen:         map[string]session{open.ID: open, child.ID: child},
		sideControls: []sideControl{{key: "session:abcd"}, {key: "group:other"}, {key: "more:other"}, {key: "session:missing"}},
	}
	if got := w.shortcutTarget(0); got == nil || got.ref() != "M#:ab" {
		t.Fatal("sidebar must target the cursor row with its machine prefix")
	}
	for i := 1; i < len(w.sideControls); i++ {
		if w.shortcutTarget(i) != nil {
			t.Fatalf("unexpected target for %s", w.sideControls[i].key)
		}
	}
	if w.shortcutTarget(-1) != &open {
		t.Fatal("messages must target the open session")
	}
	if !w.canTogglePin(open, false) || w.canTogglePin(child, false) || !w.canTogglePin(child, true) {
		t.Fatal("only roots can be newly pinned, existing child pins can be removed")
	}
}

func TestKeyboardBindings(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := loadPrefs()
	m, err := parseKeymap(p.keySource())
	if err != nil || m.action("app", 'b', gdk.ControlMask) != "" || m.label("app.quit") != "ctrl+q" {
		t.Fatalf("default shortcuts: %v", err)
	}
	for action, key := range map[string]string{
		"search": "/", "newSession": "n",
		"newProject": "shift+n", "back": "b", "forward": "f", "nextUnread": "u",
		"rename": "r", "archive": "x", "copy": "y", "pin": "p", "shortcuts": "?",
	} {
		k, ok := parseStroke(key)
		for _, scope := range []string{"sessions", "session_messages"} {
			if !ok || m.action(scope, k.key, k.mod) != action || m.label(scope+"."+action) != key {
				t.Errorf("expected %s.%s on %s", scope, action, key)
			}
		}
	}
	if m.action("sessions", gdk.KEY_question, gdk.ShiftMask) != "shortcuts" ||
		m.action("session_messages", gdk.KEY_slash, gdk.ShiftMask) != "shortcuts" ||
		m.action("app", 'R', gdk.ControlMask|gdk.ShiftMask) != "rename" ||
		m.action("app", gdk.KEY_Delete, gdk.ControlMask|gdk.ShiftMask) != "archive" {
		t.Fatal("shifted question mark or app shortcuts failed")
	}
	if m.action("sessions", 'h', 0) != "left" || m.action("sessions", 'l', 0) != "right" {
		t.Fatal("missing local shortcuts")
	}
	if m.action("session_messages", 'K', gdk.ShiftMask|gdk.LockMask) != "previousPrompt" || m.action("prompt_field", gdk.KEY_ISO_Left_Tab, 0) != "previousField" ||
		m.action("completion", gdk.KEY_KP_Enter, 0) != "confirm" || m.action("sessions", 'j', 0) != "down" || m.action("prompt_field", 'j', 0) != "" {
		t.Fatal("context or key normalization failed")
	}
	if m.action("sessions", gdk.KEY_Left, 0) != "left" || m.action("sessions", gdk.KEY_Right, 0) != "right" || m.action("sessions", 'l', gdk.ShiftMask) != "expandAll" || m.action("session_messages", gdk.KEY_ISO_Left_Tab, 0) != "sessionList" {
		t.Fatal("missing sidebar navigation")
	}
	if m.action("prompt_field", gdk.KEY_Escape, 0) != "messages" || m.action("session_messages", gdk.KEY_Escape, 0) != "sessionList" ||
		m.action("session_messages", 'h', 0) != "sessionList" || m.action("session_messages", 'i', 0) != "prompt" ||
		m.action("session_messages", 'R', gdk.ShiftMask) != "rewind" {
		t.Fatal("missing focus or rewind bindings")
	}
	for _, scope := range []string{"sessions", "session_messages"} {
		if m.action(scope, 's', 0) != "" || m.action(scope, 'm', 0) != "" {
			t.Errorf("obsolete focus keys in %s", scope)
		}
		if m.action(scope, 'g', 0) != "topTwice" || m.action(scope, 'G', gdk.ShiftMask) != "bottom" {
			t.Errorf("missing gg/G in %s", scope)
		}
	}
	for _, bad := range []string{"session_messages.shortcuts ?\nsession_messages.search shift+/", "app.search", "app.search ctrl+f ctrl+h", "unknown.action b", "prompt_field.send ctrl+ctrl+j", "prompt_field.send none\nprompt_field.send tab", "sessions.down j\nsessions.up J", "app.search ctrl+j\napp.quit CTRL+J", "prompt_field.send shfit+return"} {
		if _, err := parseKeymap(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	custom := "# comment\napp.prefix ctrl+space\nsession.search space\nmessages.up k ctrl+k\nprompt.send ctrl+return\nsidebar.up none"
	p.Keyboard = &custom
	if err := p.write(); err != nil {
		t.Fatal(err)
	}
	m, err = parseKeymap(loadPrefs().keySource())
	if err != nil || m.label("app.prefix") != "" || m.action("app", gdk.KEY_space, gdk.ControlMask) != "" || m.label("sessions.search") != "/" || m.label("session_messages.search") != "/" || m.action("session_messages", gdk.KEY_space, 0) != "" ||
		m.action("prompt_field", gdk.KEY_Return, gdk.ControlMask) != "send" || m.action("prompt_field", gdk.KEY_Return, 0) != "" || m.action("session_messages", 'k', gdk.ControlMask) != "up" || m.label("sessions.up") != "" {
		t.Fatal(err)
	}
}

func TestLegacyKeyboardBindings(t *testing.T) {
	for _, tc := range []struct{ old, want string }{
		{"session.sidebar s\nsession.messages m\nsession.shortcuts shift+/\nsidebar.search /\nmessages.sidebar h shift+tab\nmessages.rewind esc",
			"sessions.shortcuts ?\nsession_messages.shortcuts ?\nsessions.search /\nsession_messages.sessionList esc h shift+tab\nsession_messages.rewind shift+r"},
		{"sidebar.search ctrl+j\nmessages.sidebar none\nmessages.rewind alt+r",
			"sessions.search ctrl+j\nsession_messages.sessionList none\nsession_messages.rewind alt+r"},
		{"app.prefix ctrl+space\nsession.search space\nsession.copy /\nmessages.sidebar left\nmessages.rewind none",
			"sessions.search space\nsession_messages.search space\nsessions.copy /\nsession_messages.copy /\nsession_messages.sessionList left\nsession_messages.rewind none"},
		{"messages.sidebar h shift+tab\nmessages.rewind esc\nmessages.up shift+r",
			"session_messages.sessionList h shift+tab\nsession_messages.rewind esc\nsession_messages.up shift+r"},
	} {
		source := preferences{Keyboard: &tc.old}.keySource()
		if strings.TrimSpace(source) != tc.want || migrateKeymap(source) != source {
			t.Errorf("migrated %q to %q, want %q", tc.old, source, tc.want)
		}
		if _, err := parseKeymap(tc.old); err != nil {
			t.Error(err)
		}
	}
}

func TestPaneKeyboardBindings(t *testing.T) {
	for _, tc := range []struct{ source, action, list, view string }{
		{"sessions.copy a\nsession_messages.copy b", "copy", "a", "b"},
		{"sessions.copy none\nsession_messages.copy y", "copy", "", "y"},
		{"sidebar.search /\nsession.search ctrl+j", "search", "ctrl+j", "ctrl+j"},
		{"session.search ctrl+j\nsidebar.search alt+s", "search", "alt+s", "ctrl+j"},
		{"session.search /\nsidebar.search none", "search", "", "/"},
		{"session.copy j ctrl+k ? y\nsidebar.down J\nmessages.up CTRL+K shift+/", "copy", "ctrl+k / ? / y", "j / y"},
		{"messages.up y\nsession.copy y", "copy", "y", ""},
	} {
		m, err := parseKeymap(tc.source)
		if err != nil || m.label("sessions."+tc.action) != tc.list || m.label("session_messages."+tc.action) != tc.view {
			t.Errorf("%q: labels %v, error %v", tc.source, m.labels, err)
		}
	}
}

func TestModelRowsSearchAndQuota(t *testing.T) {
	w := window{models: catalog{Agy: []modelOption{{ID: "gemini-pro", Label: "Pro"}, {ID: "claude-small", Label: "Small"}}}}
	w.prefs.RecentModels = map[string][]string{"agy": {"gemini-pro"}}
	rows := w.modelRows(domain.Draft{Provider: "codex"}, []string{"codex", "agy"})
	if len(rows) != 4 || !rows[0].recent || !rows[0].matches("AGY pro") || !rows[0].matches("Antigravity Gemini") || rows[0].matches("Codex pro") {
		t.Fatal(rows)
	}
	w.quota = map[string]quotaSnapshot{"agy": {rows: []quotaRow{{Window: "gemini-weekly"}, {Window: "3p-5h"}}}}
	_, got := w.modelQuotas(domain.Draft{Provider: "agy", Model: &rows[0].id})
	if len(got) != 1 || quotaPeriod(got[0].Window) != "Gemini · Weekly" {
		t.Fatal(got)
	}
}

func TestModelDefaultEffortAndOptions(t *testing.T) {
	w := window{models: catalog{Codex: []modelOption{{ID: "chosen", Efforts: []string{"low", "high"}, DefaultEffort: "high"}}}}
	id := "chosen"
	d := domain.Draft{Provider: "codex", Model: &id}
	if textValue(domain.StringValue(w.models.modelEffort(d))) != "high" || !slices.Equal(w.models.effortChoices(d), []string{"", "low", "high"}) {
		t.Fatal("lost model capabilities")
	}
	d.Effort = effortValue("medium")
	if !slices.Contains(w.models.effortChoices(d), "medium") {
		t.Fatal("lost a saved effort")
	}
	w.models.Codex[0].DefaultEffort = "max"
	if w.models.modelEffort(d) != nil {
		t.Fatal("selected an unavailable default")
	}
	id = "claude-pinned-id"
	d.Provider, d.Effort = "claude", nil
	w.models.Claude = []modelOption{{ID: "sonnet", ResolvedModel: id, Efforts: []string{"low", "high"}, DefaultEffort: "low"}}
	selection, _ := w.models.modelSelection(d)
	if selection.ID != id || textValue(domain.StringValue(w.models.modelEffort(d))) != "low" || !slices.Equal(w.models.effortChoices(d), []string{"", "low", "high"}) {
		t.Fatal("lost model pin or alias capabilities", selection)
	}
}

func TestLatestReplyForkUsesLastCompletedText(t *testing.T) {
	turn := func(id, status, text string) domain.Turn {
		return domain.Turn{ID: id, Status: status, Events: []domain.Event{{"type": "text", "text": text}}}
	}
	s := session{Thread: domain.Thread{ID: "source", Turns: []domain.Turn{
		turn("first", "completed", "first reply"), turn("last", "completed", "last reply"),
		turn("empty", "completed", " \n"), turn("failed", "error", "partial reply"), turn("busy", "running", "streaming"),
	}}}
	if s.latestReply() != "last" {
		t.Fatal(s.latestReply())
	}
	s.Turns = s.Turns[2:]
	if s.latestReply() != "" {
		t.Fatal("no complete reply with text")
	}
	s.Turns, s.FinishedTurnCount = nil, 4
	w := window{sel: "other"}
	hasFork := func() bool {
		return slices.ContainsFunc(w.sessionActions(s), func(a action) bool { return a.label == tr("Fork from latest reply") })
	}
	if !hasFork() {
		t.Fatal("missing from sidebar summary")
	}
	s.ReadOnly = true
	if hasFork() {
		t.Fatal("offered a fork of a read-only session")
	}
}

func TestActivitySummarySurvivesCompletionAndHidesSensitiveTools(t *testing.T) {
	tool := func(name, status string, input any) domain.Event {
		return domain.Event{"type": "tool", "name": name, "input": input, "status": status}
	}
	hidden := tool("private tool", "failed", "secret command")
	hidden["masked"] = true
	hidden["output"] = "Connected to crit daemon at http://localhost:9000"
	review := tool("command_execution", "running", "/bin/bash -lc 'crit review'")
	live := tool("bash", "in_progress", params{"command": "go test ./..."})
	started := "2026-09-09T07:21:30Z"
	live["startedAt"] = started
	tu := domain.Turn{Status: "running", SentAt: started, Events: []domain.Event{
		hidden, tool("file_change", "completed", params{"changes": []any{params{"path": "main.go"}, params{"path": "main.go"}}}),
		tool("edit", "completed", params{"file_path": "main.go"}), tool("shell", "failed", "make check"), live, review,
	}}
	a := summarizeActivity(tu, false)
	if !a.review || a.reviewURL != "" || a.started.IsZero() || strings.Contains(strings.Join(a.failed, " "), "private") || !slices.Equal(a.files, []string{"main.go"}) || !slices.Equal(a.failed, []string{"Sensitive operation  ·  arguments hidden", "shell  ·  make check"}) {
		t.Fatalf("%+v", a)
	}
	review["input"] = "crit status"
	review["output"] = "Connected to crit daemon at http://localhost:1000.evil.example"
	if a = summarizeActivity(tu, false); a.review || a.reviewURL != "" || !strings.Contains(a.title, "go test") {
		t.Fatalf("%+v", a)
	}
	review["input"] = "sleep 3 && tail /tmp/result"
	review["output"] = "Connected to crit daemon at http://127.0.0.1:7890 (session test)"
	if a = summarizeActivity(tu, false); !a.review || a.reviewURL != "http://127.0.0.1:7890" {
		t.Fatalf("%+v", a)
	}
	live["status"], review["status"], tu.Status = "completed", "completed", "completed"
	if a = summarizeActivity(tu, false); a.review || !a.started.IsZero() || a.title != "6 tool events" || len(a.failed) != 2 {
		t.Fatalf("%+v", a)
	}
}

func TestRunningActivityPausesForApproval(t *testing.T) {
	request := domain.Event{"type": "permission", "requestId": "p"}
	turn := domain.Turn{Status: "running", SentAt: "2026-12-25T00:00:00Z", Events: []domain.Event{request}}
	if a := summarizeActivity(turn, false); !a.approval || a.title != "Approval required" || !a.started.IsZero() {
		t.Fatalf("pending request shown as work in progress: %+v", a)
	}
	request["decision"] = "allow"
	if a := summarizeActivity(turn, false); a.approval || a.title != "Working…" || a.started.IsZero() {
		t.Fatalf("activity did not resume after approval: %+v", a)
	}
}

func TestQuotaReadingsAndProviderRetry(t *testing.T) {
	now := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		remaining float64
		expected  string
	}{
		{0, "Exhausted"}, {.01, "Low  ·  <1%"}, {10, "Low  ·  10.0%"}, {10.01, "10.0% left"}, {35, "35.0% left"}, {-1, "Unknown"}, {101, "Unknown"},
	} {
		if got := (quotaRow{Remaining: &tc.remaining}).summary(now); got != tc.expected {
			t.Fatalf("%v: %q", tc.remaining, got)
		}
	}
	zero, low, other := 0.0, 8.0, 85.0
	before := now.Add(-time.Minute)
	w := window{}
	w.recordQuota([]quotaRow{
		{Tool: "agy", Window: "gemini-5h", Remaining: &low},
		{Tool: "agy", Window: "3p-5h", Remaining: &other},
		{Tool: "codex", Window: "weekly", Remaining: &zero, Reset: now.Format(time.RFC3339)},
	}, "", nil, before)
	w.recordQuota([]quotaRow{{Tool: "agy", Note: "offline"}}, "agy", nil, now)
	d := domain.Draft{Provider: "agy", Model: new("gemini-pro")}
	if _, q := w.currentQuota(d, now); q.summary(now) != "Low  ·  8.0%" || w.quota["agy"].issue != "offline" || !w.quota["agy"].updated.Equal(before) {
		t.Fatal("lost independent last reading", w.quota)
	}
	if _, q := w.currentQuota(domain.Draft{Provider: "codex"}, now); q.summary(now) != "Stale" || w.quota["codex"].issue != "" {
		t.Fatal(q)
	}
	w.recordQuota([]quotaRow{{Tool: "agy", Window: "gemini-5h", Remaining: &other}}, "agy", nil, now)
	if _, q := w.currentQuota(d, now); q.summary(now) != "85.0% left" || w.quota["agy"].issue != "" {
		t.Fatal(q)
	}
}

func TestLateModelListUpdatesOnlyUneditedModelChoices(t *testing.T) {
	var w window
	w.prefs.Provider, w.prefs.LastModel, w.prefs.LastEffort = "codex", "chosen", "low"
	e := w.blank("")
	e.value.Prompt = "draft"
	original := e.beginModelChoice()
	input := e.value
	input.Effort = effortValue("medium")
	w.models.Codex = []modelOption{{ID: "chosen", Efforts: []string{"high", "medium", "low"}, DefaultEffort: "high"}}
	if !w.refreshBlankEffort(e) || !sameAgent(e.value, *original) || textValue(domain.StringValue(input.Effort)) != "medium" {
		t.Fatal("late catalog invalidated a pending model choice")
	}
	request := e.next(false)
	if request == nil || textValue(domain.StringValue(request.draft.Effort)) != "high" || request.draft.Prompt != "draft" {
		t.Fatal("autosave missed the default while the picker was open", request)
	}
	e.complete(request, mutation{ID: "11111111-1111-4111-8111-111111111111", DraftGeneration: 1}, nil)
	if e.id == "" || e.dirty() || !sameAgent(e.value, *original) {
		t.Fatal("autosave invalidated the model choice")
	}
	other := session{Thread: domain.Thread{ID: e.id, Draft: &input}, Generation: 2}
	e.observe(other)
	if sameAgent(e.value, *original) {
		t.Fatal("treated an external change as a catalog default")
	}
	chosen := w.blank("")
	chosen.value.Effort = effortValue("low")
	chosen.modelChosen = true
	if w.refreshBlankEffort(chosen) {
		t.Fatal("overrode explicit choice")
	}
}

func TestNewSessionModelKeepsOnlyModelChoices(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	w := window{prefs: loadPrefs(), models: catalog{Codex: []modelOption{
		{ID: "first"}, {ID: "chosen", Efforts: []string{"high", "low"}, DefaultEffort: "high"},
	}}}
	for _, id := range []string{"first", "chosen", "first", "chosen"} {
		w.rememberModel(domain.Draft{Provider: "codex", Model: &id, Effort: effortValue("low"), Fast: true, Prompt: "private prompt"})
	}
	path, _ := state.GTKPreferencesPath()
	if data, err := os.ReadFile(path); err != nil || bytes.Contains(data, []byte("private prompt")) {
		t.Fatal("desktop settings should only store model choices", err)
	}
	w.prefs = loadPrefs()
	e := w.blank("")
	if d := e.value; d.Provider != "codex" || textValue(d.Model) != "chosen" || !d.Fast || textValue(domain.StringValue(d.Effort)) != "high" || e.mode != "" || d.Prompt != "" || e.dirty() {
		t.Fatal("did not prefer the model default", d)
	}
	ids, _ := w.models.modelChoices(e.value, "default")
	if !slices.Equal(w.prefs.RecentModels["codex"], []string{"chosen", "first"}) || !slices.Equal(w.modelMenu("codex", ids), []string{"", "chosen", "first"}) || ids[1] != "first" {
		t.Fatal("recent models must not reorder arrow navigation", ids, w.prefs.RecentModels)
	}
	w.models.Codex[1].DefaultEffort = ""
	if d := w.newSessionModel(); textValue(domain.StringValue(d.Effort)) != "low" {
		t.Fatal("lost supported effort", d)
	}
	w.models.Codex[1].Efforts = []string{"high"}
	if d := w.newSessionModel(); d.Effort != nil {
		t.Fatal("restored unavailable effort", d)
	}
	w.prefs.HiddenProviders["codex"] = true
	if d := w.newSessionModel(); d.Provider == "codex" || d.Fast || d.Model != nil || d.Effort != nil {
		t.Fatal("carried settings across providers", d)
	}
}

func TestAntigravityModelChoicesUseReportedIDs(t *testing.T) {
	options := []modelOption{
		{ID: "gemini-pro-high", Label: "Gemini Pro (High)"},
		{ID: "gemini-pro-low", Label: "Gemini Pro (Low) (default)"},
		{ID: "gemini-pro", Label: "Gemini Pro"},
		{ID: "gemini-pro-low-fast", Label: "Gemini Pro Fast (Low)"},
		{ID: "gemini-pro-high-fast", Label: "Gemini Pro Fast (High)"},
	}
	for range 2 {
		w := window{models: catalog{Agy: groupAgyModels(options)}}
		id := "gemini-pro-high"
		d := domain.Draft{Provider: "agy", Model: &id}
		ids, names := w.models.modelChoices(d, "default")
		cmd, effort := w.models.modelSelection(d)
		if len(ids) != 3 || cmd.ID != "gemini-pro-low" || names[cmd.ID] != "Gemini Pro" || effort != "high" || !slices.Equal(w.models.effortChoices(d), []string{"", "low", "high"}) {
			t.Fatal("lost model family, default or effort", ids, names, cmd, effort)
		}
		w.models.setEffort(&d, "")
		if textValue(d.Model) != "gemini-pro" || d.Effort != nil {
			t.Fatal("bare variant", d)
		}
		id = "gemini-pro-low-fast"
		d.Model = &id
		cmd, effort = w.models.modelSelection(d)
		if cmd.ID != "gemini-pro-high-fast" || names[cmd.ID] != "Gemini Pro Fast" || effort != "low" || !slices.Equal(w.models.effortChoices(d), []string{"low", "high"}) {
			t.Fatal("fast family merged or offered a missing base", cmd, effort)
		}
		w.models.setEffort(&d, "high")
		w.models.setEffort(&d, "max")
		if textValue(d.Model) != "gemini-pro-high-fast" || d.Effort != nil {
			t.Fatal("invented model", d)
		}
		slices.Reverse(options)
	}
}

func TestNativeTheme(t *testing.T) {
	if !darkPreference(gtkDark, false) || darkPreference(gtkLight, true) || !darkPreference(0, true) {
		t.Fatal("the explicit interface scheme must take precedence over the legacy preference")
	}
	if nativeTheme(false, true) != "Adwaita-dark" || nativeTheme(false, false) != "Adwaita" ||
		nativeTheme(true, true) != "HighContrastInverse" || nativeTheme(true, false) != "HighContrast" {
		t.Fatal("native controls must follow saved appearance and preserve contrast")
	}
}
