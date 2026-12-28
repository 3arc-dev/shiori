package state

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

type RemoteDevice struct {
	AllProjects bool               `json:"allProjects,omitempty"`
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Scope       domain.RemoteScope `json:"scope"`
	TokenHash   string             `json:"tokenHash,omitempty"`
	CreatedAt   time.Time          `json:"createdAt"`
	LastSeenAt  *time.Time         `json:"lastSeenAt,omitempty"`
}

type remoteRegistry struct {
	Version int            `json:"version"`
	Devices []RemoteDevice `json:"devices"`
}

// WithDeviceLock serializes approval, revocation and scope changes with session
// starts in this daemon and with queued execution in other processes.
func (s *Store) WithDeviceLock(fn func() error) error { return s.withLock(fn) }

func (s *Store) RemoteDevicesPath() string {
	return filepath.Join(s.root, "local", "devices.json")
}

func (s *Store) ReadRemoteDevices() ([]RemoteDevice, error) {
	data, err := readFile(s.RemoteDevicesPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var file remoteRegistry
	if err = decodeJSON(data, &file, true); err != nil || file.Version != 2 {
		return nil, errors.New("Invalid device registry; pair again using a compatible daemon")
	}
	for _, device := range file.Devices {
		if device.ID == "" || device.TokenHash == "" || !device.Scope.Covers(domain.RemoteReadOnly) {
			return nil, errors.New("Invalid device registration")
		}
	}
	return file.Devices, nil
}

// The daemon is the only writer. The legacy array granted no explicit scopes.
func (s *Store) OpenRemoteDevices() ([]RemoteDevice, error) {
	var devices []RemoteDevice
	err := s.WithDeviceLock(func() error {
		data, err := readFile(s.RemoteDevicesPath())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
			var legacy []RemoteDevice
			if err := decodeJSON(data, &legacy, true); err != nil {
				return err
			}
			return s.SaveRemoteDevices([]RemoteDevice{})
		}
		devices, err = s.ReadRemoteDevices()
		return err
	})
	return devices, err
}

func (s *Store) SaveRemoteDevices(devices []RemoteDevice) error {
	return writeJSON(s.RemoteDevicesPath(), remoteRegistry{Version: 2, Devices: devices}, false)
}

func (tx *Tx) checkDevice(id string, required domain.RemoteScope) (RemoteDevice, error) {
	devices, err := tx.store.ReadRemoteDevices()
	if err == nil && id != "" {
		for _, d := range devices {
			if d.ID == id && d.Scope.Covers(required) {
				return d, nil
			}
		}
	}
	return RemoteDevice{}, ErrRemoteForbidden
}
