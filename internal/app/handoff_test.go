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
		ID: "parent-id", Title: "親スレッド", Provider: "codex", Cwd: "/tmp/work",
		Turns: []domain.Turn{
			{ID: "t1", Status: "completed", Prompt: "最初の指示",
				Events: []domain.Event{
					{"type": "text", "text": "最初の回答。"},
					{"type": "tool", "name": "codex:cmd", "input": "ls", "output": "file", "status": "completed"},
				}},
			{ID: "t2", Status: "error", Prompt: "失敗した指示",
				Events: []domain.Event{{"type": "text", "text": "失敗時の回答。"}}},
		},
	}
}

func TestMemoPromptIsDeterministic(t *testing.T) {
	if MemoPrompt("pi") == MemoPrompt("codex") {
		t.Fatal("memo prompt must embed the child provider")
	}
	if !strings.Contains(MemoPrompt("pi"), "（プロバイダ: pi）") {
		t.Fatalf("memo prompt: %q", MemoPrompt("pi"))
	}
}

func TestBuildHandoffPackageSections(t *testing.T) {
	parent := handoffTestParent()
	pkg := BuildHandoffPackage(HandoffPackageInput{
		Parent: parent, ChildProvider: "pi",
		Memo:  HandoffMemo{Text: "メモ本文です。"},
		Turns: parent.Turns, TurnsLimit: 5,
		Git:            GitSnapshot{Status: "M file.go", DiffStat: "1 file changed"},
		TranscriptPath: "/tmp/state/local/handoffs/transcripts/parent-id-20260101T000000.json",
		Instruction:    "続きをやってください",
	})
	for _, want := range []string{
		"あなたはスレッド「親スレッド」（ID: parent-id、プロバイダ: codex）で進めていた作業を、",
		"このスレッド（プロバイダ: pi）で引き継ぎ",
		"## 1. 引き継ぎメモ（旧プロバイダが作成）\nメモ本文です。",
		"## 2. 直近のやり取り（そのまま・要約なし・古い順）",
		"### Turn 1/2（completed）\n指示:\n最初の指示\n回答:\n最初の回答。",
		"### Turn 2/2（error）\n指示:\n失敗した指示",
		"## 3. 全文の会話記録",
		"ツール呼び出しの出力全文を含みます",
		"## 4. 作業ディレクトリの状態\ncwd: /tmp/work",
		"$ git status --porcelain\nM file.go",
		"$ git diff --stat\n1 file changed",
		"## 5. 今後の指示\n続きをやってください",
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
		TurnsLimit: 5, Instruction: "指示", Git: GitSnapshot{Note: "norepo"}}

	for _, memo := range []HandoffMemo{
		{Reason: HandoffMemoReasonNoMemo},
		{Reason: HandoffMemoReasonParentAgy},
		{Reason: HandoffMemoReasonEmpty},
		{Reason: HandoffMemoReasonTurn("error", "プロバイダが異常終了しました")},
		{Reason: HandoffMemoReasonTurn("stopped", "")},
	} {
		input := base
		input.Memo = memo
		pkg := BuildHandoffPackage(input)
		if !strings.Contains(pkg, memo.Reason) {
			t.Fatalf("fallback reason missing: %q\n%s", memo.Reason, pkg)
		}
		if strings.Contains(pkg, "cwd は git リポジトリではありません") == false {
			t.Fatalf("norepo note missing: %s", pkg)
		}
	}
}

