package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

// handoffOutput は handoff CLI を実行して stdout / stderr / 終了コードを返す。
func (f fixture) handoffOutput(args ...string) (string, string, error) {
	f.t.Helper()
	cmd := f.command(args...)
	var out, log bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &log
	err := cmd.Run()
	return out.String(), log.String(), err
}

// runCompletedThread は codex で実行済みの親スレッドを作る。
func runCompletedThread(t *testing.T, f fixture, prompt string) string {
	t.Helper()
	var started struct{ ThreadID string }
	if err := json.Unmarshal(f.call("run", "-b", "--json", "--provider", "codex", prompt), &started); err != nil {
		t.Fatal(err)
	}
	if body := strings.TrimSpace(string(f.call("wait", started.ThreadID, "--timeout", "5"))); body != "reply "+prompt {
		t.Fatalf("parent did not complete: %q", body)
	}
	return started.ThreadID
}

func handoffChildID(t *testing.T, diag string) string {
	t.Helper()
	for _, line := range strings.Split(diag, "\n") {
		if strings.HasPrefix(line, "thread: ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "thread: "))
		}
	}
	t.Fatalf("stderr misses the child thread line: %s", diag)
	return ""
}

func readThreadJSON(t *testing.T, f fixture, id string) domain.Thread {
	t.Helper()
	var thread domain.Thread
	if err := json.Unmarshal(f.call("show", id, "--json"), &thread); err != nil {
		t.Fatal(err)
	}
	return thread
}

func TestHandoffCodexToPiWithMemo(t *testing.T) {
	f := newFixture(t)
	parentID := runCompletedThread(t, f, "親の作業")

	body, diag, err := f.handoffOutput("handoff", parentID,
		"--provider", "pi", "--model", "pi-model", "--effort", "xhigh", "次の指示")
	if err != nil {
		t.Fatalf("handoff failed: %v %s", err, diag)
	}
	if !strings.Contains(body, "pi reply ") || !strings.Contains(body, parentID) || !strings.Contains(body, "次の指示") {
		t.Fatalf("unexpected child answer: %q", body)
	}
	if !strings.Contains(diag, "memo turn: ") {
		t.Fatalf("stderr misses the memo turn marker: %s", diag)
	}
	childID := handoffChildID(t, diag)

	// 親にはメモ作成ターンが増え、handoffTo が付く。
	parent := readThreadJSON(t, f, parentID)
	if len(parent.Turns) != 2 {
		t.Fatalf("memo turn missing: %d turns", len(parent.Turns))
	}
	memo := parent.Turns[1]
	if !strings.Contains(memo.Prompt, "これはハンドオフの準備です") || !strings.Contains(memo.Prompt, "（プロバイダ: pi）") {
		t.Fatalf("memo prompt: %q", memo.Prompt)
	}
	if memo.Status != "completed" {
		t.Fatalf("memo turn status: %s", memo.Status)
	}
	if len(parent.HandoffTo) != 1 || parent.HandoffTo[0] != childID {
		t.Fatalf("parent links: %+v", parent.HandoffTo)
	}

	// 子は pi で実行済み、handoffFrom とパッケージを持つ。
	child := readThreadJSON(t, f, childID)
	if child.Provider != "pi" || child.HandoffFrom != parentID || child.Status != "idle" {
		t.Fatalf("unexpected child: %+v", child)
	}
	pkg := child.Turns[0].Prompt
	for _, want := range []string{
		"## 1. 引き継ぎメモ（旧プロバイダが作成）",
		"reply これはハンドオフの準備です",
		"## 2. 直近のやり取り（そのまま・要約なし・古い順）",
		"指示:\n親の作業",
		"## 3. 全文の会話記録",
		"## 4. 作業ディレクトリの状態",
		"## 5. 今後の指示\n次の指示",
	} {
		if !strings.Contains(pkg, want) {
			t.Fatalf("package misses %q:\n%s", want, pkg)
		}
	}

	// ローカル専用ファイル: レコード・ミラー・記録ファイル。
	handoffs := filepath.Join(f.root, "state", "local", "handoffs")
	var record struct {
		Records []state.HandoffRecord `json:"records"`
	}
	if data, err := os.ReadFile(filepath.Join(handoffs, parentID+".json")); err != nil {
		t.Fatal(err)
	} else if err := json.Unmarshal(data, &record); err != nil || len(record.Records) != 1 ||
		record.Records[0].Status != "child_created" || record.Records[0].TranscriptPath == "" {
		t.Fatalf("unexpected record: %s %v", data, err)
	}
	var mirror struct{ ParentID string }
	if data, err := os.ReadFile(filepath.Join(handoffs, "children", childID+".json")); err != nil {
		t.Fatal(err)
	} else if json.Unmarshal(data, &mirror) != nil || mirror.ParentID != parentID {
		t.Fatalf("unexpected mirror: %s", data)
	}
	transcripts, err := filepath.Glob(filepath.Join(handoffs, "transcripts", parentID+"-*.json"))
	if err != nil || len(transcripts) != 1 {
		t.Fatalf("transcript files: %v %v", transcripts, err)
	}
	if data, err := os.ReadFile(transcripts[0]); err != nil {
		t.Fatal(err)
	} else if !bytes.Contains(data, []byte(parentID)) {
		t.Fatalf("transcript misses the parent: %s", transcripts[0])
	}

	// 秘密情報はパッケージにも記録ファイルにも入らない。
	if strings.Contains(pkg, "synthetic-fixture-token") || strings.Contains(pkg, "SHIORI_WEBHOOK_SECRET") {
		t.Fatal("secret leaked into the package")
	}
	if data, err := os.ReadFile(transcripts[0]); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(data), "synthetic-fixture-token") {
		t.Fatal("secret leaked into the transcript")
	}

	// fake プロバイダは親・メモ・子の 3 回だけ起動する。
	trace := f.readTrace()
	if strings.Count(trace, "app-server\n") != 2 || strings.Count(trace, "--mode\n") != 1 {
		t.Fatalf("unexpected provider launches: %s", trace)
	}

	// show（テキスト）はリンク行を stderr に出す。
	_, showDiag, err := f.handoffOutput("show", parentID)
	if err != nil {
		t.Fatalf("show failed: %v", err)
	}
	if !strings.Contains(showDiag, "handoffTo: "+childID) {
		t.Fatalf("show misses the link line: %s", showDiag)
	}
	_, childDiag, err := f.handoffOutput("show", childID)
	if err != nil {
		t.Fatalf("show failed: %v", err)
	}
	if !strings.Contains(childDiag, "handoffFrom: "+parentID) {
		t.Fatalf("show misses the from line: %s", childDiag)
	}
}

