package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func watchRead(t *testing.T, w *Watcher, q WatchQuery) WatchResult {
	t.Helper()
	got, err := w.Watch(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cursor == "" || got.Events == nil {
		t.Fatalf("invalid watch envelope: %+v", got)
	}
	return got
}

func watchReopen(t *testing.T, s *Store) *Store {
	t.Helper()
	other, err := Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	return other
}

func watchStart(t *testing.T, s *Store) Started {
	t.Helper()
	id, gen := makeDraft(t, s, "codex")
	return startFixture(t, s, id, gen, testOwner)
}

func watchSave(t *testing.T, s *Store, r Started, status string, events ...Event) string {
	t.Helper()
	now := time.Now()
	var end *End
	if status != "" {
		end = &End{TurnID: r.Run.TurnID, Status: status}
		if status == "error" {
			msg := "private failure"
			end.Error = &msg
			end.ErrorKind = domain.ErrorKindProviderError
			end.ExitCode = 1
		}
	}
	update(t, s, func(tx *Tx) error { return tx.SaveOutput(r.Thread.ID, r.Run.ID, events, nil, end, now) })
	return domain.Timestamp(now)
}

func watchPermission(id string) Event {
	return Event{ID: id, Value: domain.Event{"type": "permission", "requestId": "request-" + id, "options": []any{}, "title": "private prompt", "command": "private command", "path": "/private/example", "result": "private result", "raw": "private event"}}
}

func TestWatchLocalReplayEnvelope(t *testing.T) {
	s, remote := newTestStore(t), newTestStore(t)
	finishedFixture(t, remote)
	copyCanonicalHistory(t, remote, s)
	w := NewWatcher(s)
	before := watchRead(t, w, WatchQuery{})
	worker := watchReopen(t, s)
	r := watchStart(t, worker)
	masked := watchPermission("a")
	masked.Value["masked"] = true
	auto := watchPermission("auto")
	auto.Value["decision"] = "allow_once"
	auto.Value["autoApproved"] = true
	first := watchSave(t, worker, r, "", masked, auto)
	changed := watchPermission("a")
	changed.Value["title"] = "updated"
	watchSave(t, worker, r, "", changed)
	decided := watchPermission("a")
	decided.Value["decision"] = "allow_once"
	second := watchSave(t, worker, r, "", decided, watchPermission("b"))
	approved := watchPermission("b")
	approved.Value["decision"] = "allow_once"
	last := watchSave(t, worker, r, "completed", approved)
	snapshot := watchRead(t, w, WatchQuery{})
	if len(snapshot.Events) != 0 || snapshot.Cursor == before.Cursor {
		t.Fatalf("snapshot: %+v", snapshot)
	}
	q := WatchQuery{Since: before.Cursor}
	got := watchRead(t, w, q)
	expected := map[string]any{"cursor": snapshot.Cursor, "events": []any{
		map[string]any{"seq": 1, "type": "permission", "sessionId": r.Thread.ID, "project": nil, "timestamp": first, "requestId": "request-a", "masked": true},
		map[string]any{"seq": 2, "type": "permission", "sessionId": r.Thread.ID, "project": nil, "timestamp": second, "requestId": "request-b", "masked": false},
		map[string]any{"seq": 3, "type": "turn_completed", "sessionId": r.Thread.ID, "project": nil, "timestamp": last},
	}}
	// Compare the entire wire object so additional fields also fail the test.
	var actual map[string]any
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &actual); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := json.Marshal(actual)
	if err != nil || string(normalized) != string(want) {
		t.Fatalf("watch JSON = %s, want %s (%v)", data, want, err)
	}
	if replay := watchRead(t, NewWatcher(watchReopen(t, s)), q); !reflect.DeepEqual(replay, got) {
		t.Fatalf("restart changed replay: %+v", replay)
	}
}

