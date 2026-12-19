package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func handoffTestParent() domain.Thread {
	return domain.Thread{
		ID: "parent-id", Title: "Parent thread", Provider: "codex", Cwd: "/tmp/work",
		Turns: []domain.Turn{
			{ID: "t1", Status: "completed", Prompt: "First prompt",
				Events: []domain.Event{
					{"type": "text", "text": "First answer."},
					{"type": "tool", "name": "codex:cmd", "input": "ls", "output": "file", "status": "completed"},
				}},
			{ID: "t2", Status: "error", Prompt: "Failed prompt",
				Events: []domain.Event{{"type": "text", "text": "Answer before failure."}}},
		},
	}
}

func TestMemoPromptIsDeterministic(t *testing.T) {
	if MemoPrompt("pi") == MemoPrompt("codex") {
		t.Fatal("memo prompt must embed the child provider")
	}
	if !strings.Contains(MemoPrompt("pi"), "(provider: pi)") {
		t.Fatalf("memo prompt: %q", MemoPrompt("pi"))
	}
}

func TestBuildHandoffPackageSections(t *testing.T) {
	parent := handoffTestParent()
	pkg := BuildHandoffPackage(HandoffPackageInput{
		Parent: parent, ChildProvider: "pi",
		Memo:  HandoffMemo{Text: "This is the memo."},
		Turns: parent.Turns, TurnsLimit: 5,
		Git:            GitSnapshot{Status: "M file.go", DiffStat: "1 file changed"},
		TranscriptPath: "/tmp/state/local/handoffs/transcripts/parent-id-20260101T000000.json",
		Instruction:    "Continue the work",
	})
	for _, want := range []string{
		"Continue the work from session \"Parent thread\" (ID: parent-id, provider: codex)",
		"in this session (provider: pi).",
		"## 1. Handoff memo from the previous provider\nThis is the memo.",
		"## 2. Recent turns (verbatim, oldest first)",
		"### Turn 1/2 (completed)\nPrompt:\nFirst prompt\nAnswer:\nFirst answer.",
		"### Turn 2/2 (error)\nPrompt:\nFailed prompt",
		"## 3. Full transcript",
		"Read it as needed for full tool output",
		"## 4. Working directory status\ncwd: /tmp/work",
		"$ git status --porcelain\nM file.go",
		"$ git diff --stat\n1 file changed",
		"## 5. Next instructions\nContinue the work",
	} {
		if !strings.Contains(pkg, want) {
			t.Fatalf("package misses %q:\n%s", want, pkg)
		}
	}
	if len(pkg) > handoffMaxPackageBytes {
		t.Fatalf("package too large: %d", len(pkg))
	}
}

func TestBuildHandoffPackageMemoFallbackReasons(t *testing.T) {
	parent := handoffTestParent()
	base := HandoffPackageInput{Parent: parent, ChildProvider: "pi", Turns: parent.Turns,
		TurnsLimit: 5, Instruction: "Instruction", Git: GitSnapshot{Note: "norepo"}}

	for _, memo := range []HandoffMemo{
		{Reason: HandoffMemoReasonNoMemo},
		{Reason: HandoffMemoReasonParentAgy},
		{Reason: HandoffMemoReasonEmpty},
		{Reason: HandoffMemoReasonTurn("error", "The provider exited unexpectedly")},
		{Reason: HandoffMemoReasonTurn("stopped", "")},
	} {
		input := base
		input.Memo = memo
		pkg := BuildHandoffPackage(input)
		if !strings.Contains(pkg, memo.Reason) {
			t.Fatalf("fallback reason missing: %q\n%s", memo.Reason, pkg)
		}
		if strings.Contains(pkg, "The working directory is outside a Git repository.") == false {
			t.Fatalf("norepo note missing: %s", pkg)
		}
	}
}

