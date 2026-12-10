package app

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestApprovalCommandCandidatesPreserveShellSyntax(t *testing.T) {
	command := "/bin/zsh -lc 'ref=$(git rev-parse HEAD) && printf \"a&&b|c\" | cat; echo \u65e5\u672c\u8a9e\npwd || cat'"
	want := []string{`ref=$(git rev-parse HEAD)`, `printf "a&&b|c"`, "cat", "echo \u65e5\u672c\u8a9e", "pwd"}
	if got := approvalCommandCandidates(command); !slices.Equal(got, want) {
		t.Fatalf("approvalCommandCandidates(%q) = %q, want %q", command, got, want)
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
		{`/bin/zsh -lc 'printf "v1.2|[ok]"'`, false},
		{`printf 'v1.2|[ok]' && cat b`, true},
		{`printf 'v1x2|[ok]'`, false},
		{`printf 'v1.2|[ok]' && cat c`, false},
		{`printf 'v1.2|[ok]' > out`, false},
		{`echo "$(pwd)"`, false},
	} {
		if got := matchesApprovalCommand(tc.command, rules.commands); got != tc.allowed {
			t.Errorf("matchesApprovalCommand(%q) = %t, want %t", tc.command, got, tc.allowed)
		}
	}
}

func TestMatchesApprovalCommand(t *testing.T) {
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`\Acat xxxx\z`),
		regexp.MustCompile(`\Agrep (-F )?(xxx|['"]a\|b['"]|a\\\|b|'` + "\u65e5\u672c\u8a9e" + `')\z`),
		regexp.MustCompile(`\Arg xxx\z`),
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
			if got := matchesApprovalCommand(tc.command, patterns); got != tc.allowed {
				t.Fatalf("matchesApprovalCommand(%q) = %t, want %t", tc.command, got, tc.allowed)
			}
		})
	}
}

func TestMatchesApprovalCommandDeclinesUnsupportedSyntax(t *testing.T) {
	patterns := []*regexp.Regexp{regexp.MustCompile(`\A(?s:.*)\z`)}
	for _, command := range []string{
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
		if matchesApprovalCommand(command, patterns) {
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
		{`zsh -c 'cat xxxx'`, `zsh -c 'cat xxxx'`},
	} {
		if got := unwrapApprovalShell(tc.command); got != tc.want {
			t.Errorf("unwrapApprovalShell(%q) = %q, want %q", tc.command, got, tc.want)
		}
	}
}
