package remote

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

type syncPeer struct {
	target      Target
	watch, pull context.CancelFunc
	idle        chan struct{}
	imported    atomic.Uint64
	stopping    bool
}

type SyncManager struct {
	store *state.Store
	ctx   context.Context
	stop  context.CancelFunc
	mu    sync.Mutex
	peers map[string]*syncPeer
	tasks sync.WaitGroup
	apply ApplyPreferences
	warn  func(error)
}

func StartSync(parent context.Context, store *state.Store, warn func(error), apply ApplyPreferences) *SyncManager {
	ctx, stop := context.WithCancel(parent)
	m := &SyncManager{store: store, apply: apply, warn: warn, ctx: ctx, stop: stop, peers: map[string]*syncPeer{}}
	m.mu.Lock()
	targets, err := ListTargets(store.Root())
	if err != nil {
		warn(err)
	}
	for _, target := range targets {
		t, status, err := m.lookup(target.Name)
		if err != nil {
			warn(err)
			continue
		}
		if status.Enabled {
			m.enable(t)
		}
	}
	m.mu.Unlock()
	m.tasks.Go(m.monitor)
	return m
}

func (m *SyncManager) Close() {
	m.mu.Lock()
	m.stop()
	m.mu.Unlock()
	m.tasks.Wait()
}

// CLI removal also works while the daemon is offline. Cancel an active Watch
// promptly if another process removed or replaced its credential. Publication
// is separately guarded by a shared lock on the target registration.
func (m *SyncManager) monitor() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-tick.C:
			m.mu.Lock()
			for name, p := range m.peers {
				t, err := LoadTarget(m.store.Root(), name)
				if errors.Is(err, ErrUnknownTarget) || err == nil && t != p.target {
					m.forget(name)
				}
			}
			m.mu.Unlock()
		}
	}
}

func (m *SyncManager) forget(name string) {
	if p := m.peers[name]; p != nil {
		if p.watch != nil {
			p.watch()
		}
		if p.pull != nil {
			p.pull()
		}
		delete(m.peers, name)
	}
}

func (m *SyncManager) lookup(name string) (Target, state.SyncStatus, error) {
	t, err := LoadTarget(m.store.Root(), name)
	if err != nil {
		return t, state.SyncStatus{}, err
	}
	status, err := m.store.ReadSyncStatus(t.DeviceID, t.Name, t.MachineID)
	if p := m.peers[name]; p != nil {
		if t != p.target {
			m.forget(name)
		} else {
			status.Running = p.pull != nil
		}
	}
	return t, status, err
}

// Overlay live progress only on responses. A settings write during a pull
// must leave the previous completed count on disk until the pull exits.
func (m *SyncManager) withProgress(status state.SyncStatus) state.SyncStatus {
	if status.Running {
		status.Imported = m.peers[status.Name].imported.Load()
	}
	return status
}

func (m *SyncManager) Status(name string) ([]state.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	targets := []Target{{Name: name}}
	if name == "" {
		var err error
		targets, err = ListTargets(m.store.Root())
		if err != nil {
			return nil, err
		}
	}
	var result []state.SyncStatus
	for _, target := range targets {
		_, status, err := m.lookup(target.Name)
		if err != nil {
			return nil, err
		}
		result = append(result, m.withProgress(status))
	}
	return result, nil
}

func (m *SyncManager) Set(name, deviceID string, enabled bool) (state.SyncStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, status, err := m.lookup(name)
	if err != nil {
		return status, err
	}
	if m.ctx.Err() != nil {
		return status, m.ctx.Err()
	}
	if deviceID != "" && deviceID != t.DeviceID {
		return state.SyncStatus{}, domain.ErrConflict
	}
	status.Enabled = enabled
	if err = m.store.SaveSyncStatus(t.DeviceID, status); err != nil {
		return status, err
	}
	if enabled {
		m.enable(t)
	} else if status.Running {
		// Keep the peer registered until the last in-flight publication
		// is counted. Re-enabling will wait for this pull to drain.
		p := m.peers[name]
		if p.watch != nil {
			p.watch()
			p.watch = nil
		}
		p.stopping = true
		p.pull()
	} else {
		m.forget(name)
	}
	return m.withProgress(status), nil
}

func (m *SyncManager) peer(t Target) *syncPeer {
	if m.peers[t.Name] == nil {
		m.peers[t.Name] = &syncPeer{target: t}
	}
	return m.peers[t.Name]
}

func (m *SyncManager) enable(t Target) {
	p := m.peer(t)
	if p.watch != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	p.watch = cancel
	m.tasks.Go(func() { m.scheduled(ctx, t) })
}

