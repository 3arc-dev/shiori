package app

import (
	"slices"
	"strings"
	"testing"
)

func TestApprovalCommandCandidates(t *testing.T) {
	command := "/bin/zsh -lc 'printf \"a&&b|c\" | cat; echo \u65e5\u672c\u8a9e\npwd || cat'"
	want := []string{`printf 'a&&b|c'`, "cat", "echo '\u65e5\u672c\u8a9e'", "pwd"}
	if got := parseApprovalShell(command).candidates(); !slices.Equal(got, want) {
		t.Fatalf("candidates(%q) = %q, want %q", command, got, want)
	}
	if got := parseApprovalShell(`ref=$(git rev-parse HEAD) && pwd`).candidates(); len(got) != 0 {
		t.Fatal("unsafe script produced partial candidates", got)
	}
}

func TestApprovalArgumentRoundTrip(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`git log "--max-count=1"`, `git log --max-count=1`},
		{`cat a\ b.txt`, `cat 'a b.txt'`},
		{`echo "a'b"`, `echo 'a'\''b'`},
		{`echo "a^b" 'a!b' ""`, `echo 'a^b' 'a!b' ''`},
		{`'git' "status"`, `'git' status`},
	} {
		first := parseApprovalShell(tc.in)
		if !first.valid || len(first.calls) != 1 || first.calls[0].normalized != tc.want {
			t.Fatalf("%q: %+v", tc.in, first)
		}
		next := parseApprovalShell(tc.want)
		if !next.valid || len(next.calls) != 1 || !slices.Equal(first.calls[0].argv, next.calls[0].argv) || next.calls[0].normalized != tc.want {
			t.Fatalf("lost argument boundaries for %q", tc.in)
		}
	}
}

func TestExactApprovalCommandsAreLiteralAndKeepShellChecks(t *testing.T) {
	settings := ApprovalSettings{
		Commands:      []string{"cat (a|b)"},
		ExactCommands: []string{`printf 'v1.2|[ok]'`, `echo "$(pwd)"`},
	}
	rules, err := settings.compile()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		command string
		allowed bool
	}{
		{`/bin/zsh -lc 'printf "v1.2|[ok]"'`, true},
		{`printf 'v1.2|[ok]' && cat b`, true},
		{`printf 'v1x2|[ok]'`, false},
		{`printf 'v1.2|[ok]' && cat c`, false},
		{`printf 'v1.2|[ok]' > out`, false},
		{`echo "$(pwd)"`, false},
	} {
		if _, got := rules.match(parseApprovalShell(tc.command).operations()); got != tc.allowed {
			t.Errorf("matchesApprovalCommand(%q) = %t, want %t", tc.command, got, tc.allowed)
		}
	}
}

func TestMatchesApprovalCommand(t *testing.T) {
	rules, err := (ApprovalSettings{Commands: []string{"cat xxxx", `grep (-F )?(xxx|'a\|b'|'` + "\u65e5\u672c\u8a9e" + `')`, "rg xxx"}}).compile()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		command string
		allowed bool
	}{
		{`cat xxxx | grep xxx`, true},
		{`cat xxxx | grep xxx && rg xxx || grep -F 'a|b'`, true},
		{`cat xxxx | grep -F "a|b"`, true},
		{`cat xxxx | grep -F a\|b`, true},
		{`cat xxxx | grep -F '` + "\u65e5\u672c\u8a9e" + `'`, true},
		{"cat xxxx; rg xxx\ngrep xxx", true},
		{"cat xxxx |\n  grep xxx", true},
		{"/bin/bash -c 'cat xxxx | grep xxx\nrg xxx'", true},
		{"/bin/bash -c 'cat xxxx | grep xxx\nrg yyy'", false},
		{`/bin/bash -c 'cat xxxx > report.txt'`, false},
		{`cat xxxx | grep xxx || printf missed`, false},
		{`cat xxxx && printf missed | grep xxx`, false},
		{`cat xxxx | grep xxx extra`, false},
		{`cat xxxx |`, false},
		{"", false},
		{"cat xxxx\x00", false},
		{"cat xxxx\xff", false},
		{"cat xxxx\r\nrg xxx", false},
		{`cat xxxx # comment`, false},
	} {
		t.Run(tc.command, func(t *testing.T) {
			if _, got := rules.match(parseApprovalShell(tc.command).operations()); got != tc.allowed {
				t.Fatalf("matchesApprovalCommand(%q) = %t, want %t", tc.command, got, tc.allowed)
			}
		})
	}
}

func TestMatchesApprovalCommandDeclinesUnsupportedSyntax(t *testing.T) {
	rules, err := (ApprovalSettings{Commands: []string{"(?s:.*)"}}).compile()
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{
		"echo 'a\nb'",
		`cat xxxx > report.txt`,
		`echo $(printf hello)`,
		"echo `printf hello`",
		`echo "$HOME"`,
		`echo ~`,
		`echo *.txt`,
		`echo aa{1,2}`,
		`echo =cat`,
		`echo <(printf hello)`,
		`VAR=1 cat xxxx`,
		`(cat xxxx | grep xxx)`,
		`cat xxxx & grep xxx`,
		`cat xxxx |& grep xxx`,
		`! cat xxxx`,
		`time cat xxxx`,
		`repeat 2 cat xxxx`,
		strings.Repeat(" ", 16*1024) + "cat xxxx",
	} {
		if _, ok := rules.match(parseApprovalShell(command).operations()); ok {
			t.Errorf("unsupported command %q was allowed", command)
		}
	}
}

