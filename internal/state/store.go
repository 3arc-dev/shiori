package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/statepath"
	"golang.org/x/sys/unix"
)

type Store struct {
	root        string
	machine     string
	fresh       bool
	mu          sync.Mutex
	loadMu      sync.Mutex // serializes lock-free history reloads within this process
	cached      *Tx
	snap        *historySnapshot
	fullReloads int
	onUpdate    func()
	diskFull    sync.Map // turn ID -> diskFullFinish, visible only to readers
}

type subagentMemo struct {
	grouped       map[string][]SubagentRecord
	err           error
	diagnostic    string
	errorReported bool
}

type Tx struct {
	remoteConfig *os.File
	subagentMemo *subagentMemo
	store        *Store
	history      map[string]historyThread
	applied      map[string]uint64
	replayed     map[string][]batchStamp
	seq          uint64
	damaged      error
	writable     bool
	exclusive    bool
	historyDirty bool
	Diagnostics  []Diagnostic
}

type dirStamp struct {
	exists     bool
	modNano    int64
	changeNano int64
	dev, ino   uint64
	size       int64
}

type historySnapshot struct {
	rootStamp       dirStamp
	draftsStamp     dirStamp
	machines        map[string]dirStamp
	scanStartedNano int64
	verified        bool
	hasRemote       bool
}

type localThread struct {
	Rewind            *pendingRewind            `json:"rewind,omitempty"`
	Fork              *forkPoint                `json:"fork,omitempty"`
	Replies           map[string]replySettings  `json:"replies,omitempty"`
	Metadata          metadata                  `json:"metadata"`
	UpdatedAt         string                    `json:"updatedAt"`
	Cwd               string                    `json:"cwd"`
	AdditionalDirs    []string                  `json:"additionalDirs,omitempty"`
	PermissionMode    string                    `json:"permissionMode"`
	ArchivedAt        json.RawMessage           `json:"archivedAt,omitempty"`
	AvailableCommands []domain.AvailableCommand `json:"availableCommands,omitempty"`
	Model             *string                   `json:"model"`
	Effort            json.RawMessage           `json:"effort,omitempty"`
	Fast              *bool                     `json:"fast,omitempty"`
	SuggestNext       *bool                     `json:"suggestNext,omitempty"`
	SessionID         *string                   `json:"providerSessionId"`
	Draft             *domain.Draft             `json:"draft"`
	Generation        uint64                    `json:"generation"`
}

func DefaultRoot() (string, error) { return statepath.DefaultRoot() }

