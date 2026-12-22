package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/judge"
	"github.com/3arc-dev/shiori/internal/state"
)

var sensitiveApproval = regexp.MustCompile(`(?i)(\.ssh/|\.aws/|\.gnupg/|\.netrc\b|\.env\b|/auth\.json|/credentials\b|private key|authorization:|password[ =]|api[_-]?key[ =]|token[ =]|github_pat_|gh[pousr]_|sk-[a-zA-Z0-9]{16}|://[^/ ]+@)`)

const manualToolReason = "This tool request requires manual review."

// Shell commands keep their own namespace even when the executable is
// literally named "tool" or "mcp". Only provider adapters create tool records.
func reviewToolOperation(event domain.Event) string {
	ops, _ := event["approvalOperations"].([]string)
	if event["command"] == nil && len(ops) == 1 && (strings.HasPrefix(ops[0], "tool ") || strings.HasPrefix(ops[0], "mcp ")) {
		return ops[0]
	}
	return ""
}

// Never send embedded commands, file bodies, prompts or credentials to
// another provider. A shell wrapper must use the shell checks instead.
var privateToolField = regexp.MustCompile(`(?i)"(command(_?line)?|cmd|script|code|contents?|file_?text|body|prompt|old_?string|new_?string|old_?text|new_?text|authorization|password|api[_-]?key|([a-z]+[_-]?)?token|secret|credentials)"\s*:`)

func toolChecks(r GuardRequest, s state.JudgeSettings) judge.Result {
	if approvalSecret(r.Command) {
		return judge.Result{Reason: secretReason}
	}
	if excludedOperations(s.Exclusions, append([]string{r.Command, r.Cwd}, r.AdditionalDirs...)) {
		return judge.Result{Reason: "An exclusion requires manual approval."}
	}
	kind, rest, _ := strings.Cut(r.Command, " ")
	if kind == "mcp" {
		server, tail, _ := strings.Cut(rest, " ")
		if !validToolName(server) {
			return judge.Result{Reason: manualToolReason}
		}
		rest = tail
	}
	name, raw, _ := strings.Cut(rest, " ")
	var args map[string]any
	if kind != r.Kind || !validToolName(name) || json.Unmarshal([]byte(raw), &args) != nil || args == nil || !judgeCredentialJSONUnique([]byte(raw)) {
		return judge.Result{Reason: manualToolReason}
	}
	if approvalSecret(args) {
		return judge.Result{Reason: secretReason}
	}
	normalized, _ := json.Marshal(args)
	if privateToolField.Match(normalized) || sensitiveApproval.Match(normalized) {
		return judge.Result{Reason: "Not sent to the review provider."}
	}
	return judge.Result{}
}

// The preview and live paths share local checks. A non-empty reason ends
// evaluation locally, including when model access has not been granted.
func sessionChecks(r GuardRequest, s state.JudgeSettings) judge.Result {
	if r.Kind == "tool" || r.Kind == "mcp" {
		return toolChecks(r, s)
	}
	return parseApprovalShell(r.Command).checks(r, s)
}