func TestUnwrapApprovalShell(t *testing.T) {
	for _, tc := range []struct{ command, want string }{
		{`/bin/zsh -lc 'cat xxxx | grep xxx'`, `cat xxxx | grep xxx`},
		{`/bin/bash -c 'grep -F '\''a|b'\'' xxxx'`, `grep -F 'a|b' xxxx`},
		{`/bin/bash -c 'grep -F '"'"'a|b'"'"' xxxx'`, `grep -F 'a|b' xxxx`},
		{`/usr/bin/sh -c 'echo "$HOME"'`, `echo "$HOME"`},
		{`/bin/sh -c 'echo "$(printf hello)"'`, `echo "$(printf hello)"`},
		{`/bin/zsh -lc runtests`, `runtests`},
		{`/bin/zsh -c ''`, ""},
		{`/bin/zsh -c "$(printf hello)"`, `/bin/zsh -c "$(printf hello)"`},
		{`/bin/zsh -c 'cat xxxx' > log`, `/bin/zsh -c 'cat xxxx' > log`},
		{`/bin/zsh -c 'cat xxxx' arg`, `/bin/zsh -c 'cat xxxx' arg`},
		{`/bin/zsh -c 'cat xxxx' && rg xxx`, `/bin/zsh -c 'cat xxxx' && rg xxx`},
		{`./zsh -c 'cat xxxx'`, `./zsh -c 'cat xxxx'`},
		{`zsh -c 'cat xxxx'`, `cat xxxx`},
	} {
		if got := parseApprovalShell(tc.command).display; got != tc.want {
			t.Errorf("unwrapApprovalShell(%q) = %q, want %q", tc.command, got, tc.want)
		}
	}
}

func TestApprovalShellOutputWrapperDiscard(t *testing.T) {
	for _, redirect := range []string{">/dev/null", "1>/dev/null 2>&1", "2>/dev/null"} {
		cmd := "/bin/zsh -lc 'swift test' " + redirect
		if s := parseApprovalShell(cmd); s.valid || s.display != cmd {
			t.Errorf("expected manual review with original display for %q", cmd)
		}
	}
	cmd := `bash -c "echo gh'p'_` + strings.Repeat("Ab71fEz4V3gL", 3) + `" >/dev/null`
	if !parseApprovalShell(cmd).secret() {
		t.Error("missed split credential inside shell wrapper")
	}
}

func TestApprovalShellOutputOnlyReachesSessionJudge(t *testing.T) {
	for _, cmd := range []string{
		"git status 2>&1", "git 2>&1 status", "/bin/zsh -lc 'go test ./... 2>&1 | tail -20'", "git diff 2>&1 && pwd",
		"pwd 2>/dev/null | head", "/bin/zsh -lc 'swift test' 2>&1",
		"pwd >/dev/null", "pwd 1> /dev/null", "pwd 2>\t/dev/null", "pwd >/dev/null 2>&1",
		"git status 1> /dev/null \t2>&1", "pwd |& tail -10", "pwd && bash -c 'git status |& head' || pwd",
	} {
		s := parseApprovalShell(cmd)
		if !s.valid || !s.sessionOnly || len(s.operations()) != 0 {
			t.Fatal(cmd)
		}
		if _, ok := NormalizeApprovalCommand(cmd); ok {
			t.Errorf("normalized %q", cmd)
		}
		if command, _ := sessionAuditCommand(cmd); command != "" {
			t.Fatalf("reusable audit command %q for %q", command, cmd)
		}
	}
	for _, cmd := range []string{
		"git status 2>&1 >out", "cat 2>&2", "pwd 2>&1 | cat <file", "pwd 2>&1 &", "pwd 2>&1 && echo $HOME",
		"pwd >/dev/null | head", "pwd 1>/dev/null | head", "pwd | cat >/dev/null 2>&1 | head | tail",
		">/dev/null", ">/dev/null pwd", "git >/dev/null status", "pwd 0>/dev/null", "pwd 02>/dev/null",
		"pwd 3>/dev/null", "pwd >>/dev/null", "pwd >|/dev/null", "pwd &>/dev/null", "pwd >'/dev/null'",
		"pwd >/dev/$file", "pwd >$(echo /dev/null)", "pwd >/dev/nullx", "pwd >/tmp/test.log; tail /tmp/test.log",
		"pwd >/dev/\\\nnull", "pwd >\\\n/dev/null", "pwd >/dev/null \\\n 2>&1", "pwd 2>&1 >/dev/null",
		"pwd 2>/dev/null 2>&1", "pwd >/dev/null 2>&2", "pwd >/dev/null 3>&1", "pwd >/dev/null 2>& 1", "pwd >/dev/null 2>&1 2>&1", "pwd >/dev/null &",
		"pwd |& head &", "pwd 2>&1 |& head", "pwd |& head >/dev/null", "pwd |& head | tail",
		"pwd | head |& tail", "pwd |& head |& tail", "(pwd) |& head", "pwd |& echo $HOME",
		"pwd >/dev/null; ret=$?; exit $ret",
	} {
		if parseApprovalShell(cmd).valid {
			t.Errorf("accepted %q", cmd)
		}
	}
}
