package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

// ハンドオフ（別のプロバイダで続ける）のパッケージ組み立て・記録ファイル・git snapshot。
// いずれも純関数に近い形にして単体テスト対象とする。実行シーケンスは RunHandoff / UI.Handoff。

const (
	handoffMaxPackageBytes  = 128 << 10 // パッケージ合計（バイト）
	handoffMemoLimit        = 64000     // メモ（字）
	handoffPromptLimit      = 8000      // 各ターンの指示（字）
	handoffAnswerLimit      = 32000     // 各ターンの回答（字）
	handoffKeepEnds         = 500       // 冒頭・末尾の必ず保持する字数
	handoffGitLimit         = 16000     // git 出力（字）
	handoffInstructionLimit = 8000      // ユーザーの次の指示（字）
	handoffOmitMark         = "…（中間を省略）"
	handoffMemoTrimMark     = "…（メモ長すぎのため切り詰めました）"
	handoffGitTrimMark      = "…（切り詰めました）"
	handoffToolTrimMark     = "…（切り詰め）"
	handoffTranscriptMax    = 4 << 20 // 記録ファイル
	handoffToolFieldLimit   = 16000   // tool イベントの input/output（字）
	handoffGitCaptureLimit  = 64 << 10
)

// 字数上限は読みやすさのため、バイト上限は 128 KiB の合計保証のため。
// CJK では字数上限だけでは合計を超えるため、両方で切り詰める。
type handoffLimits struct {
	section2    int // セクション 2 全体（バイト）
	memoBytes   int
	promptBytes int
	answerBytes int
	gitBytes    int
	instrBytes  int
}

var handoffBaseLimits = handoffLimits{
	section2: 96 << 10, memoBytes: 20 << 10,
	promptBytes: 24 << 10, answerBytes: 64 << 10,
	gitBytes: 8 << 10, instrBytes: 8 << 10,
}

// MemoPrompt は決定的なメモ依頼文（再開判定に使うため子 provider 名だけが可変）。
func MemoPrompt(childProvider string) string {
	return "これはハンドオフの準備です。このスレッドでの作業を、次の担当者が別の AI エージェント\n" +
		"（プロバイダ: " + childProvider + "）で継続できる形で引き継ぎます。以下の構成で「引き継ぎメモ」を\n" +
		"このターンの回答として出力してください。ほかの作業はしないでください。\n\n" +
		"1. 目的: このスレッドで何を達成しようとしているか\n" +
		"2. 決めたこと: 方針・設計・命名など、合意済みの判断とその理由\n" +
		"3. やったこと: 実装・修正・コミットの内容（ファイル名やコミットハッシュがあれば添える）\n" +
		"4. 残っている作業: 未実装・未検証・既知の問題\n" +
		"5. 注意点: 次の担当者が踏みそうな落とし穴、実行すべきでない操作、環境の前提\n\n" +
		"出力はこのメモだけで完結させてください。"
}

// メモなしのときパッケージに入れる理由文。
const (
	HandoffMemoReasonNoMemo    = "引き継ぎメモは作成できませんでした（理由: --no-memo 指定）。下記の直近ターンと会話記録から状況を把握してください。"
	HandoffMemoReasonParentAgy = "引き継ぎメモは作成できませんでした（理由: 親スレッドが agy のため自動作成不可）。下記の直近ターンと会話記録から状況を把握してください。"
	HandoffMemoReasonEmpty     = "引き継ぎメモは作成できませんでした（理由: メモ作成ターンが完了しましたが回答が空でした）。下記の直近ターンと会話記録から状況を把握してください。"
)

// HandoffMemoReasonTurn はメモ作成ターンが error/stopped で終わったときの理由文。
// message は error イベントの要約（2,000 字丸め）。
func HandoffMemoReasonTurn(status, message string) string {
	if status != "error" && status != "stopped" {
		status = "error"
	}
	if message == "" {
		return fmt.Sprintf("引き継ぎメモは作成できませんでした（理由: メモ作成ターンが %s で終了しました）。下記の直近ターンと会話記録から状況を把握してください。", status)
	}
	return fmt.Sprintf("引き継ぎメモは作成できませんでした（理由: メモ作成ターンが %s で終了: %s）。下記の直近ターンと会話記録から状況を把握してください。", status, message)
}

