package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

// ハンドオフ（別のプロバイダで続ける）の進行レコードと親子リンク。
// すべて local/handoffs/ 配下のローカル専用ファイル（同期対象外）に置き、
// 履歴（history/）にも localThread のスキーマにも触れない。

const handoffVersion = 1

const (
	handoffMemoPending  = "memo_pending"
	handoffChildPending = "child_pending"
	handoffChildCreated = "child_created"
)

type HandoffParams struct {
	Provider string
	Model    string
	Effort   string // "" = 未指定（agy 子でのみ許可）
	Fast     bool
	NoMemo   bool
	Turns    int
	Prompt   string
	New      bool
}

type HandoffRecord struct {
	Status         string `json:"status"`
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	Effort         string `json:"effort,omitempty"`
	Fast           bool   `json:"fast,omitempty"`
	NoMemo         bool   `json:"noMemo,omitempty"`
	Turns          int    `json:"turns"`
	Prompt         string `json:"prompt"`
	MemoTurnID     string `json:"memoTurnId,omitempty"`
	ChildThreadID  string `json:"childThreadId"`
	TranscriptPath string `json:"transcriptPath,omitempty"`
	At             string `json:"at"`
}

type handoffFile struct {
	Version int             `json:"version"`
	Records []HandoffRecord `json:"records"`
}

type handoffChildMirror struct {
	Version  int    `json:"version"`
	ParentID string `json:"parentId"`
}

type HandoffPlanKind string

const (
	// 既にハンドオフ済み（--new なしの再実行）。ChildID に既存の子を返す。
	HandoffPlanAlready HandoffPlanKind = "already"
	// メモ作成ターンが必要。メモ下書きを保存済み（MemoGeneration を返す）。
	HandoffPlanMemo HandoffPlanKind = "memo"
	// 子作成へ進む（メモ完了・メモ失敗フォールバック・メモ不要のいずれか）。
	HandoffPlanChild HandoffPlanKind = "child"
)

type HandoffPlan struct {
	Kind           HandoffPlanKind
	ChildID        string
	MemoTurnID     string
	MemoGeneration uint64
}

func (tx *Tx) handoffDir() string {
	return filepath.Join(tx.store.root, "local", "handoffs")
}

func (tx *Tx) handoffFile(id string) string {
	return filepath.Join(tx.handoffDir(), id+".json")
}

func (tx *Tx) handoffChildFile(id string) string {
	return filepath.Join(tx.handoffDir(), "children", id+".json")
}

// HandoffTranscriptPath は全文記録ファイルのパス（書き出しは app 層が行う）。
func HandoffTranscriptPath(root, id string, now time.Time) string {
	return filepath.Join(root, "local", "handoffs", "transcripts",
		fmt.Sprintf("%s-%s.json", id, now.UTC().Format("20060102T150405")))
}

func (tx *Tx) HandoffTranscriptPath(id string, now time.Time) string {
	return HandoffTranscriptPath(tx.store.root, id, now)
}

func (tx *Tx) loadHandoffs(id string) ([]HandoffRecord, error) {
	var file handoffFile
	err := readJSON(tx.handoffFile(id), &file, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || file.Version != handoffVersion {
		return nil, fmt.Errorf("スレッド %s のハンドオフ記録が不正です", id)
	}
	pending := 0
	for _, record := range file.Records {
		model := record.Model
		if record.Status != handoffMemoPending && record.Status != handoffChildPending && record.Status != handoffChildCreated ||
			!domain.ValidProvider(record.Provider) || record.Model == "" || !domain.ValidModel(&model) ||
			record.Effort != "" && !domain.ValidEffort(record.Effort) ||
			record.Turns < 1 || record.Turns > 50 || strings.TrimSpace(record.Prompt) == "" ||
			!domain.ValidID(record.ChildThreadID) || !domain.ValidTime(record.At) ||
			record.MemoTurnID != "" && !domain.ValidID(record.MemoTurnID) ||
			record.Status == handoffChildPending && record.MemoTurnID != "" ||
			record.TranscriptPath != "" && !filepath.IsAbs(record.TranscriptPath) {
			return nil, fmt.Errorf("スレッド %s のハンドオフ記録が不正です", id)
		}
		if record.Status != handoffChildCreated {
			pending++
		}
	}
	if pending > 1 {
		return nil, fmt.Errorf("スレッド %s のハンドオフ記録が不正です", id)
	}
	return file.Records, nil
}

func (tx *Tx) writeHandoffs(id string, records []HandoffRecord) error {
	return writeJSON(tx.handoffFile(id), handoffFile{Version: handoffVersion, Records: records}, false)
}

// activeHandoff は進行中（非終端）のレコードを返す。多くとも 1 件。
func activeHandoff(records []HandoffRecord) *HandoffRecord {
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].Status != handoffChildCreated {
			return &records[i]
		}
	}
	return nil
}

