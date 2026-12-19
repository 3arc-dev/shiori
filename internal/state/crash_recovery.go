package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

// Store automatic and manual crash recovery state in local files under local/crash-recovery/.
// The history and localThread schemas are independent of these records.

const (
	crashRecoveryVersion                = 1
	DefaultCrashAutoResumeLimit         = 2
	CrashResumePrompt                   = "Shiori exited unexpectedly and interrupted the previous task. Check the current state of the working directory, then resume the task, taking care to avoid duplicate work or damage."
	CrashRecoveryApprovalOutcomeUnknown = "approval_outcome_unknown"
)

type crashRecoveryFile struct {
	Version  int                  `json:"version"`
	Recovery domain.CrashRecovery `json:"recovery"`
}

func (tx *Tx) crashRecoveryDir() string {
	return filepath.Join(tx.store.root, "local", "crash-recovery")
}

func (tx *Tx) crashRecoveryFile(id string) string {
	return filepath.Join(tx.crashRecoveryDir(), id+".json")
}

func validCrashRecoveryStatus(status string) bool {
	switch status {
	case domain.CrashRecoveryStatusPending, domain.CrashRecoveryStatusResuming, domain.CrashRecoveryStatusManualRequired:
		return true
	}
	return false
}

func (tx *Tx) readCrashRecoveryRaw(id string) (*domain.CrashRecovery, error) {
	var file crashRecoveryFile
	err := readJSON(tx.crashRecoveryFile(id), &file, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || file.Version != crashRecoveryVersion {
		return nil, fmt.Errorf("Invalid crash recovery record for session %s", id)
	}
	rec := file.Recovery
	if !domain.ValidID(rec.OriginTurnID) || !domain.ValidID(rec.InterruptedTurnID) ||
		(rec.ResumeTurnID != "" && !domain.ValidID(rec.ResumeTurnID)) ||
		!validCrashRecoveryStatus(rec.Status) || rec.Attempts < 0 || rec.MaxAttempts < 1 ||
		!domain.ValidTime(rec.UpdatedAt) {
		return nil, fmt.Errorf("Invalid crash recovery record for session %s", id)
	}
	return &rec, nil
}

func (tx *Tx) crashRecovery(id string) (*domain.CrashRecovery, error) {
	rec, err := tx.readCrashRecoveryRaw(id)
	if err != nil || rec == nil {
		return nil, err
	}
	h := tx.history[id]
	if h.deleted || h.thread.ID == "" || h.thread.OwnerMachineID != tx.store.machine ||
		domain.StringValue(h.thread.ArchivedAt) != nil || len(h.thread.Turns) == 0 {
		return nil, nil
	}
	lastTurn := h.thread.Turns[len(h.thread.Turns)-1]
	if rec.Reason == CrashRecoveryApprovalOutcomeUnknown && lastTurn.ID == rec.InterruptedTurnID {
		return rec, nil
	}
	switch rec.Status {
	case domain.CrashRecoveryStatusResuming:
		if rec.ResumeTurnID == "" || lastTurn.ID != rec.ResumeTurnID {
			return nil, nil
		}
	case domain.CrashRecoveryStatusPending, domain.CrashRecoveryStatusManualRequired:
		if h.thread.Running() || lastTurn.ID != rec.InterruptedTurnID {
			return nil, nil
		}
	default:
		return nil, nil
	}
	return rec, nil
}

func (tx *Tx) saveCrashRecovery(id string, rec domain.CrashRecovery) error {
	if err := tx.requireWrite(); err != nil {
		return err
	}
	return writeJSON(tx.crashRecoveryFile(id), crashRecoveryFile{
		Version:  crashRecoveryVersion,
		Recovery: rec,
	}, false)
}

func (tx *Tx) clearCrashRecovery(id string) error {
	if err := tx.requireWrite(); err != nil {
		return err
	}
	if err := tx.checkApprovalOutcomeRecovery(id); err != nil {
		return err
	}
	return removeFile(tx.crashRecoveryFile(id))
}

func (tx *Tx) recordCrashInterruption(id, turnID string, prev *domain.CrashRecovery, wasWaitingPermission bool, now time.Time) error {
	originTurnID := turnID
	attempts := 0
	maxAttempts := DefaultCrashAutoResumeLimit
	if prev != nil && prev.ResumeTurnID == turnID {
		originTurnID = prev.OriginTurnID
		attempts = prev.Attempts
		if prev.MaxAttempts >= 1 {
			maxAttempts = prev.MaxAttempts
		}
	}
	rec := domain.CrashRecovery{
		OriginTurnID:      originTurnID,
		InterruptedTurnID: turnID,
		Status:            domain.CrashRecoveryStatusPending,
		Attempts:          attempts,
		MaxAttempts:       maxAttempts,
		UpdatedAt:         domain.Timestamp(now),
	}
	switch {
	case wasWaitingPermission:
		rec.Status = domain.CrashRecoveryStatusManualRequired
		rec.Reason = "waiting_permission"
		rec.Error = "Automatic resume was paused because Shiori exited while waiting for approval."
	case attempts >= maxAttempts:
		rec.Status = domain.CrashRecoveryStatusManualRequired
		rec.Reason = "retry_limit"
		rec.Error = fmt.Sprintf("Automatic resume stopped after reaching the limit of %d attempts.", maxAttempts)
	}
	return tx.saveCrashRecovery(id, rec)
}

// CrashRecovery returns the validated crash recovery state for a thread.
func (tx *Tx) CrashRecovery(id string) (*domain.CrashRecovery, error) {
	if !domain.ValidID(id) {
		return nil, domain.Invalid("Invalid session ID")
	}
	return tx.crashRecovery(id)
}

// PendingCrashRecoveries returns owned, unarchived threads awaiting automatic
// restart after a core crash.
func (tx *Tx) PendingCrashRecoveries() ([]string, error) {
	entries, err := os.ReadDir(tx.crashRecoveryDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pending []string
	var failures []error
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".json")
		if id == entry.Name() || !domain.ValidID(id) {
			continue
		}
		rec, err := tx.crashRecovery(id)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if rec == nil || rec.Status != domain.CrashRecoveryStatusPending {
			continue
		}
		h := tx.history[id]
		if h.thread.Status != "stopped" {
			continue
		}
		local, err := tx.readLocal(id)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if local == nil || domain.StringValue(local.ArchivedAt) != nil {
			continue
		}
		pending = append(pending, id)
	}
	sort.Strings(pending)
	return pending, errors.Join(failures...)
}

