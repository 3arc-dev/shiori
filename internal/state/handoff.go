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

// Handoff records track work that continues in a new thread with another provider.
// Store progress and parent-child links in unsynced files in local/handoffs/.
// The history and localThread schemas are independent of these records.

const handoffVersion = 1

const (
	handoffMemoPending  = "memo_pending"
	handoffChildPending = "child_pending"
	handoffChildCreated = "child_created"
)

type HandoffParams struct {
	Provider string
	Model    string
	Effort   string // Empty lets the provider choose its default.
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
	// A handoff already completed. A retry without --new returns the existing ChildID.
	HandoffPlanAlready HandoffPlanKind = "already"
	// A memo turn is needed. The memo draft was saved at MemoGeneration.
	HandoffPlanMemo HandoffPlanKind = "memo"
	// Create the child when the memo is complete, failed, or unnecessary.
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

// HandoffTranscriptPath returns the path where the app writes the full transcript.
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
		return nil, fmt.Errorf("Invalid handoff record for session %s", id)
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
			return nil, fmt.Errorf("Invalid handoff record for session %s", id)
		}
		if record.Status != handoffChildCreated {
			pending++
		}
	}
	if pending > 1 {
		return nil, fmt.Errorf("Invalid handoff record for session %s", id)
	}
	return file.Records, nil
}

func (tx *Tx) writeHandoffs(id string, records []HandoffRecord) error {
	return writeJSON(tx.handoffFile(id), handoffFile{Version: handoffVersion, Records: records}, false)
}

// activeHandoff returns the sole in-progress record, if one exists.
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
		return domain.Invalid("Specify one of codex, pi, agy, claude, or cursor for --provider")
	}
	if domain.ProviderDisabled(params.Provider) {
		return domain.ProviderDisabledError(params.Provider)
	}
	if params.Provider == parent {
		return domain.Invalid("Cannot hand off to the same provider. Use shiori run --session <ID> to continue")
	}
	if strings.TrimSpace(params.Prompt) == "" {
		return domain.Invalid("Specify the next instruction")
	}
	if params.Turns < 1 || params.Turns > 50 {
		return domain.Invalid("Specify --turns between 1 and 50")
	}
	model := params.Model
	if model == "" || !domain.ValidModel(&model) {
		return domain.Invalid("Specify --model")
	}
	if params.Effort != "" && !domain.ValidEffort(params.Effort) {
		return domain.Invalid("Specify one of off, minimal, low, medium, high, xhigh, max, ultra, or persistent for --effort")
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

// HandoffBegin validates the request and reserves a handoff record. If a memo
// is needed, it saves a draft on the parent and returns plan=memo. Otherwise it returns plan=child.
// If the child already exists, it returns plan=already unless --new was requested.
// The app supplies the current and legacy memo prompts so retries can recognize either draft.
func (tx *Tx) HandoffBegin(id string, params HandoffParams, memoPrompt, legacyMemoPrompt string, now time.Time) (HandoffPlan, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return HandoffPlan{}, err
	}
	if local.Rewind != nil {
		return HandoffPlan{}, domain.ErrConflict
	}
	if len(h.thread.Turns) == 0 {
		return HandoffPlan{}, domain.Invalid("Specify a session that has already run")
	}
	records, err := tx.loadHandoffs(id)
	if err != nil {
		return HandoffPlan{}, err
	}
	active := activeHandoff(records)
	if h.thread.Running() {
		last := h.thread.Turns[len(h.thread.Turns)-1].ID
		if active != nil && active.MemoTurnID == last {
			return HandoffPlan{}, fmt.Errorf("The handoff memo turn is running. Wait for it with shiori wait %s or stop it and retry: %w", id, domain.ErrConflict)
		}
		return HandoffPlan{}, fmt.Errorf("The parent session is running: %w", domain.ErrConflict)
	}
	if domain.StringValue(h.thread.ArchivedAt) != nil || domain.StringValue(local.ArchivedAt) != nil {
		return HandoffPlan{}, domain.Invalid("Archived sessions cannot be handed off")
	}
	if err := validateHandoffParams(local.Metadata.Provider, params); err != nil {
		return HandoffPlan{}, err
	}
	if run, err := tx.run(id); err != nil {
		return HandoffPlan{}, err
	} else if run != nil {
		return HandoffPlan{}, fmt.Errorf("The previous run record must be reconciled: %w", domain.ErrConflict)
	}
	if active != nil && params.New {
		return HandoffPlan{}, domain.Invalid("A handoff is already in progress. Specify --cancel to cancel it")
	}
	if active == nil && !params.New && len(records) > 0 {
		return HandoffPlan{Kind: HandoffPlanAlready, ChildID: records[len(records)-1].ChildThreadID}, nil
	}
	if active != nil {
		if !sameHandoffParams(*active, params) {
			return HandoffPlan{}, fmt.Errorf("The arguments differ from the previous handoff. Retry with the same arguments or specify --cancel to cancel it: %w", domain.ErrConflict)
		}
		switch active.Status {
		case handoffChildPending:
			return HandoffPlan{Kind: HandoffPlanChild, ChildID: active.ChildThreadID}, nil
		case handoffMemoPending:
			if active.MemoTurnID == "" {
				// The handoff was interrupted before the memo turn started. Resume with
				// the unsent memo draft if it exists, or discard the record and start over.
				generation, err := tx.DraftGeneration(id)
				if err != nil {
					return HandoffPlan{}, err
				}
				if generation != 0 && local.Draft != nil && domain.HasPrompt(local.Draft.Prompt, local.Draft.Attachments) {
					if local.Draft.Prompt == memoPrompt || local.Draft.Prompt == legacyMemoPrompt {
						return HandoffPlan{Kind: HandoffPlanMemo, ChildID: active.ChildThreadID, MemoGeneration: generation}, nil
					}
					return HandoffPlan{}, domain.Invalid("The parent session has an unsent draft. Send or delete it before handing off")
				}
				return tx.beginFreshHandoff(id, local.Metadata.Provider, params, memoPrompt, now, discardActiveHandoff(records))
			}
			if findTurn(h.thread.Turns, active.MemoTurnID) == nil {
				// The record and history disagree. Start the handoff over.
				return tx.beginFreshHandoff(id, local.Metadata.Provider, params, memoPrompt, now, discardActiveHandoff(records))
			}
			// The memo turn already ran. Proceed directly to creating the child.
			return HandoffPlan{Kind: HandoffPlanChild, ChildID: active.ChildThreadID, MemoTurnID: active.MemoTurnID}, nil
		}
	}
	return tx.beginFreshHandoff(id, local.Metadata.Provider, params, memoPrompt, now, records)
}