func discardActiveHandoff(records []HandoffRecord) []HandoffRecord {
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].Status != handoffChildCreated {
			records = append(records[:i:i], records[i+1:]...)
			break
		}
	}
	return records
}

func validateHandoffParams(parent string, params HandoffParams) error {
	if !domain.ValidProvider(params.Provider) {
		return domain.Invalid("--provider は codex|pi|agy|claude|cursor のいずれかを指定してください")
	}
	if domain.ProviderDisabled(params.Provider) {
		return domain.ProviderDisabledError(params.Provider)
	}
	if params.Provider == parent {
		return domain.Invalid("同じプロバイダへのハンドオフはできません。継続は shiori run --thread <ID> を使ってください")
	}
	if strings.TrimSpace(params.Prompt) == "" {
		return domain.Invalid("次の指示を指定してください")
	}
	if params.Turns < 1 || params.Turns > 50 {
		return domain.Invalid("--turns は 1〜50 で指定してください")
	}
	model := params.Model
	if model == "" || !domain.ValidModel(&model) {
		return domain.Invalid("--model を指定してください")
	}
	if params.Provider != "agy" && params.Provider != "cursor" && params.Effort == "" {
		return domain.Invalid("子が codex/pi/claude のときは --effort が必須です")
	}
	if params.Effort != "" && !domain.ValidEffort(params.Effort) {
		return domain.Invalid("--effort は low|medium|high|xhigh|max のいずれかを指定してください")
	}
	return nil
}

func sameHandoffParams(record HandoffRecord, params HandoffParams) bool {
	return record.Provider == params.Provider && record.Model == params.Model &&
		record.Effort == params.Effort && record.Fast == params.Fast &&
		record.NoMemo == params.NoMemo && record.Turns == params.Turns &&
		record.Prompt == params.Prompt
}

func findTurn(turns []domain.Turn, id string) *domain.Turn {
	for i := range turns {
		if turns[i].ID == id {
			return &turns[i]
		}
	}
	return nil
}

