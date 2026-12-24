package state

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

type RetentionEntry struct {
	ID       string    `json:"sessionId"`
	Archived string    `json:"archivedAt"`
	Expires  time.Time `json:"expiresAt"`
	Blocked  string    `json:"blocked,omitempty"`
}

// RetentionPreview never reconciles or sweeps. Listing also resolves unsent
// forks. A failed lookup could hide a dependency, so protect the entire pass.
func (tx *Tx) RetentionPreview(days float64) ([]RetentionEntry, error) {
	threads, err := tx.List(nil)
	if err != nil {
		return nil, err
	}
	return tx.retentionEntries(threads, days), nil
}

func (tx *Tx) retentionEntries(threads []domain.Thread, days float64) []RetentionEntry {
	blocked := ""
	if _, err := os.Lstat(filepath.Join(tx.store.root, "history", ".stfolder")); !errors.Is(err, os.ErrNotExist) {
		blocked = "External folder replication"
	} else if days < 30 || days > float64((1<<63-1)/(24*time.Hour)) {
		blocked = "Unsupported retention interval"
	} else if !CanonicalOwner(tx.store.machine) || len(tx.Diagnostics) > 0 || tx.checkWriter() != nil {
		blocked = "Resolve state diagnostics before cleanup"
	}
	// An undelivered subsession result can still be waiting for recovery
	// outside the regular session queue.
	if files, err := os.ReadDir(tx.deferredSubagentResultsDir()); blocked == "" && (len(files) > 0 || err != nil && !errors.Is(err, os.ErrNotExist)) {
		blocked = "Resolve pending subsession results"
	}
	oversized := map[string]bool{}
	for _, stamp := range tx.replayed[tx.store.machine] {
		if stamp.length > MaxBatchSize {
			oversized[stamp.threadID] = true
		}
	}
	sources := map[string]bool{}
	pending := map[string]bool{}
	for _, h := range tx.history {
		sources[h.thread.ForkFrom] = true
	}
	for _, t := range threads {
		sources[t.ForkFrom] = true
		if t.Running() {
			pending[t.SubagentFrom] = true
		}
		for _, link := range t.SubagentTo {
			if link.LaunchStatus == "reserved" {
				pending[t.ID] = true
			}
		}
	}
	entries := []RetentionEntry{}
	for _, t := range threads {
		at := domain.StringValue(t.ArchivedAt)
		if at == nil || t.OwnerMachineID != tx.store.machine || tx.history[t.ID].thread.ID == "" {
			continue
		}
		date, err := time.Parse(time.RFC3339Nano, *at)
		if err != nil {
			continue
		}
		why := blocked
		switch {
		case why != "":
		case oversized[t.ID]:
			why = "History exceeds the sync size limit"
		case sources[t.ID]:
			why = "Fork source"
		case t.ReadOnly || tx.history[t.ID].handoff != nil || t.HandoffFrom != "" || len(t.HandoffTo) > 0 || t.ParentHandoff != nil || len(t.ChildHandoffs) > 0:
			why = "Handoff dependency"
		case pending[t.ID] || t.Draft != nil || t.Running() || t.RewindTurnID != "" || len(t.QueuedMessages) > 0 || t.CrashRecovery != nil:
			why = "Pending work"
		default:
			if !tx.retentionLocalReady(t.ID) {
				why = "Pending or unreadable local state"
			}
		}
		entries = append(entries, RetentionEntry{t.ID, *at, date.Add(time.Duration(days * 24 * float64(time.Hour))), why})
	}
	return entries
}

func (tx *Tx) retentionLocalReady(id string) bool {
	if local, err := tx.readLocal(id); err != nil || local == nil {
		return false
	}
	if run, err := tx.run(id); err != nil || run != nil {
		return false
	}
	if owner, err := tx.ownership(id); err != nil || owner != nil {
		return false
	}
	if child, err := tx.subagent(id); err != nil || child != nil && child.Status == "reserved" {
		return false
	}
	if recovery, err := tx.readCrashRecoveryRaw(id); err != nil || recovery != nil {
		return false
	}
	_, active, err := tx.HandoffActiveRecord(id)
	return !active && err == nil
}

// A terminal delete retains the dependency even after the fork event is gone.
type purgeMarker struct {
	ForkFrom string `json:"forkFrom,omitempty"`
}

type historyReceipt struct {
	Length uint64 `json:"length"`
	SHA256 string `json:"sha256"`
}

const receiptTime = "1970-01-01T00:00:00.000Z"

func (stamp batchStamp) receiptBytes(owner string, seq uint64) []byte {
	r := historyReceipt{stamp.length, hex.EncodeToString(stamp.digest[:])}
	data, _ := marshalLine(batch{version, owner, seq, stamp.threadID, receiptTime, []change{{Kind: "receipt", Receipt: &r}}})
	return data
}

