package state

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
)

// OutgoingHandoff is the exact package reviewed by the user, saved locally
// before any transfer. Never put a target URL, token or certificate here.
type OutgoingHandoff struct {
	Package   HandoffPackage  `json:"package"`
	Digest    string          `json:"digest"`
	Name      string          `json:"name"`
	DeviceID  string          `json:"deviceId"`
	CreatedAt string          `json:"createdAt"`
	Location  HandoffLocation `json:"location"`
	Revision  string          `json:"revision,omitempty"`
	Worktree  string          `json:"worktree"`
	Snapshot  bool            `json:"snapshot"`
	Omitted   bool            `json:"omitted"`
}

type SavedHandoff struct {
	HandoffID string `json:"handoffId"`
	SourceID  string `json:"sourceId"`
	CreatedAt string `json:"createdAt"`
}

func (tx *Tx) HandoffSource(ref domain.ThreadRef, target string, snapshot bool) (domain.Thread, uint64, error) {
	var empty domain.Thread
	if !CanonicalOwner(target) || target == tx.store.machine || !validHandoffParent(ref, target) {
		return empty, 0, domain.Invalid("Select a session owned by a different computer than the target")
	}
	if snapshot != (ref.MachineID != tx.store.machine) {
		return empty, 0, domain.Invalid("Explicitly select the last synced snapshot for a session from another computer")
	}
	// An unsent fork already displays the parent's replies, but its own
	// session ID has not been committed and cannot be referenced by a peer.
	if tx.history[ref.ThreadID].thread.ID == "" {
		return empty, 0, domain.Invalid("Send the source session before handing it off")
	}
	t, err := tx.Get(ref.ThreadID, nil)
	if err != nil {
		return empty, 0, err
	}
	if t.ID != ref.ThreadID || t.OwnerMachineID != ref.MachineID {
		return empty, 0, domain.ErrConflict
	}
	if len(t.Turns) == 0 || t.Running() || t.RewindTurnID != "" || len(t.QueuedMessages) > 0 || tx.applied[ref.MachineID] == 0 {
		return empty, 0, domain.Invalid("Finish or stop the source session, resolve any rewind and clear its queue first")
	}
	last := t.Turns[len(t.Turns)-1]
	if last.Status != "completed" && last.Status != "stopped" {
		return empty, 0, domain.Invalid("The last source turn must be complete or explicitly stopped")
	}
	return t, tx.applied[ref.MachineID], nil
}

func (s *Store) outgoingDir() string { return filepath.Join(s.root, "local", "handoffs", "outgoing") }

func (s *Store) SaveOutgoingHandoff(r OutgoingHandoff) error {
	if !CanonicalOwner(r.Package.HandoffID) || r.Digest != r.Package.Digest() || r.Location.LocationDigest() != r.Package.ProjectDigest {
		return domain.ErrConflict
	}
	dir := s.outgoingDir()
	if err := writeJSON(filepath.Join(dir, r.Package.HandoffID+".json"), r, true); err != nil {
		return err
	}
	return s.SyncOutgoingHandoffs()
}

// A crash after acceptance must not lose the local recovery handle.
func (s *Store) SyncOutgoingHandoffs() error {
	for dir := s.outgoingDir(); ; dir = filepath.Dir(dir) {
		if err := syncDir(dir); err != nil {
			return err
		}
		if dir == s.root || dir == filepath.Dir(dir) {
			return nil
		}
	}
}

func (s *Store) OutgoingHandoff(id string) (OutgoingHandoff, error) {
	var r OutgoingHandoff
	if !CanonicalOwner(id) {
		return r, domain.Invalid("Invalid handoff ID")
	}
	if err := readJSON(filepath.Join(s.outgoingDir(), id+".json"), &r, true); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return r, domain.ErrNotFound
		}
		return r, err
	}
	if r.Package.HandoffID != id || r.Package.Digest() != r.Digest || r.Package.ProjectDigest != r.Location.LocationDigest() {
		return r, domain.ErrConflict
	}
	return r, nil
}

func (s *Store) ListOutgoingHandoffs(name, machine, device string) ([]SavedHandoff, error) {
	entries, err := os.ReadDir(s.outgoingDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var items []SavedHandoff
	for _, file := range entries {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !CanonicalOwner(id) {
			continue
		}
		r, err := s.OutgoingHandoff(id)
		if err != nil {
			return nil, err
		}
		if r.Name == name && r.Package.TargetMachineID == machine && r.DeviceID == device {
			items = append(items, SavedHandoff{id, r.Package.Parent.ThreadID, r.CreatedAt})
		}
	}
	slices.SortFunc(items, func(a, b SavedHandoff) int { return strings.Compare(b.CreatedAt, a.CreatedAt) })
	return items, nil
}
