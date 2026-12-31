package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestEditDuringSaveAndSend(t *testing.T) {
	e := &editor{project: "p", value: domain.Draft{Provider: "codex", Prompt: "draft"}}
	create := e.next(false)
	if create.method != "threads.createDraft" || create.args["projectId"] != "p" {
		t.Fatal(create)
	}
	e.update(domain.Draft{Provider: "codex", Prompt: "first"})
	if !e.submit() || e.next(false) != nil || e.submit() {
		t.Fatal("send overtook autosave")
	}
	e.complete(create, mutation{ID: "one", DraftGeneration: 1}, nil)
	save := e.next(false)
	if save.method != "threads.saveDraft" || save.args["expectedDraftGeneration"] != uint64(1) || save.draft.Prompt != "first" {
		t.Fatal(save)
	}
	e.update(domain.Draft{Provider: "codex", Prompt: "second"})
	e.complete(save, mutation{ID: "one", DraftGeneration: 2}, nil)
	send := e.next(false)
	if send.method != "threads.send" || send.args["draftGeneration"] != uint64(2) || e.next(false) != nil {
		t.Fatal(send)
	}
	e.complete(send, mutation{ID: "one", TurnID: "turn"}, nil)
	if e.value.Prompt != "second" || e.next(false) != nil || e.submit() {
		t.Fatal("lost input or retried before read")
	}
	s := session{Thread: domain.Thread{ID: "one", Status: "running", Provider: "codex"}}
	e.observe(s)
	if e.next(false) != nil {
		t.Fatal("saved during a run")
	}
	s.Status = "idle"
	e.observe(s)
	save = e.next(false)
	if save == nil || save.args["expectedDraftGeneration"] != uint64(0) || save.draft.Prompt != "second" {
		t.Fatal(save)
	}
}

func TestQueueAcknowledgementAndFailure(t *testing.T) {
	for _, ok := range []bool{true, false} {
		e := &editor{id: "one", running: true, value: domain.Draft{Provider: "pi", Prompt: "first", Attachments: []domain.Attachment{{Text: "a"}}}}
		e.submit()
		r := e.next(false)
		if r.method != "threads.enqueue" {
			t.Fatal(r)
		}
		e.update(domain.Draft{Provider: "pi", Prompt: "second", Attachments: []domain.Attachment{{Text: "b"}}})
		if ok {
			e.complete(r, mutation{ID: "one", MessageID: "m", StartError: "quota"}, nil)
			if e.value.Prompt != "second" || e.value.Attachments[0].Text != "b" || e.problem != "" || e.next(false) != nil {
				t.Fatal(e)
			}
		} else {
			e.complete(r, mutation{}, errors.New("disconnected"))
			if e.value.Prompt != "first\n\nsecond" || len(e.value.Attachments) != 2 || e.problem == "" || e.submit() {
				t.Fatal(e)
			}
		}
	}
}

func TestExternalGenerationConflict(t *testing.T) {
	var s session
	if err := json.Unmarshal([]byte(`{"id":"a1","draftGeneration":5,"draft":{"prompt":"saved","provider":"pi"},"canStop":false}`), &s); err != nil || s.Generation != 5 || s.CanStop == nil || *s.CanStop {
		t.Fatal(s, err)
	}
	e := editSession(s)
	local := e.value
	local.Prompt = "unsaved"
	e.update(local)
	s.Generation++
	s.Draft.Prompt = "elsewhere"
	e.observe(s)
	if e.problem == "" || e.next(false) != nil || e.value.Prompt != "unsaved" {
		t.Fatal(e)
	}
}

func TestUnavailableAndUnconfirmedDrafts(t *testing.T) {
	e := &editor{id: "one", value: domain.Draft{Prompt: "unsaved"}, generation: 5, problem: "Check the queue before sending again."}
	w := window{sel: "two", edits: map[string]*editor{"one": e, "": {}}}
	w.trackChanges([]session{{Thread: domain.Thread{ID: "one"}, Generation: 6}})
	if e.problem != "Check the queue before sending again." || e.unavailable {
		t.Fatal("lost the unconfirmed operation warning")
	}
	w.sel = "one"
	w.trackChanges(nil)
	if !e.unavailable || w.edits[""].unavailable || w.edits["one"].value.Prompt != "unsaved" {
		t.Fatal("lost the deleted session's draft or blocked a new session")
	}
}

func TestFailedImageOnlySend(t *testing.T) {
	e := &editor{id: "one", value: domain.Draft{Attachments: []domain.Attachment{{Image: []byte{1}}}}}
	if !e.submit() {
		t.Fatal("submission refused")
	}
	e.value.Prompt = "next prompt"
	e.failed(errors.New("disconnected"))
	if e.value.Prompt != "next prompt" || len(e.value.Attachments) != 1 {
		t.Fatal(e.value)
	}
}

