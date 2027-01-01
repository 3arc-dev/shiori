package state

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/3arc-dev/shiori/internal/domain"
)

const (
	MaxBatchSize     = 256 << 20
	ManifestPageSize = 128
	BatchChunkSize   = 256 << 10
)

type BatchInfo struct {
	Sequence uint64 `json:"sequence"`
	Length   uint64 `json:"length"`
	SHA256   []byte `json:"sha256"`
}

type Manifest struct {
	MachinePrefix   string      `json:"machinePrefix,omitempty"`
	MachineName     string      `json:"machineName,omitempty"`
	Owner           string      `json:"owner"`
	HighWater       uint64      `json:"highWater"`
	Batches         []BatchInfo `json:"batches,omitempty"`
	BlockedSequence uint64      `json:"blockedSequence"`
	BlockedReason   string      `json:"blockedReason"`
	NextOwner       string      `json:"nextOwner"`
	BlockedLength   uint64      `json:"blockedLength"`
	MaxSequence     uint64      `json:"maxSequence"`
	ComparisonOnly  []BatchInfo `json:"comparisonOnly,omitempty"`
	More            bool        `json:"more"`
}

// The directory cache can detect appends but not edits in place. Bind each
// digest to the bytes that actually passed replay, not a subsequent read.
type batchStamp struct {
	threadID string
	// Keep the original fingerprint even when replay started from receipts.
	length   uint64
	digest   [sha256.Size]byte
	receipt  bool
	terminal bool
}

func stampBatch(item batch, data []byte) batchStamp {
	c := item.Changes[0]
	if r := c.Receipt; r != nil {
		digest, _ := hex.DecodeString(r.SHA256) // validated by decodeHistoryBatch
		return batchStamp{threadID: item.ThreadID, length: r.Length, digest: [sha256.Size]byte(digest), receipt: true}
	}
	return batchStamp{threadID: item.ThreadID, length: uint64(len(data)), digest: sha256.Sum256(data), terminal: c.Kind == "delete"}
}

func (tx *Tx) recordBatch(item batch, data []byte) {
	if tx.replayed == nil {
		tx.replayed = map[string][]batchStamp{}
	}
	tx.replayed[item.MachineID] = append(tx.replayed[item.MachineID], stampBatch(item, data))
}

func (stamp batchStamp) original(info BatchInfo) bool {
	return stamp.length == info.Length && bytes.Equal(stamp.digest[:], info.SHA256)
}

func (stamp batchStamp) matches(owner string, info BatchInfo) bool {
	if stamp.original(info) {
		return true
	}
	if stamp.terminal || stamp.length > MaxBatchSize {
		return false
	}
	data := stamp.receiptBytes(owner, info.Sequence)
	digest := sha256.Sum256(data)
	return uint64(len(data)) == info.Length && bytes.Equal(digest[:], info.SHA256)
}

func (tx *Tx) serveReceipt(stamp batchStamp, seq uint64) bool {
	return stamp.receipt || tx.history[stamp.threadID].purgeSeq > seq
}

// Check actual logical bytes before advertising or sending a virtual receipt.
// A snapshot taken before the terminal append can encounter a concurrent rename.
func (tx *Tx) verifiedBatch(ctx context.Context, f *os.File, owner string, seq uint64, reader *historyBatchReader) (BatchInfo, error) {
	info := BatchInfo{Sequence: seq}
	digest := sha256.New()
	n, err := reader.copy(ctx, f, digest, MaxBatchSize)
	info.Length = uint64(n)
	if err != nil {
		return info, err
	}
	info.SHA256 = digest.Sum(nil)
	if seq <= tx.applied[owner] {
		stamp := tx.replayed[owner][seq-1]
		if !stamp.matches(owner, info) || stamp.receipt && stamp.original(info) {
			return info, errInvalidHistory
		}
		if tx.serveReceipt(stamp, seq) && stamp.original(info) {
			data := stamp.receiptBytes(owner, seq)
			sum := sha256.Sum256(data)
			info.Length = uint64(len(data))
			info.SHA256 = sum[:]
		}
	}
	return info, nil
}

func CanonicalOwner(owner string) bool {
	return domain.ValidMachineID(owner) && owner == strings.ToLower(owner)
}

