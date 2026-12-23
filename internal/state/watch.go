package state

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

var ErrCursorExpired = errors.New("Watch cursor expired")

type WatchQuery struct {
	Since         string        `json:"since"`
	Timeout       time.Duration `json:"timeout"`
	Types         []string      `json:"types"`
	Project       string        `json:"project"`
	IncludeResult bool          `json:"includeResult,omitempty"`
	Session       string        `json:"session"`
}

type WatchResult struct {
	Cursor string       `json:"cursor"`
	Events []WatchEvent `json:"events"`
}

type WatchReply struct {
	ShortID   string   `json:"shortId"`
	FinalText string   `json:"finalText"`
	Truncated bool     `json:"truncated"`
	PRURLs    []string `json:"prUrls"`
}

type WatchEvent struct {
	*WatchReply
	turnID    string
	Seq       int64   `json:"seq"`
	Type      string  `json:"type"`
	SessionID string  `json:"sessionId"`
	Project   *string `json:"project"`
	Timestamp string  `json:"timestamp"`
	RequestID string  `json:"requestId,omitempty"`
	Masked    *bool   `json:"masked,omitempty"`
}

type Watcher struct {
	mu       sync.Mutex
	store    *Store
	seq      uint64
	active   map[string]watchTurn
	handoffs map[string]bool
	hidden   map[string]bool
	high     int64
	ring     [1024]WatchEvent
	waiters  int
	tick     *watchTick
}

type watchTurn struct {
	id          string
	permissions map[string]bool
}

type watchTick struct {
	ready chan struct{}
	timer *time.Timer
	err   error
}

func NewWatcher(s *Store) *Watcher {
	return &Watcher{store: s, hidden: make(map[string]bool), active: make(map[string]watchTurn), handoffs: make(map[string]bool)}
}

func watchCursor(seq int64) string {
	return base64.RawURLEncoding.EncodeToString(binary.BigEndian.AppendUint64(nil, uint64(seq)))
}

func (q WatchQuery) validate() (int64, error) {
	if q.Timeout < 0 || q.Timeout > 90*time.Second {
		return 0, domain.Invalid("Watch timeout must be between 0 and 90s")
	}
	for _, kind := range q.Types {
		switch kind {
		case "permission", "turn_completed", "turn_failed":
		default:
			return 0, domain.Invalid("Invalid watch event type")
		}
	}
	if q.Since == "" {
		return 0, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(q.Since)
	if err == nil && len(data) == 8 {
		seq := int64(binary.BigEndian.Uint64(data))
		if seq >= 0 && watchCursor(seq) == q.Since {
			return seq, nil
		}
	}
	return 0, domain.Invalid("Invalid watch cursor")
}

// Capture the contiguous published prefix before replay, even under continuous writes.
func (w *Watcher) boundary(dir string) (uint64, error) {
	lo := w.seq
	hi := lo + 1
	for {
		_, err := os.Lstat(filepath.Join(dir, fileName(hi)))
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return 0, err
		}
		lo = hi
		hi += hi - w.seq
	}
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		_, err := os.Lstat(filepath.Join(dir, fileName(mid)))
		if errors.Is(err, os.ErrNotExist) {
			hi = mid
		} else if err != nil {
			return 0, err
		} else {
			lo = mid
		}
	}
	return lo, nil
}

func (w *Watcher) scan(ctx context.Context) error {
	s := w.store
	dir := filepath.Join(s.root, "history", s.machine)
	end, err := w.boundary(dir)
	if err != nil {
		return err
	}
	for w.seq < end {
		if err := ctx.Err(); err != nil {
			return err
		}
		seq := w.seq + 1
		data, err := readHistoryBatchContext(ctx, filepath.Join(dir, fileName(seq)))
		if err != nil {
			return err
		}
		b, problem := decodeHistoryBatch(data)
		if problem != "" || b.MachineID != s.machine || b.Seq != seq || !domain.ValidID(b.ThreadID) || len(b.Changes) == 0 {
			return errInvalidHistory
		}
		// A receipt may replace just the start or finish of a turn.
		if b.Changes[0].Receipt != nil || b.Changes[0].Purge != nil || w.hidden[b.ThreadID] {
			delete(w.active, b.ThreadID)
			w.hidden[b.ThreadID] = true
			w.seq = seq
			continue
		}
		if !w.validBatch(b) {
			return errInvalidHistory
		}
		w.project(b)
		w.seq = seq
	}
	return nil
}