func (tx *Tx) beginFreshHandoff(id, parentProvider string, params HandoffParams, memoPrompt string, now time.Time, records []HandoffRecord) (HandoffPlan, error) {
	// Use DraftGeneration to check for an unsent draft. Drafts already consumed by
	// the memo turn and empty drafts allow the handoff to proceed.
	generation, err := tx.DraftGeneration(id)
	if err != nil {
		return HandoffPlan{}, err
	}
	if local, err := tx.readLocal(id); err != nil {
		return HandoffPlan{}, err
	} else if generation != 0 && local != nil && local.Draft != nil &&
		domain.HasPrompt(local.Draft.Prompt, local.Draft.Attachments) {
		return HandoffPlan{}, domain.Invalid("The parent session has an unsent draft. Send or delete it before handing off")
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

// HandoffMemoStarted records memoTurnId in the same transaction as StartCLI or
// StartUI, so a crash cannot leave a started memo turn unrecorded.
func (tx *Tx) HandoffMemoStarted(id, turnID string) error {
	if !domain.ValidID(turnID) {
		return errors.New("Invalid turn ID")
	}
	records, err := tx.loadHandoffs(id)
	if err != nil {
		return err
	}
	active := activeHandoff(records)
	if active == nil || active.Status != handoffMemoPending || active.MemoTurnID != "" {
		return fmt.Errorf("No handoff record is waiting for a memo turn: %w", domain.ErrConflict)
	}
	active.MemoTurnID = turnID
	return tx.writeHandoffs(id, records)
}

// HandoffCreateChild creates or reuses a draft with the reserved child ID and
// finalizes the child mirror and handoff record. Retrying after a crash reuses the same child.
func (tx *Tx) HandoffCreateChild(id, transcriptPath, pkg string, now time.Time) (domain.Thread, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return domain.Thread{}, err
	}
	if len(h.thread.Turns) == 0 {
		return domain.Thread{}, domain.Invalid("Specify a session that has already run")
	}
	if h.thread.Running() {
		return domain.Thread{}, fmt.Errorf("The parent session is running: %w", domain.ErrConflict)
	}
	if domain.StringValue(h.thread.ArchivedAt) != nil || domain.StringValue(local.ArchivedAt) != nil {
		return domain.Thread{}, domain.Invalid("Archived sessions cannot be handed off")
	}
	if run, err := tx.run(id); err != nil {
		return domain.Thread{}, err
	} else if run != nil {
		return domain.Thread{}, fmt.Errorf("The previous run record must be reconciled: %w", domain.ErrConflict)
	}
	records, err := tx.loadHandoffs(id)
	if err != nil {
		return domain.Thread{}, err
	}
	active := activeHandoff(records)
	if active == nil {
		return domain.Thread{}, fmt.Errorf("No handoff is in progress: %w", domain.ErrConflict)
	}
	if active.Status == handoffMemoPending && active.MemoTurnID == "" {
		return domain.Thread{}, fmt.Errorf("The handoff memo turn has not run yet: %w", domain.ErrConflict)
	}
	if transcriptPath != "" && !filepath.IsAbs(transcriptPath) {
		return domain.Thread{}, domain.Invalid("Invalid transcript path")
	}
	childID := active.ChildThreadID
	if other := tx.history[childID]; other.thread.ID != "" || other.deleted {
		return domain.Thread{}, fmt.Errorf("The child session ID is already in use: %w", domain.ErrConflict)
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

// failedLastTurnImages returns images attached to the last turn when it failed
// or was stopped, so they can be included in the handoff draft.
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
		parentTitle = domain.UntitledDraftTitle
	}
	title := domain.ShortName(parentTitle + " (continued with " + active.Provider + ")")
	at := domain.Timestamp(now)
	effort := json.RawMessage(nil)
	if active.Effort != "" {
		effort = domain.StringJSON(active.Effort)
	}
	fast := active.Fast
	draft := domain.Draft{Provider: active.Provider, Prompt: pkg, Attachments: attachments,
		Model: &active.Model, Effort: effort, Fast: active.Fast}
	if !domain.ValidDraft(draft) || !domain.ValidAttachments(draft.Attachments) {
		return nil, domain.Invalid("Invalid child session settings")
	}
	child := &localThread{
		Metadata: metadata{Title: title, Provider: active.Provider, CreatedAt: at, RepoKey: parent.Metadata.RepoKey},
		Cwd:      cwd, AdditionalDirs: dirs,
		// Map the parent's permission mode to the child provider, excluding unsafe modes.
		PermissionMode: domain.HandoffPermissionModeWithDefault(parent.PermissionMode, parent.Metadata.Provider, active.Provider, tx.defaultPermissionMode(active.Provider)),
		Model:          &active.Model, Effort: effort, Fast: &fast,
		Draft: &draft, UpdatedAt: at, Generation: 1,
	}
	if err := writeJSON(tx.localFile(active.ChildThreadID), child, false); err != nil {
		return nil, err
	}
	return child, nil
}

// HandoffCancel discards the in-progress record and clears any unsent memo draft.
// Links from completed handoffs are retained.
func (tx *Tx) HandoffCancel(id, memoPrompt, legacyMemoPrompt string, now time.Time) error {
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
		return domain.Invalid("No handoff is in progress to cancel")
	}
	if active.MemoTurnID == "" {
		generation, err := tx.DraftGeneration(id)
		if err != nil {
			return err
		}
		if generation != 0 && local.Draft != nil && domain.HasPrompt(local.Draft.Prompt, local.Draft.Attachments) &&
			(local.Draft.Prompt == memoPrompt || local.Draft.Prompt == legacyMemoPrompt) {
			if _, _, err := tx.saveDraft(DraftInput{ID: id, Draft: domain.Draft{Prompt: ""}}, now, false); err != nil {
				return err
			}
		}
	}
	return tx.writeHandoffs(id, discardActiveHandoff(records))
}

// HandoffActiveRecord returns the in-progress record for callers such as cancellation prompts.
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

// handoffLinks returns the locally stored parent-child links.
func (tx *Tx) handoffLinks(id string, files listFiles) (string, []string, error) {
	from := ""
	if files.children.mayContain(id) {
		var mirror handoffChildMirror
		err := readJSON(tx.handoffChildFile(id), &mirror, true)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", nil, fmt.Errorf("Invalid handoff record for session %s", id)
		}
		if err == nil {
			if mirror.Version != handoffVersion || !domain.ValidID(mirror.ParentID) {
				return "", nil, fmt.Errorf("Invalid handoff record for session %s", id)
			}
			from = mirror.ParentID
		}
	}
	children := []string{}
	if !files.handoffs.mayContain(id) {
		return from, children, nil
	}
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