func TestHandoffMemoFailureFallsBack(t *testing.T) {
	f := newFixture(t)
	t.Setenv("SHIORI_TEST_MEMO_FAIL", "1")
	parentID := runCompletedThread(t, f, "親の作業")

	body, diag, err := f.handoffOutput("handoff", parentID,
		"--provider", "pi", "--model", "m", "--effort", "high", "次の指示")
	if err != nil {
		t.Fatalf("handoff should survive memo failure: %v %s", err, diag)
	}
	if !strings.Contains(diag, "引き継ぎメモの作成に失敗したため") {
		t.Fatalf("fallback notice missing: %s", diag)
	}
	if !strings.Contains(body, "pi reply ") {
		t.Fatalf("child did not run: %q", body)
	}
	childID := handoffChildID(t, diag)
	child := readThreadJSON(t, f, childID)
	if !strings.Contains(child.Turns[0].Prompt, "メモ作成ターンが error で終了") {
		t.Fatalf("fallback reason missing:\n%s", child.Turns[0].Prompt)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.Turns) != 2 || parent.Turns[1].Status != "error" {
		t.Fatalf("memo turn was not persisted as error: %+v", parent.Turns)
	}
}

func TestHandoffNoMemo(t *testing.T) {
	f := newFixture(t)
	parentID := runCompletedThread(t, f, "親の作業")

	_, diag, err := f.handoffOutput("handoff", parentID, "--no-memo",
		"--provider", "pi", "--model", "m", "--effort", "high", "次の指示")
	if err != nil {
		t.Fatalf("handoff failed: %v %s", err, diag)
	}
	childID := handoffChildID(t, diag)
	child := readThreadJSON(t, f, childID)
	if !strings.Contains(child.Turns[0].Prompt, "理由: --no-memo 指定") {
		t.Fatalf("no-memo reason missing:\n%s", child.Turns[0].Prompt)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.Turns) != 1 {
		t.Fatalf("memo turn must not run: %d turns", len(parent.Turns))
	}
	if trace := f.readTrace(); strings.Count(trace, "app-server\n") != 1 {
		t.Fatalf("memo unexpectedly ran: %s", trace)
	}
}