// MarkCrashRecoveryManual downgrades a pending crash recovery to manual-only
// when automatic start fails (quota exhausted, capacity, disabled provider, etc.).
func (tx *Tx) MarkCrashRecoveryManual(id, reason, errMsg string, now time.Time) error {
	if _, _, err := tx.owned(id); err != nil {
		return err
	}
	if err := tx.checkApprovalOutcomeRecovery(id); err != nil {
		return err
	}
	rec, err := tx.crashRecovery(id)
	if err != nil {
		return err
	}
	if rec == nil {
		return nil
	}
	rec.Status = domain.CrashRecoveryStatusManualRequired
	rec.ResumeTurnID = ""
	rec.Reason = reason
	rec.Error = strings.TrimSpace(errMsg)
	rec.UpdatedAt = domain.Timestamp(now)
	return tx.saveCrashRecovery(id, *rec)
}

// DismissCrashRecovery clears the crash recovery banner for a thread.
func (tx *Tx) DismissCrashRecovery(id string) error {
	if _, _, err := tx.owned(id); err != nil {
		return err
	}
	if err := tx.checkApprovalOutcomeRecovery(id); err != nil {
		return err
	}
	return tx.clearCrashRecovery(id)
}

func (tx *Tx) checkApprovalOutcomeRecovery(id string) error {
	rec, err := tx.readCrashRecoveryRaw(id)
	if err != nil {
		return err
	}
	if rec != nil && rec.Reason == CrashRecoveryApprovalOutcomeUnknown {
		return domain.ErrConflict
	}
	return nil
}

// StartCrashResume starts a continuation turn for a thread interrupted by a core
// crash. When auto is true, it increments the auto-resume attempt counter and
// keeps tracking the chain in case of another crash; when false (manual user
// click), it clears the crash recovery record and starts normally.
func (tx *Tx) StartCrashResume(id, turnID string, auto bool, owner runner.Identity, now time.Time) (Started, error) {
	h, local, err := tx.owned(id)
	if err != nil {
		return Started{}, err
	}
	if domain.ProviderDisabled(local.Metadata.Provider) {
		return Started{}, domain.ProviderDisabledError(local.Metadata.Provider)
	}
	if local.Rewind != nil || len(h.thread.Turns) == 0 || h.thread.Running() {
		return Started{}, domain.ErrConflict
	}
	rec, err := tx.crashRecovery(id)
	if err != nil {
		return Started{}, err
	}
	if rec == nil {
		return Started{}, domain.ErrConflict
	}
	if rec.Reason == CrashRecoveryApprovalOutcomeUnknown {
		return Started{}, domain.ErrConflict
	}
	lastTurn := h.thread.Turns[len(h.thread.Turns)-1]
	if lastTurn.ID != rec.InterruptedTurnID || (turnID != "" && lastTurn.ID != turnID) {
		return Started{}, domain.ErrConflict
	}
	if auto {
		if rec.Status != domain.CrashRecoveryStatusPending || h.thread.Status != "stopped" || rec.Attempts >= rec.MaxAttempts {
			return Started{}, domain.ErrConflict
		}
	} else {
		if rec.Status != domain.CrashRecoveryStatusManualRequired && rec.Status != domain.CrashRecoveryStatusPending {
			return Started{}, domain.ErrConflict
		}
		if h.thread.Status != "stopped" && h.thread.Status != "error" {
			return Started{}, domain.ErrConflict
		}
	}
	generation := h.generation + 1
	if generation == 0 {
		return Started{}, domain.ErrConflict
	}
	// Keep an unsent user draft newer than the resume turn's history entry.
	if local.Generation <= h.generation {
		local.Draft = nil
	} else if local.Draft != nil && local.Generation == generation {
		local.Generation++
		if local.Generation == 0 {
			return Started{}, domain.ErrConflict
		}
	}
	local.Generation = max(local.Generation, generation)
	resumeDraft := domain.Draft{
		Provider: local.Metadata.Provider,
		Prompt:   CrashResumePrompt,
		Model:    local.Model,
		Effort:   local.Effort,
		Fast:     local.Fast != nil && *local.Fast,
	}
	started, err := tx.startDraftRun(id, h, local, generation, resumeDraft, owner, now, "")
	if err != nil {
		return Started{}, err
	}
	if auto {
		nextRec := *rec
		nextRec.Attempts++
		nextRec.Status = domain.CrashRecoveryStatusResuming
		nextRec.ResumeTurnID = started.Run.TurnID
		nextRec.Reason = ""
		nextRec.Error = ""
		nextRec.UpdatedAt = domain.Timestamp(now)
		if err := tx.saveCrashRecovery(id, nextRec); err != nil {
			return Started{}, err
		}
	} else {
		if err := tx.clearCrashRecovery(id); err != nil {
			return Started{}, err
		}
	}
	started.Thread, err = tx.Get(id, nil)
	return started, err
}