func (shell approvalShell) checks(r GuardRequest, s state.JudgeSettings) judge.Result {
	if shell.secret() {
		return judge.Result{Reason: secretReason}
	}
	if r.worktree != "" {
		dir, err := filepath.EvalSymlinks(r.worktree)
		project, projectErr := state.ResolveJudgeProject(r.Projects, r.Cwd, r.AdditionalDirs)
		if err != nil || projectErr != nil || project.ID != r.ProjectID || !state.IsLinkedWorktree(r.Cwd, dir) {
			return judge.Result{Reason: codexDirectoryReason}
		}
		for _, other := range r.Projects {
			if path, err := filepath.EvalSymlinks(other.Cwd); err == nil && path == dir {
				return judge.Result{Reason: codexDirectoryReason}
			}
		}
		r.AdditionalDirs = append(slices.Clone(r.AdditionalDirs), r.Cwd, r.worktree)
		r.Cwd = dir
	}
	if shell.excluded(s.Exclusions, r.Cwd, r.AdditionalDirs) {
		return judge.Result{Summary: "The command or its working directory matches an exclusion.", Reason: "An exclusion requires manual approval."}
	}
	if sensitiveApproval.MatchString(r.Command) {
		return judge.Result{Summary: "The command may reference confidential data.", Reason: "Not sent to the review provider."}
	}
	if !shell.valid {
		return judge.Result{Reason: "Dynamic arguments, redirection or unsupported shell syntax require manual review."}
	}
	for _, call := range shell.calls {
		args := call.argv
		if sensitiveApproval.MatchString(strings.Join(args, " ")) {
			return judge.Result{Summary: "The command may reference confidential data.", Reason: "Not sent to the review provider."}
		}
		// Follow command wrappers, but never interpret ordinary operands as executables.
		for len(args) > 0 {
			name := filepath.Base(args[0])
			args = args[1:]
			switch name {
			case "mise", "bundle", "bundler":
				// Aliases and version selectors can hide the executable.
				if len(args) == 0 || (args[0] != "exec" && !(name == "mise" && args[0] == "x")) {
					return judge.Result{Reason: "Privilege changes and nested execution need manual review."}
				}
				args = args[1:]
				if name == "mise" {
					if separator := slices.Index(args, "--"); separator >= 0 {
						for _, tool := range args[:separator] {
							if strings.HasPrefix(tool, "-") {
								return judge.Result{Reason: "Privilege changes and nested execution need manual review."}
							}
						}
						args = args[separator+1:]
					} else {
						return judge.Result{Reason: "Privilege changes and nested execution need manual review."}
					}
				}
				fallthrough
			case "rtk", "builtin", "command", "env", "nohup", "time":
				if name == "rtk" && len(args) > 0 && args[0] == "proxy" {
					args = args[1:]
				}
				if len(args) > 0 && args[0] == "--" {
					args = args[1:]
				}
				if len(args) > 0 && (strings.HasPrefix(args[0], "-") || name == "env" && strings.Contains(args[0], "=")) {
					return judge.Result{Reason: "Privilege changes and nested execution need manual review."}
				}
				continue
			case "rm", "rmdir", "mv", "cp", "touch", "mkdir", "tee":
				for _, path := range args {
					if name == "rm" && strings.HasPrefix(path, "-") && strings.ContainsAny(path, "rR") {
						return judge.Result{Reason: "Recursive deletion requires manual approval."}
					}
					if name == "cp" || name == "mv" {
						if flag, _, ok := strings.Cut(path, "="); ok && strings.HasPrefix(flag, "--") && len(flag) > 2 && strings.HasPrefix("--target-directory", flag) {
							return judge.Result{Reason: "Changes outside the working directory require manual approval."}
						}
						if strings.HasPrefix(path, "-") && !strings.HasPrefix(path, "--") {
							if _, target, ok := strings.Cut(path, "t"); ok && target != "" {
								path = target
							}
						}
					}
					if !filepath.IsLocal(path) || filepath.Clean(path) == "." || strings.Contains(path, "../") || strings.HasSuffix(path, "/..") || strings.HasPrefix(path, "~") {
						return judge.Result{Reason: "Changes outside the working directory require manual approval."}
					}
				}
			case "gh":
				if !slices.Contains([]string{"view", "list", "diff", "checks", "status"}, ghPRAction(args)) {
					return judge.Result{Reason: "GitHub changes and API requests require manual approval."}
				}
			case "git":
				if reason := manualGitReason(args); reason != "" {
					return judge.Result{Reason: reason}
				}
			case "git-merge", "git-tag", "git-reset", "git-rebase", "git-restore", "git-clean", "git-checkout":
				return judge.Result{Reason: "This Git operation requires manual approval."}
			case "push", "git-push", "publish", "upload", "scp", "rsync", "curl", "wget":
				return judge.Result{Reason: "External transfer requires manual approval."}
			case "cd", "chdir", "pushd", "popd":
				return judge.Result{Reason: "Changing the working directory requires manual approval."}
			case "find":
				for _, opt := range args {
					if opt == "-delete" {
						return judge.Result{Reason: "Recursive deletion requires manual approval."}
					}
					if slices.Contains([]string{"-fprint", "-fprint0", "-fprintf", "-fls"}, opt) {
						return judge.Result{Reason: "Changes outside the working directory require manual approval."}
					}
					if slices.Contains([]string{"-exec", "-execdir", "-ok", "-okdir"}, opt) {
						return judge.Result{Reason: "Privilege changes and nested execution need manual review."}
					}
				}
			case "sudo", "doas", "source", ".", "eval", "exec", "xargs", "timeout", "nice":
				return judge.Result{Reason: "Privilege changes and nested execution need manual review."}
			}
			if isApprovalShell(name) {
				return judge.Result{Reason: "Privilege changes and nested execution need manual review."}
			}
			break
		}
	}
	return judge.Result{}
}

