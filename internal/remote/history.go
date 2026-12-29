package remote

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/3arc-dev/shiori/internal/domain"
	history "github.com/3arc-dev/shiori/internal/gen/shiori/history/v1"
	historyrpc "github.com/3arc-dev/shiori/internal/gen/shiori/history/v1/historyv1connect"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

// Removal locks the same inode exclusively. Recheck its name after acquiring
// the lock so a target replaced during download cannot authorize publication.
func (t Target) lockRegistration(root string) (*os.File, error) {
	path, err := targetPath(root, t.Name)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrUnknownTarget
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_SH); err != nil {
		file.Close()
		return nil, err
	}
	var saved Target
	info, err := file.Stat()
	named, statErr := os.Lstat(path)
	if err != nil || statErr != nil || !os.SameFile(info, named) || json.NewDecoder(file).Decode(&saved) != nil || saved != t {
		file.Close()
		return nil, ErrUnknownTarget
	}
	return file, nil
}

var errPage = errors.New("Invalid or inconsistent history manifest")
var errPairAgain = errors.New("Pairing expired, revoked or target changed. Pair again")

// Do not persist a remote error body (or request URL) in local status.
func syncFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var rpc *socketapi.Error
	if connect.CodeOf(err) == connect.CodeUnauthenticated || (errors.As(err, &rpc) && rpc.Code == "unauthorized") {
		return errPairAgain
	}
	if connect.CodeOf(err) == connect.CodeResourceExhausted || (errors.As(err, &rpc) && rpc.Code == "capacity") {
		return errors.New("Peer is busy. Try again later")
	}
	return errors.New("History transfer failed. Check connectivity and retry")
}

func (c *Client) manifest(ctx context.Context, owner string) (state.Manifest, error) {
	var result state.Manifest
	var after uint64
	for {
		var page state.Manifest
		input := map[string]any{"owner": owner, "after": after, "highWater": result.HighWater, "maxSequence": result.MaxSequence}
		if err := c.RPC(ctx, "history.manifest", input, &page); err != nil {
			return result, syncFailure(ctx, err)
		}
		if !state.CanonicalOwner(page.Owner) || owner != "" && owner != page.Owner || page.HighWater > page.MaxSequence ||
			page.NextOwner != "" && (!state.CanonicalOwner(page.NextOwner) || page.NextOwner <= page.Owner) ||
			len(page.Batches)+len(page.ComparisonOnly) > state.ManifestPageSize {
			return result, errPage
		}
		switch page.BlockedReason {
		case "":
			if page.HighWater != page.MaxSequence || page.BlockedSequence != 0 || page.BlockedLength != 0 {
				return result, errPage
			}
		case "gap":
			if page.BlockedSequence != page.HighWater+1 || page.MaxSequence <= page.BlockedSequence {
				return result, errPage
			}
		case "oversized":
			if page.BlockedLength <= state.MaxBatchSize {
				return result, errPage
			}
		case "conflict", "invalid":
		default:
			return result, errPage
		}
		// A later page can discover corruption or an oversized file. Drop all
		// entries for this owner and report the specific stop, even when this
		// invalidates the previously advertised prefix. Never publish a partial pass.
		if page.BlockedReason != "" && page.BlockedReason != "gap" {
			page.Batches = nil
			page.ComparisonOnly = nil
			page.More = false
			return page, nil
		}
		if after == 0 {
			owner = page.Owner
			result = page
			result.Batches = nil
			result.ComparisonOnly = nil
		} else if page.HighWater != result.HighWater || page.MaxSequence != result.MaxSequence || page.NextOwner != result.NextOwner || page.BlockedReason != result.BlockedReason || page.BlockedSequence != result.BlockedSequence || page.BlockedLength != result.BlockedLength {
			return result, errPage
		}
		previous := after
		for index, entries := range [][]state.BatchInfo{page.Batches, page.ComparisonOnly} {
			for _, b := range entries {
				if b.Sequence <= after || b.Sequence > page.MaxSequence || b.Length == 0 || b.Length > state.MaxBatchSize || len(b.SHA256) != sha256.Size {
					return result, errPage
				}
				if index == 0 {
					if b.Sequence != after+1 || b.Sequence > page.HighWater {
						return result, errPage
					}
				} else if after < page.HighWater || page.BlockedReason == "gap" && b.Sequence <= page.BlockedSequence {
					return result, errPage
				}
				after = b.Sequence
			}
		}
		result.Batches = append(result.Batches, page.Batches...)
		result.ComparisonOnly = append(result.ComparisonOnly, page.ComparisonOnly...)
		if !page.More {
			if uint64(len(result.Batches)) != result.HighWater || (result.BlockedReason == "" || result.BlockedReason == "gap") && after != result.MaxSequence {
				return result, errPage
			}
			result.More = false
			return result, nil
		}
		if after <= previous || after >= page.MaxSequence {
			return result, errPage
		}
	}
}

func (c *Client) fetchBatch(ctx context.Context, s *state.Store, manifest state.Manifest, info state.BatchInfo) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var lock *os.File
	defer func() {
		if lock != nil {
			lock.Close()
		}
	}()
	return s.ReceiveBatch(ctx, manifest, info, func(put func(uint64, []byte) error) error {
		stream, err := historyrpc.NewHistorySyncServiceClient(c.client).GetBatch(c.authorized(ctx), &history.GetBatchRequest{Owner: manifest.Owner, Sequence: info.Sequence})
		if err != nil {
			return syncFailure(ctx, err)
		}
		defer stream.Close()
		for {
			chunk, err := stream.Receive()
			if err == io.EOF {
				break
			}
			if err != nil {
				return syncFailure(ctx, err)
			}
			if err := put(chunk.Offset, chunk.Data); err != nil {
				return err
			}
		}
		lock, err = c.target.lockRegistration(s.Root())
		return err
	})
}

func (c *Client) pullHistory(ctx context.Context, s *state.Store, imported *atomic.Uint64) error {
	var problems []error
	for owner := ""; ; {
		m, err := c.manifest(ctx, owner)
		if err != nil {
			return errors.Join(append(problems, err)...)
		}
		if owner == "" && domain.ValidMachinePrefix(m.MachinePrefix) {
			c.syncedPrefix = strings.ToLower(m.MachinePrefix)
		}
		if owner == "" && ValidDeviceName(m.MachineName) {
			c.syncedName = m.MachineName
		}
		lock, err := c.target.lockRegistration(s.Root())
		if err != nil {
			return err
		}
		missing, err := s.CompareHistory(ctx, c.target.MachineID, m)
		lock.Close()
		if err == nil {
			for _, info := range missing {
				published, receiveErr := c.fetchBatch(ctx, s, m, info)
				if published {
					imported.Add(1)
				}
				if receiveErr != nil {
					err = fmt.Errorf("History %s #%d: %w", m.Owner, info.Sequence, receiveErr)
					break
				}
			}
		}
		if err == nil {
			err = m.Problem()
		}
		if err != nil {
			problems = append(problems, err)
			if ctx.Err() != nil || errors.Is(err, errPairAgain) || errors.Is(err, ErrUnknownTarget) || c.target.MachineID == s.MachineID() {
				break
			}
		}
		if m.NextOwner == "" {
			break
		}
		owner = m.NextOwner
	}
	return errors.Join(problems...)
}
