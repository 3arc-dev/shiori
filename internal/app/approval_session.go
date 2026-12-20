package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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
func sessionChecks(r GuardRequest, s state.JudgeSettings) (push *approvalPush, stop judge.Result) {
	if r.Kind == "tool" || r.Kind == "mcp" {
		return nil, toolChecks(r, s)
	}
	return parseApprovalShell(r.Command).checks(r, s)
}

func (shell approvalShell) checks(r GuardRequest, s state.JudgeSettings) (push *approvalPush, stop judge.Result) {
	if shell.secret() {
		return nil, judge.Result{Reason: secretReason}
	}
	if r.worktree != "" {
		dir, err := filepath.EvalSymlinks(r.worktree)
		project, projectErr := state.ResolveJudgeProject(r.Projects, r.Cwd, r.AdditionalDirs)
		if err != nil || projectErr != nil || project.ID != r.ProjectID || !state.IsLinkedWorktree(r.Cwd, dir) {
			return nil, judge.Result{Reason: codexDirectoryReason}
		}
		for _, other := range r.Projects {
			if path, err := filepath.EvalSymlinks(other.Cwd); err == nil && path == dir {
				return nil, judge.Result{Reason: codexDirectoryReason}
			}
		}
		r.AdditionalDirs = append(slices.Clone(r.AdditionalDirs), r.Cwd, r.worktree)
		r.Cwd = dir
	}
	if shell.excluded(s.Exclusions, r.Cwd, r.AdditionalDirs) {
		return nil, judge.Result{Summary: "The command or its working directory matches an exclusion.", Reason: "An exclusion requires manual approval."}
	}
	if sensitiveApproval.MatchString(r.Command) {
		return nil, judge.Result{Summary: "The command may reference confidential data.", Reason: "Not sent to the review provider."}
	}
	if !shell.valid {
		return nil, judge.Result{Reason: "Dynamic arguments, redirection or unsupported shell syntax require manual review."}
	}
	for _, call := range shell.calls {
		args := call.argv
		if sensitiveApproval.MatchString(strings.Join(args, " ")) {
			return nil, judge.Result{Summary: "The command may reference confidential data.", Reason: "Not sent to the review provider."}
		}
		// These arguments are data, not commands. Sensitive values and
		// exclusions above still apply to every argument.
		switch args[0] {
		case "echo", "/bin/echo", "cat", "/bin/cat":
			continue
		}
		prOptions := len(args)
		for i := 0; i < len(args); i++ {
			arg := args[i]
			if i > 1 && args[0] == "git" {
				if arg == "--" && (args[1] == "log" || args[1] == "diff" || args[1] == "status" || args[1] == "show") {
					break // Remaining arguments are pathspecs.
				}
				if args[1] == "log" {
					switch arg {
					case "--grep", "--author", "--committer", "-G", "-S":
						i++
						continue
					}
				}
			}
			name := arg
			if i == 0 {
				name = filepath.Base(arg)
			}
			if filepath.Base(arg) == "gh" {
				action, rest := ghPRAction(args[i+1:])
				if action == "merge" {
					return nil, judge.Result{Summary: "Merges a pull request.", Reason: "Merging requires manual approval."}
				}
				if action == "create" && i == 0 && args[0] == "gh" {
					prOptions = len(args) - len(rest)
				}
			}
			if i >= prOptions && (arg == "--title" || arg == "-t" || arg == "--body" || arg == "-b") {
				i++
				continue
			}
			if isApprovalShell(name) {
				return nil, judge.Result{Reason: "Privilege changes and nested execution need manual review."}
			}
			switch name {
			case "push", "git-push":
				if len(shell.calls) == 1 {
					push = localPushTarget(r, args)
				}
				if push == nil {
					return nil, judge.Result{Summary: "This operation may publish Git changes.", Reason: pushScopeReason}
				}
			case "cd", "pushd", "popd":
				if i == 0 {
					return nil, judge.Result{Reason: "Changing the working directory requires manual approval."}
				}
			case "sudo", "doas", "eval", "exec":
				if arg == "exec" && i > 0 && (args[i-1] == "mise" || args[i-1] == "bundle") {
					continue
				}
				return nil, judge.Result{Reason: "Privilege changes and nested execution need manual review."}
			}
		}
	}
	return push, stop
}

