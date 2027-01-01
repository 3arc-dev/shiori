package state

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/3arc-dev/shiori/internal/domain"
)

func readHistoryBatch(path string) ([]byte, error) {
	return readHistoryBatchContext(context.Background(), path)
}

func readHistoryBatchContext(ctx context.Context, path string) ([]byte, error) {
	f, err := openNoFollow(path, syscall.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var data bytes.Buffer
	// Validate the member and count its bytes before allocating the replay
	// buffer. Neither the file size nor the gzip trailer is a trusted length.
	var limit int64
	if compressed, err := gzipBatch(f); err != nil {
		return nil, err
	} else if compressed {
		limit, err = copyHistoryBatch(ctx, f, io.Discard, MaxBatchSize)
		if err != nil {
			return nil, err
		}
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		data.Grow(int(limit))
	}
	_, err = copyHistoryBatch(ctx, f, &data, limit)
	if err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

func gzipBatch(f *os.File) (bool, error) {
	var magic [2]byte
	_, err := f.ReadAt(magic[:], 0)
	if err != nil && err != io.EOF {
		return false, err
	}
	return magic == [2]byte{0x1f, 0x8b}, nil
}

// Reuse scratch space only within a sequential scan. Each batch still
// starts at its own descriptor and must pass all length and EOF checks.
type historyBatchReader struct {
	buf   []byte
	input *bufio.Reader
	z     *gzip.Reader
}

func copyHistoryBatch(ctx context.Context, f *os.File, dst io.Writer, limit int64) (int64, error) {
	return new(historyBatchReader).copy(ctx, f, dst, limit)
}

// A zero limit preserves local replay of oversized legacy JSON. Always bound
// gzip expansion, and read through EOF to validate the trailer before success.
func (b *historyBatchReader) copy(ctx context.Context, f *os.File, dst io.Writer, limit int64) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	compressed, err := gzipBatch(f)
	if err != nil {
		return 0, err
	}
	var r io.Reader = f
	if compressed {
		if st.Size() > MaxBatchSize {
			return 0, errInvalidHistory
		}
		if limit == 0 {
			limit = MaxBatchSize
		}
		if b.input == nil {
			b.input = new(bufio.Reader)
			b.z = new(gzip.Reader)
		}
		b.input.Reset(f)
		if err := b.z.Reset(b.input); err != nil {
			return 0, err
		}
		defer b.z.Close()
		b.z.Multistream(false)
		r = b.z
	} else {
		if limit > 0 && st.Size() > limit {
			return st.Size(), errInvalidHistory
		}
		limit = st.Size()
	}
	size := min(limit+1, BatchChunkSize)
	if compressed {
		size = min(size, 32<<10)
	}
	if int64(cap(b.buf)) < size {
		b.buf = make([]byte, size)
	}
	buf := b.buf[:size]
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, err := r.Read(buf[:min(int64(len(buf)), limit-total+1)])
		total += int64(n)
		if total > limit {
			return 0, errInvalidHistory
		}
		if n > 0 {
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return 0, writeErr
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
	}
	if total == 0 || (!compressed && total != st.Size()) {
		return 0, errInvalidHistory
	}
	if compressed {
		if _, err := b.input.ReadByte(); err != io.EOF {
			if err != nil {
				return 0, err
			}
			return 0, errInvalidHistory
		}
	}
	return total, nil
}

func (s *Store) compressionEnabled() bool {
	_, err := os.Lstat(filepath.Join(s.root, "history", ".stfolder"))
	return historyMaintenanceEnabled("SHIORI_HISTORY_COMPRESSION") && errors.Is(err, os.ErrNotExist)
}

// CompressArchivedHistory converts only the representation of replayed batches.
// Take one snapshot for the pass. A new sequence invalidates the owner's work.
func (s *Store) CompressArchivedHistory(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.compressionEnabled() {
		return nil
	}
	var failures []error
	var snapshot *Tx
	dirs := map[string]dirStamp{}
	err := s.Read(func(tx *Tx) error {
		snapshot = tx
		blocked := map[string]bool{}
		for _, d := range tx.Diagnostics {
			blocked[d.MachineID] = true
		}
		for owner := range tx.replayed {
			if err := ctx.Err(); err != nil {
				return err
			}
			if blocked[owner] || !CanonicalOwner(owner) || owner == s.machine && tx.checkWriter() != nil {
				continue
			}
			st, err := readDirStamp(s.historyDir(owner))
			if err != nil {
				failures = append(failures, fmt.Errorf("Inspect history %s: %w", owner, err))
				continue
			}
			dirs[owner] = st
		}
		return nil
	})
	if err != nil {
		return err
	}
	z, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	for owner, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Also retry durability after a prior rename whose directory sync failed.
		if err := syncCompressionDir(s.historyDir(owner)); err != nil {
			failures = append(failures, fmt.Errorf("Sync history %s: %w", owner, err))
			continue
		}
		for i, stamp := range snapshot.replayed[owner] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if stamp.length < 4096 || stamp.length > MaxBatchSize {
				continue
			}
			h := snapshot.history[stamp.threadID]
			if h.deleted || h.thread.Running() || domain.StringValue(h.thread.ArchivedAt) == nil {
				continue
			}
			seq := uint64(i) + 1
			err := snapshot.compressBatch(ctx, owner, seq, stamp, &dir, z)
			if errors.Is(err, errStaleCompression) {
				break
			}
			if err != nil {
				failures = append(failures, fmt.Errorf("Compress history %s #%d: %w", owner, seq, err))
				break
			}
		}
	}
	return errors.Join(failures...)
}