// HandoffMemo はメモ本文（Text が空なら Reason を理由文として使う）。
type HandoffMemo struct {
	Text   string
	Reason string
}

// GitSnapshot は親 cwd の git 状態。Note が "" なら取得成功、
// "norepo" は git リポジトリでない、ほかは 1 行のエラー。
type GitSnapshot struct {
	Note     string
	Status   string
	DiffStat string
}

// FetchGitSnapshot は git status --porcelain と git diff --stat を取る。
// git diff（全文）は秘密情報を含み得るため実行しない。ロック外で呼ぶこと。
func FetchGitSnapshot(ctx context.Context, cwd string) GitSnapshot {
	status, statusErr := runGit(ctx, cwd, "status", "--porcelain")
	if statusErr != nil {
		var gitErr gitError
		if errors.As(statusErr, &gitErr) && strings.Contains(gitErr.stderr, "not a git repository") {
			return GitSnapshot{Note: "norepo"}
		}
		return GitSnapshot{Note: oneLineError(statusErr)}
	}
	diff, diffErr := runGit(ctx, cwd, "diff", "--stat")
	if diffErr != nil {
		return GitSnapshot{Note: oneLineError(diffErr)}
	}
	return GitSnapshot{Status: status, DiffStat: diff}
}

type gitError struct {
	err    error
	stderr string
}

func (e gitError) Error() string { return e.err.Error() }

func oneLineError(err error) string {
	var gitErr gitError
	if errors.As(err, &gitErr) && strings.TrimSpace(gitErr.stderr) != "" {
		return firstLine(gitErr.stderr)
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "git コマンドがありません"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "git コマンドがタイムアウトしました"
	}
	return firstLine(err.Error())
}

func firstLine(text string) string {
	line := strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
	runes := []rune(line)
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes)
}

func runGit(ctx context.Context, cwd string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", append([]string{"-C", cwd}, args...)...)
	cmd.Env = providerEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Run(); err != nil {
		return "", gitError{err: err, stderr: stderr.String()}
	}
	return capString(out.String(), handoffGitCaptureLimit), nil
}

type HandoffPackageInput struct {
	Parent         domain.Thread
	ChildProvider  string
	Memo           HandoffMemo
	Turns          []domain.Turn // メモ作成ターンより前のターン（時系列のまま）
	TurnsLimit     int           // 1〜50
	Git            GitSnapshot
	TranscriptPath string
	Instruction    string
}

// BuildHandoffPackage は子の最初のプロンプト（引き継ぎパッケージ）を組み立てる。
// 合計が 128 KiB を超えるときは古いターンから丸ごと削り、それでも超えるときは
// 各リミットを半分にして組み立て直す（実運用でまず起きない経路）。
func BuildHandoffPackage(input HandoffPackageInput) string {
	limits := handoffBaseLimits
	for {
		pkg := buildHandoffPackage(input, limits)
		if len(pkg) <= handoffMaxPackageBytes || limits.section2 <= 512 {
			return pkg
		}
		limits = handoffLimits{limits.section2 / 2, limits.memoBytes / 2, limits.promptBytes / 2,
			limits.answerBytes / 2, limits.gitBytes / 2, limits.instrBytes / 2}
	}
}

func buildHandoffPackage(input HandoffPackageInput, limits handoffLimits) string {
	limit := input.TurnsLimit
	if limit < 1 {
		limit = 1
	}
	if limit > len(input.Turns) {
		limit = len(input.Turns)
	}
	for count := limit; ; count-- {
		body, omitted := renderHandoffTurns(input.Turns, count, limits)
		pkg := assembleHandoffPackage(input, body, omitted, limits)
		if len(pkg) <= handoffMaxPackageBytes || count == 0 {
			return pkg
		}
	}
}