func TestHandoffParentAgySkipsMemoAndChildAgyRuns(t *testing.T) {
	f := newFixture(t)
	socket, uiCmd, _ := f.ui()
	d := socket.draft("", "agy", "親の作業")
	socket.call("threads.send", d, "", nil)
	socket.thread(d.ID, "idle")
	parentID := d.ID

	// 親 agy: メモ作成ターンは走らない（トレースで acp が増えないこと）。
	_, diag, err := f.handoffOutput("handoff", parentID,
		"--provider", "codex", "--model", "m", "--effort", "high", "次の指示")
	if err != nil {
		t.Fatalf("handoff failed: %v %s", err, diag)
	}
	childID := handoffChildID(t, diag)
	child := readThreadJSON(t, f, childID)
	if !strings.Contains(child.Turns[0].Prompt, "親スレッドが agy のため自動作成不可") {
		t.Fatalf("agy reason missing:\n%s", child.Turns[0].Prompt)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.Turns) != 1 {
		t.Fatalf("agy parent must not gain a memo turn: %d", len(parent.Turns))
	}
	if trace := f.readTrace(); strings.Count(trace, "acp\n") != 1 {
		t.Fatalf("agy was launched during handoff: %s", trace)
	}

	// 子 agy: 他プロバイダと同じく CLI から ACP セッションで実行される。
	agyParent := runCompletedThread(t, f, "codex の作業")
	body, diag, err := f.handoffOutput("handoff", agyParent,
		"--provider", "agy", "--model", "agy-model", "次の指示")
	if err != nil {
		t.Fatalf("handoff to agy failed: %v %s", err, diag)
	}
	agyChildID := handoffChildID(t, diag)
	if !strings.Contains(body, "ACP answer") || !strings.Contains(diag, "thread: "+agyChildID) {
		t.Fatalf("unexpected agy child answer: %q", body)
	}
	agyChild := readThreadJSON(t, f, agyChildID)
	if agyChild.Provider != "agy" || agyChild.Status != "idle" || len(agyChild.Turns) != 1 {
		t.Fatalf("agy child must have run over ACP: %+v", agyChild)
	}
	if agyChild.ProviderSessionID == nil || *agyChild.ProviderSessionID != "test-acp-session" {
		t.Fatalf("agy child session: %+v", agyChild.ProviderSessionID)
	}
	if !strings.Contains(agyChild.Turns[0].Prompt, "引き継ぎ") {
		t.Fatalf("agy child package prompt: %q", agyChild.Turns[0].Prompt)
	}
	if agyChild.HandoffFrom != agyParent {
		t.Fatalf("agy child link: %q", agyChild.HandoffFrom)
	}
	// --json は実行済みスレッドの JSON を返す。
	body, _, err = f.handoffOutput("handoff", agyParent, "--new",
		"--provider", "agy", "--model", "agy-model", "--json", "もう一度")
	if err != nil {
		t.Fatalf("handoff to agy (json) failed: %v", err)
	}
	var secondThread domain.Thread
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &secondThread); err != nil {
		t.Fatalf("--json must return the executed thread: %q", body)
	}
	if secondThread.ID == agyChildID || secondThread.Provider != "agy" || secondThread.Status != "idle" {
		t.Fatalf("--json thread: %+v", secondThread)
	}
	// UI コアを閉じる（agy 親のセッションは停止される）。
	_ = socket.conn.Close()
	if err := waitForExit(t, uiCmd); err != nil {
		t.Fatalf("closing UI: %v", err)
	}
	// agy 親の UI セッション 1 回 + CLI 子 2 回。
	if trace := f.readTrace(); strings.Count(trace, "acp\n") != 3 {
		t.Fatalf("unexpected ACP launch count: %s", trace)
	}
}