// HandoffBegin は事前検証と進行レコードの確保を行う。メモが必要なときは親に
// メモ下書きを保存して plan=memo を返し、不要なら plan=child を返す。
// 既に子を作り終えていれば plan=already を返す（--new で新規ハンドオフ）。
// memoPrompt は app 層で生成する決定的なメモ依頼文（再開判定に使う）。
func (tx *Tx) HandoffBegin(id string, params HandoffParams, memoPrompt string, now time.Time) (HandoffPlan, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return HandoffPlan{}, err
	}
	if len(h.thread.Turns) == 0 {
		return HandoffPlan{}, domain.Invalid("実行済みのスレッドを指定してください")
	}
	records, err := tx.loadHandoffs(id)
	if err != nil {
		return HandoffPlan{}, err
	}
	active := activeHandoff(records)
	if h.thread.Running() {
		last := h.thread.Turns[len(h.thread.Turns)-1].ID
		if active != nil && active.MemoTurnID == last {
			return HandoffPlan{}, fmt.Errorf("メモ作成ターンが実行中です。完了を待つ（shiori wait %s）か中断して再実行してください: %w", id, domain.ErrConflict)
		}
		return HandoffPlan{}, fmt.Errorf("親スレッドが実行中です: %w", domain.ErrConflict)
	}
	if domain.StringValue(h.thread.ArchivedAt) != nil || domain.StringValue(local.ArchivedAt) != nil {
		return HandoffPlan{}, domain.Invalid("アーカイブ済みのスレッドはハンドオフできません")
	}
	if err := validateHandoffParams(local.Metadata.Provider, params); err != nil {
		return HandoffPlan{}, err
	}
	if run, err := tx.run(id); err != nil {
		return HandoffPlan{}, err
	} else if run != nil {
		return HandoffPlan{}, fmt.Errorf("前回の実行記録の照合が必要です: %w", domain.ErrConflict)
	}
	if active != nil && params.New {
		return HandoffPlan{}, domain.Invalid("進行中のハンドオフがあります。中止するには --cancel を指定してください")
	}
	if active == nil && !params.New && len(records) > 0 {
		return HandoffPlan{Kind: HandoffPlanAlready, ChildID: records[len(records)-1].ChildThreadID}, nil
	}
	if active != nil {
		if !sameHandoffParams(*active, params) {
			return HandoffPlan{}, fmt.Errorf("引数が前回のハンドオフと異なります。同じ引数で再実行するか、中止するには --cancel を指定してください: %w", domain.ErrConflict)
		}
		switch active.Status {
		case handoffChildPending:
			return HandoffPlan{Kind: HandoffPlanChild, ChildID: active.ChildThreadID}, nil
		case handoffMemoPending:
			if active.MemoTurnID == "" {
				// 実行開始前に中断した跡。未送信のメモ下書きが残っていればそのまま再開し、
				// そうでなければレコードを破棄して最初からやり直す。
				generation, err := tx.DraftGeneration(id)
				if err != nil {
					return HandoffPlan{}, err
				}
				if generation != 0 && local.Draft != nil && domain.HasPrompt(local.Draft.Prompt, local.Draft.Attachments) {
					if local.Draft.Prompt == memoPrompt {
						return HandoffPlan{Kind: HandoffPlanMemo, ChildID: active.ChildThreadID, MemoGeneration: generation}, nil
					}
					return HandoffPlan{}, domain.Invalid("親スレッドに未送信の下書きがあります。送信または削除してからハンドオフしてください")
				}
				return tx.beginFreshHandoff(id, local.Metadata.Provider, params, memoPrompt, now, discardActiveHandoff(records))
			}
			if findTurn(h.thread.Turns, active.MemoTurnID) == nil {
				// 記録と履歴が食い違う（通常は起きない）。最初からやり直す。
				return tx.beginFreshHandoff(id, local.Metadata.Provider, params, memoPrompt, now, discardActiveHandoff(records))
			}
			// メモ実行済み。メモをやり直さず子作成だけを行う。
			return HandoffPlan{Kind: HandoffPlanChild, ChildID: active.ChildThreadID, MemoTurnID: active.MemoTurnID}, nil
		}
	}
	return tx.beginFreshHandoff(id, local.Metadata.Provider, params, memoPrompt, now, records)
}

func (tx *Tx) beginFreshHandoff(id, parentProvider string, params HandoffParams, memoPrompt string, now time.Time, records []HandoffRecord) (HandoffPlan, error) {
	// 未送信下書きの判定は世代（DraftGeneration）ベース。メモ作成ターンで消費済みの
	// メモ下書きは未送信とみなさない。空の下書きは妨げない。
	generation, err := tx.DraftGeneration(id)
	if err != nil {
		return HandoffPlan{}, err
	}
	if local, err := tx.readLocal(id); err != nil {
		return HandoffPlan{}, err
	} else if generation != 0 && local != nil && local.Draft != nil &&
		domain.HasPrompt(local.Draft.Prompt, local.Draft.Attachments) {
		return HandoffPlan{}, domain.Invalid("親スレッドに未送信の下書きがあります。送信または削除してからハンドオフしてください")
	}
	childID, err := domain.NewID()
	if err != nil {
		return HandoffPlan{}, err
	}
	record := HandoffRecord{
		Status: handoffChildPending, Provider: params.Provider, Model: params.Model,
		Effort: params.Effort, Fast: params.Fast, NoMemo: params.NoMemo,
		Turns: params.Turns, Prompt: params.Prompt, ChildThreadID: childID,
		At: domain.Timestamp(now),
	}
	plan := HandoffPlan{Kind: HandoffPlanChild, ChildID: childID}
	if parentProvider != "agy" && !params.NoMemo {
		record.Status = handoffMemoPending
		if _, memoGeneration, err := tx.saveDraft(DraftInput{ID: id, Draft: domain.Draft{Prompt: memoPrompt}}, now, false); err != nil {
			return HandoffPlan{}, err
		} else {
			plan = HandoffPlan{Kind: HandoffPlanMemo, ChildID: childID, MemoGeneration: memoGeneration}
		}
	}
	if err := tx.writeHandoffs(id, append(records, record)); err != nil {
		return HandoffPlan{}, err
	}
	return plan, nil
}