// gh accepts repository flags before or between its subcommands.
func ghPRAction(args []string) (string, []string) {
	pr := false
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		switch {
		case word == "-R" || word == "--repo":
			if len(args) == 0 {
				return "", nil
			}
			args = args[1:]
		case strings.HasPrefix(word, "-"):
			continue
		case pr:
			return word, args
		case word == "pr":
			pr = true
		default:
			return "", nil
		}
	}
	return "", nil
}

// A locally valid target is only a candidate. Older branches also need
// evidence from GitHub before a rule or a model may approve the push.
type approvalPush struct {
	repo, branch string
	needsPR      bool
}

const pushScopeReason = "Only a single explicit push from the current branch to the same non-default branch on the registered origin is eligible."
const pushVerificationReason = "Could not verify an open PR by the signed-in GitHub user for this branch in the same repository."

func pushReviewRequired() judge.Result {
	return judge.Result{Summary: "This operation may publish Git changes.", Reason: pushVerificationReason}
}

// Fetch only the registered repository's PR metadata. Never send command
// text, branch names or the working directory to GitHub for verification.
const approvalPRQuery = `query($owner:String!, $name:String!, $endCursor:String) {
  repository(owner:$owner, name:$name) {
    nameWithOwner
    defaultBranchRef { name }
    pullRequests(states:OPEN, first:100, after:$endCursor) {
      pageInfo { hasNextPage endCursor }
      nodes { state headRefName headRepository { nameWithOwner } viewerDidAuthor }
    }
  }
}`

func (p *approvalPush) confirmed(ctx context.Context) bool {
	if p == nil || !p.needsPR {
		return true
	}
	owner, name, _ := strings.Cut(p.repo, "/")
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "api", "graphql", "--hostname", "github.com", "--paginate", "--slurp",
		"-f", "query="+approvalPRQuery, "-f", "owner="+owner, "-f", "name="+name)
	cmd.Dir = "/"
	cmd.Env = append(providerEnv(), "GH_PROMPT_DISABLED=1")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil || ctx.Err() != nil {
		return false
	}
	var pages []struct {
		Errors []json.RawMessage
		Data   struct {
			Repository struct {
				NameWithOwner    string
				DefaultBranchRef struct{ Name string }
				PullRequests     struct {
					Nodes []struct {
						State, HeadRefName string
						HeadRepository     struct{ NameWithOwner string }
						ViewerDidAuthor    bool
					}
				}
			}
		}
	}
	if json.Unmarshal(out, &pages) != nil {
		return false
	}
	found := false
	for _, page := range pages {
		repo := page.Data.Repository
		if len(page.Errors) != 0 || !strings.EqualFold(repo.NameWithOwner, p.repo) || repo.DefaultBranchRef.Name == "" || repo.DefaultBranchRef.Name == p.branch {
			return false
		}
		for _, pr := range repo.PullRequests.Nodes {
			if pr.State == "OPEN" && pr.ViewerDidAuthor && pr.HeadRefName == p.branch && strings.EqualFold(pr.HeadRepository.NameWithOwner, p.repo) {
				found = true
			}
		}
	}
	return found
}

