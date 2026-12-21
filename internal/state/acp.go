package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
)

func (s *Store) acpPath(id string) string {
	return filepath.Join(s.root, "local", "children", "acp-"+id+".json")
}

func (tx *Tx) acpPath(id string) string {
	return tx.store.acpPath(id)
}

func (tx *Tx) LinkACP(threadID, runID, instance string) error {
	r, local, err := tx.ownedRun(threadID, runID)
	if err != nil {
		return err
	}
	if !domain.ValidID(instance) || local.Metadata.Provider != "agy" {
		return domain.ErrConflict
	}
	r.ChildID = instance
	return writeJSON(tx.runPath(threadID), r, false)
}

// TrackACP records an active ACP child process without touching the history cache.
func (s *Store) TrackACP(instance string, owner, identity runner.Identity) error {
	if !domain.ValidID(instance) || !validIdentity(identity) || identity.PID != identity.PGID || identity.UID != owner.UID {
		return domain.ErrConflict
	}
	return s.withLock(func() error {
		return writeJSON(s.acpPath(instance), child{owner, identity}, true)
	})
}

// ForgetACP removes a tracked ACP child record without touching the history cache.
func (s *Store) ForgetACP(instance string) error {
	if !domain.ValidID(instance) {
		return domain.ErrConflict
	}
	return s.withLock(func() error {
		return removeFile(s.acpPath(instance))
	})
}

func (tx *Tx) TrackACP(instance string, owner, identity runner.Identity) error {
	if err := tx.requireWrite(); err != nil {
		return err
	}
	if !domain.ValidID(instance) || !validIdentity(identity) || identity.PID != identity.PGID || identity.UID != owner.UID {
		return domain.ErrConflict
	}
	return writeJSON(tx.acpPath(instance), child{owner, identity}, true)
}

func (tx *Tx) ForgetACP(instance string) error {
	if err := tx.requireWrite(); err != nil {
		return err
	}
	if !domain.ValidID(instance) {
		return domain.ErrConflict
	}
	return removeFile(tx.acpPath(instance))
}

// ReapOrphans inspects persisted children of vanished owners. Waiting for
// termination is outside the state lock. The same record must still be
// present before its removal lets a later transaction reconcile the turn.
func (s *Store) ReapOrphans() error {
	dir := filepath.Join(s.root, "local", "children")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var failures []error
	for _, entry := range entries {
		name := entry.Name()
		id, ok := strings.CutSuffix(strings.TrimPrefix(name, "acp-"), ".json")
		if !ok || !domain.ValidID(id) {
			continue
		}
		path := filepath.Join(dir, name)
		var c child
		if err := readJSON(path, &c, true); err != nil || !validIdentity(c.Owner) || !validIdentity(c.Process) || c.Owner.UID != c.Process.UID {
			if !errors.Is(err, os.ErrNotExist) {
				failures = append(failures, errors.New("Could not verify the child process record"))
			}
			continue
		}
		owner, err := runner.Identify(c.Owner.PID)
		if err == nil && owner == c.Owner {
			continue
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, errors.New("Could not verify the calling process"))
			continue
		}
		if err := runner.ReapOrphan(c.Process); err != nil {
			failures = append(failures, err)
			continue
		}
		if err := s.withLock(func() error {
			var current child
			if err := readJSON(path, &current, true); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			if c == current {
				return removeFile(path)
			}
			return runner.ErrReapUnconfirmed
		}); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