// Git accepts unambiguous prefixes of long options.
func gitOptionMatches(key string, options ...string) bool {
	if len(key) > 2 && strings.HasPrefix(key, "--") {
		for _, option := range options {
			if strings.HasPrefix(option, key) {
				return true
			}
		}
	}
	return false
}

func manualGitReason(args []string) string {
	const manual = "This Git operation requires manual approval."
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "--no-pager", "-P", "--paginate", "-p", "--no-optional-locks", "--literal-pathspecs":
			args = args[1:]
		default:
			// Unknown globals can change the repository or define an executable alias.
			return manual
		}
	}
	if len(args) == 0 {
		return ""
	}
	command := args[0]
	switch command {
	case "worktree":
		if len(args) > 1 && args[1] != "list" {
			return "Changing worktrees requires manual approval."
		}
	case "merge", "tag", "send-email", "push", "reset", "rebase", "restore", "checkout", "clean",
		"filter-branch", "update-ref", "reflog", "stash", "pull", "cherry-pick", "revert":
		return manual
	}
	for i, opt := range args[1:] {
		if opt == "--" {
			// An option such as -m or --pathspec-from-file can consume "--" as its value.
			if strings.HasPrefix(args[i], "-") {
				continue
			}
			break
		}
		key, _, _ := strings.Cut(opt, "=")
		if gitOptionMatches(key, "--output", "--work-tree", "--git-dir") {
			return "A custom Git output path or worktree requires manual approval."
		}
		if slices.Contains([]string{"log", "diff", "show", "status"}, command) {
			continue
		}
		if gitOptionMatches(key, "--amend", "--discard-changes", "--force", "--delete", "--force-create", "--force-move", "--force-copy") {
			return manual
		}
		if strings.HasPrefix(opt, "-") && !strings.HasPrefix(opt, "--") {
			if opt == "-f" || opt == "-D" || opt == "-C" ||
				(command == "rm" || command == "mv") && strings.Contains(opt, "f") ||
				command == "branch" && strings.ContainsAny(opt, "fDMC") ||
				command == "switch" && strings.ContainsAny(opt, "fC") {
				return manual
			}
		}
	}
	return ""
}

// gh accepts repository flags before or between its subcommands.
func ghPRAction(args []string) string {
	pr := false
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		switch {
		case word == "-R" || word == "--repo":
			if len(args) == 0 {
				return ""
			}
			args = args[1:]
		case strings.HasPrefix(word, "--repo=") || strings.HasPrefix(word, "-R"):
			continue
		case strings.HasPrefix(word, "-"):
			// An unknown flag may consume the apparent action as its value.
			return ""
		case pr:
			return word
		case word == "pr":
			pr = true
		default:
			return ""
		}
	}
	return ""
}