// Validate the entire batch before changing the ring or permission IDs.
// Only the current turn ID is needed to check transitions across batches.
func (w *Watcher) validBatch(b batch) bool {
	if !domain.ValidID(b.ThreadID) || !domain.ValidTime(b.At) || len(b.Changes) == 0 {
		return false
	}
	turn := w.active[b.ThreadID].id
	for _, c := range b.Changes {
		fields := 0
		for _, present := range []bool{c.Thread != nil, c.Start != nil, c.Finish != nil, c.Commands != nil, c.Value != nil, c.Events != nil, c.Handoff.HandoffID != ""} {
			if present {
				fields++
			}
		}
		if c.Kind == "delete" || c.Kind == "unarchive" {
			if fields != 0 || turn != "" {
				return false
			}
			continue
		}
		if fields != 1 {
			return false
		}
		switch c.Kind {
		case "create":
			if turn != "" || c.Thread == nil || !domain.ValidProvider(c.Thread.Provider) || !domain.ValidTime(c.Thread.CreatedAt) || !domain.ValidRepoKey(c.Thread.RepoKey) {
				return false
			}
		case "handoff":
			if w.handoffs[c.Handoff.HandoffID] || !validHandoffLink(b, domain.HandoffLink(c.Handoff)) {
				return false
			}
		case "start":
			if turn != "" || c.Start == nil || !domain.ValidID(c.Start.TurnID) || !domain.ValidTime(c.Start.SentAt) || c.Start.Generation == 0 {
				return false
			}
			turn = c.Start.TurnID
		case "events":
			if turn == "" || len(c.Events) == 0 {
				return false
			}
			for _, entry := range c.Events {
				e := entry.Value
				if !domain.ValidID(entry.ID) || !validEvent(e) {
					return false
				}
				if e["type"] == "permission" {
					if e["requestId"] == "" {
						return false
					}
					for _, key := range []string{"masked", "autoApproved"} {
						if _, ok := e[key].(bool); e[key] != nil && !ok {
							return false
						}
					}
				}
			}
		case "finish":
			f := c.Finish
			if turn == "" || f == nil || f.TurnID != turn || f.ExitCode < 0 || f.ErrorKind != "" && !domain.ValidErrorKind(f.ErrorKind) {
				return false
			}
			switch f.Status {
			case "completed", "stopped", "error", "needs_permission":
				turn = ""
			default:
				return false
			}
		case "commands":
			if c.Commands == nil {
				return false
			}
		case "title":
			if c.Value == nil {
				return false
			}
		case "archive":
			if turn != "" || c.Value == nil || !domain.ValidTime(*c.Value) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (w *Watcher) project(b batch) {
	id := b.ThreadID
	emit := func(kind, request string, masked *bool) {
		w.high++
		w.ring[(w.high-1)%int64(len(w.ring))] = WatchEvent{turnID: w.active[id].id, Seq: w.high, Type: kind, SessionID: id, Timestamp: b.At, RequestID: request, Masked: masked}
	}
	for _, c := range b.Changes {
		switch c.Kind {
		case "handoff":
			w.handoffs[c.Handoff.HandoffID] = true
		case "start":
			w.active[id] = watchTurn{id: c.Start.TurnID, permissions: make(map[string]bool)}
		case "events":
			for _, entry := range c.Events {
				e := entry.Value
				if e["type"] != "permission" || w.active[id].permissions[entry.ID] {
					continue
				}
				w.active[id].permissions[entry.ID] = true
				if e["decision"] != nil || e["autoApproved"] == true {
					continue
				}
				request, _ := e["requestId"].(string)
				masked, _ := e["masked"].(bool)
				emit("permission", request, &masked)
			}
		case "finish":

			switch c.Finish.Status {
			case "completed":
				emit("turn_completed", "", nil)
			case "error", "needs_permission":
				emit("turn_failed", "", nil)
			}
			delete(w.active, id)
		}
	}
}

// The first waiter to wake scans for the whole group. No poller runs while idle.
func (w *Watcher) nextTick() *watchTick {
	if w.tick == nil {
		ready := make(chan struct{})
		w.tick = &watchTick{ready: ready, timer: time.AfterFunc(100*time.Millisecond, func() { close(ready) })}
	}
	return w.tick
}

func (w *Watcher) Watch(ctx context.Context, q WatchQuery) (WatchResult, error) {
	since, err := q.validate()
	if err != nil {
		return WatchResult{}, err
	}
	if q.Session != "" && !domain.ValidMachineID(q.Session) {
		err := w.store.Read(func(tx *Tx) error {
			id, err := tx.ResolveThreadID(q.Session)
			if errors.Is(err, domain.ErrNotFound) {
				return domain.Invalid("Unknown session ID")
			}
			q.Session = id
			return err
		})
		if err != nil {
			return WatchResult{}, err
		}
	}
	deadline := time.NewTimer(q.Timeout)
	defer deadline.Stop()
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.scan(ctx); err != nil {
		return WatchResult{}, err
	}
	if q.Since == "" {
		since = w.high
	}
	if since > w.high {
		return WatchResult{}, domain.Invalid("Watch cursor is ahead of history")
	}
	w.waiters++
	defer func() {
		w.waiters--
		if w.waiters == 0 && w.tick != nil {
			w.tick.timer.Stop()
			w.tick = nil
		}
	}()
	expired := q.Timeout == 0
	validateProject := q.Project != ""
	for {
		if err := ctx.Err(); err != nil {
			return WatchResult{}, err
		}
		if since < w.high-int64(len(w.ring)) {
			return WatchResult{}, ErrCursorExpired
		}
		result := WatchResult{Cursor: watchCursor(w.high), Events: []WatchEvent{}}
		for since < w.high {
			event := w.ring[since%int64(len(w.ring))]
			since++
			if w.hidden[event.SessionID] || q.Session != "" && q.Session != event.SessionID || len(q.Types) > 0 && !slices.Contains(q.Types, event.Type) {
				continue
			}
			if event.Masked != nil {
				masked := *event.Masked
				event.Masked = &masked
			}
			result.Events = append(result.Events, event)
		}
		if validateProject || len(result.Events) > 0 {
			w.mu.Unlock()
			err := w.store.watchProjects(ctx, &result, q.Project)
			if err == nil && q.IncludeResult && len(result.Events) > 0 {
				err = w.store.watchReplies(ctx, result.Events)
			}
			w.mu.Lock()
			if err != nil {
				return WatchResult{}, err
			}
			validateProject = false
		}
		if expired || len(result.Events) > 0 {
			return result, nil
		}
		tick := w.nextTick()
		w.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-deadline.C:
			expired = true
		case <-tick.ready:
		}
		w.mu.Lock()
		if err := ctx.Err(); err != nil {
			return WatchResult{}, err
		}
		if w.tick == tick {
			if tick.timer.Stop() {
				close(tick.ready)
			}
			w.tick = nil
			tick.err = w.scan(ctx)
		}
		if tick.err != nil && !errors.Is(tick.err, context.Canceled) && !errors.Is(tick.err, context.DeadlineExceeded) {
			return WatchResult{}, tick.err
		}
	}
}

func (s *Store) watchProjects(ctx context.Context, result *WatchResult, query string) error {
	projects, err := s.readProjectsUnlocked()
	if err != nil {
		return err
	}
	var projectID string
	if query != "" {
		p, err := ResolveProject(projects, query)
		if err != nil {
			return domain.Invalid(err.Error())
		}
		projectID = p.ID
	}
	matcher := NewProjectMatcher(projects)
	refs := map[string]*domain.ProjectRef{}
	matches := result.Events[:0]
	for _, event := range result.Events {
		if err := ctx.Err(); err != nil {
			return err
		}
		ref, ok := refs[event.SessionID]
		if !ok && len(projects) > 0 {
			local, err := s.readLocalRaw(event.SessionID)
			if err != nil {
				return err
			}
			if local != nil {
				ref = matcher.Find(local.Cwd)
			}
			refs[event.SessionID] = ref
		}
		if projectID != "" && (ref == nil || ref.ID != projectID) {
			continue
		}
		if ref != nil {
			event.Project = &ref.Name
		}
		matches = append(matches, event)
	}
	result.Events = matches
	return nil
}

func (s *Store) watchReplies(ctx context.Context, events []WatchEvent) error {
	return s.Read(func(tx *Tx) error {
		shorts, err := tx.ShortIDs()
		if err != nil {
			return err
		}
		for i := range events {
			e := &events[i]
			if e.Type == "permission" {
				continue
			}
			h := tx.history[e.SessionID]
			if h.deleted {
				continue
			}
			for _, turn := range h.thread.Turns {
				if turn.ID == e.turnID {
					reply := &WatchReply{ShortID: shorts[e.SessionID]}
					reply.FinalText, reply.Truncated, reply.PRURLs = domain.ReplySummary(domain.TurnText(turn))
					e.WatchReply = reply
					break
				}
			}
		}
		return ctx.Err()
	})
}