func TestSessionLinksAndSearch(t *testing.T) {
	list := []session{{Thread: domain.Thread{ID: "aabb", Title: "Release notes", Provider: "cursor"}}, {Thread: domain.Thread{ID: "aacd"}}}
	for _, link := range []string{"shiori://session/aaB", "shiori://thread/aabb", "SHIORI://session/aabb"} {
		ref, err := linkRef(link)
		id, err2 := resolve(list, ref)
		if err != nil || err2 != nil || id != "aabb" {
			t.Fatal(link, id, err, err2)
		}
	}
	if _, err := resolve(list, "aa"); err == nil {
		t.Fatal("ambiguous prefix")
	}
	for _, link := range []string{"shiori://session/a/b", "shiori://session/a?send=1", "shiori://user@session/a", "https://session/a", "shiori://session/a#b", "shiori://session/%2Ftmp"} {
		if _, err := linkRef(link); err == nil {
			t.Fatal(link)
		}
	}
	if !list[0].matches("GROK notes #:aa") || list[0].matches("#:ab") || list[0].matches(strings.Repeat("z", 100)) {
		t.Fatal("search")
	}
}

func TestUnconfirmedDequeuePreservesLocalCopy(t *testing.T) {
	m := domain.QueuedMessage{ID: "m", Prompt: "first", Attachments: []domain.Attachment{{Text: "details"}}}
	for name, tc := range map[string]struct {
		fresh   *session
		err     error
		restore bool
	}{
		"accepted":        {nil, nil, true},
		"unknown":         {nil, errors.New("disconnected"), true},
		"removed":         {&session{}, errors.New("lost reply"), true},
		"still queued":    {&session{Thread: domain.Thread{QueuedMessages: []domain.QueuedMessage{m}}}, errors.New("rejected"), false},
		"already started": {&session{Thread: domain.Thread{Turns: []domain.Turn{{ID: m.ID}}}}, errors.New("not found"), false},
	} {
		t.Run(name, func(t *testing.T) {
			e := editor{id: "one", value: domain.Draft{Provider: "codex", Prompt: "next"}, busy: true, taking: true}
			if e.submit() {
				t.Fatal("sent during dequeue")
			}
			e.takeMessage(m, tc.fresh, tc.err)
			if e.busy || e.taking {
				t.Fatal("still busy")
			}
			if tc.restore {
				if e.value.Prompt != "first\n\nnext" || len(e.value.Attachments) != 1 {
					t.Fatalf("lost content: %+v", e.value)
				}
				if tc.err != nil && (e.problem == "" || e.submit() || e.next(false) != nil) {
					t.Fatal("unconfirmed operation must require review")
				}
			} else if e.value.Prompt != "next" || len(e.value.Attachments) != 0 {
				t.Fatal("duplicated a confirmed message")
			}
		})
	}
}

func TestNewDraftReviewKeepsPermissionAndLocation(t *testing.T) {
	e := editor{mode: "sandbox_read_only", cwd: "/missing", value: domain.Draft{Provider: "codex", Prompt: "read"}}
	e.complete(e.next(false), mutation{}, errors.New("no such directory"))
	e.cwd = "/fixed"
	e.review(session{}, true)
	r := e.next(false)
	if r == nil || r.args["permissionMode"] != "sandbox_read_only" || r.args["cwd"] != "/fixed" {
		t.Fatalf("%+v", r)
	}
}

func TestQuitBetweenSendAndRefresh(t *testing.T) {
	e := editor{id: "one", value: domain.Draft{Prompt: "run", Provider: "codex"}}
	w := window{edits: map[string]*editor{"one": &e}}
	e.submit()
	e.complete(e.next(false), mutation{ID: "one", DraftGeneration: 1}, nil)
	e.complete(e.next(false), mutation{ID: "one", TurnID: "turn"}, nil)
	if !w.hasLocalRun() {
		t.Fatal("quit without warning before the first refresh")
	}
	e.observe(session{Thread: domain.Thread{ID: "one", Provider: "codex", Status: "idle"}})
	if w.hasLocalRun() {
		t.Fatal("kept warning after the run ended")
	}
}

func TestSuggestionRequiresLatestCompletedTurnAndBlankDraft(t *testing.T) {
	s := session{Thread: domain.Thread{ID: "s", Turns: []domain.Turn{{ID: "t", Status: "completed"}}}}
	e := editSession(s)
	if got := e.suggestionTurn(&s); got != "t" {
		t.Fatal(got)
	}
	for _, block := range []func(*session, *editor){
		func(s *session, e *editor) { s.ID = "different" },
		func(s *session, e *editor) { s.ReadOnly = true },
		func(s *session, e *editor) { s.Turns = append(s.Turns, domain.Turn{ID: "later", Status: "failed"}) },
		func(s *session, e *editor) { s.QueuedMessages = []domain.QueuedMessage{{ID: "q"}} },
		func(s *session, e *editor) { s.QueuedCount = 1 },
		func(s *session, e *editor) { e.awaiting = true },
		func(s *session, e *editor) { e.value.Prompt = " "; e.saved = e.value },
		func(s *session, e *editor) {
			e.value.Attachments = []domain.Attachment{{Text: "file"}}
			e.saved = e.value
		},
	} {
		next, draft := s, *e
		block(&next, &draft)
		if draft.suggestionTurn(&next) != "" {
			t.Fatalf("suggestion in ineligible session %+v, editor %+v", next, draft)
		}
	}
}
