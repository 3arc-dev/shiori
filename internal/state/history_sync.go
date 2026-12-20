package state

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func (m Manifest) Problem() error {
	if m.BlockedReason == "" {
		return nil
	}
	if m.BlockedReason == "oversized" {
		return fmt.Errorf("History %s #%d: batch size %d exceeds %d bytes", m.Owner, m.BlockedSequence, m.BlockedLength, MaxBatchSize)
	}
	return fmt.Errorf("History %s #%d: %s", m.Owner, m.BlockedSequence, m.BlockedReason)
}

func (m Manifest) entry(seq uint64) (BatchInfo, bool) {
	if seq > 0 && seq <= uint64(len(m.Batches)) {
		return m.Batches[seq-1], true
	}
	i, ok := slices.BinarySearchFunc(m.ComparisonOnly, seq, func(b BatchInfo, n uint64) int { return cmp.Compare(b.Sequence, n) })
	if ok {
		return m.ComparisonOnly[i], true
	}
	return BatchInfo{}, false
}

// CompareHistory is called after a complete owner manifest, before downloading
// any gaps. Comparing just the visible prefix could make a conflicting suffix
// visible by filling the gap in front of it.
func (s *Store) CompareHistory(ctx context.Context, peer string, m Manifest) ([]BatchInfo, error) {
	if !CanonicalOwner(peer) || !CanonicalOwner(m.Owner) || !CanonicalOwner(s.machine) {
		return nil, errInvalidHistory
	}
	var missing []BatchInfo
	err := s.transaction(receiveHistory, func(tx *Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		self := m.Owner == s.machine
		if peer == s.machine {
			return tx.stopWriter(0, "Paired machine has the same machine ID")
		}
		fail := func(seq uint64, reason string) error {
			if self {
				return tx.stopWriter(seq, reason)
			}
			return fmt.Errorf("History %s #%d: %s", m.Owner, seq, reason)
		}
		if m.BlockedReason != "" && m.BlockedReason != "gap" {
			if self {
				return tx.stopWriter(m.BlockedSequence, m.Problem().Error())
			}
			return m.Problem()
		}
		if self && m.MaxSequence > tx.applied[s.machine] {
			return fail(m.MaxSequence, "Missing local history or duplicate machine identity")
		}
		if err := tx.checkNamespace(m.Owner); err != nil {
			return fail(tx.applied[m.Owner]+1, err.Error())
		}
		for _, list := range [][]BatchInfo{m.Batches, m.ComparisonOnly} {
			for _, expected := range list {
				if err := ctx.Err(); err != nil {
					return err
				}
				seq := expected.Sequence
				actual, err := tx.inspectBatch(ctx, m.Owner, seq)
				if errors.Is(err, os.ErrNotExist) && seq > tx.applied[m.Owner] && !self {
					if seq <= m.HighWater {
						missing = append(missing, expected)
					}
					continue
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if actual.Length > MaxBatchSize {
					return fail(seq, fmt.Sprintf("Batch size %d exceeds %d bytes", actual.Length, MaxBatchSize))
				}
				if err != nil || actual.Length != expected.Length || !bytes.Equal(actual.SHA256, expected.SHA256) {
					return fail(seq, "Missing, changed or conflicting history")
				}
			}
		}
		if len(m.Batches) > 0 && tx.applied[m.Owner] > 0 {
			// A prior process may have stopped after link but before syncing the directories.
			return s.syncHistoryDir(m.Owner)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return missing, nil
}

func (tx *Tx) checkNamespace(owner string) error {
	for _, d := range tx.Diagnostics {
		if d.MachineID != owner || d.Reason == strayHistoryFile {
			continue
		}
		if d.Reason != "Missing history sequence number" {
			return d
		}
		tail := Manifest{Owner: owner, HighWater: tx.applied[owner], BlockedReason: "gap"}
		tx.sparseTail(&tail)
		if tail.BlockedReason != "gap" {
			return tail.Problem()
		}
	}
	return nil
}

func (s *Store) syncHistoryDir(owner string) error {
	if err := syncDir(s.historyDir(owner)); err != nil {
		return err
	}
	return syncDir(filepath.Join(s.root, "history"))
}

// ReceiveBatch transfers into a private file without holding state.lock.
// transfer must return nil only after observing a clean stream termination.
func (s *Store) ReceiveBatch(ctx context.Context, manifest Manifest, info BatchInfo, transfer func(put func(uint64, []byte) error) error) (bool, error) {
	owner := manifest.Owner
	if !CanonicalOwner(owner) || strings.EqualFold(owner, s.machine) || info.Sequence == 0 || info.Length == 0 || info.Length > MaxBatchSize || len(info.SHA256) != sha256.Size {
		return false, errInvalidHistory
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	dir := filepath.Join(s.root, "local", "sync-tmp")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(dir, "batch-")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	digest := sha256.New()
	var offset uint64
	err = transfer(func(pos uint64, b []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if pos != offset || len(b) == 0 || len(b) > BatchChunkSize || uint64(len(b)) > info.Length-offset {
			return errInvalidHistory
		}
		if _, err := tmp.Write(b); err != nil {
			return err
		}
		_, _ = digest.Write(b)
		offset += uint64(len(b))
		return nil
	})
	if err != nil {
		return false, err
	}
	if offset != info.Length || !bytes.Equal(digest.Sum(nil), info.SHA256) {
		return false, errInvalidHistory
	}
	if err := tmp.Sync(); err != nil {
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	published := false
	err = s.transaction(receiveHistory, func(tx *Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		seq := info.Sequence
		if seq <= tx.applied[owner] {
			actual, err := tx.inspectBatch(ctx, owner, seq)
			if err != nil || actual.Length != info.Length || !bytes.Equal(actual.SHA256, info.SHA256) {
				return errInvalidHistory
			}
			return s.syncHistoryDir(owner)
		}
		if seq != tx.applied[owner]+1 {
			return errInvalidHistory
		}
		if err := tx.checkNamespace(owner); err != nil {
			return err
		}
		data, err := readFile(tmp.Name())
		if err != nil {
			return err
		}
		hash := sha256.Sum256(data)
		if uint64(len(data)) != info.Length || !bytes.Equal(hash[:], info.SHA256) {
			return errInvalidHistory
		}
		if ok, reason := tx.applyBatch(data, owner, seq, false); !ok {
			return errors.New(reason)
		}
		tx.applied[owner] = seq
		dst := s.historyDir(owner)
		if err := os.Mkdir(dst, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if st, err := os.Lstat(dst); err != nil || !st.IsDir() {
			return errInvalidHistory
		}
		// Validate the entire newly reachable suffix against all existing owners.
		// On failure the transaction clone is discarded; no file has been linked.
		for next := seq + 1; next != 0; next++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			st, err := os.Lstat(filepath.Join(dst, fileName(next)))
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			if err != nil || !st.Mode().IsRegular() {
				return errInvalidHistory
			}
			if st.Size() > MaxBatchSize {
				return fmt.Errorf("History %s #%d: batch size %d exceeds %d bytes", owner, next, st.Size(), MaxBatchSize)
			}
			current, err := readFile(filepath.Join(dst, fileName(next)))
			if err != nil {
				return err
			}
			if expected, found := manifest.entry(next); found {
				sum := sha256.Sum256(current)
				if expected.Length != uint64(len(current)) || !bytes.Equal(expected.SHA256, sum[:]) {
					return fmt.Errorf("History %s #%d: conflicting batch arrived during transfer", owner, next)
				}
			}
			if ok, reason := tx.applyBatch(current, owner, next, false); !ok {
				return fmt.Errorf("History %s #%d: %s", owner, next, reason)
			}
			tx.applied[owner] = next
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := publish(tmp.Name(), filepath.Join(dst, fileName(seq))); err != nil {
			return err
		}
		published = true
		return s.syncHistoryDir(owner)
	})
	if published {
		s.notifyUpdate()
	}
	return published, err
}