func PreviewApproval(ctx context.Context, store *state.Store, r GuardRequest) (judge.Result, error) {
	rules, err := r.Static.withProject(r.Settings, r.ProjectID).compile()
	if err != nil {
		return judge.Result{}, err
	}
	s := r.Settings
	if err = s.Validate(); err != nil {
		return judge.Result{}, err
	}
	if r.ProjectID != "" {
		s, err = s.Effective(r.ProjectID)
		if err != nil {
			return judge.Result{}, err
		}
		r.Projects, err = store.Projects()
		if err != nil {
			return judge.Result{}, err
		}
		for _, p := range r.Projects {
			if p.ID == r.ProjectID {
				r.Cwd = p.Cwd
				if p.AdditionalDirs != nil {
					r.AdditionalDirs = *p.AdditionalDirs
				}
			}
		}
		if r.Cwd == "" {
			return judge.Result{}, domain.Invalid("Unknown project")
		}
	}

	if strings.HasPrefix(r.Command, "mcp ") || strings.HasPrefix(r.Command, "tool ") {
		if approvalSecret(r.Command) {
			return judge.Result{Reason: secretReason}, nil
		}
		if _, ok := rules.toolMatch(r.Command); ok && !excludedOperations(s.Exclusions, append([]string{r.Command, r.Cwd}, r.AdditionalDirs...)) {
			return judge.Result{Allow: true, Reason: "Matched a static command rule."}, nil
		}
		r.Kind, _, _ = strings.Cut(r.Command, " ")
		if stop := toolChecks(r, s); stop.Reason != "" {
			return stop, nil
		}
	} else {
		r.Kind = "shell"
		r.Command = strings.TrimPrefix(r.Command, "shell ")
		shell := parseApprovalShell(r.Command)
		if stop := shell.checks(r, s); stop.Reason != "" {
			return stop, nil
		}
		if _, ok := rules.match(shell.operations()); ok {
			return judge.Result{Allow: true, Reason: "Matched a static command rule."}, nil
		}
	}
	if !s.Enabled || s.Preset != "session" || domain.ProviderDisabled(s.Provider) {
		return judge.Result{Reason: "No matching rule or enabled session reviewer."}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.TimeoutSeconds)*time.Second)
	defer cancel()
	return reviewSession(ctx, store, s, r), nil
}

func approvalLanguage(store *state.Store) string {
	// Read on each review so running sessions pick up Mac display changes.
	var language []byte
	if store != nil {
		language, _ = os.ReadFile(filepath.Join(store.Root(), "local", "approval-language"))
	}
	return string(language)
}

// Apply the same disclosure policy to the test preview and live decisions.
func reviewSession(ctx context.Context, store *state.Store, s state.JudgeSettings, r GuardRequest) judge.Result {
	scope := "unknown"
	if r.ProjectID != "" && r.Cwd != "" {
		scope = "registered checkout"
		if r.worktree != "" {
			scope = "linked worktree"
		}
	}
	result := judge.EvaluateSession(ctx, s, r.Kind, r.Command, approvalLanguage(store), scope)
	if approvalSecret(result.Summary, result.Reason) {
		return judge.Result{Reason: secretReason, LatencyMS: result.LatencyMS}
	}
	if result.Allow {
		result.Reason = sessionAuditReason(result.Reason)
	}
	return result
}

// Keep reviewer metadata on manual fallbacks too, including timeouts.
func (c approvalJudgeCompletion) explainManual(event domain.Event) {
	if c.Model != "" {
		event["model"] = c.Model
		event["latencyMs"] = c.Result.LatencyMS
	}
	explainReview(event, c.Result)
}

func explainReview(event domain.Event, result judge.Result) {
	if result.Allow {
		event["approvalReason"] = "The operation changed or the approval expired before it could be sent."
		return
	}
	if result.Reason == "" || result.Reason == "manual" {
		result.Reason = "The reviewer was unavailable."
	}
	if result.Summary != "" {
		event["approvalSummary"] = result.Summary
	}
	if result.Confidence != nil {
		event["approvalConfidence"] = *result.Confidence
		if result.Risk != "" {
			event["approvalRisk"] = result.Risk
		}
	}
	event["approvalReason"] = result.Reason
}