// HandoffMemoStarted はメモ作成ターンの開始（StartCLI/StartUI）と同一トランザクションで
// 呼び、memoTurnId を記録する。これで「開始成功〜記録」のクラッシュ窓を消す。
func (tx *Tx) HandoffMemoStarted(id, turnID string) error {
	if !domain.ValidID(turnID) {
		return errors.New("無効なターン ID")
	}
	records, err := tx.loadHandoffs(id)
	if err != nil {
		return err
	}
	active := activeHandoff(records)
	if active == nil || active.Status != handoffMemoPending || active.MemoTurnID != "" {
		return fmt.Errorf("メモ作成ターンの対象がありません: %w", domain.ErrConflict)
	}
	active.MemoTurnID = turnID
	return tx.writeHandoffs(id, records)
}

// HandoffCreateChild は事前採番済みの子 ID に対して子下書きを作成し（既にあれば再利用）、
// 子ミラーとレコードを確定する。クラッシュからの再実行で二重の子はできない。
func (tx *Tx) HandoffCreateChild(id, transcriptPath, pkg string, now time.Time) (domain.Thread, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return domain.Thread{}, err
	}
	if len(h.thread.Turns) == 0 {
		return domain.Thread{}, domain.Invalid("実行済みのスレッドを指定してください")
	}
	if h.thread.Running() {
		return domain.Thread{}, fmt.Errorf("親スレッドが実行中です: %w", domain.ErrConflict)
	}
	if domain.StringValue(h.thread.ArchivedAt) != nil || domain.StringValue(local.ArchivedAt) != nil {
		return domain.Thread{}, domain.Invalid("アーカイブ済みのスレッドはハンドオフできません")
	}
	if run, err := tx.run(id); err != nil {
		return domain.Thread{}, err
	} else if run != nil {
		return domain.Thread{}, fmt.Errorf("前回の実行記録の照合が必要です: %w", domain.ErrConflict)
	}
	records, err := tx.loadHandoffs(id)
	if err != nil {
		return domain.Thread{}, err
	}
	active := activeHandoff(records)
	if active == nil {
		return domain.Thread{}, fmt.Errorf("進行中のハンドオフがありません: %w", domain.ErrConflict)
	}
	if active.Status == handoffMemoPending && active.MemoTurnID == "" {
		return domain.Thread{}, fmt.Errorf("引き継ぎメモがまだ実行されていません: %w", domain.ErrConflict)
	}
	if transcriptPath != "" && !filepath.IsAbs(transcriptPath) {
		return domain.Thread{}, domain.Invalid("記録ファイルのパスが不正です")
	}
	childID := active.ChildThreadID
	if other := tx.history[childID]; other.thread.ID != "" || other.deleted {
		return domain.Thread{}, fmt.Errorf("子スレッド ID が競合しています: %w", domain.ErrConflict)
	}
	child, err := tx.readLocal(childID)
	if err != nil {
		return domain.Thread{}, err
	}
	if child == nil {
		child, err = tx.createChildDraft(*local, *active, h.thread.Title, pkg, failedLastTurnImages(h.thread.Turns), now)
		if err != nil {
			return domain.Thread{}, err
		}
	}
	if err := writeJSON(tx.handoffChildFile(childID), handoffChildMirror{Version: handoffVersion, ParentID: id}, false); err != nil {
		return domain.Thread{}, err
	}
	active.Status = handoffChildCreated
	active.TranscriptPath = transcriptPath
	if err := tx.writeHandoffs(id, records); err != nil {
		return domain.Thread{}, err
	}
	return tx.Get(childID, nil)
}

// failedLastTurnImages は直前のターンが失敗・中断で終わったときに限り、
// そのターンに添付されていた画像を引き継ぎ先の下書きへ引き継ぐために取り出す。
func failedLastTurnImages(turns []domain.Turn) []domain.Attachment {
	if len(turns) == 0 {
		return nil
	}
	last := turns[len(turns)-1]
	if last.Status != "error" && last.Status != "stopped" {
		return nil
	}
	var images []domain.Attachment
	for _, att := range last.Attachments {
		if len(att.Image) > 0 {
			images = append(images, domain.Attachment{Image: att.Image})
		}
	}
	if len(images) == 0 || !domain.ValidAttachments(images) {
		return nil
	}
	return images
}