func TestHandoffRejections(t *testing.T) {
	f := newFixture(t)
	parentID := runCompletedThread(t, f, "親の作業")

	cases := []struct {
		name    string
		args    []string
		message string
	}{
		{"same provider", []string{"handoff", parentID, "--provider", "codex", "--model", "m", "--effort", "high", "指示"}, "run --thread"},
		{"missing model", []string{"handoff", parentID, "--provider", "pi", "--effort", "high", "指示"}, "--model"},
		{"missing effort", []string{"handoff", parentID, "--provider", "pi", "--model", "m", "指示"}, "--effort"},
		{"turns zero", []string{"handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "high", "--turns", "0", "指示"}, "--turns"},
		{"turns too many", []string{"handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "high", "--turns", "51", "指示"}, "--turns"},
		{"turns not numeric", []string{"handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "high", "--turns", "abc", "指示"}, "--turns"},
		{"empty instruction", []string{"handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "high", " "}, "次の指示"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			_, diag, err := f.handoffOutput(item.args...)
			if err == nil {
				t.Fatalf("accepted: %v", item.args)
			}
			if !strings.Contains(diag, item.message) {
				t.Fatalf("message %q missing: %s", item.message, diag)
			}
		})
	}

	// 未実行のスレッドは拒否。
	link := strings.TrimSpace(string(f.call("draft", "--provider", "codex", "未実行")))
	unexecuted := strings.TrimPrefix(link, "shiori://thread/")
	if _, diag, err := f.handoffOutput("handoff", unexecuted, "--provider", "pi", "--model", "m", "--effort", "high", "指示"); err == nil ||
		!strings.Contains(diag, "実行済みのスレッドを指定してください") {
		t.Fatalf("unexecuted parent accepted: %v %s", err, diag)
	}

	// 未送信の下書きを持つ親は拒否。
	f.call("draft", "--thread", parentID, "未送信の下書き")
	if _, diag, err := f.handoffOutput("handoff", parentID, "--provider", "pi", "--model", "m", "--effort", "high", "指示"); err == nil ||
		!strings.Contains(diag, "未送信の下書きがあります") {
		t.Fatalf("parent with an unsent draft accepted: %v %s", err, diag)
	}

	// 実行中の親は拒否（run 記録を作らず履歴だけ running にする）。
	running := runCompletedThread(t, f, "もう一つの親")
	f.call("draft", "--thread", running, "次の下書き")
	store, err := state.Open(filepath.Join(f.root, "state"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(tx *state.Tx) error {
		generation, err := tx.DraftGeneration(running)
		if err != nil {
			return err
		}
		owner, err := runner.Identify(os.Getpid())
		if err != nil {
			return err
		}
		_, err = tx.StartCLI(running, generation, owner, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, diag, err := f.handoffOutput("handoff", running, "--provider", "pi", "--model", "m", "--effort", "high", "指示"); err == nil ||
		!strings.Contains(diag, "親スレッドが実行中です") {
		t.Fatalf("running parent accepted: %v %s", err, diag)
	}
}

func TestHandoffIdempotentNewCancelAndArgumentMismatch(t *testing.T) {
	f := newFixture(t)
	parentID := runCompletedThread(t, f, "親の作業")
	args := []string{"handoff", parentID, "--no-memo",
		"--provider", "pi", "--model", "m", "--effort", "high", "指示A"}

	_, firstDiag, err := f.handoffOutput(args...)
	if err != nil {
		t.Fatalf("first handoff failed: %v %s", err, firstDiag)
	}
	firstChild := handoffChildID(t, firstDiag)

	// 再実行は already（終了 0・子は増えない）。
	body, diag, err := f.handoffOutput(args...)
	if err != nil {
		t.Fatalf("re-run failed: %v %s", err, diag)
	}
	if body != "" || !strings.Contains(diag, "既にハンドオフ済みです: "+firstChild) {
		t.Fatalf("unexpected already result: %q %s", body, diag)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.HandoffTo) != 1 {
		t.Fatalf("children duplicated: %+v", parent.HandoffTo)
	}
	if trace := f.readTrace(); strings.Count(trace, "--mode\n") != 1 {
		t.Fatalf("child re-ran on already: %s", trace)
	}

	// 完了済みなら引数が違っても already（進行中でなければ衝突しない）。
	changed := append(append([]string{}, args[:len(args)-1]...), "指示B")
	if _, diag, err := f.handoffOutput(changed...); err != nil ||
		!strings.Contains(diag, "既にハンドオフ済みです") {
		t.Fatalf("changed arguments after completion: %v %s", err, diag)
	}

	// 進行中が無い状態での --cancel はエラー。
	if _, diag, err := f.handoffOutput("handoff", parentID, "--cancel"); err == nil ||
		!strings.Contains(diag, "破棄できる進行中のハンドオフはありません") {
		t.Fatalf("cancel without a record succeeded: %v %s", err, diag)
	}

	// --new で 2 つ目の子を作る。
	renewed := append(append([]string{}, args[:len(args)-1]...), "--new", "指示B")
	if _, diag, err := f.handoffOutput(renewed...); err != nil {
		t.Fatalf("--new failed: %v %s", err, diag)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.HandoffTo) != 2 || parent.HandoffTo[0] != firstChild {
		t.Fatalf("--new did not append: %+v", parent.HandoffTo)
	}

	// 進行中（クラッシュ跡）のレコードを手動で置き、再実行の仲裁と --cancel を検証する。
	handoffs := filepath.Join(f.root, "state", "local", "handoffs")
	record := map[string]any{"version": 1, "records": []any{map[string]any{
		"status": "memo_pending", "provider": "pi", "model": "other-model", "effort": "high",
		"turns": 5, "prompt": "記録済みの指示", "childThreadId": "pending-child-fixture",
		"at": "2026-01-01T00:00:00.000Z",
	}}}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(handoffs, parentID+".json"), append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if _, diag, err := f.handoffOutput(args...); err == nil || !strings.Contains(diag, "引数が前回のハンドオフと異なります") {
		t.Fatalf("mismatched restart accepted: %v %s", err, diag)
	}
	if _, diag, err := f.handoffOutput("handoff", parentID, "--cancel"); err != nil ||
		!strings.Contains(diag, "ハンドオフを破棄しました") {
		t.Fatalf("cancel failed: %v %s", err, diag)
	}
	// 破棄後は最初からやり直せる（手動レコードで履歴を置き換えたため子は 1 件に戻る）。
	if _, diag, err := f.handoffOutput(args...); err != nil {
		t.Fatalf("handoff after cancel failed: %v %s", err, diag)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.HandoffTo) != 1 || parent.HandoffTo[0] == firstChild {
		t.Fatalf("unexpected children after restart: %+v", parent.HandoffTo)
	}
}

type handoffReply struct {
	ID              string `json:"id"`
	MemoTurnID      string `json:"memoTurnId"`
	MemoFailed      bool   `json:"memoFailed"`
	DraftGeneration uint64 `json:"draftGeneration"`
}

func handoffSocketParams(parentID string) map[string]any {
	return map[string]any{"id": parentID, "provider": "pi", "model": "m", "effort": "high",
		"fast": false, "noMemo": false, "turns": 5, "newChild": false, "prompt": "次の指示"}
}

func TestHandoffSocketSyncCancelStopAndConcurrency(t *testing.T) {
	f := newFixture(t)
	parentID := runCompletedThread(t, f, "親の作業")
	otherParent := runCompletedThread(t, f, "もう一つの親")

	socket, uiCmd, _ := f.ui()

	// 同期ハンドラ: メモ完了まで応答が返り、子は下書き（GUI は codex/pi 子も自動起動しない）。
	id := socket.send("threads.handoff", handoffSocketParams(parentID), 1)
	reply := socket.receive()
	if reply.ID != id || reply.Error != nil {
		t.Fatalf("threads.handoff failed: %+v", reply.Error)
	}
	var result handoffReply
	if err := json.Unmarshal(reply.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.MemoTurnID == "" || result.DraftGeneration == 0 {
		t.Fatalf("unexpected response: %+v", result)
	}
	child := socket.thread(result.ID, "draft")
	if child.Provider != "pi" || child.HandoffFrom != parentID {
		t.Fatalf("unexpected child: %+v", child)
	}
	if child.Draft == nil || !strings.Contains(child.Draft.Prompt, "## 1. 引き継ぎメモ") {
		t.Fatalf("child draft misses the package: %+v", child.Draft)
	}
	if parent := readThreadJSON(t, f, parentID); len(parent.Turns) != 2 || parent.Turns[1].ID != result.MemoTurnID {
		t.Fatalf("memo turn not persisted: %+v", parent.Turns)
	}
	// 起動は親 2 件（事前実行）+ メモ 1 回だけ。子（pi）は自動起動しない。
	if trace := f.readTrace(); strings.Count(trace, "app-server\n") != 3 || strings.Contains(trace, "--mode") {
		t.Fatalf("unexpected launches (child must stay a draft): %s", trace)
	}

	// already は conflict で返る。
	socket.call("threads.handoff", handoffSocketParams(parentID), "conflict", nil)

	// 破棄: 進行中が無ければ invalid_params。
	socket.call("threads.handoff", map[string]any{"id": parentID, "cancel": true}, "invalid_params", nil)

	// 進行中（クラッシュ跡）レコードの破棄。
	handoffs := filepath.Join(f.root, "state", "local", "handoffs")
	record := map[string]any{"version": 1, "records": []any{map[string]any{
		"status": "memo_pending", "provider": "pi", "model": "m", "effort": "high",
		"turns": 5, "prompt": "次の指示", "childThreadId": "pending-socket-fixture",
		"at": "2026-01-01T00:00:00.000Z",
	}}}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(handoffs, otherParent+".json"), append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	var cancelled handoffReply
	socket.call("threads.handoff", map[string]any{"id": otherParent, "cancel": true}, "", &cancelled)
	if cancelled.ID != otherParent {
		t.Fatalf("unexpected cancel response: %+v", cancelled)
	}

	_ = socket.conn.Close()
	if err := waitForExit(t, uiCmd); err != nil {
		t.Fatalf("closing UI: %v", err)
	}

	// メモ実行中の中断と並行実行: fake プロバイダをブロックしてメモを実行中に保つ。
	os.Setenv("SHIORI_TEST_BLOCK_PROVIDER", "1")
	defer os.Unsetenv("SHIORI_TEST_BLOCK_PROVIDER")
	socket, uiCmd, _ = f.ui()
	blocked := socket.send("threads.handoff", handoffSocketParams(otherParent), 1)
	socket.thread(otherParent, "running")

	// 同時実行の後着（CLI）は案内メッセージで拒否される。
	if _, diag, err := f.handoffOutput("handoff", otherParent,
		"--provider", "pi", "--model", "m", "--effort", "high", "次の指示"); err == nil ||
		!strings.Contains(diag, "メモ作成ターンが実行中です") {
		t.Fatalf("concurrent handoff accepted: %v %s", err, diag)
	}

	// threads.stop でメモを止めるとハンドオフは conflict で返る。
	socket.call("threads.stop", map[string]string{"id": otherParent}, "", nil)
	reply = socket.receive()
	if reply.ID != blocked || reply.Error == nil || reply.Error.Code != "conflict" ||
		!strings.Contains(reply.Error.Message, "引き継ぎメモが中断されました") {
		t.Fatalf("unexpected stop reply: %+v", reply.Error)
	}
	socket.thread(otherParent, "stopped")

	// 再実行すればメモなしパッケージで子が作れる。
	var recovered handoffReply
	socket.call("threads.handoff", handoffSocketParams(otherParent), "", &recovered)
	if !recovered.MemoFailed || recovered.ID == "" {
		t.Fatalf("unexpected recovery response: %+v", recovered)
	}
	second := socket.thread(recovered.ID, "draft")
	if second.Draft == nil || !strings.Contains(second.Draft.Prompt, "メモ作成ターンが stopped で終了") {
		t.Fatalf("fallback package missing:\n%s", second.Draft.Prompt)
	}

	_ = socket.conn.Close()
	if err := waitForExit(t, uiCmd); err != nil {
		t.Fatalf("closing UI: %v", err)
	}
}
