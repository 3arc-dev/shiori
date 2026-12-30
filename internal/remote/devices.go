// Package remote contains the remote gateway's device authentication state.
package remote

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/update"
	"github.com/3arc-dev/shiori/internal/wire"
)

var (
	ErrPairing    = errors.New("pairing code is invalid or expired")
	errDeviceName = errors.New("Use a device name of at most 128 bytes without leading or trailing whitespace or control characters")
	errDenied     = errors.New("the receiving machine declined pairing")
	errRate       = errors.New("retry later or request a new code")
)

type Device = state.RemoteDevice
type Audit = state.RemoteAudit
type auditRecord = state.RemoteAuditRecord

type Pending struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	ExpiresAt time.Time `json:"expiresAt"`
}
type request struct {
	Pending
	ctx  context.Context
	done chan decision
}
type decision struct {
	device Device
	token  string
	err    error
}

type DeviceView struct {
	Device
	Delivery *HistoryDelivery `json:"delivery,omitempty"`
}

type HistoryDelivery struct {
	LastAccess  time.Time `json:"lastAccess"`
	Active      uint32    `json:"active"`
	Batches     uint64    `json:"batches"`
	SentBytes   uint64    `json:"sentBytes"`
	Interrupted uint64    `json:"interrupted"`
	Failed      uint64    `json:"failed"`
}

type Devices struct {
	delivery map[string]*HistoryDelivery
	mu       sync.Mutex
	store    *state.Store
	code     [32]byte
	expires  time.Time
	failures int
	next     time.Time
	pending  *request
	waiters  map[string]map[*waiter]struct{}
	Warn     func(error)
}

type waiter struct {
	cancel   context.CancelFunc
	transfer bool
}

func OpenDevices(store *state.Store) (*Devices, error) {
	if _, err := store.OpenRemoteDevices(); err != nil {
		return nil, err
	}
	return &Devices{store: store, delivery: make(map[string]*HistoryDelivery), waiters: make(map[string]map[*waiter]struct{})}, nil
}

func randomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func (d *Devices) audit(id, method, result string, scope wire.Scope) {
	err := d.store.RemoteAudit().Append(auditRecord{At: time.Now().UTC(), DeviceID: id, Method: method, ResultCode: result, Scope: scope})
	if err != nil && d.Warn != nil {
		d.Warn(err)
	}
}

func (d *Devices) PairCode(now time.Time) (string, error) {
	code, _, err := d.IssuePairCode(now, nil)
	return code, err
}

// IssuePairCode checks and replaces under one lock. A nil token preserves
// unconditional CLI issuance. A code and its pending request have distinct IDs.
func (d *Devices) IssuePairCode(now time.Time, confirmed *string) (string, string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if confirmed != nil {
		var current string
		if now.Before(d.expires) && d.failures < 10 {
			current = base64.RawURLEncoding.EncodeToString(d.code[:])
		} else if p := d.pending; p != nil && p.ctx.Err() == nil && now.Before(p.ExpiresAt) {
			current = p.ID
		}
		if current != "" && current != *confirmed {
			return "", current, nil
		}
	}
	code, err := randomToken()
	if err != nil {
		return "", "", err
	}
	if d.pending != nil {
		d.finish(decision{err: ErrPairing})
	}
	d.code = sha256.Sum256([]byte(code))
	d.expires = now.Add(5 * time.Minute).UTC()
	d.failures = 0
	d.next = time.Time{}
	return code, "", nil
}

// Never hold a device or state lock while waiting for an operator.
func (d *Devices) Request(ctx context.Context, code, name string, now time.Time) (Device, string, error) {
	req, err := d.begin(ctx, code, name, now)
	if err != nil {
		return Device{}, "", err
	}
	timer := time.NewTimer(time.Until(req.ExpiresAt))
	defer timer.Stop()
	select {
	case result := <-req.done:
		return result.device, result.token, result.err
	case <-ctx.Done():
		err = ctx.Err()
	case <-timer.C:
		err = ErrPairing
	}
	// A decision already committing under the lock wins over the timer.
	// Every exit consumes exactly one definitive result from finish.
	d.mu.Lock()
	if d.pending == req {
		d.finish(decision{err: err})
	}
	d.mu.Unlock()
	result := <-req.done
	return result.device, result.token, result.err
}

