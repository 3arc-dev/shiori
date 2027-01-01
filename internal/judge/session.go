package judge

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/provider"
)

// ErrEmptyOutput indicates a successful CLI run without a response.
var ErrEmptyOutput = errors.New("empty judge CLI output")

// RunSession uses the CLI's own login. The caller checks consent, sets the
// deadline and validates the returned text against the decision protocol.
func RunSession(ctx context.Context, name, model, effort, prompt string) (string, error) {
	args, err := sessionArgs(name, model, effort)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "shiori-judge-")
	if err != nil {
		return "", errors.New("cannot create judge working directory")
	}
	defer os.RemoveAll(dir)

	cmd := exec.CommandContext(ctx, provider.Bin(name), args...)
	cmd.Dir = dir
	for _, entry := range cmd.Environ() {
		// Prefer CLI logins over ambient API billing and endpoint overrides.
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_API_KEY":
			continue
		}
		if strings.HasPrefix(entry, "SHIORI_") || strings.HasPrefix(entry, "GIT_") || strings.HasPrefix(entry, "OLDPWD=") {
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Stdin = strings.NewReader(prompt)
	var out sessionOutput
	cmd.Stdout = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	// CLI errors and diagnostics can echo the full request.
	if err != nil {
		return "", errors.New("judge CLI failed")
	}
	text := strings.TrimSpace(out.buf.String())
	if text == "" {
		return "", ErrEmptyOutput
	}
	if !utf8.ValidString(text) {
		return "", errors.New("invalid judge CLI output")
	}
	return text, nil
}

type sessionOutput struct{ buf strings.Builder }

func (o *sessionOutput) Write(p []byte) (int, error) {
	if o.buf.Len()+len(p) > 64*1024 {
		return 0, errors.New("judge CLI output too large")
	}
	return o.buf.Write(p)
}

func sessionArgs(name, model, effort string) ([]string, error) {
	if !domain.ValidModel(&model) || effort != "" && !domain.ValidEffort(effort) {
		return nil, errors.New("invalid judge model or effort")
	}
	switch name {
	case "codex":
		// Codex has individual feature switches instead of a no-tools flag.
		args := []string{"exec", "--model", model, "--ephemeral", "--skip-git-repo-check",
			"--ignore-user-config", "--ignore-rules", "--strict-config", "--sandbox", "read-only",
			"-c", `approval_policy="never"`, "-c", "mcp_servers={}", "-c", `web_search="disabled"`,
			"-c", "project_doc_max_bytes=0", "--enable", "skip_host_skill_discovery",
			"-c", "tools.update_plan.enabled=false", "-c", "tools.experimental_request_user_input.enabled=false"}
		for _, feature := range []string{"apps", "plugins", "hooks", "shell_tool", "unified_exec", "shell_snapshot",
			"image_generation", "view_image", "multi_agent", "browser_use", "computer_use", "goals", "sleep_tool"} {
			args = append(args, "--disable", feature)
		}
		if effort != "" {
			args = append(args, "-c", `model_reasoning_effort="`+effort+`"`)
		}
		return append(args, "-"), nil
	case "claude":
		// --bare also disables OAuth and keychain authentication.
		args := []string{"-p", "--model", model, "--output-format", "text", "--safe-mode",
			"--tools", "", "--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence"}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
		return args, nil
	case "pi":
		args := []string{"-p", "--model", model, "--mode", "text", "--no-session", "--no-tools",
			"--no-mcp", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-context-files",
			"--no-approve", "--offline"}
		if effort != "" {
			args = append(args, "--thinking", effort)
		}
		return args, nil
	default:
		return nil, errors.New("provider does not support tool-free judge sessions")
	}
}
