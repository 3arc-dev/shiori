package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRejectsThreadOption(t *testing.T) {
	for _, command := range []string{"run", "draft"} {
		var out bytes.Buffer
		err := Run(context.Background(), []string{command, "--thread", "a3", "prompt"}, strings.NewReader(""), &out, &out)
		if err == nil || !strings.Contains(err.Error(), "unknown option: --thread") {
			t.Fatalf("%s accepted obsolete option or returned the wrong error: %v", command, err)
		}
	}
}

func TestHelpListsAcceptedOptions(t *testing.T) {
	required := []string{
		"--model",
		"--effort off|minimal|low|medium|high|xhigh|max|ultra|persistent",
		"--fast",
		"--no-fast",
		"--cwd",
		"--additional-dir",
		"--add-dir",
		"--on-done",
		"--background",
		"-b",
		"--notify-webhook",
		"--repo-key",
		"--clear-add-dirs",
		"--binary",
		"--exit-on-stdin-close",
		"--archived",
		"--with-tool-logs",
		"--session",
		"--parent",
		"--request-id",
		"--turns",
		"--no-memo",
		"-V",
	}
	for _, args := range [][]string{
		{"--help"},
		{"-h"},
		{"help"},
	} {
		out := runHelp(t, args)
		for _, needle := range required {
			if !strings.Contains(out, needle) {
				t.Errorf("%v help missing %q", args, needle)
			}
		}
	}

	for command, option := range map[string]string{"run": "--background", "draft": "--provider", "projects": "--clear-add-dirs", "watch": "--include-result", "wait": "--return-on-permission", "show": "--with-tool-logs", "list": "--waiting", "answer": "<option-id>", "subsession": "--parent"} {
		out := runHelp(t, []string{command, "--help"})
		for _, want := range []string{"Usage: shiori " + command + " ", option, "Example:", "Exit 0"} {
			if !strings.Contains(out, want) || strings.Contains(out, "shiori daemon") {
				t.Errorf("%s help missing %s or too broad: %s", command, want, out)
			}
		}
	}
	checks := []struct {
		args []string
		want []string
	}{
		{[]string{"daemon", "--help"}, []string{"--binary", "install", "uninstall", "restart"}},
		{[]string{"daemon", "install", "--help"}, []string{"--binary ABSOLUTE_PATH"}},
		{[]string{"serve", "--help"}, []string{"--exit-on-stdin-close"}},
		{[]string{"status", "--help"}, []string{"shiori status [--json]"}},
		{[]string{"migrate", "--help"}, []string{"--from", "--to", "--json"}},
		{[]string{"remote", "--help"}, []string{"pair", "devices", "revoke"}},
		{[]string{"remote", "targets", "--help"}, []string{"shiori remote targets", "pair", "remove"}},
		{[]string{"remote", "targets", "pair", "--help"}, []string{"shiori remote targets pair [NAME]", "stdin", "automatic sync"}},
		{[]string{"remote", "targets", "remove", "-h"}, []string{"shiori remote targets remove NAME"}},
		{[]string{"remote", "projects", "-h"}, []string{"shiori remote projects", "--target"}},
		{[]string{"remote", "run", "--help"}, []string{"shiori remote run", "--target", "--project", "--permission-mode"}},
		{[]string{"remote", "show", "-h"}, []string{"shiori remote show", "SESSION_ID"}},
		{[]string{"remote", "answer", "--help"}, []string{"shiori remote answer", "REQUEST_ID", "OPTION_ID"}},
		{[]string{"rename", "thread", "--help"}, []string{`shiori rename <ID> [--json]`}},
		{[]string{"handoff", "thread", "--help"}, []string{"--provider", "--model", "--fast", "--no-fast", "--no-memo", "--turns", "--new", "--cancel"}},
	}
	for _, tc := range checks {
		out := runHelp(t, tc.args)
		for _, needle := range tc.want {
			if !strings.Contains(out, needle) {
				t.Errorf("%v help missing %q\n%s", tc.args, needle, out)
			}
		}
	}
}

func TestRemoteClientHelpFlags(t *testing.T) {
	for _, command := range [][]string{
		{"targets"}, {"targets", "pair"}, {"targets", "remove"},
		{"projects"}, {"run"}, {"show"}, {"answer"},
	} {
		for _, flag := range []string{"--help", "-h"} {
			args := append(append([]string{"remote"}, command...), flag)
			if out := runHelp(t, args); !strings.Contains(out, "Usage: shiori remote "+strings.Join(command, " ")) {
				t.Errorf("%v: unexpected help %q", args, out)
			}
		}
	}
}

func runHelp(t *testing.T, args []string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if err := Run(context.Background(), args, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	if errOut.Len() != 0 {
		t.Fatalf("%v wrote stderr: %s", args, errOut.String())
	}
	return out.String()
}

func TestCommandHelp(t *testing.T) {
	for _, path := range []string{"run", "draft", "show", "list", "archive", "answer", "watch", "wait", "rename", "handoff", "projects", "subsession", "rename x", "handoff x", "projects add", "projects update", "projects remove", "subsession spawn", "subsession wait"} {
		args := strings.Fields(path)
		var out bytes.Buffer
		if err := Run(t.Context(), append(args, "--help"), nil, &out, &out); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, want := range []string{"Usage: shiori " + args[0] + " ", "Example: shiori " + args[0] + " ", "Exit 0"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s missing %q: %s", path, want, out.String())
			}
		}
		if path == "run" && !strings.Contains(out.String(), "Example: shiori run --provider codex ") {
			t.Error(out.String())
		}
	}
}