func TestBuildHandoffPackageTrimmingRules(t *testing.T) {
	parent := handoffTestParent()
	longPrompt := strings.Repeat("\u5148", 20000)
	longAnswer := strings.Repeat("\u7b54", 60000)
	parent.Turns = []domain.Turn{{
		ID: "t1", Status: "completed", Prompt: longPrompt,
		Events: []domain.Event{{"type": "text", "text": longAnswer}},
	}}
	pkg := BuildHandoffPackage(HandoffPackageInput{
		Parent: parent, ChildProvider: "pi", Memo: HandoffMemo{Text: strings.Repeat("\u30e1", 70000)},
		Turns: parent.Turns, TurnsLimit: 5,
		Git:         GitSnapshot{Status: strings.Repeat("s", 20000), DiffStat: strings.Repeat("d", 20000)},
		Instruction: "Instruction",
	})
	// Keep the first 500 runes of the prompt and the last 500 of the answer, omitting the middle as needed.
	if !strings.Contains(pkg, strings.Repeat("\u5148", 500)) || !strings.Contains(pkg, handoffOmitMark) {
		t.Fatalf("prompt head/omit mark missing")
	}
	if !strings.Contains(pkg, strings.Repeat("\u7b54", 500)) {
		t.Fatalf("answer tail not preserved")
	}
	if !strings.Contains(pkg, handoffMemoTrimMark) {
		t.Fatalf("memo trim mark missing")
	}
	if !strings.Contains(pkg, handoffGitTrimMark) {
		t.Fatalf("git trim mark missing")
	}
	if len(pkg) > handoffMaxPackageBytes {
		t.Fatalf("package too large: %d", len(pkg))
	}
}

func TestBuildHandoffPackageDropsOldTurnsWhenTooLarge(t *testing.T) {
	parent := handoffTestParent()
	parent.Turns = nil
	for i := 0; i < 50; i++ {
		parent.Turns = append(parent.Turns, domain.Turn{
			ID: fmt.Sprintf("t%d", i), Status: "completed",
			Prompt: strings.Repeat("\u6307", 8000),
			Events: []domain.Event{{"type": "text", "text": strings.Repeat("\u7b54", 32000)}},
			SentAt: "2026-01-01T00:00:00.000Z",
		})
	}
	pkg := BuildHandoffPackage(HandoffPackageInput{
		Parent: parent, ChildProvider: "pi", Memo: HandoffMemo{Text: "Memo"},
		Turns: parent.Turns, TurnsLimit: 50,
		Git:         GitSnapshot{},
		Instruction: "Instruction",
	})
	if len(pkg) > handoffMaxPackageBytes {
		t.Fatalf("package too large: %d", len(pkg))
	}
	if !strings.Contains(pkg, "(See the transcript for ") || !strings.Contains(pkg, " earlier turns.)") {
		t.Fatalf("omission note missing: %s", pkg[:200])
	}
	// Keep the newest turns and omit the oldest first.
	if !strings.Contains(pkg, "### Turn ") {
		t.Fatal("all turns were dropped")
	}
}

func TestBuildHandoffPackageImageAttachmentsNoted(t *testing.T) {
	parent := handoffTestParent()
	parent.Turns[0].Attachments = []domain.Attachment{{Image: []byte{0xff, 0xd8}}, {Text: "Attached text"}}
	pkg := BuildHandoffPackage(HandoffPackageInput{
		Parent: parent, ChildProvider: "pi", Memo: HandoffMemo{Text: "Memo"},
		Turns: parent.Turns, TurnsLimit: 5, Instruction: "Instruction",
	})
	if !strings.Contains(pkg, "Attached text") || !strings.Contains(pkg, "[Image attachments: 1]") {
		t.Fatalf("attachments not noted: %s", pkg)
	}
	if strings.Contains(pkg, "\xff") {
		t.Fatal("image bytes leaked into the package")
	}
}

