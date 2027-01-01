package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"
)

func liveFixture() liveSession {
	return liveSession{
		liveTarget: liveTarget{liveRef: liveRef{MachineID: "owner", ID: "session"}, Name: "host", DeviceID: "device"},
		Online:     true, Scope: "full", TurnID: "turn", Provider: "codex", PermissionMode: "inherit",
		CanEnqueue: true, CanStop: true, CanAnswer: true,
		Approvals: []liveApproval{{RequestID: "request", Options: []liveOption{{OptionID: "allow"}}}},
	}
}

func TestSyncedActivityPreservesEventsWithoutRunningIndicator(t *testing.T) {
	turn := domain.Turn{Status: "running", Events: []domain.Event{{"type": "tool", "name": "example", "status": "in_progress"}}}
	synced := summarizeActivity(turn, true)
	if synced.working || !synced.hasDetails || synced.title != "At last sync  ·  1 tool event" {
		t.Fatalf("synced activity: %+v", synced)
	}
	if local := summarizeActivity(turn, false); !local.working || !strings.Contains(local.title, "example") {
		t.Fatalf("local activity: %+v", local)
	}
}

func TestLiveSyncedWindow(t *testing.T) {
	s := liveSession{Online: true, HasMoreTurns: true, Turns: []liveTurn{{ID: "earlier"}, {ID: "a", Prompt: "old", Output: "abcdef", SentAt: "stamp", Events: []domain.Event{{"type": "tool"}, {"type": "text", "text": "abcdef"}}}, {ID: "b", Output: "reply"}, {ID: "c"}}}
	prior := []domain.Turn{{ID: "first"}, {ID: "a", Status: "running", Attachments: []domain.Attachment{{Text: "file"}}, Events: []domain.Event{{"type": "text", "text": "abc"}}}}
	got, gap := s.merge(prior)
	if gap != -1 || len(got) != 4 || got[0].ID != "first" || got[1].ID != "a" || got[2].ID != "b" || got[3].ID != "c" || domain.TurnText(got[1]) != "abcdef" || got[1].SentAt != "stamp" || len(got[1].Events) != 2 || len(got[1].Attachments) != 1 || domain.TurnText(got[2]) != "reply" || domain.TurnText(prior[1]) != "abc" {
		t.Fatal(got, gap)
	}
	prior[1].Status = "completed"
	if got, _ := s.merge(prior); domain.TurnText(got[1]) != "abc" {
		t.Fatal(got)
	}
	s.Turns = s.Turns[2:]
	s.Turns[0].SentAt, s.Turns[1].SentAt = "2026-01-01T00:01:00Z", "2026-01-01T00:02:00Z"
	if got, _ := s.merge(prior); len(got) != 2 || got[1].ID != "a" {
		t.Fatal("replaced history without a valid timestamp", got)
	}
	prior[1].SentAt = "2026-01-01T00:00:00Z"
	if got, gap := s.merge(prior); gap != 2 || len(got) != 4 || got[2].ID != "b" {
		t.Fatal(got, gap)
	}
	s.HasMoreTurns = false
	if got, gap := s.merge(prior); gap != -1 || len(got) != 2 || got[0].ID != "b" {
		t.Fatal(got, gap)
	}
	s.RewindTurnID = "first"
	s.Turns = nil
	if got, _ := s.merge(prior); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestLivePollKeepsSyncedEventsAndChronology(t *testing.T) {
	synced := []domain.Turn{{ID: "a"}, {ID: "b", SentAt: "2026-01-01T00:02:00Z", Status: "running",
		Events: []domain.Event{{"type": "tool", "name": "shell"}, {"type": "text", "text": "abcdef"}}}}
	s := liveSession{Online: true, Turns: []liveTurn{{ID: "a"}}}
	if got, _ := s.merge(synced); len(got) != 2 {
		t.Fatal("stale poll hid the tail", got)
	}
	for _, tc := range []struct {
		update liveTurn
		want   string
	}{
		{liveTurn{ID: "b", Output: "abc", Truncated: true}, "abcdef"},
		{liveTurn{ID: "b", Output: "other"}, "abcdef"},
		{liveTurn{ID: "b", Output: "abcdefg"}, "abcdefg"},
	} {
		s.Turns = []liveTurn{tc.update}
		got, _ := s.merge(synced)
		if len(got) != 2 || domain.TurnText(got[1]) != tc.want || got[1].Events[0]["name"] != "shell" {
			t.Fatal(got)
		}
	}
	for _, page := range [][]liveTurn{{{ID: "b"}, {ID: "a"}}, {{ID: "b"}, {ID: "b"}}, {{ID: "b"}, {}}} {
		s.Turns = page
		if got, _ := s.merge(synced); len(got) != 2 || got[1].ID != "b" || got[1].Status != "running" {
			t.Fatal("invalid page changed synced history", got)
		}
	}
	s.HasMoreTurns = true
	s.Turns = []liveTurn{{ID: "c", SentAt: "2026-01-01T00:01:00Z"}, {ID: "d", SentAt: "2026-01-01T00:03:00Z"}}
	if got, gap := s.merge(synced); len(got) != 2 || got[0].ID != "c" || gap != 0 {
		t.Fatal(got, gap)
	}
	s.RewindTurnID = "earlier"
	s.Turns = s.Turns[:1]
	if got, gap := s.merge(synced); len(got) != 1 || got[0].ID != "c" || gap != 0 {
		t.Fatal(got, gap)
	}
}

func TestLiveModelAndRewindControls(t *testing.T) {
	s := liveFixture()
	s.Scope = "execute"
	s.CanSend, s.CanChangeModel, s.CanRewind = true, true, true
	s.CanEnqueue = false
	model, effort, fast := "", "", false
	send := s.command("send")
	send.Prompt = "next"
	send.Model, send.Effort, send.Fast = &model, &effort, &fast
	raw, err := json.Marshal(send)
	if err != nil || !s.allows(send) || !strings.Contains(string(raw), `"model":"","effort":"","fast":false`) {
		t.Fatal(string(raw), err)
	}
	root := t.TempDir()
	if err := send.save(root); err != nil {
		t.Fatal(err)
	}
	if err := send.remove(root); err != nil {
		t.Fatal(err)
	}
	rewind := s.command("rewind")
	rewind.TargetTurnID = "earlier"
	if s.allows(rewind) {
		t.Fatal("execute allowed rewind")
	}
	s.Scope = "full"
	if !s.allows(rewind) || rewind.TurnID != "turn" {
		t.Fatal(rewind)
	}
	s.RewindTurnID = "earlier"
	s.CanUndoRewind = true
	s.CanEnqueue = true
	if s.allows(send) || s.allows(rewind) || s.allows(s.command("stop")) || s.promptCommand().Action != "send" {
		t.Fatal("unexpected pending capability")
	}
	replacement := s.command("send")
	if s.allows(replacement) || replacement.liveTarget == send.liveTarget || !s.canEditModel() {
		t.Fatal("rewound input must be nonempty, independent and editable")
	}
	replacement.Model, replacement.Effort, replacement.Fast = &model, &effort, &fast
	replacement.Prompt = "edited"
	if !s.allows(replacement) || !s.allows(s.command("undoRewind")) {
		t.Fatal("first-turn rewind")
	}
	s.Scope = "execute"
	if s.allows(replacement) || s.allows(s.command("undoRewind")) {
		t.Fatal("execute changed pending rewind")
	}
	s.Scope, s.TurnID = "full", ""
	if s.canCompose() || s.allows(s.command("undoRewind")) {
		t.Fatal("missing pre-rewind tip")
	}
}

func TestLiveWireAndCapabilities(t *testing.T) {
	var s liveSession
	if err := json.Unmarshal([]byte(`{"machineId":"owner","id":"session","name":"host","deviceId":"device","online":true,"scope":"execute","canSend":true,"turnId":"turn","provider":"codex","permissionMode":"inherit","queuedCount":0,"turns":[{"output":"old"},{"output":"latest","truncated":true}]}`), &s); err != nil {
		t.Fatal(err)
	}
	if last := s.Turns; len(last) != 2 || last[1].Output != "latest" || !last[1].Truncated {
		t.Fatal("wrong live reply", last)
	}
	send := s.command("send")
	send.Prompt = " exact text\n"
	if !s.allows(send) || s.allows(s.command("stop")) || s.QueuedCount == nil || *s.QueuedCount != 0 {
		t.Fatal(s)
	}
	raw, err := json.Marshal(send)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"machineId":"owner","id":"session","name":"host","deviceId":"device","action":"send","turnId":"turn","provider":"codex","permissionMode":"inherit","draftGeneration":0,"prompt":" exact text\n"}`
	if string(raw) != want {
		t.Fatalf("control: %s", raw)
	}
	s = liveFixture()
	answer := s.command("answer")
	answer.RequestID, answer.OptionID = "request", "allow"
	queue := s.command("enqueue")
	queue.Prompt = "next"
	stop := s.command("stop")
	if !s.allows(queue) || !s.allows(stop) || !s.allows(answer) {
		t.Fatal("missing capabilities")
	}
	s.CanEnqueue = false
	if s.allows(queue) || !s.allows(stop) {
		t.Fatal("queue and stop must be independent")
	}
	s.Scope = "execute"
	if s.allows(answer) || !s.allows(stop) {
		t.Fatal("wrong access")
	}
	s.Scope = "read-only"
	if s.allows(stop) {
		t.Fatal("read-only stop")
	}
	for _, change := range []func(*liveSession){
		func(s *liveSession) { s.Online = false },
		func(s *liveSession) { s.DeviceID = "replacement" },
		func(s *liveSession) { s.TurnID = "next" },
		func(s *liveSession) { s.DraftGeneration++ },
		func(s *liveSession) { s.Provider = "pi" },
		func(s *liveSession) { s.PermissionMode = "other" },
	} {
		fresh := liveFixture()
		change(&fresh)
		if fresh.allows(queue) || fresh.allows(answer) || fresh.allows(stop) {
			t.Fatal("stale command", fresh)
		}
	}
	s = liveFixture()
	s.Approvals[0].Options[0].OptionID = "deny"
	if s.allows(answer) {
		t.Fatal("stale option")
	}
}

func TestLivePendingRecord(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "local")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c := liveFixture().command("answer")
	c.ID = "../../not-a-path"
	c.RequestID, c.OptionID = "request-123", "choice-456"
	if err := c.save(root); err != nil {
		t.Fatal(err)
	}
	path := c.path(root)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 || filepath.Dir(path) != dir {
		t.Fatalf("private path: %s %v %v", path, info, err)
	}
	other := c
	other.OptionID = "replacement"
	if other.save(root) == nil || other.remove(root) == nil {
		t.Fatal("replaced pending answer")
	}
	got, err := c.liveRef.restore(root)
	if err != nil || got == nil || *got != c {
		t.Fatalf("restore: %v %v", got, err)
	}
	for _, id := range []string{c.RequestID, c.OptionID, c.TurnID, c.DeviceID, c.ID} {
		if !strings.Contains(got.description(), id) {
			t.Fatal("missing identifier", id)
		}
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.liveRef.restore(root); err == nil || c.save(root) == nil {
		t.Fatal("replaced corrupt record")
	}
}

func TestLiveControlOutcomes(t *testing.T) {
	for _, tc := range []struct {
		outcome        string
		err            error
		pending, clear bool
	}{
		{"accepted", nil, false, true},
		{"rejected", nil, false, false},
		{"unknown", nil, true, false},
		{"", nil, true, false},
		{"accepted", errors.New("disconnected"), true, false},
	} {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
			t.Fatal(err)
		}
		c := liveFixture().command("enqueue")
		c.Prompt = "safe to recover\n"
		if err := c.save(root); err != nil {
			t.Fatal(err)
		}
		st := liveState{text: make(map[liveTarget]string)}
		st.restore(root, c.liveRef)
		newPair := c.liveTarget
		newPair.DeviceID = "other"
		if st.pending == nil || *st.pending != c || st.text[c.liveTarget] != c.Prompt || st.text[newPair] != "" {
			t.Fatal("incorrect recovery", st)
		}
		st.busy = true
		st.finish(root, c, tc.outcome, tc.err)
		saved, err := c.liveRef.restore(root)
		if err != nil || st.busy || st.storageErr != nil || (saved != nil) != tc.pending || (st.pending != nil) != tc.pending || (st.text[c.liveTarget] == "") != tc.clear {
			t.Fatalf("%+v: %+v %v", tc, st, err)
		}
		if tc.pending {
			st.clearPending(root, c)
			if st.pending != nil || st.text[c.liveTarget] != c.Prompt {
				t.Fatal("acknowledgment discarded prompt")
			}
		}
	}
}

func TestLiveIssuePersistsBeforeRPCAndNeverRetries(t *testing.T) {
	root := t.TempDir()
	c := liveFixture().command("enqueue")
	c.Prompt = "next"
	calls := 0
	call := func(_ context.Context, method string, args, _ any) error {
		calls++
		saved, err := c.liveRef.restore(root)
		if method != "targets.control" || args != c || err != nil || saved == nil || *saved != c {
			t.Fatalf("unrecorded RPC: %s %v %v", method, args, err)
		}
		return errors.New("reply lost")
	}
	if result := c.issue(t.Context(), root, "targets.control", call); result.rpcErr == nil || result.saveErr != nil || calls != 1 {
		t.Fatal(result, calls)
	}
	if result := c.issue(t.Context(), root, "targets.control", call); result.saveErr == nil || calls != 1 {
		t.Fatal("repeated outstanding request", calls)
	}
	st := liveState{text: map[liveTarget]string{c.liveTarget: "a later edit"}, pending: &c}
	st.finish(root, c, "accepted", nil)
	if st.storageErr != nil || st.text[c.liveTarget] != "a later edit" {
		t.Fatal("cleared unrelated text", st)
	}
}

func TestLiveInputBoundToTurnAndSettings(t *testing.T) {
	session := liveFixture()
	st := liveState{text: make(map[liveTarget]string)}
	root := t.TempDir()
	st.restore(root, session.liveRef)
	st.edit(session.promptCommand(), "next")
	if st.needsReview(session.promptCommand()) {
		t.Fatal("unexpected change")
	}
	session.TurnID = "other"
	st.edit(session.promptCommand(), "next edit")
	st = liveState{text: make(map[liveTarget]string)}
	st.restore(root, session.liveRef)
	if st.locked() || st.text[session.liveTarget] != "next edit" {
		t.Fatal(st)
	}
	if !st.needsReview(session.promptCommand()) {
		t.Fatal("silently retargeted a different turn")
	}
	session.TurnID = "turn"
	session.PermissionMode = "new-mode"
	if !st.needsReview(session.promptCommand()) {
		t.Fatal("silently changed permissions")
	}
	st.edit(session.promptCommand(), "")
	st.edit(session.promptCommand(), "new message")
	if st.needsReview(session.promptCommand()) {
		t.Fatal("new draft inherited old context")
	}
}

func TestLiveSettingsAnswerSharesLockAndClassifiesLocalFailures(t *testing.T) {
	root := t.TempDir()
	c := liveFixture().command("answer")
	c.RequestID, c.OptionID = "request", "choice"
	calls := 0
	call := func(_ context.Context, method string, args, out any) error {
		calls++
		saved, err := c.liveRef.restore(root)
		if method != "targets.answer" || args.(params)["requestId"] != c.RequestID || args.(params)["optionId"] != c.OptionID ||
			saved == nil || *saved != c || err != nil {
			t.Fatal(method, args, saved, err)
		}
		return errors.New("lost response")
	}
	reply := c.issue(t.Context(), root, "targets.answer", call)
	if reply.rpcErr == nil || reply.saveErr != nil {
		t.Fatal(reply)
	}
	if next := c.issue(t.Context(), root, "targets.control", call); next.saveErr == nil || calls != 1 {
		t.Fatal(next, calls)
	}
	w := &window{}
	w.localStatus = liveLocal{MachineID: "local", StateRoot: root}
	st := w.liveStateFor(c.liveRef)
	if !st.locked() || st != w.liveStateFor(c.liveRef) {
		t.Fatal("pending answer not shared")
	}
	st.clearPending(root, c)
	if st.locked() {
		t.Fatal(st.storageErr)
	}
	for _, code := range []string{"request_too_large", "capacity", "forbidden", "response_too_large"} {
		result := c.issue(t.Context(), root, "targets.answer", func(context.Context, string, any, any) error {
			return &socketclient.RPCError{Code: code}
		})
		st.pending = &c
		st.finish(root, c, result.Outcome, result.rpcErr)
		if code == "response_too_large" {
			if !st.locked() {
				t.Fatal("ambiguous response was cleared")
			}
		} else if st.locked() || result.Outcome != "rejected" || result.Problem == "" {
			t.Fatal(code, result)
		}
	}
}

func TestLiveOptionLabels(t *testing.T) {
	allow := liveOption{OptionID: "x", Name: "OK", Kind: "allow_once"}
	deny := allow
	deny.Kind = "reject_once"
	if allow.label() == deny.label() {
		t.Fatal(allow.label())
	}
	request := liveApproval{ApprovalSummary: "summary", ApprovalReason: "reason"}
	if text := request.description(); !strings.Contains(text, "summary") || !strings.Contains(text, "reason") {
		t.Fatal(text)
	}
}

func TestRetryAcceptedDraftCleanup(t *testing.T) {
	root := t.TempDir()
	c := liveFixture().command("enqueue")
	c.Prompt = "sent"
	st := liveState{text: make(map[liveTarget]string)}
	st.restore(root, c.liveRef)
	st.edit(c, c.Prompt)
	if err := c.save(root); err != nil {
		t.Fatal(err)
	}
	st.pending = &c
	path := st.draftPath
	st.draftPath = filepath.Dir(path)
	st.finish(root, c, "accepted", nil)
	if st.storageErr == nil {
		t.Fatal("expected failed draft cleanup")
	}
	st.draftPath = path
	st.restore(root, c.liveRef)
	if st.locked() || st.text[c.liveTarget] != "" {
		t.Fatal(st)
	}
}

func TestLiveApprovalDanger(t *testing.T) {
	prev := japanese
	defer func() { japanese = prev }()
	for _, tc := range []struct {
		fields, score string
		high, ja      bool
	}{
		{`"approvalDanger":89,"approvalDangerThreshold":0`, "Danger 89/100  ·  Threshold 0", false, false},
		{`"approvalDanger":90,"approvalDangerThreshold":0`, "⚠  Danger 90/100  ·  Threshold 0", true, false},
		{`"approvalDanger":100,"approvalDangerThreshold":100`, "⚠  危険度 100/100  ·  閾値 100", true, true},
		{`"approvalDanger":90`, "", false, false},
		{`"approvalDangerThreshold":0`, "", false, false},
		{`"approvalDanger":90,"approvalDangerThreshold":101`, "", false, false},
		{`"title":"Sensitive operation","approvalReason":"A potential secret was detected. Manual approval is required."`, "", false, false},
	} {
		japanese = tc.ja
		var a liveApproval
		if err := json.Unmarshal([]byte("{"+tc.fields+"}"), &a); err != nil {
			t.Fatal(err)
		}
		want := a.body()
		if tc.score != "" {
			want = tc.score + "\n" + want
		}
		if got := a.description(); got != want {
			t.Fatalf("%s: got %q, want %q", tc.fields, got, want)
		}
		if heading := liveApprovalHeading([]liveApproval{{}, a}); strings.Contains(heading, "⚠") != tc.high {
			t.Fatal(tc.fields, heading)
		}
	}
}

func TestMaskedOwnerApprovalLimits(t *testing.T) {
	s := liveFixture()
	a := &s.Approvals[0]
	a.Masked = true
	a.Command = "sensitive command"
	a.Options = []liveOption{{Kind: "allow_once", OptionID: "allow"}, {Kind: "reject_always", OptionID: "always"}, {Kind: "reject_once", OptionID: "deny"}}
	c := s.command("answer")
	c.RequestID = a.RequestID
	for _, o := range a.Options {
		c.OptionID = o.OptionID
		if s.allows(c) != (o.OptionID == "deny") || strings.Contains(a.description(), a.Command) {
			t.Fatal(o)
		}
	}
}

func TestLiveQueryAndPresentation(t *testing.T) {
	s := liveFixture()
	s.Status = "running"
	s.Turns = []liveTurn{{ID: "turn", Status: "running", Output: "reply"}}
	q := liveQuery{liveRef: s.liveRef, KnownTurnID: "synced"}
	raw, err := json.Marshal(q)
	if err != nil || string(raw) != `{"machineId":"owner","id":"session","knownTurnId":"synced"}` {
		t.Fatal(string(raw), err)
	}
	q.IncludeModels = true
	if raw, err := json.Marshal(q); err != nil || !strings.Contains(string(raw), `"includeModels":true`) {
		t.Fatal(string(raw), err)
	}
	w := &window{detail: &session{Thread: domain.Thread{ID: s.ID, ReadOnly: true, OwnerMachineID: s.MachineID}}}
	w.live = &livePanel{ref: s.liveRef, session: s, state: &liveState{}}
	view := w.conversationSession()
	_, _, _, running := w.statusSession(*w.detail).displayStatus()
	if !running || view.writable() || len(w.detail.Turns) != 0 || len(view.Turns) != 1 || len(w.requestCards()) != 1 {
		t.Fatal(view)
	}
	w.detail.FinishedTurnCount = 20
	w.live.session.RewindTurnID = "first"
	w.live.session.Turns = nil
	if w.conversationSession().earlierCount() != 0 {
		t.Fatal("rewound conversation retained stale page count")
	}
	w.live.session.Online = false
	if w.conversationSession() != w.detail {
		t.Fatal("offline live events")
	}
}