func localPushTarget(r GuardRequest, args []string) *approvalPush {
	if len(args) < 4 || args[0] != "git" || args[1] != "push" || r.ProjectID == "" {
		return nil
	}
	args = args[2:]
	if args[0] == "-u" || args[0] == "--set-upstream" {
		args = args[1:]
	}
	if len(args) != 2 || args[0] != "origin" {
		return nil
	}
	ref, dest, ok := strings.Cut(args[1], ":")
	branch := strings.TrimPrefix(ref, "refs/heads/")
	if !ok || ref != dest || branch == "" || ref == branch || strings.EqualFold(branch, "main") || strings.EqualFold(branch, "master") {
		return nil
	}
	var repo string
	for _, p := range r.Projects {
		if p.ID == r.ProjectID {
			repo = p.RepoKey
		}
	}
	if !domain.ValidRepoKey(repo) || strings.Count(repo, "/") != 1 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	git := func(args ...string) string {
		c := exec.CommandContext(ctx, "git", args...)
		c.Dir = r.Cwd
		data, err := c.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(data))
	}
	if git("symbolic-ref", "HEAD") != ref || git("symbolic-ref", "refs/remotes/origin/HEAD") == "refs/remotes/origin/"+branch {
		return nil
	}
	url := git("remote", "get-url", "--push", "--all", "origin")
	url = strings.TrimSuffix(url, ".git")
	if url != "git@github.com:"+repo && url != "https://github.com/"+repo && url != "ssh://git@github.com/"+repo {
		return nil
	}
	target := &approvalPush{repo: repo, branch: branch, needsPR: true}
	created, err := time.Parse(time.RFC3339Nano, r.ThreadCreated)
	// Only a positive result containing the local ref alone can qualify
	// for the first-push path. A failed ref lookup is not proof of absence.
	if err != nil || git("for-each-ref", "--format=%(refname)", ref, "refs/remotes/origin/"+branch) != ref {
		return target
	}
	history := strings.Split(git("reflog", "show", "--date=unix", "--format=%gD%x09%gs", ref), "\n")
	oldest := history[len(history)-1]
	stamp, action, ok := strings.Cut(oldest, "}\t")
	if !ok || !strings.HasPrefix(action, "branch: Created from ") {
		return target
	}
	seconds, err := strconv.ParseInt(strings.TrimPrefix(stamp, ref+"@{"), 10, 64)
	target.needsPR = err != nil || seconds < created.Unix()
	return target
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
		err = store.Read(func(tx *state.Tx) error { var e error; r.Projects, e = tx.Projects(); return e })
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
	var push *approvalPush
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
		var stop judge.Result
		push, stop = shell.checks(r, s)
		if stop.Reason != "" {
			return stop, nil
		}
		if _, ok := rules.match(shell.operations()); ok {
			if !push.confirmed(ctx) {
				return pushReviewRequired(), nil
			}
			return judge.Result{Allow: true, Reason: "Matched a static command rule."}, nil
		}
	}
	if !s.Enabled || s.Preset != "session" || domain.ProviderDisabled(s.Provider) {
		return judge.Result{Reason: "No matching rule or enabled session reviewer."}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.TimeoutSeconds)*time.Second)
	defer cancel()
	if !push.confirmed(ctx) {
		return pushReviewRequired(), nil
	}
	return reviewSession(ctx, store, s, r, push != nil), nil
}

// Apply the same disclosure policy to the test preview and live decisions.
func reviewSession(ctx context.Context, store *state.Store, s state.JudgeSettings, r GuardRequest, verifiedPush bool) judge.Result {
	// Read on each review so running sessions pick up Mac display changes.
	var language []byte
	if store != nil {
		language, _ = os.ReadFile(filepath.Join(store.Root(), "local", "approval-language"))
	}
	result := judge.EvaluateSession(ctx, s, r.Kind, r.Command, verifiedPush, string(language))
	if approvalSecret(result.Summary, result.Reason) {
		return judge.Result{Reason: secretReason, LatencyMS: result.LatencyMS}
	}
	if result.Allow {
		result.Reason = sessionAuditReason(result.Reason, verifiedPush)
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
		result.Reason = "The operation changed or the approval expired before it could be sent."
	}
	if result.Reason == "" || result.Reason == "manual" {
		result.Reason = "The reviewer was unavailable."
	}
	if result.Summary != "" {
		event["approvalSummary"] = result.Summary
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
			push, stop := sessionChecks(r, settings)
			if stop.Reason != "" {
				explainReview(event, stop)
				return
			}
			if push != nil && push.needsPR {
				rules, err := r.Static.withProject(r.Settings, r.ProjectID).compile()
				if _, matched := rules.match(parseApprovalShell(command).operations()); err == nil && matched {
					explainReview(event, pushReviewRequired())
					return
				}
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
	if _, stop := sessionChecks(r, settings); stop.Reason != "" {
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
