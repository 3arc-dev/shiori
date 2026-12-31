package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

// SubagentRecord is a machine-local link. Conversation and execution state
// continue to live in the normal thread history and run records.
type SubagentRecord struct {
	Version      int             `json:"version"`
	ChildID      string          `json:"childId"`
	ParentID     string          `json:"parentId"`
	ParentTurnID string          `json:"parentTurnId"`
	FirstTurnID  string          `json:"firstTurnId,omitempty"`
	RequestID    string          `json:"requestId"`
	RequestHash  string          `json:"requestHash"`
	Status       string          `json:"status"`
	Failure      string          `json:"failure,omitempty"`
	CreatedAt    string          `json:"createdAt"`
	Reserver     runner.Identity `json:"reserver"`
}

func validSubagentRecord(r SubagentRecord) bool {
	hash, err := hex.DecodeString(r.RequestHash)
	if err != nil || len(hash) != 32 || r.RequestHash != strings.ToLower(r.RequestHash) {
		return false
	}
	if !domain.ValidID(r.ChildID) || !domain.ValidID(r.ParentID) || r.ChildID == r.ParentID ||
		!domain.ValidID(r.ParentTurnID) || strings.TrimSpace(r.RequestID) == "" ||
		r.FirstTurnID != "" && !domain.ValidID(r.FirstTurnID) ||
		!domain.ValidTime(r.CreatedAt) || !validIdentity(r.Reserver) || r.Version != 1 {
		return false
	}
	switch r.Status {
	case "reserved":
		return r.Failure == ""
	case "started":
		return domain.ValidID(r.FirstTurnID) && r.Failure == ""
	case "failed":
		return strings.TrimSpace(r.Failure) != ""
	default:
		return false
	}
}

func (tx *Tx) subagentPath(id string) string {
	return filepath.Join(tx.store.root, "local", "subagents", id+".json")
}

