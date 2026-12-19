package state

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

const approvalProgressVersion = 1

// ApprovalProgress contains only public identifiers and digests, never provider identifiers.
type ApprovalProgress struct {
	Generation  uint64 `json:"generation"`
	Correlation string `json:"correlation"`
	State       string `json:"state"`
	Decision    string `json:"decision,omitempty"`
}

type activeRunOwnership struct {
	Version int    `json:"version"`
	RunID   string `json:"runId"`
	TurnID  string `json:"turnId"`
}

func (tx *Tx) ownershipPath(id string) string {
	return filepath.Join(tx.store.root, "local", "active-runs", id+".json")
}

func (tx *Tx) ownership(id string) (*activeRunOwnership, error) {
	var entry activeRunOwnership
	err := readJSON(tx.ownershipPath(id), &entry, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || entry.Version != approvalProgressVersion || !domain.ValidID(entry.RunID) || !domain.ValidID(entry.TurnID) {
		return nil, fmt.Errorf("Invalid active run ownership for session %s", id)
	}
	return &entry, nil
}

// ApprovalCorrelation returns an owner-local digest. Provider IDs must never be persisted directly.
func ApprovalCorrelation(runID, providerReference string) string {
	sum := sha256.Sum256([]byte("shiori-approval-correlation-v1\x00" + runID + "\x00" + providerReference))
	return hex.EncodeToString(sum[:])
}

func validApprovalProgress(r *Run) bool {
	if r.ApprovalVersion != approvalProgressVersion || r.Approvals == nil {
		return false
	}
	seen := make(map[string][]ApprovalProgress, len(r.Approvals))
	for id, p := range r.Approvals {
		digest, err := hex.DecodeString(p.Correlation)
		if !domain.ValidID(id) || p.Generation == 0 || err != nil || len(digest) != sha256.Size || p.Correlation != hex.EncodeToString(digest) {
			return false
		}
		seen[p.Correlation] = append(seen[p.Correlation], p)
		switch p.State {
		case "judging":
			if p.Decision != "" {
				return false
			}
		case "resolving", "response_sent", "outcome_unknown", "completed":
			if p.Decision != "allow_once" {
				return false
			}
		case "cancelled":
			if p.Decision != "" {
				return false
			}
		case "human_resolved":
			if p.Decision != "" && p.Decision != "allow_once" {
				return false
			}
		default:
			return false
		}
	}
	for _, entries := range seen {
		for i, p := range entries {
			for j, other := range entries {
				if i == j {
					continue
				}
				if p.Generation == other.Generation || (p.State != "cancelled" && (other.State != "cancelled" || other.Generation >= p.Generation)) {
					return false
				}
			}
		}
	}
	return true
}

func unresolvedApprovals(r *Run) bool {
	if !validApprovalProgress(r) {
		return true
	}
	for _, p := range r.Approvals {
		if p.State != "completed" && p.State != "cancelled" && p.State != "human_resolved" {
			return true
		}
	}
	return false
}

func (tx *Tx) approvalRun(id, runID string) (*Run, error) {
	if err := tx.requireWrite(); err != nil {
		return nil, err
	}
	r, _, err := tx.ownedRun(id, runID)
	if err != nil {
		return nil, err
	}
	owner, err := tx.ownership(id)
	if err != nil || owner == nil || owner.RunID != r.ID || owner.TurnID != r.TurnID || !validApprovalProgress(r) {
		return nil, domain.ErrConflict
	}
	return r, nil
}

// ApprovalProgressForRun returns a copy of the durable owner-local progress.
func (tx *Tx) ApprovalProgressForRun(id, runID string) (map[string]ApprovalProgress, error) {
	if !domain.ValidID(id) || !domain.ValidID(runID) {
		return nil, domain.ErrConflict
	}
	r, err := tx.run(id)
	if err != nil || r == nil || r.ID != runID || !validApprovalProgress(r) {
		return nil, domain.ErrConflict
	}
	owner, err := tx.ownership(id)
	if err != nil || owner == nil || owner.RunID != r.ID || owner.TurnID != r.TurnID {
		return nil, domain.ErrConflict
	}
	copy := make(map[string]ApprovalProgress, len(r.Approvals))
	for key, value := range r.Approvals {
		copy[key] = value
	}
	return copy, nil
}

// BeginApproval persists a unique request before judging or any external effect.
// providerReference is used only to derive the durable digest. All progress
// writes can return an error after publication: on any error the caller must
// stop effects and reconcile persisted state, not retry an approval response.
func (tx *Tx) BeginApproval(id, runID, requestID string, generation uint64, providerReference string) error {
	r, err := tx.approvalRun(id, runID)
	if err != nil {
		return err
	}
	if !domain.ValidID(requestID) || generation == 0 || providerReference == "" {
		return domain.ErrConflict
	}
	if _, exists := r.Approvals[requestID]; exists {
		return domain.ErrConflict
	}
	digest := ApprovalCorrelation(runID, providerReference)
	for _, p := range r.Approvals {
		if p.Correlation == digest && (p.State != "cancelled" || p.Generation >= generation) {
			return domain.ErrConflict
		}
	}
	r.Approvals[requestID] = ApprovalProgress{Generation: generation, Correlation: digest, State: "judging"}
	return writeJSON(tx.runPath(id), r, false)
}

func (tx *Tx) transitionApproval(id, runID, requestID string, generation uint64, from, to, decision string) error {
	r, err := tx.approvalRun(id, runID)
	if err != nil {
		return err
	}
	p, ok := r.Approvals[requestID]
	if !ok || p.Generation != generation || p.State != from {
		return domain.ErrConflict
	}
	p.State, p.Decision = to, decision
	r.Approvals[requestID] = p
	return writeJSON(tx.runPath(id), r, false)
}

// PrepareApprovalResponse must succeed before sending an allow-once response.
func (tx *Tx) PrepareApprovalResponse(id, runID, requestID string, generation uint64) error {
	return tx.transitionApproval(id, runID, requestID, generation, "judging", "resolving", "allow_once")
}

// MarkApprovalResponseSent records the transport result, not the operation outcome.
func (tx *Tx) MarkApprovalResponseSent(id, runID, requestID string, generation uint64) error {
	return tx.transitionApproval(id, runID, requestID, generation, "resolving", "response_sent", "allow_once")
}

// MarkApprovalResponseUnknown records an ambiguous response without retrying it.
func (tx *Tx) MarkApprovalResponseUnknown(id, runID, requestID string, generation uint64) error {
	return tx.transitionApproval(id, runID, requestID, generation, "resolving", "outcome_unknown", "allow_once")
}

// CancelJudgingApproval is valid only before an approval response is prepared.
func (tx *Tx) CancelJudgingApproval(id, runID, requestID string, generation uint64) error {
	return tx.transitionApproval(id, runID, requestID, generation, "judging", "cancelled", "")
}

// RecordApprovalOutcome persists a matching provider execution result, not a turn completion.
func (tx *Tx) RecordApprovalOutcome(id, runID, requestID string, generation uint64, providerReference string) error {
	r, err := tx.approvalRun(id, runID)
	if err != nil {
		return err
	}
	p, ok := r.Approvals[requestID]
	if !ok || p.Generation != generation || providerReference == "" || p.Correlation != ApprovalCorrelation(runID, providerReference) || (p.State != "response_sent" && p.State != "resolving") {
		return domain.ErrConflict
	}
	p.State = "completed"
	r.Approvals[requestID] = p
	return writeJSON(tx.runPath(id), r, false)
}

func (tx *Tx) markUnknownApproval(id, turnID string, now time.Time) error {
	previous, err := tx.readCrashRecoveryRaw(id)
	if err != nil {
		return err
	}
	if previous != nil && previous.Reason == CrashRecoveryApprovalOutcomeUnknown && previous.InterruptedTurnID == turnID {
		return nil
	}
	return tx.saveCrashRecovery(id, domain.CrashRecovery{OriginTurnID: turnID, InterruptedTurnID: turnID, Status: domain.CrashRecoveryStatusManualRequired, Reason: CrashRecoveryApprovalOutcomeUnknown, Error: "An approval outcome could not be established. Resolve each request explicitly before continuing.", MaxAttempts: DefaultCrashAutoResumeLimit, UpdatedAt: domain.Timestamp(now)})
}

// ResolveApprovalOutcome records a human decision for one specific unresolved request.
// It never sends a provider response or starts a run.
func (tx *Tx) ResolveApprovalOutcome(id, runID, requestID string, generation uint64, now time.Time) error {
	if err := tx.requireWrite(); err != nil {
		return err
	}
	if _, _, err := tx.owned(id); err != nil {
		return err
	}
	owner, err := tx.ownership(id)
	if err != nil || owner == nil || owner.RunID != runID {
		return domain.ErrConflict
	}
	r, err := tx.run(id)
	if err != nil || r == nil || r.ID != runID || r.TurnID != owner.TurnID || !validApprovalProgress(r) {
		return domain.ErrConflict
	}
	rec, err := tx.readCrashRecoveryRaw(id)
	if err != nil {
		return err
	}
	if rec == nil || rec.Reason != CrashRecoveryApprovalOutcomeUnknown || rec.InterruptedTurnID != r.TurnID {
		return domain.ErrConflict
	}
	p, ok := r.Approvals[requestID]
	if !ok || p.Generation != generation {
		return domain.ErrConflict
	}
	// Human resolution is a durable outcome, separate from a provider result.
	if p.State == "human_resolved" {
		// A previous resolution may have committed before a later write failed.
	} else {
		if p.State == "completed" || p.State == "cancelled" {
			return domain.ErrConflict
		}
		p.State = "human_resolved"
	}
	r.Approvals[requestID] = p
	if err := writeJSON(tx.runPath(id), r, false); err != nil {
		return err
	}
	if unresolvedApprovals(r) {
		return nil
	}
	rec.Reason = "approval_resolved"
	rec.Error = "The approval outcome was reviewed. Resume only after checking the task state."
	rec.UpdatedAt = domain.Timestamp(now)
	if err := tx.saveCrashRecovery(id, *rec); err != nil {
		return err
	}
	return tx.recoverRun(id, now)
}

// ApprovalRecoveryRequest is a sanitized, owner-local recovery projection.
type ApprovalRecoveryRequest struct {
	RequestID  string `json:"requestId"`
	Generation uint64 `json:"generation"`
	State      string `json:"state"`
}
type ApprovalRecovery struct {
	RunID    string                    `json:"runId"`
	Requests []ApprovalRecoveryRequest `json:"requests"`
}

// ApprovalRecoveryForThread exposes only unresolved public identifiers. It
// never changes a run or starts a provider.
func (tx *Tx) ApprovalRecoveryForThread(id string) (ApprovalRecovery, error) {
	if !domain.ValidID(id) {
		return ApprovalRecovery{}, domain.ErrConflict
	}
	thread, err := tx.Get(id, nil)
	if err != nil {
		return ApprovalRecovery{}, err
	}
	if thread.ReadOnly || thread.OwnerMachineID != tx.store.machine {
		return ApprovalRecovery{}, domain.ErrReadOnly
	}
	rec, err := tx.readCrashRecoveryRaw(id)
	if err != nil {
		return ApprovalRecovery{}, err
	}
	if rec == nil || rec.Reason != CrashRecoveryApprovalOutcomeUnknown {
		return ApprovalRecovery{}, domain.ErrConflict
	}
	owner, err := tx.ownership(id)
	if err != nil || owner == nil || owner.TurnID != rec.InterruptedTurnID {
		return ApprovalRecovery{}, domain.ErrConflict
	}
	progress, err := tx.ApprovalProgressForRun(id, owner.RunID)
	if err != nil {
		return ApprovalRecovery{}, err
	}
	result := ApprovalRecovery{RunID: owner.RunID, Requests: make([]ApprovalRecoveryRequest, 0)}
	for id, p := range progress {
		if p.State == "completed" || p.State == "cancelled" || p.State == "human_resolved" {
			continue
		}
		result.Requests = append(result.Requests, ApprovalRecoveryRequest{RequestID: id, Generation: p.Generation, State: p.State})
	}
	sort.Slice(result.Requests, func(i, j int) bool { return result.Requests[i].RequestID < result.Requests[j].RequestID })
	return result, nil
}