func assembleHandoffPackage(input HandoffPackageInput, turnsBody string, omitted int, limits handoffLimits) string {
	var b strings.Builder
	title := input.Parent.Title
	if title == "" {
		title = "無題の下書き"
	}
	fmt.Fprintf(&b, "あなたはスレッド「%s」（ID: %s、プロバイダ: %s）で進めていた作業を、\n", title, input.Parent.ID, input.Parent.Provider)
	fmt.Fprintf(&b, "このスレッド（プロバイダ: %s）で引き継ぎ、続きを行います。\n", input.ChildProvider)
	b.WriteString("以下の引き継ぎ資料を読んでから、最後の「今後の指示」に従ってください。\n\n")

	b.WriteString("## 1. 引き継ぎメモ（旧プロバイダが作成）\n")
	if input.Memo.Text != "" {
		b.WriteString(trimHeadCap(input.Memo.Text, handoffMemoLimit, limits.memoBytes, handoffMemoTrimMark))
		b.WriteString("\n")
	} else {
		reason := input.Memo.Reason
		if reason == "" {
			reason = HandoffMemoReasonNoMemo
		}
		b.WriteString(reason + "\n")
	}

	b.WriteString("\n## 2. 直近のやり取り（そのまま・要約なし・古い順）\n")
	b.WriteString(turnsBody)
	if omitted > 0 {
		fmt.Fprintf(&b, "\n（ほか %d ターンは会話記録ファイルを参照してください）\n", omitted)
	}

	b.WriteString("\n## 3. 全文の会話記録\n")
	b.WriteString("親スレッドの全ターン（指示・回答・ツール呼び出し・思考を含む）を次のファイルに保存してあります:\n")
	b.WriteString("  " + input.TranscriptPath + "\n")
	b.WriteString("必要に応じて読んでください。このファイルはツール呼び出しの出力全文を含みます。このファイルが読めない環境でも「2. 直近のやり取り」だけで作業を再開できる情報量としてあります。\n")

	b.WriteString("\n## 4. 作業ディレクトリの状態\n")
	fmt.Fprintf(&b, "cwd: %s\n\n", input.Parent.Cwd)
	switch {
	case input.Git.Note == "norepo":
		b.WriteString("cwd は git リポジトリではありません。\n")
	case input.Git.Note != "":
		fmt.Fprintf(&b, "git の状態を取得できませんでした（%s）。\n", input.Git.Note)
	default:
		b.WriteString("$ git status --porcelain\n")
		b.WriteString(trimHeadCap(input.Git.Status, handoffGitLimit, limits.gitBytes, handoffGitTrimMark) + "\n\n")
		b.WriteString("$ git diff --stat\n")
		b.WriteString(trimHeadCap(input.Git.DiffStat, handoffGitLimit, limits.gitBytes, handoffGitTrimMark) + "\n")
	}

	b.WriteString("\n## 5. 今後の指示\n")
	b.WriteString(trimHeadCap(input.Instruction, handoffInstructionLimit, limits.instrBytes, handoffGitTrimMark) + "\n")
	return b.String()
}

// renderHandoffTurns は最新 count 件のターンを古い順に並べる。戻り値の omitted は
// セクション上限で丸ごと落とした件数。
func renderHandoffTurns(turns []domain.Turn, count int, limits handoffLimits) (string, int) {
	omitted := len(turns) - count
	selected := turns[len(turns)-count:]
	for {
		body := renderTurnsBody(selected, limits)
		if len(body) <= limits.section2 || len(selected) == 0 {
			return body, omitted
		}
		selected = selected[1:]
		omitted++
	}
}

func renderTurnsBody(turns []domain.Turn, limits handoffLimits) string {
	var b strings.Builder
	for index, turn := range turns {
		fmt.Fprintf(&b, "### Turn %d/%d（%s）\n", index+1, len(turns), turn.Status)
		b.WriteString("指示:\n")
		b.WriteString(trimMiddle(handoffPromptText(turn), handoffPromptLimit, handoffKeepEnds, limits.promptBytes, handoffOmitMark) + "\n")
		b.WriteString("回答:\n")
		b.WriteString(trimMiddle(handoffTurnText(turn), handoffAnswerLimit, handoffKeepEnds, limits.answerBytes, handoffOmitMark) + "\n\n")
	}
	return b.String()
}