func TestWatchFiltersAndTerminalStatuses(t *testing.T) {
	s := newTestStore(t)
	w := NewWatcher(s)
	start := watchRead(t, w, WatchQuery{}).Cursor
	a := watchStart(t, s)
	denied := watchPermission("shared")
	denied.Value["decision"] = "decline"
	watchSave(t, s, a, "", watchPermission("shared"))
	watchSave(t, s, a, "error", denied)
	b := watchStart(t, s)
	watchSave(t, s, b, "", watchPermission("shared"))
	watchSave(t, s, b, "needs_permission", denied)
	watchSave(t, s, watchStart(t, s), "stopped")
	finishedFixture(t, s)
	all := watchRead(t, w, WatchQuery{Since: start})
	var kinds []string
	for _, e := range all.Events {
		kinds = append(kinds, e.Type)
	}
	if !reflect.DeepEqual(kinds, []string{"permission", "turn_failed", "permission", "turn_failed", "turn_completed"}) {
		t.Fatalf("types: %v", kinds)
	}
	// Change the isolated fixture after projection. Names must be resolved at read time.
	p := domain.Project{ID: "eead6ac4-bc31-416b-91ae-76d947302d54", Name: "fixture", Cwd: s.root, CreatedAt: domain.Timestamp(time.Now())}
	other := p
	other.ID = "ba09a252-d1ba-4004-bcbe-40d690c1e55b"
	other.Name = "fixture-other"
	other.Cwd = t.TempDir()
	if err := writeJSON(s.projectsPath(), projectsFile{Projects: []domain.Project{p, other}}, true); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{p.Name, p.ID, other.Name} {
		q := WatchQuery{Since: start, Types: []string{"permission", "turn_failed"}, Session: b.Thread.ID, Project: project}
		got := watchRead(t, w, q)
		if got.Cursor != all.Cursor {
			t.Fatal("cursor did not advance over trailing nonmatches")
		}
		if project == other.Name {
			if len(got.Events) != 0 {
				t.Fatal("matched wrong project")
			}
			continue
		}
		if len(got.Events) != 2 {
			t.Fatalf("filtered: %+v", got)
		}
		for i, e := range got.Events {
			if e.Seq != int64(i+3) || e.SessionID != b.Thread.ID || e.Project == nil || *e.Project != p.Name {
				t.Fatalf("event: %+v", e)
			}
		}
	}
	only := watchRead(t, w, WatchQuery{Since: start, Types: []string{"turn_completed"}})
	if len(only.Events) != 1 || only.Events[0].Seq != 5 {
		t.Fatalf("type filter: %+v", only)
	}
}

func TestWatchRetentionAcrossRestart(t *testing.T) {
	s := newTestStore(t)
	w := NewWatcher(s)
	zero := watchRead(t, w, WatchQuery{}).Cursor
	r := watchStart(t, s)
	watchSave(t, s, r, "", watchPermission("0"))
	one := watchRead(t, w, WatchQuery{}).Cursor
	batch := make([]Event, 1024)
	for i := range batch {
		batch[i] = watchPermission(fmt.Sprint(i + 1))
	}
	watchSave(t, s, r, "", batch...)
	var cursor string
	for _, reader := range []*Watcher{w, NewWatcher(watchReopen(t, s))} {
		_, err := reader.Watch(t.Context(), WatchQuery{Since: zero, Types: []string{"turn_failed"}})
		if !errors.Is(err, ErrCursorExpired) {
			t.Fatalf("expired before filtering: %v", err)
		}
		got := watchRead(t, reader, WatchQuery{Since: one})
		if len(got.Events) != 1024 {
			t.Fatalf("retained %d", len(got.Events))
		}
		for i, e := range got.Events {
			if e.Seq != int64(i+2) || e.RequestID != fmt.Sprintf("request-%d", i+1) {
				t.Fatalf("event %d: %+v", i, e)
			}
		}
		if cursor != "" && cursor != got.Cursor {
			t.Fatal("cursor changed across restart")
		}
		cursor = got.Cursor
	}
}

func TestWatchInvalidQuery(t *testing.T) {
	s := newTestStore(t)
	w := NewWatcher(s)
	ahead := newTestStore(t)
	id := finishedFixture(t, ahead)
	future := watchRead(t, NewWatcher(ahead), WatchQuery{}).Cursor
	for _, q := range []WatchQuery{{Since: "!"}, {Since: future}, {Timeout: -1}, {Timeout: 90*time.Second + 1}, {Types: []string{"permission", "unknown"}}, {Types: []string{""}}, {Session: id[:8]}, {Session: "invalid"}} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err := w.Watch(ctx, q)
		cancel()
		if !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%+v: %v", q, err)
		}
	}
}