func TestFetchGitSnapshot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	ctx := context.Background()

	// The working directory is outside a Git repository.
	empty := t.TempDir()
	snapshot := FetchGitSnapshot(ctx, empty)
	if snapshot.Note != "norepo" {
		t.Fatalf("expected norepo, got %+v", snapshot)
	}

	// Collect status and diff --stat inside a Git repository.
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "t"}} {
		cmd := exec.Command("git", append(args, repo)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("x\n"), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot = FetchGitSnapshot(ctx, repo)
	if snapshot.Note != "" || !strings.Contains(snapshot.Status, "a.txt") {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
}

func TestWriteHandoffTranscript(t *testing.T) {
	root := t.TempDir()
	parent := handoffTestParent()
	now := time.Now()

	path, err := WriteHandoffTranscript(root, "child-id", parent, now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(path, filepath.Join(root, "local", "handoffs", "transcripts")) {
		t.Fatalf("unexpected path: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var transcript struct {
		Version  int    `json:"version"`
		ParentID string `json:"parentId"`
		ChildID  string `json:"childId"`
		Provider string `json:"provider"`
		Turns    []struct {
			TurnID string         `json:"turnId"`
			Events []domain.Event `json:"events"`
		} `json:"turns"`
	}
	if err := json.Unmarshal(data, &transcript); err != nil {
		t.Fatal(err)
	}
	if transcript.Version != 1 || transcript.ParentID != "parent-id" || transcript.ChildID != "child-id" {
		t.Fatalf("unexpected transcript header: %+v", transcript)
	}
	if len(transcript.Turns) != 2 {
		t.Fatalf("turns: %d", len(transcript.Turns))
	}
	if transcript.Turns[0].Events[1]["name"] != "codex:cmd" {
		t.Fatalf("tool events must be preserved: %+v", transcript.Turns[0].Events)
	}

	// Writes in the same second still use distinct paths.
	second, err := WriteHandoffTranscript(root, "child-id", parent, now)
	if err != nil {
		t.Fatal(err)
	}
	if second == path {
		t.Fatalf("collision not avoided: %s", second)
	}

	// Tool inputs and outputs are truncated.
	big := handoffTestParent()
	big.Turns = []domain.Turn{{
		ID: "t1", Status: "completed", Prompt: "Instruction",
		Events: []domain.Event{{"type": "tool", "name": "codex:cmd",
			"input": map[string]any{"command": strings.Repeat("x", 40000)}, "status": "completed"}},
	}}
	path, err = WriteHandoffTranscript(root, "child-id", big, now)
	if err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), handoffToolTrimMark) {
		t.Fatalf("tool output was not trimmed: %s", string(data)[:200])
	}
}

func TestWriteHandoffTranscriptStripsHeavyEventsWhenTooLarge(t *testing.T) {
	root := t.TempDir()
	parent := domain.Thread{ID: "p", Provider: "codex", Cwd: "/w"}
	// Three hundred turns with two tool outputs each exceed 4 MiB after truncation.
	for i := 0; i < 300; i++ {
		parent.Turns = append(parent.Turns, domain.Turn{
			ID: fmt.Sprintf("t%d", i), Status: "completed", Prompt: "Instruction",
			Events: []domain.Event{
				{"type": "tool", "name": "codex:cmd", "input": strings.Repeat("x", 16000), "output": strings.Repeat("y", 16000), "status": "completed"},
				{"type": "text", "text": fmt.Sprintf("Answer %d", i)},
			},
		})
	}
	path, err := WriteHandoffTranscript(root, "c", parent, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > handoffTranscriptMax {
		t.Fatalf("transcript too large: %d", len(data))
	}
	var transcript struct {
		Turns []struct {
			Events []domain.Event `json:"events"`
		} `json:"turns"`
	}
	if err := json.Unmarshal(data, &transcript); err != nil {
		t.Fatal(err)
	}
	if len(transcript.Turns) != 300 {
		t.Fatalf("turns were dropped: %d", len(transcript.Turns))
	}
	sawText := false
	stripped := 0
	for _, turn := range transcript.Turns {
		tool := false
		for _, event := range turn.Events {
			if event["type"] == "tool" {
				tool = true
			}
			if event["type"] == "text" {
				sawText = true
			}
		}
		if !tool {
			stripped++
		}
	}
	// Omit tool events from the oldest turns to stay within 4 MiB.
	if stripped < 100 {
		t.Fatalf("oldest turns were not stripped: %d", stripped)
	}
	if stripped == len(transcript.Turns) {
		t.Fatal("newest turns should keep their tool events")
	}
	if !sawText {
		t.Fatal("text events must be preserved")
	}
}
