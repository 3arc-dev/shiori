package app

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func historyPermission(id, source, outcome string, operations ...string) domain.Event {
	return domain.Event{
		"type": "permission", "requestId": id, "title": "Run command", "approvalReason": "Reviewed",
		"approvalSource": source, "approvalOutcome": outcome, "approvalOperations": operations,
	}
}

func TestApprovalHistory(t *testing.T) {
	rule := historyPermission("rule", "rule", "allowed")
	rule["approvalRuleLines"] = []any{json.Number("1"), json.Number("3")}
	rule["approvalOperations"] = []any{"shell pwd", "shell git status"}
	secret := historyPermission("secret", "secret", "allowed", "shell echo hidden")
	secret["title"], secret["approvalReason"] = "echo hidden", "hidden"
	thread := domain.Thread{Turns: []domain.Turn{
		{Events: []domain.Event{{"type": "text"}, rule, secret}},
		{Events: []domain.Event{
			historyPermission("model", "model", "allowed", "shell pwd"),
			historyPermission("pending", "manual", "pending", "shell pwd"),
			historyPermission("denied", "manual", "denied", "shell pwd"),
			historyPermission("manual", "manual", "allowed", "shell pwd", "shell git status"),
		}},
	}}
	got := ApprovalHistory(thread)
	if len(got) != 6 || got[0].ID != "rule" || got[0].Reason != "Reviewed" ||
		!slices.Equal(got[0].RuleLines, []int{1, 3}) || !slices.Equal(got[0].Operations, []string{"shell pwd", "shell git status"}) {
		t.Fatalf("unexpected history: %+v", got)
	}
	for _, entry := range got[:5] {
		if len(entry.Suggestions) != 0 {
			t.Fatalf("unexpected suggestions: %+v", entry)
		}
	}
	data, _ := json.Marshal(got)
	if strings.Contains(string(data), "hidden") || strings.Contains(string(data), "null") || len(got[1].Operations) != 0 {
		t.Fatalf("unsafe history or missing arrays: %s", data)
	}
	if !slices.Equal(got[5].Suggestions, got[5].Operations) {
		t.Fatalf("missing suggestions: %+v", got[5])
	}
}

func TestApprovalHistoryGeneralizesArguments(t *testing.T) {
	for _, tc := range []struct{ original, similar, outside string }{
		{"shell rg -n 'func .*|Stop' src/a.go", "shell rg -n Start src/b.go", "shell rg -n --pre src/b.go"},
		{"shell tail -c 12", "shell tail -c 90", "shell tail -f"},
		{"shell head -28", "shell head -50", "shell head -c50"},
		{"shell tail -22", "shell tail -10", "shell tail -f"},
		{"shell git log --oneline -10", "shell git log --oneline -5", "shell git log --oneline --all"},
		{"shell sed -n 64,99p docs/a.md", "shell sed -n 3,5p docs/b.md", "shell sed -n 3,5d docs/b.md"},
		{"shell sed -n '1,2p;3,4p' a.go", "shell sed -n '8p;12,13p;19p' b.go", "shell sed -n '8p;1w out' b.go"},
		{"shell cat src/a.go", "shell cat src/b_2.go", "shell cat src/../b.go"},
		{"shell cat src/a.txt", "shell cat src/b.txt", "shell cat src/a b.txt"},
	} {
		t.Run(tc.original, func(t *testing.T) {
			thread := domain.Thread{Turns: []domain.Turn{{Events: []domain.Event{
				historyPermission("original", "manual", "allowed", tc.original),
				historyPermission("similar", "manual", "denied", tc.similar),
				historyPermission("outside", "manual", "denied", tc.outside),
			}}}}
			patterns := ApprovalHistory(thread)[0].Suggestions
			matched, denied, err := ApprovalMatches(thread, patterns)
			if err != nil || !slices.Equal(matched, []string{"original", "similar"}) || !slices.Equal(denied, []string{"similar"}) {
				t.Fatalf("patterns %q matched %v, denied %v, err %v", patterns, matched, denied, err)
			}
		})
	}
}

func TestApprovalSuggestionDeduplication(t *testing.T) {
	for _, commands := range [][]string{
		{"head -28", "head -50"},
		{"rg -n 'a|b' src", "rg -n word src"},
	} {
		event := historyPermission("manual", "manual", "allowed", "shell "+strings.Join(commands, " && "))
		thread := domain.Thread{Turns: []domain.Turn{{Events: []domain.Event{event}}}}
		entry := ApprovalHistory(thread)[0]
		if len(entry.Operations) != 2 || len(entry.Suggestions) != 1 {
			t.Fatalf("expected one suggestion for %v, got %+v", commands, entry)
		}
	}
}