func handoffPromptText(turn domain.Turn) string {
	parts := []string{}
	if strings.TrimSpace(turn.Prompt) != "" {
		parts = append(parts, turn.Prompt)
	}
	images := 0
	for _, attachment := range turn.Attachments {
		if attachment.Text != "" {
			parts = append(parts, attachment.Text)
		}
		if len(attachment.Image) > 0 {
			images++
		}
	}
	if images > 0 {
		parts = append(parts, fmt.Sprintf("[画像添付 %d 枚]", images))
	}
	return strings.Join(parts, "\n\n")
}

func handoffTurnText(turn domain.Turn) string {
	var b strings.Builder
	for _, event := range turn.Events {
		if event["type"] == "text" {
			if text, ok := event["text"].(string); ok {
				b.WriteString(text)
			}
		}
	}
	return b.String()
}

// trimMiddle は rune 上限とバイト上限の両方を満たすよう
// 「冒頭 head 字 + マーク + 末尾側」を保持し中間を省く。
func trimMiddle(text string, runeLimit, head, byteLimit int, mark string) string {
	runes := []rune(text)
	if len(runes) <= runeLimit && len(text) <= byteLimit {
		return text
	}
	limit := runeLimit
	if len(text) > byteLimit {
		// バイト超過時は rune 上限をバイト予算に合わせて縮める。
		limit = runeLimit * byteLimit / len(text)
		if floor := head*2 + len([]rune(mark)); limit < floor {
			limit = floor
		}
		if limit > len(runes) {
			limit = len(runes)
		}
	}
	if len(runes) <= limit {
		return text
	}
	tail := limit - head - len([]rune(mark))
	if tail < 0 {
		tail = 0
	}
	return string(runes[:head]) + mark + string(runes[len(runes)-tail:])
}

// trimHead は rune 上限を超えるとき末尾をマークに置き換える。
func trimHead(text string, limit int, mark string) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	keep := limit - len([]rune(mark))
	if keep < 0 {
		keep = 0
	}
	return string(runes[:keep]) + mark
}

// trimHeadCap は rune 上限とバイト上限の両方を満たすよう末尾をマークに置き換える。
func trimHeadCap(text string, runeLimit, byteLimit int, mark string) string {
	text = trimHead(text, runeLimit, mark)
	if len(text) <= byteLimit {
		return text
	}
	keep := byteLimit - len(mark)
	cut := 0
	for cut < len(text) && cut < keep {
		_, size := utf8.DecodeRuneInString(text[cut:])
		if cut+size > keep {
			break
		}
		cut += size
	}
	return text[:cut] + mark
}

func capString(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit]
}

// 記録ファイル（全文の会話記録）。親セッションが既に保持している範囲のみを含める。

type handoffTranscript struct {
	Version   int                     `json:"version"`
	ParentID  string                  `json:"parentId"`
	ChildID   string                  `json:"childId"`
	CreatedAt string                  `json:"createdAt"`
	Cwd       string                  `json:"cwd"`
	Provider  string                  `json:"provider"`
	Turns     []handoffTranscriptTurn `json:"turns"`
}

type handoffTranscriptTurn struct {
	TurnID string         `json:"turnId"`
	Status string         `json:"status"`
	Prompt string         `json:"prompt"`
	Events []domain.Event `json:"events"`
}

// WriteHandoffTranscript は全ターンの正規化イベントを記録ファイルに書き出し、
// 実際に使ったパスを返す（同秒衝突時は -2 連番）。ロック外で呼ぶこと。
func WriteHandoffTranscript(root, childID string, parent domain.Thread, now time.Time) (string, error) {
	transcript := handoffTranscript{
		Version: 1, ParentID: parent.ID, ChildID: childID,
		CreatedAt: now.UTC().Format(time.RFC3339), Cwd: parent.Cwd, Provider: parent.Provider,
		Turns: make([]handoffTranscriptTurn, 0, len(parent.Turns)),
	}
	for _, turn := range parent.Turns {
		transcript.Turns = append(transcript.Turns, handoffTranscriptTurn{
			TurnID: turn.ID, Status: turn.Status,
			Prompt: handoffPromptText(turn), Events: trimTranscriptEvents(turn.Events),
		})
	}
	data, err := marshalTranscript(transcript)
	if err != nil {
		return "", err
	}
	if len(data) > handoffTranscriptMax {
		// それでも超えるなら古いターンから tool/raw イベントを省く（text と prompt は保持）。
		for i := range transcript.Turns {
			transcript.Turns[i].Events = stripHeavyEvents(transcript.Turns[i].Events)
			data, err = marshalTranscript(transcript)
			if err != nil {
				return "", err
			}
			if len(data) <= handoffTranscriptMax {
				break
			}
		}
		if len(data) > handoffTranscriptMax {
			return "", errors.New("会話記録が大きすぎるためハンドオフできません")
		}
	}
	path := uniqueTranscriptPath(state.HandoffTranscriptPath(root, parent.ID, now))
	if err := writeTranscriptFile(path, data); err != nil {
		return "", err
	}
	return path, nil
}

