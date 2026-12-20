package app

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

// GuardDecision is a routing decision, not an approval or a sandbox guarantee.
type GuardDecision string

const (
	GuardManual GuardDecision = "manual"
	GuardStatic GuardDecision = "static"
	GuardJudge  GuardDecision = "judge"
)

// GuardObservation must come from the execution owner, not a provider request.
// The caller verifies executable identity, command resolution and effective OS
// isolation independently for the current provider, request and execution.
// InvocationScopeVerified means an operator-registered exact invocation and
// project scope were independently checked, including execution semantics and
// all operation-specific restrictions. Unavailable observations must leave
// the booleans false or fields empty.
type GuardObservation struct {
	Provider, ProviderVersion, ExecutablePath, ExecutableSHA256         string
	Sandbox, RequestKind, ConfigFingerprint                             string
	VerifiedConditions                                                  []string
	IsolationVerified, CommandIdentityVerified, InvocationScopeVerified bool
}

// GuardRequest is evaluated against fresh, owner-local project and settings
// snapshots. Only a single operation with an unambiguous allow-once
// option can be reviewed. HTTP evidence is specific to shell commands.
type GuardRequest struct {
	worktree                                     string // Alternate command directory from Codex, checked at every decision.
	Kind, Command, Cwd, ProjectID, ThreadCreated string
	AdditionalDirs                               []string
	UniqueAllowOnce                              bool
	Projects                                     []domain.Project
	Settings                                     state.JudgeSettings
	Static                                       ApprovalSettings
	Observation                                  GuardObservation
}

// PublicGuardCommand recognizes only literal invocations whose text can be
// projected without revealing free-form arguments. It does not establish
// isolation, command identity, safety of output, or privacy of cwd/metadata.
func PublicGuardCommand(command string) (operation string, ok bool) {
	switch command {
	case "pwd", "git status --short", "git diff --no-ext-diff --no-textconv":
		return "read", true
	case "go test ./...":
		return "test", true
	case "go build ./...":
		return "build", true
	case "git commit --no-edit":
		return "commit", true
	default:
		return "", false
	}
}

// Session review is explicitly delegated by the user on a registered project.
// The legacy HTTP route still requires independent isolation evidence.
// Recheck the route at reservation, model start, and response.
func AssessApprovalGuard(r GuardRequest) GuardDecision {
	decision, _ := assessApprovalGuard(r)
	return decision
}

// Only inspect local state during routing. The asynchronous reviewer checks
// any pending PR evidence before the command can reach the model.
func assessApprovalGuard(r GuardRequest) (GuardDecision, *approvalPush) {
	if !r.UniqueAllowOnce || (r.Kind != "shell" && r.Kind != "mcp" && r.Kind != "tool") {
		return GuardManual, nil
	}
	if r.Settings.Preset == "session" {
		s, err := r.Settings.Effective(r.ProjectID)
		if err != nil || !s.Enabled || s.Preset != "session" || domain.ProviderDisabled(s.Provider) {
			return GuardManual, nil
		}
		project, err := state.ResolveJudgeProject(r.Projects, r.Cwd, r.AdditionalDirs)
		if err != nil || project.ID != r.ProjectID {
			return GuardManual, nil
		}
		push, stop := sessionChecks(r, s)
		if stop.Reason != "" {
			return GuardManual, nil
		}
		return GuardJudge, push
	}
	return assessHTTPGuard(r), nil
}

func assessHTTPGuard(r GuardRequest) GuardDecision {
	if r.Kind != "shell" || r.worktree != "" {
		return GuardManual
	}
	operation, ok := PublicGuardCommand(r.Command)
	if !ok {
		return GuardManual
	}
	obs := r.Observation
	if !obs.IsolationVerified || !obs.CommandIdentityVerified || !obs.InvocationScopeVerified {
		return GuardManual
	}
	project, err := state.ResolveJudgeProject(r.Projects, r.Cwd, r.AdditionalDirs)
	if err != nil || project.ID != r.ProjectID {
		return GuardManual
	}
	cwd, err := filepath.EvalSymlinks(r.Cwd)
	if err != nil || !filepath.IsAbs(cwd) {
		return GuardManual
	}
	cwd = filepath.Clean(cwd)
	settings := r.Settings
	if err = settings.Validate(); err != nil {
		return GuardManual
	}
	effective, err := settings.Effective(project.ID)
	if err != nil {
		return GuardManual
	}
	exclusionValues := []string{r.Command, "shell " + r.Command, r.Cwd, cwd}
	for _, dir := range r.AdditionalDirs {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || !filepath.IsAbs(resolved) {
			return GuardManual
		}
		exclusionValues = append(exclusionValues, dir, filepath.Clean(resolved))
	}
	for _, rule := range effective.Exclusions {
		re, err := regexp.Compile(rule)
		if err != nil {
			return GuardManual
		}
		for _, value := range exclusionValues {
			if re.MatchString(value) {
				return GuardManual
			}
		}
	}
	rules, err := r.Static.compile()
	if err != nil {
		return GuardManual
	}
	executable, err := filepath.EvalSymlinks(obs.ExecutablePath)
	if err != nil || !filepath.IsAbs(executable) || executable != obs.ExecutablePath {
		return GuardManual
	}
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() {
		return GuardManual
	}
	// Static approval needs evidence, but does not depend on a judge candidate.
	// Side-effectful test/build/commit invocations additionally require an
	// exact static registration and the independently verified project scope.
	exactStatic := slices.Contains(r.Static.ExactCommands, r.Command) || slices.Contains(r.Static.Patterns, "shell "+regexp.QuoteMeta(r.Command))
	_, match := rules.match([]string{"shell " + r.Command})
	for _, e := range settings.Evidence {
		if !guardEvidenceMatches(e, obs, executable, operation) {
			continue
		}
		if match && (operation == "read" || exactStatic) {
			return GuardStatic
		}
		if !effective.Enabled {
			continue
		}
		for _, candidate := range settings.Candidates {
			if candidate.Version == 1 && candidate.EvidenceID == e.ID && candidate.ProjectID == project.ID && candidate.Cwd == cwd && candidate.Operation == operation && candidate.Command == r.Command && guardConditionsEqual(candidate.VerifiedConditions, obs.VerifiedConditions) {
				return GuardJudge
			}
		}
	}

	return GuardManual
}

func guardEvidenceMatches(e state.JudgeEvidence, obs GuardObservation, executable, operation string) bool {
	return e.Enabled && e.Version == 1 && e.Operation == operation && e.Provider == obs.Provider && e.ProviderVersion == obs.ProviderVersion && e.ExecutablePath == executable && e.ExecutableSHA256 == obs.ExecutableSHA256 && e.Sandbox == obs.Sandbox && e.RequestKind == obs.RequestKind && e.ConfigFingerprint == obs.ConfigFingerprint
}

func guardConditionsEqual(expected, observed []string) bool {
	if len(expected) == 0 || len(expected) != len(observed) {
		return false
	}
	a := slices.Clone(expected)
	b := slices.Clone(observed)
	slices.Sort(a)
	slices.Sort(b)
	for i := range a {
		if a[i] == "" || a[i] != b[i] || (i > 0 && a[i] == a[i-1]) {
			return false
		}
	}
	return true
}