func TestApprovalMatches(t *testing.T) {
	thread := domain.Thread{Turns: []domain.Turn{{Events: []domain.Event{
		historyPermission("all", "rule", "allowed", "shell pwd", "shell git status"),
		historyPermission("partial", "manual", "denied", "shell pwd", "shell git status --short"),
		historyPermission("secret", "secret", "allowed"),
		historyPermission("denied", "manual", "denied", "shell pwd"),
	}}}}
	matched, denied, err := ApprovalMatches(thread, []string{"shell pwd|shell echo", "shell git status"})
	if err != nil || !slices.Equal(matched, []string{"all", "denied"}) || !slices.Equal(denied, []string{"denied"}) {
		t.Fatalf("matched %v, denied %v, err %v", matched, denied, err)
	}
	if _, _, err := ApprovalMatches(thread, []string{"shell pwd", "["}); err == nil {
		t.Fatal("accepted invalid RE2")
	}
}

func TestNormalizeHistoricalShellOperations(t *testing.T) {
	old := []string{`shell git "status"`, `shell cat "src/a.go"`}
	thread := domain.Thread{Turns: []domain.Turn{{Events: []domain.Event{
		historyPermission("original", "manual", "allowed", old...),
		historyPermission("denied", "manual", "denied", "shell git status", "shell cat src/b.go"),
		historyPermission("dynamic", "manual", "allowed", "shell git status", "shell cat $HOME"),
		historyPermission("discard", "manual", "allowed", "shell pwd", "shell bash -c 'git status >/dev/null'"),
		historyPermission("pipe", "manual", "allowed", "shell pwd", "shell git status |& head"),
	}}}}
	entries := ApprovalHistory(thread)
	if !slices.Equal(entries[0].Operations, []string{"shell git status", "shell cat src/a.go"}) || old[0] != `shell git "status"` {
		t.Fatalf("unexpected history: %+v", entries)
	}
	for _, entry := range entries[2:] {
		if len(entry.Operations) != 0 || len(entry.Suggestions) != 0 {
			t.Fatalf("partial history: %+v", entry)
		}
	}
	matched, denied, err := ApprovalMatches(thread, entries[0].Suggestions)
	if err != nil || !slices.Equal(matched, []string{"original", "denied"}) || !slices.Equal(denied, []string{"denied"}) {
		t.Fatalf("matches %v, denied %v, error %v", matched, denied, err)
	}
}

func TestApprovalHistoryReviewDetails(t *testing.T) {
	event := historyPermission("review", "manual", "denied", "shell pwd")
	event["approvalSummary"], event["model"], event["latencyMs"] = "Lists files.", "private-model", json.Number("0")
	secret := historyPermission("secret", "manual", "allowed", "shell pwd")
	secret["approvalSummary"] = "ghp_" + strings.Repeat("Ab71fEz4V3gL", 3)
	secret["model"], secret["latencyMs"], secret["approvalRuleLines"] = "private-model", 42, []int{3}
	h := ApprovalHistory(domain.Thread{Turns: []domain.Turn{{Events: []domain.Event{event, secret}}}})
	if h[0].Summary != "Lists files." || h[0].Model != "redacted" || h[0].LatencyMS == nil || *h[0].LatencyMS != 0 {
		t.Fatal(h[0])
	}
	if h[1].Source != "secret" || h[1].Summary != "" || h[1].Model != "" || h[1].LatencyMS != nil || len(h[1].RuleLines) > 0 || len(h[1].Operations) > 0 || len(h[1].Suggestions) > 0 {
		t.Fatal("secret metadata exposed")
	}
}

func TestHistorySuggestsOnlyUncoveredReads(t *testing.T) {
	for _, cmd := range []string{"rm -rf .render", "kill -TERM 42", "ifconfig", "ps -axo pid,command", "cat ../secret.go", "cat /tmp/tmp.go", "cat config.toml", "cat .env", "git merge main", "git diff --output=file", "git add a.go", "git commit -m msg", "git switch main", "git fetch origin main", "git worktree remove /tmp/example", "open shiori://session/id", "rg --pre cmd", "rg query ../dir", "rg query", "rg query src --pre cmd", "sed -n 1w a.go", "cat tmp/12345678-1234-1234-1234-123456789012/a.go", "./test.sh", "git status 2>&1"} {
		if got := approvalSuggestion("shell " + cmd); got != "" {
			t.Errorf("%s: %s", cmd, got)
		}
	}
	thread := domain.Thread{Turns: []domain.Turn{{Events: []domain.Event{historyPermission("a", "manual", "allowed", "shell git status -sb | head -10")}}}}
	root := t.TempDir()
	writeApprovalRules(t, root, `{"autoApprove":{"patterns":["shell git status.*"]}}`)
	entries, err := ReadApprovalHistory(root, thread)
	if err != nil || len(entries) != 1 || !slices.Equal(entries[0].Suggestions, []string{"shell head -[0-9]+"}) || len(entries[0].Operations) != 2 {
		t.Fatalf("%+v %v", entries, err)
	}
}