func ValidDeviceName(name string) bool {
	return name != "" && len(name) <= 128 && utf8.ValidString(name) && strings.TrimSpace(name) == name &&
		strings.IndexFunc(name, func(r rune) bool { return !unicode.IsGraphic(r) && r != 0x200c && r != 0x200d }) < 0
}

func (d *Devices) begin(ctx context.Context, code, name string, now time.Time) (*request, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if now.Before(d.next) || d.failures >= 10 {
		return nil, errRate
	}
	hash := sha256.Sum256([]byte(code))
	if !now.Before(d.expires) || subtle.ConstantTimeCompare(hash[:], d.code[:]) != 1 {
		d.failures++
		d.next = now.Add(time.Second << min(d.failures-1, 5))
		d.audit("", "devices.pair", "unauthorized", "")
		return nil, ErrPairing
	}
	if !ValidDeviceName(name) {
		d.audit("", "devices.pair", "invalid_name", "")
		return nil, errDeviceName
	}
	expires := d.expires
	d.expires = time.Time{}
	d.code = [32]byte{}
	id, err := randomToken()
	if err != nil {
		return nil, err
	}
	d.pending = &request{Pending: Pending{ID: id, Name: name, ExpiresAt: expires}, ctx: ctx, done: make(chan decision, 1)}
	d.audit(id, "devices.pair", "pending", "")
	return d.pending, nil
}

func (d *Devices) Pending() []Pending {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pending == nil || d.pending.ctx.Err() != nil || !time.Now().Before(d.pending.ExpiresAt) {
		return []Pending{}
	}
	return []Pending{d.pending.Pending}
}

func (d *Devices) finish(result decision) {
	status := "approved"
	if result.err != nil {
		status = "rejected"
	}
	d.audit(d.pending.ID, "remote.decide", status, result.device.Scope)
	d.pending.done <- result
	d.pending = nil
}

// Cancel only the code shown in this sheet. Another client may have replaced it.
func (d *Devices) CancelCode(code string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if code == "" || sha256.Sum256([]byte(code)) == d.code {
		d.code = [32]byte{}
		d.expires = time.Time{}
	}
	if code == "" && d.pending != nil {
		d.finish(decision{err: ErrPairing})
	}
}

func (d *Devices) Decide(id string, approve bool, scope wire.Scope) error {
	return d.DecideProjects(id, approve, scope, false)
}

func (d *Devices) DecideProjects(id string, approve bool, scope wire.Scope, allProjects bool) error {
	if allProjects && (!approve || scope != wire.Full) {
		return domain.Invalid("Full access requires an explicit approval")
	}
	if approve && !scope.Covers(wire.ReadOnly) || !approve && scope != "" {
		return domain.Invalid("Select an explicit device scope when approving")
	}
	return d.store.WithDeviceLock(func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		p := d.pending
		if p == nil || p.ID != id {
			return domain.NotFound("No pending pairing with that ID")
		}
		if p.ctx.Err() != nil || !time.Now().Before(p.ExpiresAt) {
			d.finish(decision{err: ErrPairing})
			return domain.ErrConflict
		}
		if !approve {
			d.finish(decision{err: errDenied})
			return nil
		}
		token, err := randomToken()
		if err != nil {
			return err
		}
		hash := sha256.Sum256([]byte(token))
		device := Device{AllProjects: allProjects, ID: id, Name: p.Name, CreatedAt: time.Now().UTC(), Scope: scope, TokenHash: hex.EncodeToString(hash[:])}
		devices, err := d.store.ReadRemoteDevices()
		if err == nil {
			err = d.store.SaveRemoteDevices(append(devices, device))
		}
		if err != nil {
			d.finish(decision{err: err})
			return err
		}
		device.TokenHash = ""
		d.finish(decision{device: device, token: token})
		return nil
	})
}

func (d *Devices) Authenticate(token string) (Device, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	device, ok, _ := d.authenticate(token, time.Time{})
	return device, ok
}

// IssuedHere checks the freshly approved grant against this installation's
// registry, without modifying or claiming the device's last-seen timestamp.
func IssuedHere(store *state.Store, t Target) (bool, error) {
	devices, err := store.ReadRemoteDevices()
	if err != nil {
		return false, err
	}
	for _, device := range devices {
		if device.ID == t.DeviceID {
			hash := sha256.Sum256([]byte(t.Token))
			stored, err := hex.DecodeString(device.TokenHash)
			if err != nil || subtle.ConstantTimeCompare(hash[:], stored) != 1 {
				return false, errors.New("The new device ID matches a local registration but the token does not")
			}
			return true, nil
		}
	}
	return false, nil
}