func TestBuildHandoffPackageTrimmingRules(t *testing.T) {
	parent := handoffTestParent()
	longPrompt := strings.Repeat("先", 20000)
	longAnswer := strings.Repeat("答", 60000)
	parent.Turns = []domain.Turn{{
		ID: "t1", Status: "completed", Prompt: longPrompt,
		Events: []domain.Event{{"type": "text", "text": longAnswer}},
	}}
	pkg := BuildHandoffPackage(HandoffPackageInput{
		Parent: parent, ChildProvider: "pi", Memo: HandoffMemo{Text: strings.Repeat("メ", 70000)},
		Turns: parent.Turns, TurnsLimit: 5,
		Git:         GitSnapshot{Status: strings.Repeat("s", 20000), DiffStat: strings.Repeat("d", 20000)},
		Instruction: "指示",
	})
	// 指示は冒頭 500 字 + 末尾側、回答は冒頭側 + 末尾 500 字を保持し中間を省略する。
	if !strings.Contains(pkg, strings.Repeat("先", 500)) || !strings.Contains(pkg, handoffOmitMark) {
		t.Fatalf("prompt head/omit mark missing")
	}
	if !strings.Contains(pkg, strings.Repeat("答", 500)) {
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
			Prompt: strings.Repeat("指", 8000),
			Events: []domain.Event{{"type": "text", "text": strings.Repeat("答", 32000)}},
			SentAt: "2026-01-01T00:00:00.000Z",
		})
	}
	pkg := BuildHandoffPackage(HandoffPackageInput{
		Parent: parent, ChildProvider: "pi", Memo: HandoffMemo{Text: "メモ"},
		Turns: parent.Turns, TurnsLimit: 50,
		Git:         GitSnapshot{},
		Instruction: "指示",
	})
	if len(pkg) > handoffMaxPackageBytes {
		t.Fatalf("package too large: %d", len(pkg))
	}
	if !strings.Contains(pkg, "（ほか ") || !strings.Contains(pkg, "ターンは会話記録ファイルを参照してください）") {
		t.Fatalf("omission note missing: %s", pkg[:200])
	}
	// 最新ターンは残る（古い側から削る）。
	if !strings.Contains(pkg, "### Turn ") {
		t.Fatal("all turns were dropped")
	}
}

func TestBuildHandoffPackageImageAttachmentsNoted(t *testing.T) {
	parent := handoffTestParent()
	parent.Turns[0].Attachments = []domain.Attachment{{Image: []byte{0xff, 0xd8}}, {Text: "添付テキスト"}}
	pkg := BuildHandoffPackage(HandoffPackageInput{
		Parent: parent, ChildProvider: "pi", Memo: HandoffMemo{Text: "メモ"},
		Turns: parent.Turns, TurnsLimit: 5, Instruction: "指示",
	})
	if !strings.Contains(pkg, "添付テキスト") || !strings.Contains(pkg, "[画像添付 1 枚]") {
		t.Fatalf("attachments not noted: %s", pkg)
	}
	if strings.Contains(pkg, "\xff") {
		t.Fatal("image bytes leaked into the package")
	}
}

func TestFetchGitSnapshot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git がありません")
	}
	ctx := context.Background()

	// git リポジトリでない cwd。
	empty := t.TempDir()
	snapshot := FetchGitSnapshot(ctx, empty)
	if snapshot.Note != "norepo" {
		t.Fatalf("expected norepo, got %+v", snapshot)
	}

	// git リポジトリなら status / diff --stat を取る。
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

	// 同秒でも別パスに書ける。
	second, err := WriteHandoffTranscript(root, "child-id", parent, now)
	if err != nil {
		t.Fatal(err)
	}
	if second == path {
		t.Fatalf("collision not avoided: %s", second)
	}

	// tool の input/output は切り詰める。
	big := handoffTestParent()
	big.Turns = []domain.Turn{{
		ID: "t1", Status: "completed", Prompt: "指示",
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
	// トリム後も 4 MiB を超える大きさ: 300 ターン × tool 出力 2 件。
	for i := 0; i < 300; i++ {
		parent.Turns = append(parent.Turns, domain.Turn{
			ID: fmt.Sprintf("t%d", i), Status: "completed", Prompt: "指示",
			Events: []domain.Event{
				{"type": "tool", "name": "codex:cmd", "input": strings.Repeat("x", 16000), "output": strings.Repeat("y", 16000), "status": "completed"},
				{"type": "text", "text": fmt.Sprintf("回答 %d", i)},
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
	// 古いターンから tool イベントを省いて 4 MiB に収まっている。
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