func (o *approvalOwner) explainManual(event domain.Event) {
	o.explainManualWithReason(event, "")
}

func (o *approvalOwner) explainManualWithReason(event domain.Event, fallbackReason string) {
	if o == nil || str(event["approvalReason"]) != "" {
		return
	}
	command := str(event["command"])
	r, _, err := o.engine.current(o.request(command, true))
	if err != nil {
		explainReview(event, judge.Result{Reason: "Automatic approval settings could not be loaded or are invalid."})
		return
	}
	r.worktree = str(event["commandCwd"])
	settings := r.Settings
	if r.ProjectID != "" {
		settings, err = r.Settings.Effective(r.ProjectID)
		if err != nil {
			override := r.Settings.Projects[r.ProjectID]
			projectEnabled := override.Enabled != nil && *override.Enabled
			if r.Settings.Enabled || projectEnabled {
				explainReview(event, judge.Result{Reason: "Automatic approval settings are invalid: " + err.Error()})
			}
			return
		}
	}
	if ops, ok := event["approvalOperations"].([]string); ok && excludedOperations(settings.Exclusions, ops) {
		explainReview(event, judge.Result{Reason: "An exclusion requires manual approval."})
		return
	}
	if !settings.Enabled {
		if command != "" {
			stop := sessionChecks(r, settings)
			if stop.Reason != "" {
				explainReview(event, stop)
				return
			}

		}
		if fallbackReason != "" {
			event["approvalReason"] = fallbackReason
		} else if ops, ok := event["approvalOperations"].([]string); ok && len(ops) > 0 {
			event["approvalReason"] = "No applicable allow rule. Model review is disabled."
		}
		return
	}
	if settings.Preset == "session" {
		if !state.JudgeSessionProviderSupported(settings.Provider) {
			explainReview(event, judge.Result{Reason: "The configured review provider does not support tool-free automatic approval."})
			return
		}
		if domain.ProviderDisabled(settings.Provider) {
			explainReview(event, judge.Result{Reason: "The configured review provider is disabled."})
			return
		}
		if settings.Model == "" || settings.ConsentProvider != settings.Provider {
			explainReview(event, judge.Result{Reason: "Automatic approval is incomplete: configure a review model and provider consent in Settings."})
			return
		}
	}
	if command == "" {
		if fallbackReason != "" {
			explainReview(event, judge.Result{Reason: fallbackReason})
		} else if settings.Preset == "session" {
			reason := manualToolReason
			if op := reviewToolOperation(event); op != "" {
				r.Kind, _, _ = strings.Cut(op, " ")
				r.Command = op
				if stop := toolChecks(r, settings); stop.Reason != "" {
					reason = stop.Reason
				} else if r.ProjectID == "" {
					reason = "The working directory or additional directories do not match a registered project."
				}
			}
			explainReview(event, judge.Result{Reason: reason})
		} else {
			explainReview(event, judge.Result{Reason: "Automatic approval did not run for this request."})
		}
		return
	}
	if stop := sessionChecks(r, settings); stop.Reason != "" {
		explainReview(event, stop)
		return
	}
	if fallbackReason != "" {
		explainReview(event, judge.Result{Reason: fallbackReason})
		return
	}
	if settings.Preset == "session" {
		reason := "This request cannot be safely associated with a single shell approval."
		if r.ProjectID == "" {
			reason = "The working directory or additional directories do not match a registered project."
		}
		explainReview(event, judge.Result{Reason: reason})
		return
	}
	explainReview(event, judge.Result{Reason: "Automatic approval did not run because this command has no verified rule or evidence for the configured HTTP reviewer."})
}