func (d *Devices) authenticate(token string, now time.Time) (Device, bool, error) {
	if !validToken(token) {
		return Device{}, false, nil
	}
	devices, err := d.store.ReadRemoteDevices()
	if err != nil {
		return Device{}, false, err
	}
	hash := sha256.Sum256([]byte(token))
	for i, device := range devices {
		stored, err := hex.DecodeString(device.TokenHash)
		if err != nil || subtle.ConstantTimeCompare(hash[:], stored) != 1 {
			continue
		}
		if !now.IsZero() {
			seen := now.UTC()
			devices[i].LastSeenAt = &seen
			if err := d.store.SaveRemoteDevices(devices); err != nil {
				return Device{}, false, err
			}
		}
		device.TokenHash = ""
		return device, true, nil
	}
	return Device{}, false, nil
}

func (d *Devices) AuthenticateAndTouch(token string, now time.Time) (bool, error) {
	_, ok, err := d.AuthenticateDeviceAndTouch(token, now)
	return ok, err
}
func (d *Devices) AuthenticateDeviceAndTouch(token string, now time.Time) (Device, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.authenticate(token, now)
}

func (d *Devices) WaitContext(parent context.Context, token string) (context.Context, context.CancelFunc, bool) {
	return d.waitContext(parent, token, false)
}

// A peer may watch while pulling, but cannot reserve a second slot of either kind.
func (d *Devices) waitContext(parent context.Context, token string, transfer bool) (context.Context, context.CancelFunc, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	device, ok, _ := d.authenticate(token, time.Time{})
	if !ok {
		return nil, nil, false
	}
	for w := range d.waiters[device.ID] {
		if w.transfer == transfer {
			return nil, nil, false
		}
	}
	ctx, cancel := context.WithCancel(parent)
	w := &waiter{cancel: cancel, transfer: transfer}
	if d.waiters[device.ID] == nil {
		d.waiters[device.ID] = map[*waiter]struct{}{}
	}
	d.waiters[device.ID][w] = struct{}{}
	return ctx, func() {
		cancel()
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.waiters[device.ID], w)
	}, true
}

func (d *Devices) List() ([]DeviceView, error) {
	devices, err := d.store.ReadRemoteDevices()
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	views := make([]DeviceView, len(devices))
	for i, device := range devices {
		device.TokenHash = ""
		views[i].Device = device
		if current := d.delivery[device.ID]; current != nil {
			snapshot := *current
			views[i].Delivery = &snapshot
		}
	}
	return views, nil
}

// A scope downgrade can free a slot before the canceled handler returns.
func (d *Devices) beginDelivery(id string) *HistoryDelivery {
	d.mu.Lock()
	defer d.mu.Unlock()
	current := d.delivery[id]
	if current == nil {
		current = &HistoryDelivery{}
		d.delivery[id] = current
	}
	current.LastAccess = time.Now().UTC()
	current.Active++
	return current
}

func (d *Devices) Revoke(id string) error { return d.change(id, "", "remote.revoke") }
func (d *Devices) SetScope(id string, scope wire.Scope) error {
	if !scope.Covers(wire.ReadOnly) {
		return domain.Invalid("Unknown device scope")
	}
	return d.change(id, scope, "remote.scope")
}
func (d *Devices) change(id string, scope wire.Scope, method string) error {
	return d.store.WithDeviceLock(func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		devices, err := d.store.ReadRemoteDevices()
		if err != nil {
			return err
		}
		for i, device := range devices {
			if id != device.ID {
				continue
			}
			// Downgrades and revocations take effect even if updater state is
			// unavailable. Clear any stale grant before Full becomes visible.
			if scope == wire.Full && device.Scope != wire.Full {
				if err := update.ForgetGrant(d.store.Root(), id); err != nil {
					return err
				}
			}
			if scope == "" {
				devices = append(devices[:i], devices[i+1:]...)
			} else {
				if scope != wire.Full {
					devices[i].AllProjects = false
				}
				devices[i].Scope = scope
			}
			if err := d.store.SaveRemoteDevices(devices); err != nil {
				return err
			}
			if scope == "" {
				delete(d.delivery, id)
			}
			if !scope.Covers(device.Scope) {
				for w := range d.waiters[id] {
					w.cancel()
				}
				delete(d.waiters, id)
			}
			d.audit(id, method, "ok", scope)
			return nil
		}
		return domain.NotFound("Device not found")
	})
}
