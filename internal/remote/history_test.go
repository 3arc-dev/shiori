package remote

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

func TestScheduledPullWaitsForManualAndRechecksRegistration(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		target := Target{Name: "desk"}
		active := &syncPeer{target: target, pull: func() {}, idle: make(chan struct{})}
		m := SyncManager{store: store, ctx: t.Context(), peers: map[string]*syncPeer{target.Name: active}}
		done := make(chan error, 1)
		go func() { _, err := m.pull(t.Context(), target.Name, "", &target); done <- err }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("invalidation lost during active download: %v", err)
		default:
		}
		active.pull = nil
		close(active.idle)
		if err := <-done; !errors.Is(err, ErrUnknownTarget) {
			t.Fatalf("registration not checked again: %v", err)
		}
	})
}

func TestManifestChecksEveryPage(t *testing.T) {
	const owner = "00000000-0000-4000-8000-000000000001"
	const next = "00000000-0000-4000-8000-000000000002"
	for _, name := range []string{"oversize", "owner", "next", "water", "hole", "empty", "hash", "length"} {
		t.Run(name, func(t *testing.T) {
			g, _, c := testGateway(t, socketapi.Methods{"history.manifest": func(_ context.Context, raw json.RawMessage) (any, *socketapi.Error) {
				var req struct{ After uint64 }
				if err := json.Unmarshal(raw, &req); err != nil {
					t.Error(err)
				}
				m := state.Manifest{Owner: owner, HighWater: 129, MaxSequence: 129, NextOwner: next}
				batch := func(seq uint64) state.BatchInfo {
					return state.BatchInfo{Sequence: seq, Length: 1, SHA256: make([]byte, 32)}
				}
				if req.After == 0 {
					for i := uint64(1); i <= 128; i++ {
						m.Batches = append(m.Batches, batch(i))
					}
					m.More = true
					return m, nil
				}
				if req.After != 128 {
					t.Error("unexpected cursor", req.After)
				}
				m.Batches = []state.BatchInfo{batch(129)}
				switch name {
				case "oversize":
					m.HighWater = 128
					m.Batches = nil
					m.BlockedSequence = 129
					m.BlockedReason = "oversized"
					m.BlockedLength = state.MaxBatchSize + 1
				case "owner":
					m.Owner = next
					m.NextOwner = ""
				case "next":
					m.NextOwner = owner
				case "water":
					m.HighWater++
					m.MaxSequence++
				case "hole":
					m.Batches[0].Sequence = 127
				case "empty":
					m.Batches = nil
					m.More = true
				case "hash":
					m.Batches[0].SHA256 = []byte{1}
				case "length":
					m.Batches[0].Length = 0
				}
				return m, nil
			}})
			testPair(t, g, c)
			page, err := c.manifest(t.Context(), "")
			if name == "oversize" {
				if err != nil || page.NextOwner != next || len(page.Batches) > 0 || page.Problem() == nil || !strings.Contains(page.Problem().Error(), "#129: batch size 268435457 exceeds 268435456") {
					t.Fatalf("lost stop: %+v, %v", page, err)
				}
			} else if !errors.Is(err, errPage) {
				t.Fatalf("malformed manifest accepted: %v", err)
			}
		})
	}
}

func TestHistoryTransferAndWatchCancelOnDowngrade(t *testing.T) {
	var live atomic.Int32
	started := make(chan struct{}, 2)
	block := func(ctx context.Context, _ json.RawMessage) (any, *socketapi.Error) {
		live.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		live.Add(-1)
		return nil, &socketapi.Error{Code: "unauthorized", Message: "canceled"}
	}
	g, _, c := testGateway(t, socketapi.Methods{"history.manifest": block, "ui.waitChanges": block})
	testPair(t, g, c)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 2)
	go func() { done <- c.Watch(ctx, func(string, uint64) {}) }()
	go func() { done <- c.RPC(ctx, "history.manifest", nil, nil) }()
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("watch and manifest did not overlap")
		}
	}
	wantFailure(t, c.RPC(ctx, "history.manifest", nil, nil), "capacity")
	if err := g.Devices.SetScope(c.target.DeviceID, wire.ReadOnly); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("accepted after downgrade")
			}
		case <-ctx.Done():
			t.Fatal("not canceled by downgrade")
		}
	}
	if live.Load() != 0 {
		t.Fatal("stale operation")
	}
}

func TestPreferenceReaderRechecksGrantAndWireSize(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("A", 43)
	ctx := context.WithValue(t.Context(), deviceKey{}, Device{ID: id})
	path := filepath.Join(store.Root(), "local", "settings-sync.json")
	policy := `{"shareWith":["` + id + `"],"autoArchive":true}`
	set := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, policy string
		size         int
		want         string
	}{
		{"limit", policy, preferenceLimit - 4, ""},
		{"over", policy, preferenceLimit - 3, "internal"},
		{"removed", "", 2, "forbidden"},
		{"archive disabled", `{"shareWith":["` + id + `"]}`, 2, "forbidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set(policy)
			called := false
			handler := PreferenceReader(store.Root(), func(_ context.Context, archive bool) ([]byte, error) {
				called = true
				if !archive {
					t.Fatal("archive unexpectedly disabled")
				}
				if tc.policy == "" {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				} else {
					set(tc.policy)
				}
				return make([]byte, tc.size), nil
			})
			got, issue := handler(ctx, nil)
			if !called || tc.want == "" && (issue != nil || got == nil) || tc.want != "" && (issue == nil || issue.Code != tc.want || got != nil) {
				t.Fatalf("read=%v response=%T issue=%v", called, got, issue)
			}
		})
	}
}
