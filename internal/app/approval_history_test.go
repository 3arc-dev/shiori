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
		{`shell git commit -m 'Fix it' -m 'It'\''s fixed'`, `shell git commit -m Update`, `shell git commit -m Update --amend -m 'New body'`},
		{"shell git add internal/a.go internal/b.go", "shell git add internal/c.go", "shell git add internal/c.go other/d.go"},
		{"shell git add a/a.go a/b.go b/a.go", "shell git add a/c.go b/d.go b/e.go", "shell git add a/a.go b/b.sh"},
		{"shell git switch -c docs/old origin/main", "shell git switch -c docs/new-1 origin/main", "shell git switch -c fix/new origin/main"},
		{"shell cp -n /private/tmp/shiori-desktop.6DfVac/a.md docs/b.md", "shell cp -n /private/tmp/shiori-desktop.a12345/c.md docs/d.md", "shell cp -n /private/tmp/other.a12345/c.md docs/d.md"},
		{"shell head -28", "shell head -50", "shell head -c50"},
		{"shell tail -22", "shell tail -10", "shell tail -f"},
		{"shell git log --oneline -10", "shell git log --oneline -5", "shell git log --oneline --all"},
		{"shell sed -n 64,99p docs/a.md", "shell sed -n 3,5p docs/b.md", "shell sed -n 3,5d docs/b.md"},
		{"shell sed -n '1,2p;3,4p' a.go", "shell sed -n '8p;12,13p;19p' b.go", "shell sed -n '8p;1w out' b.go"},
		{"shell rg -n 'func .*|Stop' src/a.go -A26", "shell rg -n Start src/b.go -A3", "shell rg -n --pre src/b.go -A3"},
		{"shell rg -n 'one|two' src -g '!**/*test.go'", "shell rg -n 'a b' src -g '!**/*test.go'", "shell rg -n 'a' --pre 'x y' src -g '!**/*test.go'"},
		{"shell curl https://example.org/a.txt -o a.txt", "shell curl https://example.org/a.txt -o b.txt", "shell curl https://example.org/b.txt -o b.txt"},
		{"shell cat src/a.go", "shell cat src/b_2.go", "shell cat src/../b.go"},
		{"shell cat 'a.txt'", "shell cat 'b.txt'", "shell cat '-x.txt'"},
		{"shell cat '資料/会議 1.md'", "shell cat '資料/議事録 2.md'", "shell cat '資料/会議' '2.md'"},
		{"shell cat 'report 1.tar.gz'", "shell cat 'report 2.tar.gz'", "shell cat 'report 2.gz'"},
		{"shell cat '資料/集計.csv'", "shell cat '資料/レポート.csv'", "shell cat '資料/../秘密.csv'"},
		{"shell cat src/a.txt", "shell cat src/b.txt", "shell cat src/a b.txt"},
		{`tool Read {"file_path":"/資料/概要 1.md"}`, `tool Read {"file_path":"/資料/概要 2.md"}`, `tool Read {"file_path":"/資料/.hidden.md"}`},
		{`mcp files read {"path":"my folder/my report.md"}`, `mcp files read {"path":"my folder/報告.md"}`, `mcp files read {"path":"other folder/報告.md"}`},
		{"shell gh pr view 145", "shell gh pr view 987", "shell gh pr view 4; pwd"},
		{"shell ./test.sh foo.txt", "shell ./test.sh baz.txt", "shell ./other.sh baz.txt"},
		{`mcp shiori read_session {"session":"#152"}`, `mcp shiori read_session {"session":"#93"}`, `mcp shiori read_session {"session":"#93","approvals":true}`},
		{`mcp shiori read_session {"session":"#:7a"}`, `mcp shiori read_session {"session":"#:ab"}`, `mcp shiori read_session {"session":"#:ab","approvals":true}`},
		{`tool Read {"file_path":"/tmp/a.go"}`, `tool Read {"file_path":"/tmp/b.go"}`, `tool Read {"file_path":"/tmp/b.sh"}`},
		{`tool Read {"file_path":"/path"}`, `tool Read {"file_path":"/other"}`, `tool Read {"file_path":"/etc/other"}`},
		{`tool Fetch {"id":123,"limit":10}`, `tool Fetch {"id":2,"limit":10}`, `tool Fetch {"id":2,"limit":12}`},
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
		{"git commit -m Update", `git commit -m 'Fix it' -m 'It'\''s fixed'`},
		{"git add src/a.go", "git add src/a.go src/b.go"},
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
	}}}}
	entries := ApprovalHistory(thread)
	if !slices.Equal(entries[0].Operations, []string{"shell git status", "shell cat src/a.go"}) || old[0] != `shell git "status"` || len(entries[2].Suggestions) != 0 {
		t.Fatalf("unexpected history: %+v", entries)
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
