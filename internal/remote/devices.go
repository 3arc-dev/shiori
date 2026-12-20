// Package remote contains the remote gateway's device authentication state.
package remote

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var ErrPairing = errors.New("pairing code is invalid or expired")

type Device struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	TokenHash  string     `json:"tokenHash,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastSeenAt *time.Time `json:"lastSeenAt,omitempty"`
}

// Devices serializes exchange, persistence, authentication and revocation.
type Devices struct {
	mu      sync.Mutex
	path    string
	devices []Device
	code    [32]byte
	expires time.Time
	waiters map[string]map[*waiter]struct{}
}

type waiter struct{ cancel context.CancelFunc }

func OpenDevices(path string) (*Devices, error) {
	d := &Devices{path: path, waiters: make(map[string]map[*waiter]struct{})}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(b, &d.devices); err != nil {
		return nil, err
	}
	return d, nil
}

func randomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func (d *Devices) PairCode(now time.Time) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	code, err := randomToken()
	if err != nil {
		return "", err
	}
	d.code = sha256.Sum256([]byte(code))
	d.expires = now.Add(3 * time.Minute)
	return code, nil
}

func (d *Devices) Exchange(code, name string, now time.Time) (Device, string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	hash := sha256.Sum256([]byte(code))
	if d.expires.IsZero() || !now.Before(d.expires) || subtle.ConstantTimeCompare(hash[:], d.code[:]) != 1 {
		return Device{}, "", ErrPairing
	}
	// Consume even when writing fails; never issue two tokens for one code.
	d.expires = time.Time{}
	d.code = [32]byte{}
	token, err := randomToken()
	if err != nil {
		return Device{}, "", err
	}
	id, err := randomToken()
	if err != nil {
		return Device{}, "", err
	}
	tokenHash := sha256.Sum256([]byte(token))
	device := Device{ID: id, Name: name, TokenHash: hex.EncodeToString(tokenHash[:]), CreatedAt: now.UTC()}
	next := append(append([]Device(nil), d.devices...), device)
	if err := d.save(next); err != nil {
		return Device{}, "", err
	}
	d.devices = next
	return device, token, nil
}

func (d *Devices) Authenticate(token string) (Device, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.authenticate(token)
}

func (d *Devices) authenticate(token string) (Device, bool) {
	hash := sha256.Sum256([]byte(token))
	for _, device := range d.devices {
		stored, err := hex.DecodeString(device.TokenHash)
		if err == nil && subtle.ConstantTimeCompare(hash[:], stored) == 1 {
			device.TokenHash = ""
			return device, true
		}
	}
	return Device{}, false
}

// AuthenticateAndTouch records the latest authenticated connection.
func (d *Devices) AuthenticateAndTouch(token string, now time.Time) (bool, error) {
	_, ok, err := d.AuthenticateDeviceAndTouch(token, now)
	return ok, err
}

func (d *Devices) AuthenticateDeviceAndTouch(token string, now time.Time) (Device, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	device, ok := d.authenticate(token)
	if !ok {
		return Device{}, false, nil
	}
	next := append([]Device(nil), d.devices...)
	for i := range next {
		if next[i].ID == device.ID {
			seen := now.UTC()
			next[i].LastSeenAt = &seen
			break
		}
	}
	if err := d.save(next); err != nil {
		return Device{}, false, err
	}
	d.devices = next
	return device, true, nil
}

// WaitContext atomically authenticates and registers a cancellable long poll.
func (d *Devices) WaitContext(parent context.Context, token string) (context.Context, context.CancelFunc, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	device, ok := d.authenticate(token)
	if !ok {
		return nil, nil, false
	}
	if len(d.waiters[device.ID]) != 0 {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(parent)
	w := &waiter{cancel: cancel}
	if d.waiters[device.ID] == nil {
		d.waiters[device.ID] = make(map[*waiter]struct{})
	}
	d.waiters[device.ID][w] = struct{}{}
	return ctx, func() {
		cancel()
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.waiters[device.ID], w)
	}, true
}

func (d *Devices) List() []Device {
	d.mu.Lock()
	defer d.mu.Unlock()
	result := append([]Device{}, d.devices...)
	for i := range result {
		result[i].TokenHash = ""
	}
	return result
}

func (d *Devices) Revoke(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	next := make([]Device, 0, len(d.devices))
	for _, device := range d.devices {
		if device.ID != id {
			next = append(next, device)
		}
	}
	if len(next) == len(d.devices) {
		return os.ErrNotExist
	}
	if err := d.save(next); err != nil {
		return err
	}
	d.devices = next
	for w := range d.waiters[id] {
		w.cancel()
	}
	delete(d.waiters, id)
	return nil
}

func (d *Devices) save(devices []Device) error {
	data, err := json.Marshal(devices)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(d.path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(d.path), ".devices-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), d.path)
}