func (m *SyncManager) scheduled(ctx context.Context, t Target) {
	// A generation change is an invalidation, not a reliable history cursor.
	// Keep the periodic pull for missed external writes and offline recovery.
	changes := make(chan struct{}, 1)
	watch := NewClient(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer watch.Close()
		var instance string
		var generation uint64
		reconnecting := false
		for ctx.Err() == nil {
			err := watch.Watch(ctx, func(id string, gen uint64) {
				if reconnecting || instance != "" && (id != instance || generation != gen) {
					select {
					case changes <- struct{}{}:
					default:
					}
				}
				reconnecting = false
				instance, generation = id, gen
			})
			reconnecting = true
			if errors.Is(syncFailure(ctx, err), errPairAgain) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
		}
	}()
	defer func() { <-done }()
	poll := time.NewTicker(5 * time.Minute)
	defer poll.Stop()
	for ctx.Err() == nil {
		_, _ = m.pull(ctx, t.Name, t.DeviceID, &t)
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		case <-changes:
			select {
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
				return
			}
		}
	}
}

func (m *SyncManager) Pull(ctx context.Context, name, deviceID string) (state.SyncStatus, error) {
	return m.pull(ctx, name, deviceID, nil)
}

func (m *SyncManager) pull(request context.Context, name, deviceID string, scheduled *Target) (state.SyncStatus, error) {
	m.mu.Lock()
	// Do not lose a Watch invalidation while a manual pull is downloading
	// an older snapshot. Coalesce updates and recheck the registration after it.
	for scheduled != nil {
		active := m.peers[name]
		if active == nil || active.pull == nil {
			break
		}
		idle := active.idle
		m.mu.Unlock()
		select {
		case <-request.Done():
			return state.SyncStatus{}, request.Err()
		case <-idle:
		}
		m.mu.Lock()
	}
	t, status, err := m.lookup(name)
	if err != nil || m.ctx.Err() != nil || request.Err() != nil {
		m.mu.Unlock()
		return status, errors.Join(err, m.ctx.Err(), request.Err())
	}
	if deviceID != "" && t.DeviceID != deviceID {
		m.mu.Unlock()
		return state.SyncStatus{}, domain.ErrConflict
	}
	if scheduled != nil && (*scheduled != t || !status.Enabled) {
		m.mu.Unlock()
		return status, ErrUnknownTarget
	}
	p := m.peer(t)
	if p.pull != nil {
		m.mu.Unlock()
		return status, fmt.Errorf("%w: History sync is running", domain.ErrConflict)
	}
	ctx, cancel := context.WithTimeout(m.ctx, 30*time.Minute)
	stop := context.AfterFunc(request, cancel)
	p.imported.Store(0)
	p.stopping = false
	p.pull = cancel
	p.idle = make(chan struct{})
	defer close(p.idle)
	m.tasks.Add(1)
	m.mu.Unlock()
	defer m.tasks.Done()
	defer stop()
	defer cancel()
	client := NewClient(t)
	defer client.Close()
	pullErr := client.pullHistory(ctx, m.store, &p.imported)
	if ctx.Err() == nil && !errors.Is(pullErr, errPairAgain) && !errors.Is(pullErr, ErrUnknownTarget) {
		if err := client.pullPreferences(ctx, m.store, m.apply); err != nil && ctx.Err() == nil {
			m.warn(err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p.pull = nil
	if m.peers[name] != p {
		return status, context.Canceled
	}
	if p.watch == nil {
		delete(m.peers, name)
	}
	current, status, err := m.lookup(name)
	if err != nil {
		return status, err
	}
	if current != t {
		return status, ErrUnknownTarget
	}
	if client.syncedPrefix != "" {
		status.MachinePrefix = client.syncedPrefix
	}
	if client.syncedName != "" {
		status.MachineName = client.syncedName
	}
	status.Imported = p.imported.Load()
	if p.stopping {
		return status, errors.Join(context.Canceled, m.store.SaveSyncStatus(t.DeviceID, status))
	}
	status.LastError = ""
	if pullErr == nil {
		status.LastSuccess = time.Now().UTC().Format(time.RFC3339)
	} else {
		status.LastError = pullErr.Error()
		if errors.Is(pullErr, errPairAgain) {
			status.Enabled = false
			m.forget(name)
		}
	}
	return status, errors.Join(pullErr, m.store.SaveSyncStatus(t.DeviceID, status))
}

// Remove only the exact grant selected in the management UI. A name can be
// reused by another process while the confirmation dialog is open.
func (m *SyncManager) Remove(name, deviceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := LoadTarget(m.store.Root(), name)
	if err != nil {
		return err
	}
	if t.DeviceID != deviceID {
		return domain.ErrConflict
	}
	path, err := targetPath(m.store.Root(), name)
	if err != nil {
		return err
	}
	if err := removeTargetFile(path, &t); err != nil {
		return err
	}
	if p := m.peers[name]; p != nil && p.target == t {
		m.forget(name)
	}
	return nil
}