func (tx *Tx) createChildDraft(parent localThread, active HandoffRecord, parentTitle, pkg string, attachments []domain.Attachment, now time.Time) (*localThread, error) {
	cwd, err := domain.WorkDir(parent.Cwd)
	if err != nil {
		return nil, err
	}
	dirs, err := domain.WorkDirs(parent.AdditionalDirs, cwd)
	if err != nil {
		return nil, err
	}
	if parentTitle == "" {
		parentTitle = "無題の下書き"
	}
	title := domain.ShortName(parentTitle + "（" + active.Provider + " 継続）")
	at := domain.Timestamp(now)
	effort := json.RawMessage(nil)
	if active.Effort != "" {
		effort = domain.StringJSON(active.Effort)
	}
	fast := active.Fast
	draft := domain.Draft{Provider: active.Provider, Prompt: pkg, Attachments: attachments,
		Model: &active.Model, Effort: effort, Fast: active.Fast}
	if !domain.ValidDraft(draft) || !domain.ValidAttachments(draft.Attachments) {
		return nil, domain.Invalid("子スレッドの設定が不正です")
	}
	child := &localThread{
		Metadata: metadata{Title: title, Provider: active.Provider, CreatedAt: at, RepoKey: parent.Metadata.RepoKey},
		Cwd:      cwd, AdditionalDirs: dirs,
		// 親の権限モードは子プロバイダ向けへ翻訳する（危険モードは写さない）。
		PermissionMode: domain.HandoffPermissionModeWithDefault(parent.PermissionMode, parent.Metadata.Provider, active.Provider, tx.defaultPermissionMode(active.Provider)),
		Model:          &active.Model, Effort: effort, Fast: &fast,
		Draft: &draft, UpdatedAt: at, Generation: 1,
	}
	if err := writeJSON(tx.localFile(active.ChildThreadID), child, false); err != nil {
		return nil, err
	}
	return child, nil
}

// HandoffCancel は進行中（非終端）のレコードを破棄する。未送信のまま残った
// メモ下書きは空で上書きして残骸を残さない。child_created のリンクは消さない。
func (tx *Tx) HandoffCancel(id, memoPrompt string, now time.Time) error {
	_, local, err := tx.owned(id)
	if err != nil {
		return err
	}
	records, err := tx.loadHandoffs(id)
	if err != nil {
		return err
	}
	active := activeHandoff(records)
	if active == nil {
		return domain.Invalid("破棄できる進行中のハンドオフはありません")
	}
	if active.MemoTurnID == "" {
		generation, err := tx.DraftGeneration(id)
		if err != nil {
			return err
		}
		if generation != 0 && local.Draft != nil && domain.HasPrompt(local.Draft.Prompt, local.Draft.Attachments) &&
			local.Draft.Prompt == memoPrompt {
			if _, _, err := tx.saveDraft(DraftInput{ID: id, Draft: domain.Draft{Prompt: ""}}, now, false); err != nil {
				return err
			}
		}
	}
	return tx.writeHandoffs(id, discardActiveHandoff(records))
}

// HandoffActiveRecord は進行中のレコードを返す（破棄の案内など読み取り用）。
func (tx *Tx) HandoffActiveRecord(id string) (HandoffRecord, bool, error) {
	records, err := tx.loadHandoffs(id)
	if err != nil {
		return HandoffRecord{}, false, err
	}
	active := activeHandoff(records)
	if active == nil {
		return HandoffRecord{}, false, nil
	}
	return *active, true, nil
}

// handoffLinks は読み取り側の親子リンク（ローカル専用）を返す。
func (tx *Tx) handoffLinks(id string) (string, []string, error) {
	from := ""
	var mirror handoffChildMirror
	err := readJSON(tx.handoffChildFile(id), &mirror, true)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", nil, fmt.Errorf("スレッド %s のハンドオフ記録が不正です", id)
	}
	if err == nil {
		if mirror.Version != handoffVersion || !domain.ValidID(mirror.ParentID) {
			return "", nil, fmt.Errorf("スレッド %s のハンドオフ記録が不正です", id)
		}
		from = mirror.ParentID
	}
	children := []string{}
	records, err := tx.loadHandoffs(id)
	if err != nil {
		return "", nil, err
	}
	for _, record := range records {
		if record.Status == handoffChildCreated {
			children = append(children, record.ChildThreadID)
		}
	}
	return from, children, nil
}