func syncCompressionDir(path string) error {
	dir, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

var errStaleCompression = errors.New("History changed during compression")

func unchangedFile(path string, original os.FileInfo) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular() && os.SameFile(st, original) && st.Size() == original.Size() && st.ModTime().Equal(original.ModTime())
}

func (tx *Tx) compressBatch(ctx context.Context, owner string, seq uint64, stamp batchStamp, dir *dirStamp, z *gzip.Writer) error {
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
	if compressed, err := gzipBatch(src); err != nil || compressed {
		return err
	}
	if uint64(original.Size()) != stamp.length {
		return errStaleCompression
	}

	stage := filepath.Join(s.root, "local", "sync-tmp")
	if err := os.MkdirAll(stage, 0700); err != nil {
		return err
	}
	if st, err := os.Lstat(stage); err != nil || !st.IsDir() {
		return errInvalidHistory
	}
	tmp, err := os.CreateTemp(stage, "compress-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	z.Reset(tmp)
	digest := sha256.New()
	_, err = copyHistoryBatch(ctx, src, io.MultiWriter(z, digest), int64(stamp.length))
	if err == nil {
		err = z.Close()
	}
	if err == nil {
		err = tmp.Sync()
	}
	staged, statErr := tmp.Stat()
	if err = errors.Join(err, statErr, tmp.Close()); err != nil {
		return err
	}
	if !bytes.Equal(digest.Sum(nil), stamp.digest[:]) {
		return errInvalidHistory
	}
	if staged.Size() >= original.Size() {
		return nil
	}
	verify, err := openNoFollow(tmp.Name(), syscall.O_RDONLY)
	if err != nil {
		return err
	}
	defer verify.Close()
	verified, err := verify.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(staged, verified) {
		return errStaleCompression
	}
	digest.Reset()
	n, err := copyHistoryBatch(ctx, verify, digest, int64(stamp.length))
	if err != nil {
		return err
	}
	if uint64(n) != stamp.length || !bytes.Equal(digest.Sum(nil), stamp.digest[:]) {
		return errInvalidHistory
	}

	return s.withLock(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.compressionEnabled() || owner == s.machine && tx.checkWriter() != nil {
			return errStaleCompression
		}
		path := s.historyDir(owner)
		if st, err := os.Lstat(path); err != nil || !st.IsDir() {
			return errStaleCompression
		}
		current, err := readDirStamp(path)
		if err != nil {
			return err
		}
		// The directory stamp catches replacements. Check the next sequence
		// explicitly even on filesystems with coarse timestamp granularity.
		_, nextErr := os.Lstat(filepath.Join(path, fileName(tx.applied[owner]+1)))
		if current != *dir || !errors.Is(nextErr, os.ErrNotExist) || !unchangedFile(src.Name(), original) || !unchangedFile(tmp.Name(), staged) {
			return errStaleCompression
		}
		if err := os.Rename(tmp.Name(), src.Name()); err != nil {
			return err
		}
		if err := syncCompressionDir(path); err != nil {
			return err
		}
		*dir, err = readDirStamp(path)
		return err
	})
}