func marshalTranscript(transcript handoffTranscript) ([]byte, error) {
	data, err := json.Marshal(transcript)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// trimTranscriptEvents は tool イベントの input/output を各 16,000 字で切り詰める。
func trimTranscriptEvents(events []domain.Event) []domain.Event {
	result := make([]domain.Event, len(events))
	copy(result, events)
	for i, entry := range result {
		if entry["type"] != "tool" {
			continue
		}
		value := make(domain.Event, len(entry))
		for key, field := range entry {
			value[key] = field
		}
		for _, key := range []string{"input", "output"} {
			if field, ok := value[key]; ok && field != nil {
				value[key] = trimToolField(field)
			}
		}
		result[i] = value
	}
	return result
}

func trimToolField(field any) any {
	text := ""
	switch value := field.(type) {
	case string:
		text = value
	case nil:
		return nil
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return field
		}
		text = string(data)
	}
	if len([]rune(text)) <= handoffToolFieldLimit {
		return field
	}
	return trimHead(text, handoffToolFieldLimit, handoffToolTrimMark)
}

func stripHeavyEvents(events []domain.Event) []domain.Event {
	result := make([]domain.Event, 0, len(events))
	for _, entry := range events {
		switch entry["type"] {
		case "tool", "raw":
			continue
		}
		result = append(result, entry)
	}
	return result
}

func uniqueTranscriptPath(path string) string {
	if _, err := os.Lstat(path); err != nil {
		return path
	}
	base := strings.TrimSuffix(path, ".json")
	for i := 2; ; i++ {
		candidate := base + "-" + strconv.Itoa(i) + ".json"
		if _, err := os.Lstat(candidate); err != nil {
			return candidate
		}
	}
}

func writeTranscriptFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".shiori-tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

// ---- 実行シーケンス（CLI / UI で共用） ----

// HandoffResult はハンドオフの確定結果。
type HandoffResult struct {
	Child      domain.Thread
	MemoTurnID string
	// MemoFailed は「メモ作成ターンを試みたが失敗した」だけを意味する。
	// --no-memo 指定や親 agy での自動作成省略は失敗に数えない。
	MemoFailed bool
	MemoReason string // MemoFailed のときパッケージに入れた理由文
}

// BeginHandoff は検証と進行レコードの確保だけを行う（メモ実行は呼び出し側）。
func BeginHandoff(store *state.Store, id string, params state.HandoffParams) (state.HandoffPlan, error) {
	var plan state.HandoffPlan
	err := store.Update(func(tx *state.Tx) error {
		var err error
		plan, err = tx.HandoffBegin(id, params, MemoPrompt(params.Provider), time.Now())
		return err
	})
	return plan, err
}

// StartHandoffMemoCLI は CLI 向けにメモ作成ターンを開始（StartCLI）し、
// MemoTurnID を同一トランザクションで記録する。
func StartHandoffMemoCLI(store *state.Store, id string, generation uint64) (state.Started, error) {
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		return state.Started{}, fmt.Errorf("実行元の起動時刻を取得できません: %w", err)
	}
	var started state.Started
	err = store.Update(func(tx *state.Tx) error {
		var err error
		started, err = tx.StartCLI(id, generation, owner, time.Now())
		if err != nil {
			return err
		}
		return tx.HandoffMemoStarted(id, started.Run.TurnID)
	})
	return started, err
}