func (tx *Tx) subagent(id string) (*SubagentRecord, error) {
	if !domain.ValidID(id) {
		return nil, domain.Invalid("Invalid subsession ID")
	}
	var record SubagentRecord
	err := readJSON(tx.subagentPath(id), &record, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !validSubagentRecord(record) || record.ChildID != id {
		return nil, fmt.Errorf("Invalid delegation record for subsession %s", id)
	}
	return &record, nil
}

func (tx *Tx) createSubagent(record SubagentRecord) error {
	if err := tx.requireWrite(); err != nil {
		return err
	}
	if !validSubagentRecord(record) || record.Status != "reserved" || record.FirstTurnID == "" {
		return domain.Invalid("Invalid delegation record")
	}
	err := writeJSON(tx.subagentPath(record.ChildID), record, true)
	if err == nil {
		tx.subagentMemo = nil
	}
	return err
}

type SubagentRequest struct {
	Prompt      string `json:"prompt"`
	RequestID   string `json:"request_id"`
	Provider    string `json:"provider,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Title       string `json:"title,omitempty"`
	SuggestNext *bool  `json:"suggest_next,omitempty"`
}

func (tx *Tx) CanSpawnSubagent(id string) (bool, error) {
	link, err := tx.subagent(id)
	return link == nil && err == nil, err
}

// CanSpawnSubagent checks the machine-local subsession record under a shared
// state lock without loading the history cache.
func (s *Store) CanSpawnSubagent(id string) (bool, error) {
	var allowed bool
	err := s.locked(syscall.LOCK_SH, func() error {
		link, err := (&Tx{store: s}).subagent(id)
		allowed = link == nil && err == nil
		return err
	})
	return allowed, err
}

// Subagent returns the machine-local delegation record for a child thread.
func (tx *Tx) Subagent(id string) (*SubagentRecord, error) {
	return tx.subagent(id)
}

func (tx *Tx) checkManualDraft(id string, history historyThread) error {
	if len(history.thread.Turns) != 0 {
		return nil
	}
	link, err := tx.subagent(id)
	if err == nil && link != nil && link.Status == "reserved" {
		return domain.ErrConflict
	}
	return err
}

// ReserveCLISubagent selects the current parent run within the reservation transaction.
func (tx *Tx) ReserveCLISubagent(parentRef string, request SubagentRequest, reserver runner.Identity, now time.Time) (SubagentRecord, uint64, error) {
	id, err := tx.ResolveThreadID(parentRef)
	if err != nil {
		return SubagentRecord{}, 0, err
	}
	run, err := tx.run(id)
	if err != nil {
		return SubagentRecord{}, 0, err
	}
	if run == nil {
		return SubagentRecord{}, 0, domain.Invalid("Specify a running parent session")
	}
	return tx.ReserveSubagent(id, run.instanceID(), request, reserver, now)
}

// ReserveSubagent returns a nonzero generation only to the caller that created the reservation.
func (tx *Tx) ReserveSubagent(parentID, instance string, request SubagentRequest, reserver runner.Identity, now time.Time) (SubagentRecord, uint64, error) {
	if err := tx.requireWrite(); err != nil {
		return SubagentRecord{}, 0, err
	}
	if strings.TrimSpace(request.Prompt) == "" || len(request.Prompt) > 128<<10 ||
		strings.TrimSpace(request.RequestID) == "" || !validIdentity(reserver) {
		return SubagentRecord{}, 0, domain.Invalid("Invalid delegation request")
	}
	if err := tx.ValidateActiveRunInstance(parentID, instance); err != nil {
		return SubagentRecord{}, 0, err
	}
	if allowed, err := tx.CanSpawnSubagent(parentID); err != nil {
		return SubagentRecord{}, 0, err
	} else if !allowed {
		return SubagentRecord{}, 0, domain.Invalid("Subsessions cannot delegate")
	}
	parentHistory, parent, err := tx.owned(parentID)
	if err != nil {
		return SubagentRecord{}, 0, err
	}
	parentTurnID := parentHistory.thread.Turns[len(parentHistory.thread.Turns)-1].ID
	encoded, err := json.Marshal(request)
	if err != nil {
		return SubagentRecord{}, 0, err
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(encoded))
	children, err := tx.subagents(parentID)
	if err != nil {
		return SubagentRecord{}, 0, err
	}
	for _, child := range children {
		if child.ParentTurnID == parentTurnID && child.RequestID == request.RequestID {
			if child.RequestHash != fingerprint {
				return SubagentRecord{}, 0, domain.Invalid("The same request_id was used for a different delegation request")
			}
			child, err = tx.reconcileSubagent(child, "")
			return child, 0, err
		}
	}
	if tx.subagentMemo.diagnostic != "" {
		return SubagentRecord{}, 0, fmt.Errorf("Repair the delegation records: %s", tx.subagentMemo.diagnostic)
	}
	active := 0
	for _, child := range children {
		child, err = tx.reconcileSubagent(child, "")
		if err != nil {
			return SubagentRecord{}, 0, err
		}
		h := tx.history[child.ChildID]
		if child.Status == "reserved" || (child.Status == "started" && h.thread.Running() &&
			len(h.thread.Turns) > 0 && h.thread.Turns[len(h.thread.Turns)-1].ID == child.FirstTurnID) {
			active++
		}
	}
	if active >= 4 {
		return SubagentRecord{}, 0, domain.Invalid("The limit of four concurrent first turns has been reached")
	}
	provider := request.Provider
	if provider == "" {
		provider = parent.Metadata.Provider
	}
	draft := domain.Draft{Provider: provider, Prompt: request.Prompt}
	var fast *bool
	if provider == parent.Metadata.Provider {
		draft.Model, fast = parent.Model, parent.Fast
		if request.Model == "" || parent.Model != nil && request.Model == *parent.Model {
			draft.Effort = parent.Effort
		}
	}
	if request.Model != "" {
		draft.Model = &request.Model
	}
	if request.Effort != "" {
		draft.Effort = domain.StringJSON(request.Effort)
	}
	if !domain.ValidDraft(draft) || request.Title != "" && normalizeThreadTitle(request.Title) == "" {
		return SubagentRecord{}, 0, domain.Invalid("Invalid subsession settings")
	}
	if domain.ProviderDisabled(provider) {
		return SubagentRecord{}, 0, domain.ProviderDisabledError(provider)
	}
	childID, err := domain.NewID()
	if err != nil {
		return SubagentRecord{}, 0, err
	}
	turnID, err := domain.NewID()
	if err != nil {
		return SubagentRecord{}, 0, err
	}
	reservation := SubagentRecord{
		Version: 1, ChildID: childID, ParentID: parentID, ParentTurnID: parentTurnID, FirstTurnID: turnID,
		RequestID: request.RequestID, RequestHash: fingerprint, Status: "reserved", CreatedAt: domain.Timestamp(now), Reserver: reserver,
	}
	if err := tx.createSubagent(reservation); err != nil {
		return SubagentRecord{}, 0, err
	}
	_, generation, err := tx.saveDraftWithNewID(DraftInput{
		SuggestNext: request.SuggestNext,
		Draft:       draft, Fast: fast, Cwd: parent.Cwd, AdditionalDirs: parent.AdditionalDirs,
		PermissionMode: domain.HandoffPermissionModeWithDefault(parent.PermissionMode, parent.Metadata.Provider, provider, tx.defaultPermissionMode(provider)), RepoKey: tx.ThreadRepoKey(parentID),
	}, now, true, childID)
	if err == nil && request.Title != "" {
		err = tx.SetTitle(childID, request.Title, now)
	}
	if err != nil {
		reservation, err = tx.reconcileSubagent(reservation, err.Error())
		return reservation, 0, err
	}
	return reservation, generation, nil
}

func (tx *Tx) StartSubagent(reservation SubagentRecord, generation uint64, owner runner.Identity, now time.Time) (Started, error) {
	if err := tx.requireWrite(); err != nil {
		return Started{}, err
	}
	current, err := tx.subagent(reservation.ChildID)
	if err != nil {
		return Started{}, err
	}
	if current == nil || *current != reservation || current.Status != "reserved" || current.FirstTurnID == "" {
		return Started{}, domain.ErrConflict
	}
	resolved, err := tx.reconcileSubagent(*current, "")
	if err != nil {
		return Started{}, err
	}
	if resolved.Status != "reserved" {
		return Started{}, domain.ErrConflict
	}
	started, err := tx.startRunWithTurnID(current.ChildID, generation, owner, now, current.FirstTurnID)
	if err != nil {
		return Started{}, err
	}
	// History already owns the turn. The worker must run it even if the link write fails.
	if _, err := tx.reconcileSubagent(*current, ""); err != nil {
		tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Reason: err.Error(), Kind: "subagent"})
	}
	return started, nil
}

// ResolveSubagent rechecks history before applying a confirmed launch failure.
// Leave failure empty when the launch outcome is unknown.
func (tx *Tx) ResolveSubagent(reservation SubagentRecord, failure string) (SubagentRecord, error) {
	if err := tx.requireWrite(); err != nil {
		return SubagentRecord{}, err
	}
	current, err := tx.subagent(reservation.ChildID)
	if err != nil {
		return SubagentRecord{}, err
	}
	if current == nil {
		return SubagentRecord{}, domain.ErrConflict
	}
	expected := reservation
	expected.Status, expected.Failure = current.Status, current.Failure
	if *current != expected {
		return SubagentRecord{}, domain.ErrConflict
	}
	return tx.reconcileSubagent(*current, failure)
}

func (tx *Tx) reconcileSubagent(record SubagentRecord, failure string) (SubagentRecord, error) {
	if record.Status != "reserved" {
		return record, nil
	}
	h := tx.history[record.ChildID]
	if len(h.thread.Turns) > 0 {
		if h.thread.OwnerMachineID != tx.store.machine || h.thread.Turns[0].ID != record.FirstTurnID {
			return record, fmt.Errorf("The first turn of subsession %s does not match its delegation reservation", record.ChildID)
		}
		record.Status = "started"
	} else {
		if failure == "" {
			parent := tx.history[record.ParentID]
			if parent.deleted || !parent.thread.Running() || len(parent.thread.Turns) == 0 ||
				parent.thread.Turns[len(parent.thread.Turns)-1].ID != record.ParentTurnID {
				failure = "The parent turn ended before the first turn started"
			} else {
				owner, err := runner.Identify(record.Reserver.PID)
				if errors.Is(err, os.ErrNotExist) || err == nil && owner != record.Reserver {
					failure = "The process that reserved the subsession exited before the first turn started"
				}
			}
		}
		if failure == "" {
			return record, nil
		}
		record.Status, record.Failure = "failed", failure
	}
	err := writeJSON(tx.subagentPath(record.ChildID), record, false)
	if err == nil {
		tx.subagentMemo = nil
	}
	return record, err
}

func (tx *Tx) recoverSubagents() {
	grouped, err := tx.subagentsByParent()
	if err != nil {
		tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Reason: err.Error(), Kind: "subagent"})
		return
	}
	for _, records := range grouped {
		for _, record := range records {
			if _, err := tx.reconcileSubagent(record, ""); err != nil {
				tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Reason: err.Error(), Kind: "subagent"})
			}
		}
	}
}

// subagentsByParent reads each link once and skips damaged records with a diagnostic.
func (tx *Tx) subagentsByParent() (map[string][]SubagentRecord, error) {
	if tx.subagentMemo != nil {
		return tx.subagentMemo.grouped, tx.subagentMemo.err
	}
	memo := &subagentMemo{}
	tx.subagentMemo = memo
	before := len(tx.Diagnostics)
	defer func() {
		if len(tx.Diagnostics) > before {
			memo.diagnostic = tx.Diagnostics[before].Reason
		}
	}()
	grouped, err := tx.scanSubagentsByParent()
	memo.grouped, memo.err = grouped, err
	return grouped, err
}

func (tx *Tx) scanSubagentsByParent() (map[string][]SubagentRecord, error) {
	grouped := make(map[string][]SubagentRecord)
	entries, err := os.ReadDir(filepath.Join(tx.store.root, "local", "subagents"))
	if errors.Is(err, os.ErrNotExist) {
		return grouped, nil
	}
	if err != nil {
		return nil, err
	}
	type datedRecord struct {
		record SubagentRecord
		at     time.Time
	}
	var records []datedRecord
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if entry.IsDir() {
			tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Reason: fmt.Sprintf("Delegation record %s is a directory", entry.Name()), Kind: "subagent"})
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		record, err := tx.subagent(id)
		if err != nil {
			tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Reason: err.Error(), Kind: "subagent"})
			continue
		}
		if record != nil {
			at, err := time.Parse(time.RFC3339Nano, record.CreatedAt)
			if err != nil { // subagent validates the timestamp.
				return nil, err
			}
			records = append(records, datedRecord{*record, at})
		}
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].at.Equal(records[j].at) {
			return records[i].record.ChildID < records[j].record.ChildID
		}
		return records[i].at.Before(records[j].at)
	})
	for _, item := range records {
		grouped[item.record.ParentID] = append(grouped[item.record.ParentID], item.record)
	}
	return grouped, nil
}

func (tx *Tx) subagents(parentID string) ([]SubagentRecord, error) {
	if !domain.ValidID(parentID) {
		return nil, domain.Invalid("Invalid parent session ID")
	}
	grouped, err := tx.subagentsByParent()
	return grouped[parentID], err
}

// applySubagentLinks scans once for a list or detail response. Broken links
// remain diagnostic-only so other conversations can still be opened.
func (tx *Tx) applySubagentLinks(threads []*domain.Thread) {
	grouped, err := tx.subagentsByParent()
	if err != nil {
		if !tx.subagentMemo.errorReported {
			tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Kind: "subagent", Reason: err.Error()})
			tx.subagentMemo.errorReported = true
		}
		return
	}
	byID := make(map[string]*domain.Thread, len(threads))
	for _, thread := range threads {
		if !thread.ReadOnly {
			byID[thread.ID] = thread
		}
	}
	for parentID, records := range grouped {
		for _, record := range records {
			if child := byID[record.ChildID]; child != nil {
				child.SubagentFrom = parentID
				if record.Status == "failed" && len(child.Turns) == 0 {
					child.Status = "error"
					child.ErrorKind = domain.ErrorKindProviderError
					child.Error = record.Failure
				}
			}
			if parent := byID[parentID]; parent != nil {
				parent.SubagentTo = append(parent.SubagentTo, domain.SubagentLink{ThreadID: record.ChildID, ParentTurnID: record.ParentTurnID, RequestID: record.RequestID, LaunchStatus: record.Status, Error: record.Failure})
			}
		}
	}
}
