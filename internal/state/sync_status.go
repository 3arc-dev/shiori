package state

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/3arc-dev/shiori/internal/domain"
)

// Only the daemon updates these files. The grant ID, not a mutable target
// alias, owns the opt-in. Persisting status must never invalidate a Watch.
type SyncStatus struct {
	Name        string `json:"name"`
	MachineID   string `json:"machineId"`
	Enabled     bool   `json:"enabled"`
	Running     bool   `json:"running"`
	LastSuccess string `json:"lastSuccess,omitempty"`
	LastError   string `json:"lastError,omitempty"`
	Imported    uint64 `json:"imported"`
}

func (s *Store) ReadSyncStatus(deviceID, name, machine string) (SyncStatus, error) {
	empty := SyncStatus{Name: name, MachineID: machine}
	if !domain.ValidID("d" + deviceID) {
		return empty, errInvalidHistory
	}
	var status SyncStatus
	err := readJSON(filepath.Join(s.root, "local", "sync", deviceID+".json"), &status, true)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	if status.MachineID != machine || status.Name != name {
		return empty, nil
	}
	status.Running = false
	return status, nil
}

func (s *Store) SaveSyncStatus(deviceID string, status SyncStatus) error {
	if !domain.ValidID("d" + deviceID) {
		return errInvalidHistory
	}
	status.Running = false
	return writeJSON(filepath.Join(s.root, "local", "sync", deviceID+".json"), status, false)
}
