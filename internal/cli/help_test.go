package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestHelpListsAcceptedOptions(t *testing.T) {
	required := []string{
		"--model",
		"--effort low|medium|high|xhigh|max",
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
		"--thread",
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
		{"run", "--help"},
		{"draft", "--help"},
		{"projects", "add", "--help"},
		{"projects", "update", "--help"},
	} {
		out := runHelp(t, args)
		for _, needle := range required {
			if !strings.Contains(out, needle) {
				t.Errorf("%v help missing %q", args, needle)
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