func Open(root string) (*Store, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"threads", "projects.json", "config.json", "server.json", "allowed-commands.json"} {
		if _, err := os.Lstat(filepath.Join(root, name)); err == nil {
			return nil, errors.New("The state is in a legacy format. Use shiori migrate --from <backup> --to <new-root>")
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	store := &Store{root: root}
	// Fast path for already-initialized state directories: verify layout and
	// machine identity under a shared lock so concurrent readers or short-lived
	// helper processes do not block on or contend for an exclusive lock.
	initialized := false
	err = store.locked(syscall.LOCK_SH, func() error {
		var layout struct {
			Version int `json:"version"`
		}
		layoutErr := readJSON(filepath.Join(root, "layout.json"), &layout, true)
		if errors.Is(layoutErr, os.ErrNotExist) {
			return nil
		}
		if layoutErr != nil || layout.Version != version {
			return errors.New("layout.json is invalid or uses an unsupported version")
		}
		var machine struct {
			ID string `json:"id"`
		}
		machineErr := readJSON(filepath.Join(root, "local", "machine.json"), &machine, true)
		if machineErr != nil || !domain.ValidMachineID(machine.ID) {
			return errors.New("machine.json is invalid or missing")
		}
		store.machine = machine.ID
		initialized = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	if initialized {
		return store, nil
	}
	err = store.withLock(func() error {
		var layout struct {
			Version int `json:"version"`
		}
		layoutFile := filepath.Join(root, "layout.json")
		layoutErr := readJSON(layoutFile, &layout, true)
		newLayout := errors.Is(layoutErr, os.ErrNotExist)
		if newLayout {
			entries, err := os.ReadDir(root)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				switch entry.Name() {
				case "local", "history":
				default:
					return errors.New("The state is incomplete or uses a legacy format. Use shiori migrate --from <backup> --to <new-root>")
				}
			}
		} else if layoutErr != nil || layout.Version != version {
			return errors.New("layout.json is invalid or uses an unsupported version")
		}
		machineFile := filepath.Join(root, "local", "machine.json")
		var machine struct {
			ID string `json:"id"`
		}
		machineErr := readJSON(machineFile, &machine, true)
		if newLayout && errors.Is(machineErr, os.ErrNotExist) {
			// Never mint a new identity over existing history or local state.
			for _, dir := range []string{filepath.Join(root, "history"), filepath.Join(root, "local")} {
				entries, err := os.ReadDir(dir)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				for _, entry := range entries {
					if filepath.Base(dir) == "local" && entry.Name() == "locks" || strings.HasPrefix(entry.Name(), ".shiori-tmp-") {
						continue
					}
					return errors.New("machine.json is missing from the existing state")
				}
			}
			var err error
			machine.ID, err = domain.NewID()
			if err != nil {
				return err
			}
			if err := writeJSON(machineFile, machine, true); err != nil {
				return err
			}
			store.fresh = true
		} else if machineErr != nil || !domain.ValidMachineID(machine.ID) {
			return errors.New("machine.json is invalid or missing")
		}
		store.machine = machine.ID
		if newLayout {
			if err := os.MkdirAll(filepath.Join(root, "history", machine.ID), 0700); err != nil {
				return err
			}
			if err := syncDir(filepath.Join(root, "history")); err != nil {
				return err
			}
			layout.Version = version
			return writeJSON(layoutFile, layout, true)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return store, nil
}

func (s *Store) MachineID() string { return s.machine }

// FreshlyCreated reports whether Open minted a new identity for an empty
// directory instead of finding existing state.
func (s *Store) FreshlyCreated() bool   { return s.fresh }
func (s *Store) CompletionFile() string { return filepath.Join(s.root, "events", "completions.jsonl") }

// AppendDaemonLog is called by the daemon while it holds the serve lock.
func (s *Store) AppendDaemonLog(entry []byte) error {
	const maxSize = 1 << 20
	path := filepath.Join(s.root, "local", "daemon.log")
	file, err := openNoFollow(path, syscall.O_CREAT|syscall.O_WRONLY|syscall.O_APPEND)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0077 != 0 {
		return errors.New("Daemon log permissions grant access to users other than the owner")
	}
	if info.Size()+int64(len(entry)) > maxSize {
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
		file, err = openNoFollow(path, syscall.O_CREAT|syscall.O_WRONLY|syscall.O_APPEND)
		if err != nil {
			return err
		}
		defer file.Close()
	}
	_, err = file.Write(entry)
	return err
}

func (s *Store) withLock(operation func() error) error {
	return s.locked(syscall.LOCK_EX, operation)
}

func (s *Store) locked(mode int, operation func() error) error {
	return s.lockedFile("state.lock", mode, operation)
}

// withConfigLock and lockedConfig coordinate local/config.json,
// local/projects.json, and local/judge-generation.json independently of
// state.lock so history I/O cannot stall judge checks or project metadata.
// Lock ordering invariant: whenever both locks are held, state.lock must be
// acquired before config.lock.
func (s *Store) withConfigLock(operation func() error) error {
	return s.lockedConfig(syscall.LOCK_EX, operation)
}

func (s *Store) lockedConfig(mode int, operation func() error) error {
	return s.lockedFile("config.lock", mode, operation)
}

func (s *Store) lockedFile(name string, mode int, operation func() error) error {
	file, err := s.lockFile(name, mode)
	if err != nil {
		return err
	}
	defer file.Close()
	return operation()
}

func (s *Store) lockFile(name string, mode int) (*os.File, error) {
	dir := filepath.Join(s.root, "local", "locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	file, err := openNoFollow(filepath.Join(dir, name), syscall.O_CREAT|syscall.O_RDWR|syscall.O_NONBLOCK)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(file.Fd()), mode)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// Read uses a shared filesystem lock; Update serializes writers.
func (s *Store) Read(operation func(*Tx) error) error {
	return s.transaction(readState, operation)
}

// SetUpdateObserver installs an in-process notification for committed writes.
func (s *Store) SetUpdateObserver(observer func()) {
	s.mu.Lock()
	s.onUpdate = observer
	s.mu.Unlock()
}

func (s *Store) Update(operation func(*Tx) error) error {
	err := s.transaction(writeState, operation)
	if err == nil {
		s.notifyUpdate()
	}
	return err
}

func (s *Store) notifyUpdate() {
	s.mu.Lock()
	observer := s.onUpdate
	s.mu.Unlock()
	if observer != nil {
		observer()
	}
}

type transactionMode int

const (
	readState transactionMode = iota
	writeState
	receiveHistory
)

func (tx *Tx) runOperation(operation func(*Tx) error) error {
	defer func() {
		if tx.remoteConfig != nil {
			tx.remoteConfig.Close()
			tx.remoteConfig = nil
		}
	}()
	return operation(tx)
}

func (s *Store) transaction(access transactionMode, operation func(*Tx) error) error {
	write := access != readState
	// Warm the history cache outside state.lock so cold starts never hold the
	// cross-process lock while replaying thousands of history files.
	s.mu.Lock()
	needPreload := !s.cacheReady()
	s.mu.Unlock()
	if needPreload {
		if err := s.preloadCache(false); err != nil {
			return err
		}
	}

	mode := syscall.LOCK_SH
	if write {
		mode = syscall.LOCK_EX
	}

	const maxPreloadRetries = 1
	for attempt := 0; ; attempt++ {
		var needUnlockedReload bool
		err := s.locked(mode, func() error {
			s.mu.Lock()
			if attempt < maxPreloadRetries {
				ok, err := s.ensureCacheIncremental()
				if err != nil {
					s.mu.Unlock()
					return err
				}
				if !ok {
					s.mu.Unlock()
					needUnlockedReload = true
					return nil
				}
			} else {
				if err := s.ensureCache(); err != nil {
					s.mu.Unlock()
					return err
				}
			}
			baseHadDiagnostics := len(s.cached.Diagnostics) > 0
			snapshot := *s.cached
			snapshot.Diagnostics = append([]Diagnostic(nil), s.cached.Diagnostics...)
			snapshot.writable = access == writeState
			snapshot.exclusive = false
			snapshot.historyDirty = false
			tx := &snapshot
			if write {
				// Keep the cached read snapshot immutable when the writer
				// applies an update to its history map.
				tx.history = maps.Clone(snapshot.history)
				tx.applied = maps.Clone(snapshot.applied)
				tx.replayed = maps.Clone(snapshot.replayed)
			}
			s.mu.Unlock()
			if access == writeState {
				if err := tx.checkWriter(); err != nil {
					return err
				}
			}
			err := tx.runOperation(operation)
			if write {
				s.mu.Lock()
				if err == nil && tx.damaged == nil && !baseHadDiagnostics {
					if tx.historyDirty {
						tx.writable = false
						tx.subagentMemo = nil
						// History itself is healthy; do not leak transient operation
						// diagnostics (such as run or subagent warnings) into future reads.
						tx.Diagnostics = nil
						if snap, snapErr := s.captureSnapshot(true, tx.hasRemoteThreads()); snapErr == nil {
							s.cached, s.snap = tx, snap
						} else {
							s.cached, s.snap = nil, nil
						}
					}
					// When !tx.historyDirty, s.cached is unchanged and remains valid.
				} else if tx.historyDirty {
					s.cached, s.snap = nil, nil
				}
				// When err != nil and !tx.historyDirty (e.g. ErrConflict or ErrInvalid
				// before appending history), s.cached was never mutated and stays valid.
				s.mu.Unlock()
			}
			return err
		})
		if err != nil || !needUnlockedReload {
			return err
		}
		if err := s.preloadCache(true); err != nil {
			return err
		}
	}
}

const dirStatFreshWindow = 2 * time.Second

func readDirStamp(path string) (dirStamp, error) {
	var st unix.Stat_t
	err := unix.Lstat(path, &st)
	if errors.Is(err, os.ErrNotExist) {
		return dirStamp{}, nil
	}
	if err != nil {
		return dirStamp{}, err
	}
	return dirStamp{
		exists: true, modNano: st.Mtim.Nano(), changeNano: st.Ctim.Nano(),
		dev: uint64(st.Dev), ino: st.Ino, size: st.Size,
	}, nil
}

func (d dirStamp) unchangedAndSettled(prev dirStamp, nowNano int64) bool {
	if d != prev {
		return false
	}
	if !d.exists {
		return true
	}
	return nowNano-max(d.modNano, d.changeNano) > int64(dirStatFreshWindow)
}

func (snap *historySnapshot) machineUnchanged(id string, st dirStamp, nowNano int64) bool {
	prev, ok := snap.machines[id]
	if !snap.verified || !ok || st != prev {
		return false
	}
	if st.unchangedAndSettled(prev, nowNano) {
		return true
	}
	// Linux can assign the same sub-millisecond timestamp throughout a
	// kernel tick. Require a scan that *started* after that tick, not just
	// a later read. Keep the full window for coarse or restored mtimes.
	const tickGuard = 20 * time.Millisecond
	return st.modNano == st.changeNano && st.changeNano%int64(time.Millisecond) != 0 &&
		min(snap.scanStartedNano, nowNano)-st.changeNano > int64(tickGuard)
}

// localDraftConflictsWithRemote reports whether any local thread file collides
// with a thread already replayed from a remote machine namespace.
func (s *Store) localDraftConflictsWithRemote(cached *Tx) (bool, error) {
	if cached == nil {
		return false, nil
	}
	drafts, err := os.ReadDir(filepath.Join(s.root, "local", "threads"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, draft := range drafts {
		name := draft.Name()
		if strings.HasPrefix(name, ".shiori-tmp-") {
			continue
		}
		id, ok := strings.CutSuffix(name, ".json")
		if !ok || !domain.ValidID(id) {
			continue
		}
		if h := cached.history[id]; h.thread.ID != "" && h.thread.OwnerMachineID != s.machine {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) captureSnapshot(verified, hasRemote bool) (*historySnapshot, error) {
	root := filepath.Join(s.root, "history")
	rootStamp, err := readDirStamp(root)
	if err != nil {
		return nil, err
	}
	var draftsStamp dirStamp
	if hasRemote {
		draftsStamp, err = readDirStamp(filepath.Join(s.root, "local", "threads"))
		if err != nil {
			return nil, err
		}
	}
	dirs, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	machines := map[string]dirStamp{}
	for _, dir := range dirs {
		if !dir.IsDir() || !domain.ValidMachineID(dir.Name()) {
			continue
		}
		st, err := readDirStamp(filepath.Join(root, dir.Name()))
		if err != nil {
			return nil, err
		}
		machines[dir.Name()] = st
	}
	return &historySnapshot{
		rootStamp:   rootStamp,
		draftsStamp: draftsStamp,
		machines:    machines,
		verified:    verified,
		hasRemote:   hasRemote,
	}, nil
}

// Gaps and stray entries can only be repaired by changing a directory.
// Re-read other failures on the next transaction to detect repairs in place.
func (s *Store) cacheReady() bool {
	if s.cached == nil || s.snap == nil {
		return false
	}
	for _, d := range s.cached.Diagnostics {
		if d.Reason != missingHistorySequence && d.Reason != strayHistoryFile {
			return false
		}
	}
	return true
}

// preloadCache replays history without holding state.lock or s.mu. The result
// is marked unverified so the subsequent locked transaction always validates
// and incrementally catches up before exposing it to callers.
func (s *Store) preloadCache(force bool) error {
	s.loadMu.Lock()
	defer s.loadMu.Unlock()

	if !force {
		s.mu.Lock()
		ready := s.cacheReady()
		s.mu.Unlock()
		if ready {
			return nil
		}
	}

	// For a non-contiguous namespace, validate the directories against their
	// state *before* replay. A fill during replay must invalidate the result.
	snap, err := s.captureSnapshot(false, true)
	if err != nil {
		return err
	}
	tx := &Tx{store: s, history: map[string]historyThread{}, applied: map[string]uint64{}, exclusive: true}
	if err := tx.loadHistory(); err != nil {
		return err
	}
	tx.exclusive = false
	if len(tx.Diagnostics) == 0 {
		snap, err = s.captureSnapshot(false, tx.hasRemoteThreads())
		if err != nil {
			return err
		}
	}
	s.mu.Lock()
	if force || !s.cacheReady() {
		s.cached, s.snap = tx, snap
		s.fullReloads++
	}
	s.mu.Unlock()
	return nil
}

// ensureCacheIncremental verifies or incrementally updates the in-memory
// history snapshot while holding s.mu and at least a shared flock on state.lock.
// It returns ok=false when a full replay is needed.
func (s *Store) ensureCacheIncremental() (bool, error) {
	nowNano := time.Now().UnixNano()
	if s.cached != nil && s.snap != nil {
		if len(s.cached.Diagnostics) != 0 {
			current, err := s.captureSnapshot(false, true)
			if err != nil {
				return false, err
			}
			return current.rootStamp == s.snap.rootStamp && current.draftsStamp == s.snap.draftsStamp &&
				maps.Equal(current.machines, s.snap.machines), nil
		}
		if s.fastUnchanged(nowNano) {
			return true, nil
		}
		return s.tryIncremental(nowNano)
	}
	return false, nil
}

// ensureCache verifies or incrementally updates the in-memory history snapshot
// while holding s.mu and at least a shared flock on state.lock, falling back to
// a full replay under the lock if incremental catch-up cannot proceed.
func (s *Store) ensureCache() error {
	if ok, err := s.ensureCacheIncremental(); err != nil {
		return err
	} else if ok {
		return nil
	}
	tx := &Tx{store: s, history: map[string]historyThread{}, applied: map[string]uint64{}, exclusive: true}
	if err := tx.loadHistory(); err != nil {
		return err
	}
	tx.exclusive = false
	snap, err := s.captureSnapshot(true, tx.hasRemoteThreads() || len(tx.Diagnostics) > 0)
	if err != nil {
		return err
	}
	s.cached, s.snap = tx, snap
	s.fullReloads++
	return nil
}

func (s *Store) fastUnchanged(nowNano int64) bool {
	if !s.snap.verified {
		return false
	}
	root := filepath.Join(s.root, "history")
	rootStamp, err := readDirStamp(root)
	if err != nil || !rootStamp.unchangedAndSettled(s.snap.rootStamp, nowNano) {
		return false
	}
	if s.snap.hasRemote {
		draftsStamp, err := readDirStamp(filepath.Join(s.root, "local", "threads"))
		if err != nil || !draftsStamp.unchangedAndSettled(s.snap.draftsStamp, nowNano) {
			return false
		}
	}
	for machineID := range s.snap.machines {
		st, err := readDirStamp(filepath.Join(root, machineID))
		if err != nil || !s.snap.machineUnchanged(machineID, st, nowNano) {
			return false
		}
	}
	return true
}

func (s *Store) tryIncremental(nowNano int64) (bool, error) {
	root := filepath.Join(s.root, "history")
	rootStamp, err := readDirStamp(root)
	if err != nil {
		return false, err
	}
	hasRemote := s.snap.hasRemote
	var draftsStamp dirStamp
	if hasRemote {
		draftsStamp, err = readDirStamp(filepath.Join(s.root, "local", "threads"))
		if err != nil {
			return false, err
		}
		if !s.snap.verified || !draftsStamp.unchangedAndSettled(s.snap.draftsStamp, nowNano) {
			conflict, err := s.localDraftConflictsWithRemote(s.cached)
			if err != nil {
				return false, err
			}
			if conflict {
				return false, nil
			}
		}
	}
	dirs, err := os.ReadDir(root)
	if err != nil {
		return false, err
	}
	seenMachines := map[string]dirStamp{}
	for _, dir := range dirs {
		name := dir.Name()
		if name == ".stfolder" || strings.HasPrefix(name, ".shiori-tmp-") {
			continue
		}
		if !dir.IsDir() || !domain.ValidMachineID(name) {
			return false, nil
		}
		st, err := readDirStamp(filepath.Join(root, name))
		if err != nil {
			return false, err
		}
		seenMachines[name] = st
	}
	// If any previously seen machine directory vanished, fall back to full replay.
	for machineID := range s.snap.machines {
		if _, ok := seenMachines[machineID]; !ok {
			return false, nil
		}
	}
	var next *Tx
	cloneTx := func() *Tx {
		if next == nil {
			copied := *s.cached
			copied.history = maps.Clone(s.cached.history)
			copied.applied = maps.Clone(s.cached.applied)
			copied.replayed = maps.Clone(s.cached.replayed)
			copied.Diagnostics = append([]Diagnostic(nil), s.cached.Diagnostics...)
			next = &copied
		}
		return next
	}
	// Process own machine first so local namespace always takes precedence,
	// matching loadHistory().
	machineOrder := make([]string, 0, len(seenMachines))
	if _, ok := seenMachines[s.machine]; ok {
		machineOrder = append(machineOrder, s.machine)
	}
	for machineID := range seenMachines {
		if machineID != s.machine {
			machineOrder = append(machineOrder, machineID)
		}
	}
	for _, machineID := range machineOrder {
		st := seenMachines[machineID]
		if s.snap.machineUnchanged(machineID, st, nowNano) {
			continue
		}
		dir := filepath.Join(root, machineID)
		// The continuity check only needs names, in any order.
		directory, err := os.Open(dir)
		if err != nil {
			return false, nil
		}
		names, err := directory.Readdirnames(-1)
		directory.Close()
		if err != nil {
			return false, nil
		}
		prevSeq := s.cached.applied[machineID]
		var count, maxSeq uint64
		for _, name := range names {
			if strings.HasPrefix(name, ".shiori-tmp-") {
				continue
			}
			seq, ok := parseCanonicalSeq(name)
			if !ok {
				return false, nil
			}
			count++
			if seq > maxSeq {
				maxSeq = seq
			}
		}
		// Only pure contiguous appends (1..maxSeq with maxSeq >= prevSeq) can be
		// applied incrementally; gaps, deletions, or conflicts fall back to full replay.
		if count != maxSeq || maxSeq < prevSeq {
			return false, nil
		}
		if maxSeq == prevSeq {
			continue
		}
		target := cloneTx()
		own := machineID == s.machine
		for seq := prevSeq + 1; seq <= maxSeq; seq++ {
			if ok, _ := target.applySeqFile(dir, machineID, seq, fileName(seq), own); !ok {
				return false, nil
			}
			target.applied[machineID] = seq
			if own {
				target.seq = seq
			}
		}
		if !own {
			hasRemote = true
		}
	}
	if hasRemote && !s.snap.hasRemote {
		draftsStamp, err = readDirStamp(filepath.Join(s.root, "local", "threads"))
		if err != nil {
			return false, err
		}
	}
	if next != nil {
		s.cached = next
	}
	s.snap = &historySnapshot{
		rootStamp:       rootStamp,
		draftsStamp:     draftsStamp,
		machines:        seenMachines,
		scanStartedNano: nowNano,
		verified:        true,
		hasRemote:       hasRemote,
	}
	return true, nil
}

func openNoFollow(path string, flag int) (*os.File, error) {
	fd, err := syscall.Open(path, flag|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("Expected a regular file")
	}
	return f, nil
}

func readFile(path string) ([]byte, error) {
	f, err := openNoFollow(path, syscall.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func readJSON(path string, result any, strict bool) error {
	data, err := readFile(path)
	if err != nil {
		return err
	}
	if !utf8.Valid(data) {
		return errors.New("Expected UTF-8 JSON")
	}
	return decodeJSON(data, result, strict)
}

func decodeJSON(data []byte, result any, strict bool) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if strict {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(result); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("Unexpected data after the JSON value")
	}
	return nil
}

func writeJSON(path string, value any, immutable bool) error {
	data, err := marshalLine(value)
	if err != nil {
		return err
	}
	return writeFile(path, data, immutable)
}

func marshalLine(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	return append(data, '\n'), err
}

func writeFile(path string, data []byte, immutable bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".shiori-tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if immutable {
		err = publish(file.Name(), path)
	} else {
		err = os.Rename(file.Name(), path)
	}
	if err != nil {
		return err
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return syncDir(filepath.Dir(path))
}

func (s *Store) localFile(id string) string {
	return filepath.Join(s.root, "local", "threads", id+".json")
}

func (tx *Tx) localFile(id string) string {
	return tx.store.localFile(id)
}

func (s *Store) readLocalRaw(id string) (*localThread, error) {
	var local localThread
	err := readJSON(s.localFile(id), &local, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !domain.ValidProvider(local.Metadata.Provider) || !domain.ValidRepoKey(local.Metadata.RepoKey) ||
		!domain.ValidTime(local.Metadata.CreatedAt) || !domain.ValidTime(local.UpdatedAt) || !domain.ValidTimeJSON(local.ArchivedAt) ||
		!filepath.IsAbs(local.Cwd) || !domain.ValidMode(local.PermissionMode) ||
		!domain.ValidModel(local.Model) || !domain.ValidEffortJSON(local.Effort) ||
		!domain.ValidSession(local.Metadata.Provider, local.SessionID) ||
		(local.Draft != nil && (local.Generation == 0 || !domain.ValidDraft(*local.Draft) ||
			!domain.ValidAttachments(local.Draft.Attachments) ||
			local.Draft.Provider != local.Metadata.Provider)) {
		return nil, fmt.Errorf("Invalid local session %s", id)
	}
	for _, dir := range local.AdditionalDirs {
		if !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("Invalid additional directory for local session %s", id)
		}
	}
	return &local, nil
}

// LocalThreadCanCreateDraft reports whether a local thread's permission mode
// allows creating new drafts from an MCP tool call by inspecting only the
// machine-local thread settings under a shared lock, without loading history.
func (s *Store) LocalThreadCanCreateDraft(id string) (bool, error) {
	if !domain.ValidID(id) {
		return false, domain.Invalid("Invalid session ID")
	}
	var allowed bool
	err := s.locked(syscall.LOCK_SH, func() error {
		local, err := s.readLocalRaw(id)
		if err != nil || local == nil {
			return err
		}
		allowed = domain.CanCreateRunDraft(local.PermissionMode)
		return nil
	})
	return allowed, err
}

func (tx *Tx) readLocal(id string) (*localThread, error) {
	// After the history link but before the receipt, a crash may leave a
	// fully written draft. Hide it from readers and all tx.owned mutations.
	if h := tx.history[id]; h.handoff != nil && h.thread.OwnerMachineID == tx.store.machine && h.generation == 0 {
		r, err := tx.incoming(h.handoff.HandoffID)
		if err != nil {
			return nil, err
		}
		if r.Link != *h.handoff {
			return nil, domain.ErrConflict
		}
		if r.Prepared != nil {
			return nil, nil
		}
	}
	local, err := tx.store.readLocalRaw(id)
	if err != nil || local == nil {
		return local, err
	}
	// The replacement start and its cutoff commit in the same history batch.
	if local.Rewind != nil && local.Rewind.BaseGeneration != tx.history[id].generation {
		// A remote replacement consumes only the rewind draft. Restore the
		// owner's independent draft after publication, also on crash replay.
		if local.Rewind.RestoreDraft {
			previous := local.Rewind.Previous
			local.Draft = &previous
			local.Generation++
		}
		local.Rewind = nil
	}
	return local, nil
}

func (tx *Tx) requireWrite() error {
	if !tx.writable {
		return domain.ErrReadOnly
	}
	if tx.damaged != nil {
		return tx.damaged
	}
	return nil
}

func (tx *Tx) owned(id string) (historyThread, *localThread, error) {
	if err := tx.requireWrite(); err != nil {
		return historyThread{}, nil, err
	}
	if !domain.ValidID(id) {
		return historyThread{}, nil, errors.New("Invalid session ID")
	}
	h := tx.history[id]
	if h.deleted {
		return h, nil, domain.ErrNotFound
	}
	if h.thread.ID != "" && h.thread.OwnerMachineID != tx.store.machine {
		return h, nil, domain.ErrReadOnly
	}
	local, err := tx.readLocal(id)
	if err != nil {
		return h, nil, err
	}
	if local == nil {
		if h.thread.ID != "" {
			return h, nil, errors.New("Local session settings are missing")
		}
		return h, nil, domain.ErrNotFound
	}
	return h, local, nil
}

// ReadThread resolves a session reference and returns its detail and projects
// using the same active IDs for resolution and display.
func (tx *Tx) ReadThread(ref string) (domain.Thread, []domain.Project, error) {
	lookup, err := tx.lookupThread(ref)
	if err != nil {
		return domain.Thread{}, nil, err
	}
	projects, err := tx.Projects()
	if err != nil {
		return domain.Thread{}, nil, err
	}
	t, err := tx.getThread(lookup, projects)
	return t, projects, err
}

func (tx *Tx) Get(id string, projects []domain.Project) (domain.Thread, error) {
	return tx.getThread(threadLookup{id: id}, projects)
}

func (tx *Tx) getThread(lookup threadLookup, projects []domain.Project) (domain.Thread, error) {
	t, err := tx.get(lookup.id, projects, listFiles{})
	if err != nil {
		return t, err
	}
	tx.applySharedHandoffs([]*domain.Thread{&t})
	tx.applySubagentLinks([]*domain.Thread{&t})
	if lookup.active == nil {
		lookup.active, err = tx.activeThreadIDSet()
		if err != nil {
			return t, nil
		}
	}
	if lookup.prefixes == nil {
		lookup.prefixes = tx.store.uniquePrefixes()
	}
	t.OwnerPrefix = lookup.prefixes[t.OwnerMachineID]
	t.ShortID = tx.shortID(lookup)
	return t, nil
}

// A nil set means the directory was not checked or could not be searched.
// In that case let the usual file read report any errors.
type sessionFileSet map[string]bool

func sessionFiles(dir string) sessionFileSet {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return sessionFileSet{}
	}
	if err != nil || unix.Access(dir, unix.X_OK) != nil {
		return nil
	}
	files := make(sessionFileSet, len(entries))
	for _, entry := range entries {
		// Fold only for the presence check. Open the original path so the
		// filesystem still decides whether a case mismatch is a match.
		if id, ok := strings.CutSuffix(strings.ToLower(entry.Name()), ".json"); ok {
			files[id] = true
		}
	}
	return files
}

func (files sessionFileSet) mayContain(id string) bool {
	return files == nil || files[strings.ToLower(id)]
}

type listFiles struct {
	handoffs, children, queues, recovery sessionFileSet
}

func (tx *Tx) get(id string, projects []domain.Project, files listFiles) (domain.Thread, error) {
	if !domain.ValidID(id) {
		return domain.Thread{}, errors.New("Invalid session ID")
	}
	h := tx.history[id]
	if h.deleted {
		return domain.Thread{}, domain.ErrNotFound
	}
	t := h.thread
	if t.ID != "" && t.OwnerMachineID != tx.store.machine {
		t.ReadOnly = true
		t.ArchiveExpired = archiveExpired(t, time.Now(), ArchiveDays())
		for _, project := range projects {
			if h.repoKey != "" && project.RepoKey == h.repoKey {
				if t.Cwd != "" {
					t.Cwd = ""
					break
				}
				t.Cwd = project.Cwd
			}
		}
		return t, nil
	}
	local, err := tx.readLocal(id)
	if err != nil {
		return t, err
	}
	if local == nil && t.ID == "" {
		return t, domain.ErrNotFound
	}
	if local == nil && h.handoff != nil {
		t.ReadOnly = true
	}
	if local != nil {
		if t.ID == "" {
			t = domain.Thread{
				ID: id, Title: local.Metadata.Title, Provider: local.Metadata.Provider,
				CreatedAt: local.Metadata.CreatedAt, UpdatedAt: local.UpdatedAt,
				OwnerMachineID: tx.store.machine, Status: "draft", Turns: []domain.Turn{},
				ArchivedAt: local.ArchivedAt, AvailableCommands: local.AvailableCommands,
			}
			if local.Fork != nil {
				if err := tx.inheritReplies(&t, *local.Fork); err != nil {
					return t, err
				}
			}
		} else if local.Metadata.Provider != t.Provider {
			t.Provider = local.Metadata.Provider
			if local.SessionID == nil {
				t.AvailableCommands = local.AvailableCommands
			}
		}
		t.Cwd, t.AdditionalDirs, t.PermissionMode = local.Cwd, local.AdditionalDirs, local.PermissionMode
		t.Model, t.Effort, t.Fast, t.ProviderSessionID = local.Model, local.Effort, local.Fast, local.SessionID
		if local.Rewind != nil {
			t.RewindTurnID = local.Rewind.TurnID
			t.Turns, err = beforePrompt(t.Turns, t.RewindTurnID)
			if err != nil {
				return t, err
			}
			t.Status, t.Error, t.ErrorKind, t.ErrorResetAt = "idle", "", "", ""
			t.AvailableCommands = nil
		}
		if local.Draft != nil && local.Generation > h.generation {
			t.Draft = local.Draft
			t.DraftGeneration = local.Generation
			if local.UpdatedAt > t.UpdatedAt {
				t.UpdatedAt = local.UpdatedAt
			}
		}
	}
	// Populate handoff links at read time from local files.
	from, children, err := tx.handoffLinks(id, files)
	if err != nil {
		return t, err
	}
	t.HandoffFrom, t.HandoffTo = from, children
	// Populate the pending message queue at read time from local files.
	if files.queues.mayContain(id) {
		queued, err := tx.loadQueue(id)
		if err != nil {
			return t, err
		}
		t.QueuedMessages = queued
	}
	// Populate crash recovery state at read time from local files.
	if files.recovery.mayContain(id) {
		recovery, err := tx.crashRecovery(id)
		if err != nil {
			return t, err
		}
		if t.RewindTurnID == "" {
			t.CrashRecovery = recovery
		}
	}
	if t.Running() {
		run, err := tx.run(id)
		if err != nil {
			return t, err
		}
		if run != nil {
			if !tx.writable {
				if pending, ok := tx.store.diskFull.Load(run.TurnID); ok {
					f := pending.(diskFullFinish)
					h.thread = t
					h.thread.Turns = slices.Clone(t.Turns)
					if err := h.applyChange(batch{}, change{Kind: "events", Events: f.eventsFor(h)}); err != nil {
						return t, err
					}
					err := h.applyChange(batch{}, change{Kind: "finish", Finish: &f.end})
					return h.thread, err
				}
			}
			t.RunnerPID, t.RunnerStartedAt = run.Owner.PID, run.Owner.StartedAt
		}
	}
	return t, nil
}

func (tx *Tx) List(projects []domain.Project) ([]domain.Thread, error) {
	ids, err := tx.activeThreadIDs()
	if err != nil {
		return nil, err
	}
	files := listFiles{
		handoffs: sessionFiles(tx.handoffDir()),
		children: sessionFiles(filepath.Dir(tx.handoffChildFile("x"))),
		queues:   sessionFiles(filepath.Dir(tx.queueFile("x"))),
		recovery: sessionFiles(tx.crashRecoveryDir()),
	}
	threads := []domain.Thread{}
	for _, id := range ids {
		t, err := tx.get(id, projects, files)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: tx.store.machine, Reason: err.Error()})
			if t.ID == "" {
				continue
			}
		}
		threads = append(threads, t)
	}
	linked := make([]*domain.Thread, len(threads))
	for i := range threads {
		linked[i] = &threads[i]
	}
	tx.applySharedHandoffs(linked)
	tx.applySubagentLinks(linked)
	prefixes := tx.store.uniquePrefixes()
	shorts := tx.shortIDs(ids, prefixes)
	for i := range threads {
		threads[i].OwnerPrefix = prefixes[threads[i].OwnerMachineID]
		threads[i].ShortID = shorts[threads[i].ID]
	}
	sort.Slice(threads, func(i, j int) bool {
		if threads[i].UpdatedAt == threads[j].UpdatedAt {
			return threads[i].ID < threads[j].ID
		}
		return threads[i].UpdatedAt > threads[j].UpdatedAt
	})
	return threads, nil
}

func ArchiveDays() float64 {
	days, err := strconv.ParseFloat(os.Getenv("SHIORI_ARCHIVE_RETENTION_DAYS"), 64)
	if err != nil || days <= 0 || math.IsNaN(days) || math.IsInf(days, 0) {
		return 30
	}
	return days
}

func archiveExpired(t domain.Thread, now time.Time, days float64) bool {
	value := domain.StringValue(t.ArchivedAt)
	if value == nil || t.Running() {
		return false
	}
	date, err := time.Parse(time.RFC3339Nano, *value)
	return err == nil && now.Sub(date).Hours()/24 >= days
}

func (tx *Tx) threadPinsPath() string {
	return filepath.Join(tx.store.root, "local", "pinned-threads.json")
}

func (tx *Tx) threadPins() ([]string, error) {
	var ids []string
	if err := readJSON(tx.threadPinsPath(), &ids, true); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("could not read pinned sessions: %w", err)
	}
	return ids, nil
}

// When auto-archive.json is absent, keep the five newest unpinned sessions
// per project (cwd) and sessions updated within 24 hours. Pins are always kept.
const (
	AutoArchiveKeep  = 5
	AutoArchiveHours = 24 * time.Hour
)

type autoArchiveSettings struct {
	Keep  int `json:"keep"`
	Hours int `json:"hours"`
}

func (tx *Tx) AutoArchive(now time.Time) error {
	_, err := tx.autoArchive(now)
	return err
}

func (tx *Tx) AutoArchiveAndSweep(now time.Time, days float64) error {
	threads, err := tx.autoArchive(now)
	if err != nil || threads == nil {
		return errors.Join(err, tx.Sweep(now, days))
	}
	return tx.sweep(threads, now, days)
}

// autoArchive returns the list for reuse only if no archive writes were attempted.
func (tx *Tx) autoArchive(now time.Time) ([]domain.Thread, error) {
	var settings autoArchiveSettings
	path := filepath.Join(tx.store.root, "local", "auto-archive.json")
	if err := readJSON(path, &settings, true); errors.Is(err, os.ErrNotExist) {
		settings = autoArchiveSettings{Keep: AutoArchiveKeep, Hours: int(AutoArchiveHours / time.Hour)}
	} else if err != nil {
		// Skip this check without blocking startup or applying more aggressive defaults.
		return nil, nil
	}
	if settings.Keep < 1 || settings.Keep > 1000 || settings.Hours < 1 || settings.Hours > 8760 {
		return nil, nil
	}
	threads, err := tx.List(nil)
	if err != nil {
		return nil, err
	}
	ids, err := tx.threadPins()
	if err != nil {
		return nil, err
	}
	pins := make(map[string]bool, len(ids))
	for _, id := range ids {
		pins[id] = true
	}
	// List sorts by descending UpdatedAt, so the first threads in each cwd group are the newest.
	seen := map[string]int{}
	reusable := threads
	var failures []error
	for _, t := range threads {
		if pins[t.ID] || t.Running() || t.ReadOnly || domain.StringValue(t.ArchivedAt) != nil || len(t.QueuedMessages) > 0 {
			continue
		}
		if seen[t.Cwd] < settings.Keep {
			seen[t.Cwd]++
			continue
		}
		updated, err := time.Parse(time.RFC3339Nano, t.UpdatedAt)
		if err != nil || now.Sub(updated) < time.Duration(settings.Hours)*time.Hour {
			continue
		}
		reusable = nil // Even a failed write may have changed the archive state.
		if err := tx.setArchive(t.ID, true, now); err != nil {
			failures = append(failures, fmt.Errorf("Could not automatically archive session %s: %w", t.ID, err))
		}
	}
	return reusable, errors.Join(failures...)
}

func historyMaintenanceEnabled(key string) bool {
	value, set := os.LookupEnv(key)
	return !set || value == "1"
}

func (tx *Tx) Sweep(now time.Time, days float64) error {
	threads, err := tx.List(nil)
	if err != nil {
		return err
	}
	return tx.sweep(threads, now, days)
}

func (tx *Tx) sweep(threads []domain.Thread, now time.Time, days float64) error {
	var failures []error
	physical := historyMaintenanceEnabled("SHIORI_HISTORY_PURGE") && days >= 30
	eligible := map[string]bool{}
	if physical {
		for _, entry := range tx.retentionEntries(threads, days) {
			eligible[entry.ID] = entry.Blocked == "" && !now.Before(entry.Expires)
		}
	}
	for _, t := range threads {
		if !t.ReadOnly && archiveExpired(t, now, days) {
			var marker *purgeMarker
			// Draft-only sessions expire locally and never issue history markers.
			if physical && tx.history[t.ID].thread.ID != "" {
				if !eligible[t.ID] {
					continue
				}
				marker = &purgeMarker{ForkFrom: t.ForkFrom}
			}
			if err := tx.deleteSession(t.ID, now, marker); err != nil {
				failures = append(failures, fmt.Errorf("Could not process expiration for session %s: %w", t.ID, err))
			}
		}
	}
	return errors.Join(failures...)
}

func (tx *Tx) SetArchive(id string, archive bool, now time.Time) error {
	if !archive {
		return tx.setArchive(id, false, now)
	}
	pins, err := tx.threadPins()
	if err != nil {
		return err
	}
	if err := tx.setArchive(id, true, now); err != nil {
		return err
	}
	if slices.Contains(pins, id) {
		return writeJSON(tx.threadPinsPath(), slices.DeleteFunc(pins, func(pin string) bool { return pin == id }), false)
	}
	return nil
}

func (tx *Tx) setArchive(id string, archive bool, now time.Time) error {
	h, local, err := tx.owned(id)
	if err != nil {
		return err
	}
	if h.thread.Running() {
		return domain.ErrConflict
	}
	at := domain.Timestamp(now)
	var archived = h.thread.ArchivedAt
	if h.thread.ID == "" {
		archived = local.ArchivedAt
	}
	if archive && domain.StringValue(archived) != nil {
		return nil
	}
	item := change{Kind: "unarchive"}
	if archive {
		item = change{Kind: "archive", Value: &at}
	}
	if h.thread.ID != "" {
		if err := tx.append(id, at, item); err != nil {
			return err
		}
		if archive {
			return tx.clearCrashRecovery(id)
		}
		return nil
	}
	local.ArchivedAt = json.RawMessage("null")
	if archive {
		local.ArchivedAt = domain.StringJSON(at)
	}
	local.UpdatedAt = at
	if err := writeJSON(tx.localFile(id), local, false); err != nil {
		return err
	}
	if archive {
		return tx.clearCrashRecovery(id)
	}
	return nil
}

func (tx *Tx) Delete(id string, now time.Time) error {
	return tx.deleteSession(id, now, nil)
}

func (tx *Tx) deleteSession(id string, now time.Time, marker *purgeMarker) error {
	h, _, err := tx.owned(id)
	if err != nil {
		return err
	}
	if h.thread.Running() {
		return domain.ErrConflict
	}
	if run, err := tx.run(id); err != nil {
		return err
	} else if run != nil && !run.Reaped {
		return domain.ErrConflict
	}
	if h.thread.ID != "" {
		if err := tx.append(id, domain.Timestamp(now), change{Kind: "delete", Purge: marker}); err != nil {
			return err
		}
	}
	if err := removeFile(tx.queueFile(id)); err != nil {
		return err
	}
	if err := removeFile(tx.crashRecoveryFile(id)); err != nil {
		return err
	}
	if err := removeFile(filepath.Join(tx.store.root, "local", "forks", id+".md")); err != nil {
		return err
	}
	return removeFile(tx.localFile(id))
}

func (s *Store) Root() string { return s.root }