// CompleteHandoff はメモ実行後の残りを行う: メモ成否の読み取り → git snapshot →
// 記録ファイル → パッケージ → 子作成。メモが不要だった経路では memoTurnID に "" を渡す。
func CompleteHandoff(ctx context.Context, store *state.Store, id string, params state.HandoffParams, plan state.HandoffPlan, memoTurnID string) (HandoffResult, error) {
	var parent domain.Thread
	if err := store.Read(func(tx *state.Tx) error {
		var err error
		parent, err = tx.Get(id, nil)
		return err
	}); err != nil {
		return HandoffResult{}, err
	}
	memo, turns := handoffMemoAndTurns(parent, params, memoTurnID)
	if turns == nil {
		return HandoffResult{}, fmt.Errorf("メモ作成ターンが見つかりません: %w", domain.ErrConflict)
	}
	git := FetchGitSnapshot(ctx, parent.Cwd)
	now := time.Now()
	transcriptPath, err := WriteHandoffTranscript(store.Root(), plan.ChildID, parent, now)
	if err != nil {
		return HandoffResult{}, err
	}
	pkg := BuildHandoffPackage(HandoffPackageInput{
		Parent: parent, ChildProvider: params.Provider, Memo: memo, Turns: turns,
		TurnsLimit: params.Turns, Git: git, TranscriptPath: transcriptPath, Instruction: params.Prompt,
	})
	var child domain.Thread
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		child, err = tx.HandoffCreateChild(id, transcriptPath, pkg, time.Now())
		return err
	}); err != nil {
		return HandoffResult{}, err
	}
	return HandoffResult{Child: child, MemoTurnID: memoTurnID,
		MemoFailed: memoTurnID != "" && memo.Text == "", MemoReason: memo.Reason}, nil
}

// handoffMemoAndTurns はメモの成否とパッケージに含めるターン（メモより前）を決める。
// メモ作成ターンが見つからないときは turns が nil。
func handoffMemoAndTurns(parent domain.Thread, params state.HandoffParams, memoTurnID string) (HandoffMemo, []domain.Turn) {
	if memoTurnID == "" {
		if params.NoMemo {
			return HandoffMemo{Reason: HandoffMemoReasonNoMemo}, parent.Turns
		}
		return HandoffMemo{Reason: HandoffMemoReasonParentAgy}, parent.Turns
	}
	for index, turn := range parent.Turns {
		if turn.ID != memoTurnID {
			continue
		}
		text := strings.TrimSpace(handoffTurnText(turn))
		switch {
		case turn.Status == "completed" && text != "":
			return HandoffMemo{Text: handoffTurnText(turn)}, parent.Turns[:index]
		case turn.Status == "completed":
			return HandoffMemo{Reason: HandoffMemoReasonEmpty}, parent.Turns[:index]
		default:
			return HandoffMemo{Reason: HandoffMemoReasonTurn(turn.Status, memoErrorMessage(turn))}, parent.Turns[:index]
		}
	}
	return HandoffMemo{}, nil
}

func memoErrorMessage(turn domain.Turn) string {
	messages := []string{}
	for _, event := range turn.Events {
		if event["type"] == "error" {
			if message, ok := event["message"].(string); ok {
				messages = append(messages, message)
			}
		}
	}
	runes := []rune(strings.Join(messages, "\n"))
	if len(runes) > 2000 {
		runes = runes[:2000]
	}
	return string(runes)
}

// ---- UI（継承 FD の UI 専用接続）からのハンドオフ ----

// UIHandoffParams は threads.handoff の要求。
type UIHandoffParams struct {
	ID       string
	Provider string
	Model    string
	Effort   string
	Fast     bool
	NoMemo   bool
	Turns    int
	NewChild bool
	Cancel   bool
	Prompt   string
}

// UIHandoffResult は threads.handoff の応答。
type UIHandoffResult struct {
	ID              string `json:"id"`
	MemoTurnID      string `json:"memoTurnId,omitempty"`
	MemoFailed      bool   `json:"memoFailed,omitempty"`
	DraftGeneration uint64 `json:"draftGeneration,omitempty"`
}