func TestWatchConcurrentWorkerAndCancellation(t *testing.T) {
	s := newTestStore(t)
	w := NewWatcher(s)
	worker := watchReopen(t, s)
	since := watchRead(t, w, WatchQuery{}).Cursor
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type response struct {
		result WatchResult
		err    error
	}
	const n = 6
	replies := make(chan response, n)
	canceled := make(chan error, 1)
	q := WatchQuery{Since: since, Timeout: 5 * time.Second}
	for range n {
		go func() { got, err := w.Watch(t.Context(), q); replies <- response{got, err} }()
	}
	go func() { _, err := w.Watch(ctx, q); canceled <- err }()
	select {
	case early := <-replies:
		t.Fatalf("returned before write: %+v", early)
	case <-time.After(150 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled watcher blocked")
	}
	id := finishedFixture(t, worker)
	deadline := time.After(3 * time.Second)
	want := watchRead(t, NewWatcher(worker), WatchQuery{Since: since})
	for range n {
		select {
		case reply := <-replies:
			if reply.err != nil || len(reply.result.Events) != 1 || reply.result.Events[0].SessionID != id || !reflect.DeepEqual(reply.result, want) {
				t.Fatalf("waiter: %+v", reply)
			}
		case <-deadline:
			t.Fatal("worker write did not wake all waiters")
		}
	}
}

func TestWatchTimeoutAndDeadline(t *testing.T) {
	s := newTestStore(t)
	w := NewWatcher(s)
	since := watchRead(t, w, WatchQuery{}).Cursor
	finishedFixture(t, s)
	start := time.Now()
	got := watchRead(t, w, WatchQuery{Since: since, Timeout: 100 * time.Millisecond, Types: []string{"permission"}})
	if time.Since(start) < 100*time.Millisecond || len(got.Events) != 0 || got.Cursor == since || got.Cursor != watchRead(t, w, WatchQuery{}).Cursor {
		t.Fatalf("timeout: %+v", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := w.Watch(ctx, WatchQuery{Timeout: 90 * time.Second})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
}

func TestWatchUnreadableBatchRetry(t *testing.T) {
	s := newTestStore(t)
	w := NewWatcher(s)
	q := WatchQuery{Since: watchRead(t, w, WatchQuery{}).Cursor}
	id := finishedFixture(t, s)
	path := filepath.Join(historyPath(s), fileName(1))
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Watch(t.Context(), q); err == nil {
		t.Fatal("skipped unreadable history")
	}
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	got := watchRead(t, w, q)
	if len(got.Events) != 1 || got.Events[0].Seq != 1 || got.Events[0].SessionID != id {
		t.Fatalf("recovered: %+v", got)
	}
}

func TestWatchSkipsSharedHandoffWithoutAdvancingCursor(t *testing.T) {
	source, dest := newTestStore(t), newTestStore(t)
	b, _ := sharedFixture(t, source, dest)
	watcher := NewWatcher(dest)
	before := watchRead(t, watcher, WatchQuery{})
	update(t, dest, func(tx *Tx) error { return tx.append(b.ThreadID, b.At, b.Changes...) })
	after := watchRead(t, watcher, WatchQuery{Since: before.Cursor})
	if after.Cursor != before.Cursor || len(after.Events) != 0 {
		t.Fatalf("handoff emitted events: %+v", after)
	}
	id := finishedFixture(t, dest)
	next := watchRead(t, NewWatcher(dest), WatchQuery{Since: before.Cursor})
	if len(next.Events) != 1 || next.Events[0].SessionID != id || next.Events[0].Seq != 1 {
		t.Fatalf("replay after handoff: %+v", next)
	}
}

func TestWatchRejectsReusedHandoffID(t *testing.T) {
	source, dest := newTestStore(t), newTestStore(t)
	w := NewWatcher(dest)
	for seq := uint64(1); seq <= 2; seq++ {
		b, _ := sharedFixture(t, source, dest)
		b.Seq = seq
		if err := writeJSON(filepath.Join(dest.root, "history", dest.machine, fileName(seq)), b, true); err != nil {
			t.Fatal(err)
		}
		if seq == 1 {
			watchRead(t, w, WatchQuery{})
		}
	}
	if _, err := w.Watch(t.Context(), WatchQuery{}); !errors.Is(err, errInvalidHistory) || w.seq != 1 {
		t.Fatalf("duplicate handoff: seq=%d, err=%v", w.seq, err)
	}
}

func TestWatchReplyOptIn(t *testing.T) {
	s := newTestStore(t)
	w := NewWatcher(s)
	cursor := watchRead(t, w, WatchQuery{}).Cursor
	for _, status := range []string{"completed", "error"} {
		r := watchStart(t, s)
		const link = "https://github.com/example/repo/pull/7"
		masked := watchPermission("request")
		masked.Value["masked"] = true
		watchSave(t, s, r, "", masked)
		approved := watchPermission("request")
		approved.Value["decision"] = "allow_once"
		watchSave(t, s, r, status, approved,
			Event{ID: "hidden", Value: domain.Event{"type": "thought", "text": "private https://github.com/example/repo/pull/8"}},
			Event{ID: "reply", Value: domain.Event{"type": "text", "text": strings.Repeat("a", 4095) + "栞 " + link}},
		)
		q := WatchQuery{Since: cursor, Session: "#" + r.Thread.ID[:8], IncludeResult: true}
		got := watchRead(t, w, q)
		if len(got.Events) != 2 || got.Events[0].WatchReply != nil || got.Events[0].Masked == nil || !*got.Events[0].Masked {
			t.Fatal(got)
		}
		reply := got.Events[1].WatchReply
		if reply == nil || reply.ShortID == "" || !strings.HasPrefix(r.Thread.ID, reply.ShortID) || !reply.Truncated || reply.FinalText != strings.Repeat("a", 4095) || !reflect.DeepEqual(reply.PRURLs, []string{link}) {
			t.Fatalf("reply: %+v", reply)
		}
		q.IncludeResult = false
		q.Session = r.Thread.ID[:8]
		if watchRead(t, w, q).Events[1].WatchReply != nil {
			t.Fatal("reply leaked into default response")
		}
		q.IncludeResult = true
		update(t, s, func(tx *Tx) error { return tx.Delete(r.Thread.ID, time.Now()) })
		q.Session = r.Thread.ID
		if deleted := watchRead(t, w, q); len(deleted.Events) != 2 || deleted.Events[1].WatchReply != nil {
			t.Fatalf("deleted: %+v", deleted)
		}
		cursor = got.Cursor
	}
}