func (s *Store) historyDir(owner string) string { return filepath.Join(s.root, "history", owner) }
func (s *Store) stopPath() string               { return filepath.Join(s.root, "local", "history-write-stop.json") }

func (tx *Tx) checkWriter() error {
	if tx.damaged != nil {
		return fmt.Errorf("Stopped writing history for this machine: %w", tx.damaged)
	}
	if _, err := os.Lstat(tx.store.stopPath()); !errors.Is(err, os.ErrNotExist) {
		return errors.New("History writes are suspended. Run shiori doctor and resolve the local identity conflict before resuming")
	}
	return nil
}

func (s *Store) StopDuplicateWriter() error {
	return s.transaction(receiveHistory, func(tx *Tx) error {
		return tx.stopWriter(0, "Paired machine has the same machine ID")
	})
}

func (tx *Tx) stopWriter(seq uint64, reason string) error {
	finding := HistoryFinding{MachineID: tx.store.machine, Sequence: seq, Reason: reason, Recovery: "Stop all writers, restore verified originals or resolve the duplicate machine ID, verify with shiori doctor, then remove local/history-write-stop.json."}
	err := writeJSON(tx.store.stopPath(), finding, true)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("Failed to persist writer stop: %w", err)
	}
	return fmt.Errorf("History writes stopped for %s #%d: %s", finding.MachineID, seq, reason)
}

// Read only regular files from canonical, real owner directories.
func (s *Store) openBatch(owner string, seq uint64) (*os.File, error) {
	dir := s.historyDir(owner)
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, errInvalidHistory
	}
	return openNoFollow(filepath.Join(dir, fileName(seq)), syscall.O_RDONLY)
}

func (tx *Tx) inspectBatch(ctx context.Context, owner string, seq uint64) (BatchInfo, error) {
	return tx.inspectBatchWith(ctx, owner, seq, new(historyBatchReader))
}

func (tx *Tx) inspectBatchWith(ctx context.Context, owner string, seq uint64, reader *historyBatchReader) (BatchInfo, error) {
	info := BatchInfo{Sequence: seq}
	f, err := tx.store.openBatch(owner, seq)
	if err != nil {
		return info, err
	}
	defer f.Close()
	return tx.verifiedBatch(ctx, f, owner, seq, reader)
}

// The caller freezes both bounds on the first page. A sparse tail can only
// participate in comparison, never in a GetBatch response.
func (s *Store) HistoryManifest(ctx context.Context, owner string, after, highWater, maxSequence uint64) (Manifest, error) {
	var page Manifest
	if (owner != "" && !CanonicalOwner(owner)) || (after == 0 && (highWater != 0 || maxSequence != 0)) || (after != 0 && (owner == "" || after >= maxSequence || highWater > maxSequence)) {
		return page, errInvalidHistory
	}
	var snapshot *Tx
	var suffix []uint64
	err := s.Read(func(tx *Tx) error {
		if !CanonicalOwner(s.machine) {
			return errInvalidHistory
		}
		owners := []string{s.machine}
		entries, err := os.ReadDir(filepath.Join(s.root, "history"))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.Name() != s.machine && CanonicalOwner(entry.Name()) {
				owners = append(owners, entry.Name())
			}
		}
		slices.Sort(owners)
		if owner == "" {
			owner = owners[0]
		}
		i, ok := slices.BinarySearch(owners, owner)
		if !ok {
			return errInvalidHistory
		}
		page.Owner = owner
		if i+1 < len(owners) {
			page.NextOwner = owners[i+1]
		}
		page.HighWater = tx.applied[owner]
		page.MaxSequence = page.HighWater
		for _, d := range tx.Diagnostics {
			if d.MachineID != owner || d.Reason == strayHistoryFile {
				continue
			}
			page.BlockedReason = "invalid"
			page.BlockedSequence = d.Seq
			if d.Reason == missingHistorySequence {
				page.BlockedReason = "gap"
			}
			if d.Reason == "Conflicting history sequence numbers" {
				page.BlockedReason = "conflict"
			}
			break
		}
		if page.BlockedReason != "" {
			suffix = tx.sparseTail(&page)
		}
		if after > 0 {
			if highWater > page.HighWater || maxSequence > page.MaxSequence {
				return errInvalidHistory
			}
			page.HighWater = highWater
			page.MaxSequence = maxSequence
		}
		snapshot = tx
		return nil
	})
	if err != nil {
		return page, err
	}
	// Writers clone the replay maps. Check file bytes against this immutable
	// prefix without delaying writers or device revocation while reading a page.
	var reader historyBatchReader
	add := func(seq uint64) bool {
		if len(page.Batches)+len(page.ComparisonOnly) >= ManifestPageSize {
			page.More = true
			return false
		}
		info, err := snapshot.inspectBatchWith(ctx, owner, seq, &reader)
		if err != nil {
			page.HighWater = min(page.HighWater, seq-1)
			page.BlockedSequence = seq
			page.BlockedReason = "invalid"
			if info.Length > MaxBatchSize {
				page.BlockedReason = "oversized"
				page.BlockedLength = info.Length
			}
			return false
		}
		if seq <= page.HighWater {
			page.Batches = append(page.Batches, info)
		} else {
			page.ComparisonOnly = append(page.ComparisonOnly, info)
		}
		return true
	}
	for seq := after + 1; seq <= page.HighWater; seq++ {
		if !add(seq) {
			return page, ctx.Err()
		}
	}
	for _, seq := range suffix {
		if seq > after && seq <= page.MaxSequence && !add(seq) {
			break
		}
	}
	return page, ctx.Err()
}