// Handoff は UI からのハンドオフを同期で行う。メモ作成ターンは codex/pi に限り
// このメソッドが自動実行する。子は下書きで返し、GUI が threads.send で自動送信する
// （子の開始は threads.send だけ）。
func (u *UI) Handoff(ctx context.Context, p UIHandoffParams) (UIHandoffResult, error) {
	if p.Cancel {
		var active state.HandoffRecord
		var found bool
		err := u.store.Update(func(tx *state.Tx) error {
			var err error
			active, found, err = tx.HandoffActiveRecord(p.ID)
			if err != nil || !found {
				return err
			}
			return tx.HandoffCancel(p.ID, MemoPrompt(active.Provider), time.Now())
		})
		if err != nil {
			return UIHandoffResult{}, err
		}
		if !found {
			return UIHandoffResult{}, domain.Invalid("破棄できる進行中のハンドオフはありません")
		}
		return UIHandoffResult{ID: p.ID}, nil
	}
	if err := u.Lookup.checkQuota(p.Provider, &p.Model, time.Now()); err != nil {
		return UIHandoffResult{}, err
	}
	params := state.HandoffParams{Provider: p.Provider, Model: p.Model, Effort: p.Effort,
		Fast: p.Fast, NoMemo: p.NoMemo, Turns: p.Turns, New: p.NewChild, Prompt: p.Prompt}
	plan, err := BeginHandoff(u.store, p.ID, params)
	if err != nil {
		return UIHandoffResult{}, err
	}
	if plan.Kind == state.HandoffPlanAlready {
		return UIHandoffResult{}, fmt.Errorf("既にハンドオフ済みです: %s（やり直すには --new）: %w", plan.ChildID, domain.ErrConflict)
	}
	memoTurnID := plan.MemoTurnID
	if plan.Kind == state.HandoffPlanMemo {
		job, err := u.startHandoffMemo(p.ID, plan)
		if err != nil {
			return UIHandoffResult{}, err
		}
		memoTurnID = job.started.Run.TurnID
		select {
		case <-job.done:
		case <-ctx.Done():
			// 要求が切断されてもコミット済みのターンは UI の回収経路に任せる。
			return UIHandoffResult{}, ctx.Err()
		}
		// 中断（threads.stop）で止まったときはフォールバックせずエラーで返す。
		var parent domain.Thread
		if err := u.store.Read(func(tx *state.Tx) error {
			var err error
			parent, err = tx.Get(p.ID, nil)
			return err
		}); err != nil {
			return UIHandoffResult{}, err
		}
		for _, turn := range parent.Turns {
			if turn.ID != memoTurnID {
				continue
			}
			if turn.Status == "stopped" {
				return UIHandoffResult{}, fmt.Errorf("引き継ぎメモが中断されました。再実行するとメモなしでハンドオフできます: %w", domain.ErrConflict)
			}
			break
		}
	}
	result, err := CompleteHandoff(u.ctx, u.store, p.ID, params, plan, memoTurnID)
	if err != nil {
		return UIHandoffResult{}, err
	}
	var generation uint64
	if err := u.store.Read(func(tx *state.Tx) error {
		var err error
		generation, err = tx.DraftGeneration(result.Child.ID)
		return err
	}); err != nil {
		return UIHandoffResult{}, err
	}
	return UIHandoffResult{ID: result.Child.ID, MemoTurnID: memoTurnID,
		MemoFailed: result.MemoFailed, DraftGeneration: generation}, nil
}

// startHandoffMemo は Send と同じ構造でメモ作成ターンを開始・登録する。
func (u *UI) startHandoffMemo(id string, plan state.HandoffPlan) (*uiRun, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.active[id] != nil {
		return nil, domain.ErrConflict
	}
	var started state.Started
	err := u.store.Update(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if err := u.Lookup.checkQuota(t.Provider, t.Model, time.Now()); err != nil {
			return err
		}
		started, err = tx.StartUI(id, plan.MemoGeneration, u.owner, time.Now())
		if err != nil {
			return err
		}
		return tx.HandoffMemoStarted(id, started.Run.TurnID)
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(u.ctx)
	job := &uiRun{started: started, cancel: cancel, done: make(chan struct{}), permissions: make(chan permissionAnswer), mobile: u.mobile}
	u.active[id] = job
	u.jobs.Add(1)
	go u.execute(ctx, job, nil, nil)
	return job, nil
}
