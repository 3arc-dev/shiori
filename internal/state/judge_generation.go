package state

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ErrJudgeStateChanged requires the caller to discard the pending decision.
var ErrJudgeStateChanged = errors.New("judge state changed")

// JudgeSnapshot is an opaque, process-local reservation. Its fingerprints must
// never be persisted or logged. Additional returns authoritative external
// credential identity and content; it must not return a cached environment
// value when the authoritative value can no longer be checked.
type JudgeSnapshot struct {
	generation uint64
	key        [32]byte
	digest     [32]byte
	additional func() ([]byte, error)
}

type judgeGeneration struct {
	Generation uint64 `json:"generation"`
}

func (s *Store) judgeGenerationPath() string {
	return filepath.Join(s.root, "local", "judge-generation.json")
}

// advanceJudgeGeneration must be called under the config lock, before the
// associated write. A failed write may consume a generation, never reuse one.
func (s *Store) advanceJudgeGeneration() error {
	n, err := s.readJudgeGeneration()
	if err != nil {
		return err
	}
	if n == math.MaxUint64 {
		return errors.New("judge generation exhausted")
	}
	return writeJSON(s.judgeGenerationPath(), judgeGeneration{n + 1}, false)
}

func (s *Store) readJudgeGeneration() (uint64, error) {
	var g judgeGeneration
	err := readJSON(s.judgeGenerationPath(), &g, true)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil || g.Generation == 0 {
		return 0, errors.New("invalid judge generation")
	}
	return g.Generation, nil
}

// stableJudgeFile reads twice and rejects changes or malformed JSON. The
// lock does not coordinate external writers; boundary checks and watch still
// cannot recall bytes already sent to an external destination.
func stableJudgeFile(path string) ([]byte, error) {
	read := func() ([]byte, error) {
		before, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !before.Mode().IsRegular() {
			return nil, errors.New("invalid judge state file")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		after, err := os.Lstat(path)
		if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			return nil, errors.New("unstable judge state file")
		}
		if !json.Valid(data) {
			return nil, errors.New("invalid judge state file")
		}
		return data, nil
	}
	a, err := read()
	if err != nil {
		return nil, err
	}
	b, err := read()
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(a, b) {
		return nil, errors.New("unstable judge state file")
	}
	return a, nil
}

func (s *Store) judgeDigest(snapshot *JudgeSnapshot) ([32]byte, error) {
	var result [32]byte
	mac := hmac.New(sha256.New, snapshot.key[:])
	for _, name := range []string{"config.json", "projects.json"} {
		data, err := stableJudgeFile(filepath.Join(s.root, "local", name))
		if err != nil {
			return result, err
		}
		if len(data) > 0 {
			if name == "config.json" {
				var config map[string]json.RawMessage
				if json.Unmarshal(data, &config) != nil || config == nil {
					return result, errors.New("invalid judge config")
				}
			} else {
				var projects projectsFile
				if json.Unmarshal(data, &projects) != nil || projects.Projects == nil {
					return result, errors.New("invalid judge projects")
				}
				seen := map[string]bool{}
				for _, project := range projects.Projects {
					if validateProject(project) != nil || seen[project.ID] {
						return result, errors.New("invalid judge projects")
					}
					seen[project.ID] = true
				}
			}
		}
		// Length-prefix each value so different file contents cannot alias.
		fmt.Fprintf(mac, "%d:", len(data))
		mac.Write(data)
	}
	if snapshot.additional != nil {
		a, err := snapshot.additional()
		if err != nil {
			return result, err
		}
		b, err := snapshot.additional()
		if err != nil {
			return result, err
		}
		if !bytes.Equal(a, b) {
			return result, errors.New("unstable external judge identity")
		}
		fmt.Fprintf(mac, "%d:", len(a))
		mac.Write(a)
	}
	copy(result[:], mac.Sum(nil))
	return result, nil
}

// ReserveJudgeSnapshot captures a validated reservation under the shared config
// lock. additional may be nil for fully managed credentials.
func (s *Store) ReserveJudgeSnapshot(additional func() ([]byte, error)) (*JudgeSnapshot, error) {
	snapshot := &JudgeSnapshot{additional: additional}
	if _, err := rand.Read(snapshot.key[:]); err != nil {
		return nil, err
	}
	err := s.lockedConfig(syscall.LOCK_SH, func() error {
		var err error
		snapshot.generation, err = s.readJudgeGeneration()
		if err != nil {
			return err
		}
		snapshot.digest, err = s.judgeDigest(snapshot)
		return err
	})
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

// VerifyJudgeSnapshot rechecks the reservation under the shared config lock
// without running a state transition or contending with exclusive writers
// unless a config or project write is in flight.
func (s *Store) VerifyJudgeSnapshot(snapshot *JudgeSnapshot) error {
	if snapshot == nil {
		return errors.New("invalid judge snapshot")
	}
	return s.lockedConfig(syscall.LOCK_SH, func() error {
		n, err := s.readJudgeGeneration()
		if err != nil {
			return err
		}
		digest, err := s.judgeDigest(snapshot)
		if err != nil {
			return err
		}
		if n != snapshot.generation || !hmac.Equal(digest[:], snapshot.digest[:]) {
			return ErrJudgeStateChanged
		}
		return nil
	})
}

// JudgeTransition verifies the reservation and runs a short transition while
// holding the same exclusive config lock used by managed config and project
// writes. transition must not wait for HTTP, perform network I/O, or reacquire
// either the config lock or the state lock. It may start asynchronous work or
// commit a response decision; callers must separately validate all effective
// settings and provider conditions at each boundary.
func (s *Store) JudgeTransition(snapshot *JudgeSnapshot, transition func() error) error {
	if snapshot == nil || transition == nil {
		return errors.New("invalid judge transition")
	}
	return s.withConfigLock(func() error {
		n, err := s.readJudgeGeneration()
		if err != nil {
			return err
		}
		digest, err := s.judgeDigest(snapshot)
		if err != nil {
			return err
		}
		if n != snapshot.generation || !hmac.Equal(digest[:], snapshot.digest[:]) {
			return ErrJudgeStateChanged
		}
		return transition()
	})
}

// WatchJudgeSnapshot cancels its returned context when a managed or observed
// external change occurs. Polling cannot detect a transient external change
// that is restored between observations. Call the returned cancel to stop it.
func (s *Store) WatchJudgeSnapshot(parent context.Context, snapshot *JudgeSnapshot, interval time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	go func() {
		defer cancel()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if err := s.VerifyJudgeSnapshot(snapshot); err != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return ctx, cancel
}