// ReadDir returns the fixed-width sequence names in order. Include conflict
// copies in the maximum even when no canonical copy remains.
func (tx *Tx) sparseTail(m *Manifest) []uint64 {
	dir := tx.store.historyDir(m.Owner)
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		m.BlockedReason = "invalid"
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		m.BlockedReason = "invalid"
		return nil
	}
	var tail []uint64
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".shiori-tmp-") {
			continue
		}
		conflict := conflictPattern.MatchString(name)
		if !conflict && !seqPattern.MatchString(name) {
			continue
		}
		seq, err := strconv.ParseUint(name[:20], 10, 64)
		if err != nil || seq == 0 {
			m.BlockedReason = "invalid"
			continue
		}
		m.MaxSequence = max(seq, m.MaxSequence)
		if conflict {
			m.BlockedSequence = seq
			m.BlockedReason = "conflict"
			continue
		}
		if seq > m.HighWater {
			tail = append(tail, seq)
		}
	}
	return tail
}

func (s *Store) StreamBatch(ctx context.Context, owner string, seq uint64, send func(uint64, []byte) error) error {
	if !CanonicalOwner(owner) || seq == 0 {
		return errInvalidHistory
	}
	var stamp batchStamp
	var snapshot *Tx
	if err := s.Read(func(tx *Tx) error {
		if seq > tx.applied[owner] {
			return errInvalidHistory
		}
		snapshot = tx
		stamp = tx.replayed[owner][seq-1]
		if stamp.length > MaxBatchSize {
			return errInvalidHistory
		}
		return nil
	}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := s.openBatch(owner, seq)
	if err != nil {
		return err
	}
	defer f.Close()
	// Network writes must not hold a state lock. Check the exact bytes before
	// sending any of them, including for a direct request without a manifest.
	info, err := snapshot.verifiedBatch(ctx, f, owner, seq, new(historyBatchReader))
	if err != nil {
		return err
	}
	if !stamp.original(info) {
		return send(0, stamp.receiptBytes(owner, seq))
	}
	// A marker may have committed while hashing a large original.
	if err := s.Read(func(tx *Tx) error {
		if seq > tx.applied[owner] || !tx.replayed[owner][seq-1].matches(owner, info) || tx.serveReceipt(tx.replayed[owner][seq-1], seq) {
			return errInvalidHistory
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	stream := &batchStream{send: send}
	n, err := copyHistoryBatch(ctx, f, stream, int64(stamp.length))
	if err != nil {
		return err
	}
	if uint64(n) != stamp.length {
		return errInvalidHistory
	}
	return ctx.Err()
}

type batchStream struct {
	send   func(uint64, []byte) error
	offset uint64
}

func (s *batchStream) Write(p []byte) (int, error) {
	if err := s.send(s.offset, bytes.Clone(p)); err != nil {
		return 0, err
	}
	s.offset += uint64(len(p))
	return len(p), nil
}