func validRetentionBatch(item batch, c change, data []byte) bool {
	if len(item.Changes) != 1 || !CanonicalOwner(item.MachineID) || !domain.ValidID(item.ThreadID) || item.Seq == 0 || !domain.ValidTime(item.At) {
		return false
	}
	switch {
	case c.Receipt != nil:
		r := c.Receipt
		digest, err := hex.DecodeString(r.SHA256)
		if err != nil || len(digest) != sha256.Size || r.Length == 0 || r.Length > MaxBatchSize {
			return false
		}
		stamp := batchStamp{threadID: item.ThreadID, length: r.Length, digest: [sha256.Size]byte(digest)}
		return bytes.Equal(data, stamp.receiptBytes(item.MachineID, item.Seq))
	case c.Purge != nil:
		from := c.Purge.ForkFrom
		if from != "" && (!domain.ValidID(from) || from == item.ThreadID) {
			return false
		}
		item.Changes = []change{{Kind: "delete", Purge: c.Purge}}
		canonical, err := marshalLine(item)
		return err == nil && bytes.Equal(data, canonical)
	}
	return false
}

func (tx *Tx) applyRetention(item batch, h historyThread) error {
	c := item.Changes[0]
	if c.Purge == nil && c.Receipt == nil {
		// The creation or an intermediate turn may already be missing.
		// Only the canonical terminal marker can authorize further compaction.
		for _, u := range item.Changes {
			if u.Kind == "delete" || u.Kind == "handoff" {
				return errInvalidHistory
			}
		}
		return nil
	}
	if h.handoff != nil {
		return errInvalidHistory
	}
	reserved := domain.Thread{ID: item.ThreadID, OwnerMachineID: item.MachineID, ForkFrom: h.thread.ForkFrom}
	next := historyThread{thread: reserved, deleted: true, partial: true, missingCreation: h.missingCreation || h.thread.ID == ""}
	if c.Purge != nil {
		at, err := time.Parse(time.RFC3339Nano, item.At)
		if err != nil || !h.partial && !archiveExpired(h.thread, at, 30) {
			return errInvalidHistory
		}
		// Only a missing creation batch can leave the fork source unknown.
		if !h.missingCreation && h.thread.ForkFrom != c.Purge.ForkFrom {
			return errInvalidHistory
		}
		for _, other := range tx.history {
			if other.thread.ForkFrom == item.ThreadID {
				return errInvalidHistory
			}
		}
		next.partial = false
		next.purgeSeq = item.Seq
		next.thread.ForkFrom = c.Purge.ForkFrom
	}
	tx.history[item.ThreadID] = next
	return nil
}

// CompactPurgedHistory runs on every replica, independently of the owner's
// purge setting. A receipt alone is never authority to replace another sequence.
func (s *Store) CompactPurgedHistory(ctx context.Context) error {
	if _, err := os.Lstat(filepath.Join(s.root, "history", ".stfolder")); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var snapshot *Tx
	if err := s.Read(func(tx *Tx) error { snapshot = tx; return ctx.Err() }); err != nil {
		return err
	}
	blocked := map[string]bool{}
	for _, d := range snapshot.Diagnostics {
		blocked[d.MachineID] = true
	}
	var failures []error
	for owner, stamps := range snapshot.replayed {
		if blocked[owner] || !CanonicalOwner(owner) || owner == s.machine && snapshot.checkWriter() != nil {
			continue
		}
		synced := false
		for i, stamp := range stamps {
			if err := ctx.Err(); err != nil {
				return err
			}
			seq := uint64(i) + 1
			marker := snapshot.history[stamp.threadID].purgeSeq
			if marker <= seq {
				continue
			}
			if !synced {
				// Also retry a previous publication whose directory sync failed.
				if err := s.syncHistoryDir(owner); err != nil {
					failures = append(failures, fmt.Errorf("Sync history %s: %w", owner, err))
					break
				}
				synced = true
			}
			if stamp.receipt {
				continue
			}
			if err := snapshot.compactBatch(ctx, owner, seq, stamp, marker); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				failures = append(failures, fmt.Errorf("Compact history %s #%d: %w", owner, seq, err))
			}
		}
	}
	return errors.Join(failures...)
}

func (tx *Tx) compactBatch(ctx context.Context, owner string, seq uint64, stamp batchStamp, marker uint64) error {
	s := tx.store
	src, err := s.openBatch(owner, seq)
	if err != nil {
		return err
	}
	defer src.Close()
	original, err := src.Stat()
	if err != nil {
		return err
	}
	digest := sha256.New()
	n, err := copyHistoryBatch(ctx, src, digest, MaxBatchSize)
	if err != nil {
		return err
	}
	info := BatchInfo{seq, uint64(n), digest.Sum(nil)}
	if !stamp.matches(owner, info) {
		return errInvalidHistory
	}
	if !stamp.original(info) {
		return nil
	}
	receipt := stamp.receiptBytes(owner, seq)
	return s.withLock(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := os.Lstat(filepath.Join(s.root, "history", ".stfolder")); !errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if owner == s.machine && tx.checkWriter() != nil {
			return nil
		}
		// Terminal markers are small, immutable and never compressed. Verify
		// authority on disk under the lock, even with a warm replay cache.
		terminal, err := s.openBatch(owner, marker)
		if err != nil {
			return err
		}
		defer terminal.Close()
		expected := tx.replayed[owner][marker-1]
		digest.Reset()
		count, err := copyHistoryBatch(ctx, terminal, digest, int64(expected.length))
		if err != nil || !expected.terminal || expected.threadID != stamp.threadID || !expected.original(BatchInfo{marker, uint64(count), digest.Sum(nil)}) {
			return errInvalidHistory
		}
		if !unchangedFile(src.Name(), original) {
			return nil
		}
		return writeFile(src.Name(), receipt, false)
	})
}
