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
	f, err := openNoFollow(path, syscall.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var data bytes.Buffer
	_, err = copyHistoryBatch(context.Background(), f, &data, 0)
	return data.Bytes(), err
}

func gzipBatch(f *os.File) (bool, error) {
	var magic [2]byte
	_, err := f.ReadAt(magic[:], 0)
	if err != nil && err != io.EOF {
		return false, err
	}
	return magic == [2]byte{0x1f, 0x8b}, nil
}

// A zero limit preserves local replay of oversized legacy JSON. Always bound
// gzip expansion, and read through EOF to validate the trailer before success.
func copyHistoryBatch(ctx context.Context, f *os.File, dst io.Writer, limit int64) (int64, error) {
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	compressed, err := gzipBatch(f)
	if err != nil {
		return 0, err
	}
	var r io.Reader = f
	var input *bufio.Reader
	if compressed {
		if st.Size() > MaxBatchSize {
			return 0, errInvalidHistory
		}
		if limit == 0 {
			limit = MaxBatchSize
		}
		input = bufio.NewReader(f)
		z, err := gzip.NewReader(input)
		if err != nil {
			return 0, err
		}
		defer z.Close()
		z.Multistream(false)
		r = z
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
	buf := make([]byte, size)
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
		if _, err := input.ReadByte(); err != io.EOF {
			return 0, errInvalidHistory
		}
	}
	return total, nil
}

func (s *Store) compressionEnabled() bool {
	_, err := os.Lstat(filepath.Join(s.root, "history", ".stfolder"))
	return os.Getenv("SHIORI_HISTORY_COMPRESSION") != "0" && errors.Is(err, os.ErrNotExist)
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
	var snapshot *Tx
	dirs := map[string]dirStamp{}
	err := s.Read(func(tx *Tx) error {
		snapshot = tx
		for owner := range tx.replayed {
			if !CanonicalOwner(owner) || owner == s.machine && tx.checkWriter() != nil {
				continue
			}
			st, err := readDirStamp(s.historyDir(owner))
			if err != nil {
				return err
			}
			dirs[owner] = st
		}
		for _, d := range tx.Diagnostics {
			delete(dirs, d.MachineID)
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
		if err := syncDir(s.historyDir(owner)); err != nil {
			return err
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
				return fmt.Errorf("Compress history %s #%d: %w", owner, seq, err)
			}
		}
	}
	return nil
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
		if err := syncDir(path); err != nil {
			return err
		}
		*dir, err = readDirStamp(path)
		return err
	})
}
