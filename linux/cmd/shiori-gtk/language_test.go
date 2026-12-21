package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"
)

func TestDisplayLanguage(t *testing.T) {
	for _, tc := range []struct {
		pref, prefs string
		want        bool
	}{
		{"system", "fr_FR ja_JP.UTF-8 en_US", true},
		{"", "en-GB ja", false},
		{"bad", "ja.UTF-8", true},
		{"en", "ja", false},
		{"ja", "en", true},
		{"system", "fr_FR C", false},
	} {
		if useJapanese(tc.pref, strings.Fields(tc.prefs)) != tc.want {
			t.Errorf("wrong language for %+v", tc)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := loadPrefs()
	if p.Language != "system" {
		t.Fatal(p.Language)
	}
	p.Language = "ja"
	if err := p.write(); err != nil {
		t.Fatal(err)
	}
	if loadPrefs().Language != "ja" {
		t.Fatal("language not saved")
	}
}

func TestJapaneseDisplayKeepsUserData(t *testing.T) {
	old := japanese
	t.Cleanup(func() { japanese = old })
	japanese = true
	s := session{Thread: domain.Thread{Title: "New session", Cwd: "/tmp/Save"}}
	if s.name() != s.Title || s.projectName() != "Save" || tr(s.Title) == s.Title {
		t.Fatal("project and session names must not be translated")
	}
	for _, provider := range providers {
		for _, mode := range permissionModes(provider, false) {
			if modeName(mode) == mode || modeName(mode) == "" {
				t.Errorf("unknown mode %s", mode)
			}
		}
	}
	if modeName("custom_mode") != "custom_mode" {
		t.Fatal("changed an unknown mode")
	}
	if tr("Send") != "送信" || tr("Next unread") != "次の未読" || tr("Computers") != "コンピュータ" {
		t.Fatal("missing translated controls")
	}
	ctx := map[string]any{"steps": []any{"test", "tail:9"}, "justification": "New session"}
	msg := approvalText(domain.Event{"type": "permission", "title": "Allow", "command": "Save", "approvalContext": ctx, "approvalReason": "Matched an allow rule."})
	for _, want := range []string{"Allow", "Save", "New session", "テストを実行", "末尾 9 行を表示", "許可ルールに一致しました。"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in %q", want, msg)
		}
	}
	if approvalMessage("My review.") != "My review." || approvalLabel("denied") != "拒否" {
		t.Fatal("wrong approval translation")
	}
	if problemText("Session not found") != "セッションが見つかりません" ||
		!strings.Contains(errorText(&socketclient.RPCError{Code: "conflict", Message: "revoke device abcd, run shiori doctor"}), "revoke device abcd, run shiori doctor") {
		t.Fatal("lost error or recovery instructions")
	}
	stamp := time.Date(2026, 4, 8, 14, 55, 6, 0, time.Local)
	if localTimestamp(stamp.Format(time.RFC3339Nano)) != "2026年4月8日 14:55:06" || localTimestamp("unknown") != "unknown" {
		t.Fatal("wrong date")
	}
}

func TestJapaneseApprovalsAndDiagnostics(t *testing.T) {
	old := japanese
	t.Cleanup(func() { japanese = old })
	japanese = true
	for key, want := range map[string]string{"accept": "許可", "decline": "拒否", "allow_once": "今回のみ許可", "cancelled": "キャンセル済み"} {
		if got := approvalLabel(key); got != want {
			t.Errorf("%s: %s", key, got)
		}
	}
	if approvalMessage("Allow for this turn") != "このターンのみ許可" || statusText("needs_permission") != "承認が必要" {
		t.Fatal("missing permission messages")
	}
	if approvalMessage("The approval review timed out before starting.") != "自動判定を開始する前に時間切れになりました。" ||
		approvalMessage("The review could not start because approval settings could not be verified.") != "承認設定を確認できなかったため、自動判定を開始できませんでした。" {
		t.Fatal("missing approval preparation failures")
	}
	for raw, want := range map[string]string{
		"History writes stopped for abc #2: History abc #2: conflict": "履歴 abc #2 の書き込みを停止しました。履歴 abc #2　履歴が競合しています。",
		"Stopped writing history for this machine: abc #2":            "このマシンの履歴の書き込みを停止しました。 abc #2",
		"Check handoff 9a-01 before taking any further action. Send failed or the reply was lost. Inspect this session on the target before trying again. timeout at 10s": "引き継ぎ 9a-01 の状態を確認してください。送信に失敗したか、応答が届きませんでした。再試行の前に接続先でこのセッションを確認してください。 timeout at 10s",
		"invalid judge limits":                          "タイムアウト",
		"invalid judge exclusion":                       "正規表現",
		"Reached the limit for concurrent agy sessions": "同時実行",
		"usage_limit":                                   "利用上限",
		"provider_error":                                "プロバイダ",
		"Shiori could not confirm that the Codex process exited.":                 "終了を確認",
		"History abc #5: gap\nHistory def #129: batch size 500 exceeds 400 bytes": "履歴 abc #5　履歴に欠番があります。\n履歴 def #129　バッチのサイズ（500 バイト）が上限の 400 バイト",
		"History writes stopped for abc #6: unexpected detail":                    "履歴 abc #6 の書き込みを停止しました。unexpected detail",
		"Check handoff 9a-01 before taking any further action. see shiori doctor": "引き継ぎ 9a-01 の状態を確認してください。see shiori doctor",
	} {
		if got := problemText(raw); !strings.Contains(got, want) {
			t.Errorf("%q: %q", raw, got)
		}
	}
}

func TestTranslationKeysAndFormats(t *testing.T) {
	formats := regexp.MustCompile(`%(?:[0-9.]*[wsvdfqtg]|%)`)
	for key, value := range japaneseUI {
		if strings.TrimSpace(value) == "" || !slices.Equal(formats.FindAllString(key, -1), formats.FindAllString(value, -1)) {
			t.Errorf("translation format mismatch: %q -> %q", key, value)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			id, ok := call.Fun.(*ast.Ident)
			if !ok || id.Name != "tr" {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok {
				key, err := strconv.Unquote(lit.Value)
				if err != nil || japaneseUI[key] == "" {
					t.Errorf("%v: missing translation for %q", fset.Position(lit.Pos()), key)
				}
			}
			return true
		})
	}
}
