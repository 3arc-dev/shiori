package domain

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Event = map[string]any

type Attachment struct {
	Text  string `json:"text,omitempty"`
	Image []byte `json:"image,omitempty"`
}

func PromptText(prompt string, attachments []Attachment) string {
	parts := []string{}
	if strings.TrimSpace(prompt) != "" {
		parts = append(parts, prompt)
	}
	for _, attachment := range attachments {
		if attachment.Text != "" {
			parts = append(parts, attachment.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func HasPrompt(prompt string, attachments []Attachment) bool {
	return strings.TrimSpace(prompt) != "" || len(attachments) != 0
}

func ValidAttachments(attachments []Attachment) bool {
	images := 0
	for _, attachment := range attachments {
		if len(attachment.Image) == 0 {
			if strings.TrimSpace(attachment.Text) == "" {
				return false
			}
			continue
		}
		images++
		if images > 4 || len(attachment.Image) > 160<<10 || attachment.Text != "" {
			return false
		}
		size, err := jpeg.DecodeConfig(bytes.NewReader(attachment.Image))
		if err != nil || size.Width < 1 || size.Height < 1 || size.Width > 2048 || size.Height > 2048 {
			return false
		}
	}
	return true
}

type Draft struct {
	Attachments []Attachment    `json:"attachments,omitempty"`
	Prompt      string          `json:"prompt"`
	Provider    string          `json:"provider"`
	Model       *string         `json:"model"`
	Effort      json.RawMessage `json:"effort,omitempty"`
	Fast        bool            `json:"fast,omitempty"`
}

type ErrorKind string

const (
	ErrorKindUsageLimit    ErrorKind = "usage_limit"
	ErrorKindAuth          ErrorKind = "auth"
	ErrorKindProviderError ErrorKind = "provider_error"
	ErrorKindNetwork       ErrorKind = "network"
	ErrorKindSandbox       ErrorKind = "sandbox"
	ErrorKindCanceled      ErrorKind = "canceled"
	ErrorKindInternal      ErrorKind = "internal"
	ErrorKindUnknown       ErrorKind = "unknown"
)

func ValidErrorKind(kind ErrorKind) bool {
	switch kind {
	case ErrorKindUsageLimit, ErrorKindAuth, ErrorKindProviderError,
		ErrorKindNetwork, ErrorKindSandbox, ErrorKindCanceled,
		ErrorKindInternal, ErrorKindUnknown:
		return true
	}
	return false
}

type RunError struct {
	Kind    ErrorKind `json:"kind"`
	Message string    `json:"message"`
	ResetAt string    `json:"resetAt,omitempty"`
}

const ComputerUseApprovalTimeout = "computer_use_approval_timeout"

type Turn struct {
	Attachments  []Attachment `json:"attachments,omitempty"`
	ID           string       `json:"id"`
	Prompt       string       `json:"prompt"`
	SentAt       string       `json:"sentAt"`
	Events       []Event      `json:"events"`
	Status       string       `json:"status"`
	ErrorKind    ErrorKind    `json:"errorKind,omitempty"`
	Error        string       `json:"error,omitempty"`
	ErrorResetAt string       `json:"errorResetAt,omitempty"`
	// Derived from the timestamps of the existing history batches.
	ThinkingSince string         `json:"-"`
	ApprovalTimes map[int]string `json:"-"`
}

// PreservesHandoffDraft identifies a turn that ran ahead of the original
// handoff prompt. This survives replay on a different computer.
func (t Turn) PreservesHandoffDraft() bool {
	return len(t.Events) > 0 && t.Events[0]["preservesHandoffDraft"] == true
}

func IsRunningTool(event Event) bool {
	return event["type"] == "tool" && (event["status"] == "running" || event["status"] == "in_progress")
}

type RemoteScope string

const (
	RemoteReadOnly RemoteScope = "read-only"
	RemoteExecute  RemoteScope = "execute"
	RemoteFull     RemoteScope = "full"
)

// Covers compares device scopes only. Neither an unrecognized scope nor a
// one-time pairing code grants any of these privileges.
func (s RemoteScope) Covers(required RemoteScope) bool {
	switch required {
	case RemoteReadOnly:
		return s == RemoteReadOnly || s == RemoteExecute || s == RemoteFull
	case RemoteExecute:
		return s == RemoteExecute || s == RemoteFull
	case RemoteFull:
		return s == RemoteFull
	default:
		return false
	}
}

type QueuedMessage struct {
	// The origin is stored in local/queues only and never sent in a session projection.
	RemoteDeviceID string       `json:"-"`
	ID             string       `json:"id"`
	Remote         bool         `json:"remote,omitempty"`
	Prompt         string       `json:"prompt"`
	Attachments    []Attachment `json:"attachments,omitempty"`
	CreatedAt      string       `json:"createdAt"`
}

type AvailableCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type SubagentLink struct {
	ThreadID     string `json:"sessionId"`
	ParentTurnID string `json:"parentTurnId"`
	RequestID    string `json:"requestId,omitempty"`
	LaunchStatus string `json:"launchStatus,omitempty"`
	Error        string `json:"error,omitempty"`
}

const (
	CrashRecoveryStatusPending        = "pending"
	CrashRecoveryStatusResuming       = "resuming"
	CrashRecoveryStatusManualRequired = "manual_required"
)

type CrashRecovery struct {
	OriginTurnID      string `json:"originTurnId"`
	InterruptedTurnID string `json:"interruptedTurnId"`
	ResumeTurnID      string `json:"resumeTurnId,omitempty"`
	Status            string `json:"status"`
	Attempts          int    `json:"attempts"`
	MaxAttempts       int    `json:"maxAttempts"`
	Reason            string `json:"reason,omitempty"`
	Error             string `json:"error,omitempty"`
	UpdatedAt         string `json:"updatedAt"`
}

// A handoff can refer to a session whose owner's history has not arrived yet.
type ThreadRef struct {
	MachineID string `json:"machineId"`
	ThreadID  string `json:"threadId"`
}

type HandoffLink struct {
	HandoffID string    `json:"handoffId"`
	Parent    ThreadRef `json:"parent"`
	Child     ThreadRef `json:"child"`
}

type Thread struct {
	ID string `json:"id"`
	// Short session number: the shortest unique UUID prefix, at least two characters.
	// Set when reading the thread and omitted from history and localThread.
	ShortID           string             `json:"shortId,omitempty"`
	OwnerPrefix       string             `json:"ownerPrefix,omitempty"`
	Title             string             `json:"title"`
	Provider          string             `json:"provider"`
	Model             *string            `json:"model"`
	Effort            json.RawMessage    `json:"effort,omitempty"`
	Fast              *bool              `json:"fast,omitempty"`
	Cwd               string             `json:"cwd"`
	AdditionalDirs    []string           `json:"additionalDirs,omitempty"`
	CreatedAt         string             `json:"createdAt"`
	UpdatedAt         string             `json:"updatedAt"`
	Status            string             `json:"status"`
	PermissionMode    string             `json:"permissionMode"`
	ArchivedAt        json.RawMessage    `json:"archivedAt,omitempty"`
	RunnerPID         int                `json:"runnerPid,omitempty"`
	RunnerStartedAt   string             `json:"runnerStartedAt,omitempty"`
	ProviderSessionID *string            `json:"providerSessionId"`
	AvailableCommands []AvailableCommand `json:"availableCommands,omitempty"`
	Turns             []Turn             `json:"turns"`
	Draft             *Draft             `json:"draft"`
	DraftGeneration   uint64             `json:"-"` // Local snapshot metadata, exposed only by the UI RPCs.
	OwnerMachineID    string             `json:"ownerMachineId,omitempty"`
	Ref               *ThreadRef         `json:"ref,omitempty"`
	ParentHandoff     *HandoffLink       `json:"parentHandoff,omitempty"`
	ChildHandoffs     []HandoffLink      `json:"childHandoffs,omitempty"`
	ReadOnly          bool               `json:"readOnly"`
	ArchiveExpired    bool               `json:"archiveExpired,omitempty"`
	ErrorKind         ErrorKind          `json:"errorKind,omitempty"`
	Error             string             `json:"error,omitempty"`
	ErrorResetAt      string             `json:"errorResetAt,omitempty"`
	RewindTurnID      string             `json:"rewindTurnId,omitempty"`
	ForkFrom          string             `json:"forkFrom,omitempty"`
	ForkTurnID        string             `json:"forkTurnId,omitempty"`
	// Populate handoff links at read time from files in local/handoffs/.
	// Omitted from history and localThread.
	HandoffFrom string   `json:"handoffFrom,omitempty"` // On the child: source thread ID
	HandoffTo   []string `json:"handoffTo,omitempty"`   // On the parent: destination thread IDs, oldest first
	// Populate subsession links at read time from local/subagents/.
	SubagentFrom string         `json:"subagentFrom,omitempty"`
	SubagentTo   []SubagentLink `json:"subagentTo,omitempty"`
	// Populate the pending message queue at read time from files in local/queues/.
	// Omitted from history and localThread.
	QueuedMessages []QueuedMessage `json:"queuedMessages,omitempty"`
	// Populate crash recovery state at read time from files in local/crash-recovery/.
	// Omitted from history and localThread.
	CrashRecovery *CrashRecovery `json:"crashRecovery,omitempty"`
}

func (t Thread) Running() bool {
	return t.Status == "running" || t.Status == "waiting_permission"
}

type Project struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Cwd            string    `json:"cwd"`
	AdditionalDirs *[]string `json:"additionalDirs,omitempty"`
	RepoKey        string    `json:"repoKey,omitempty"`
	CreatedAt      string    `json:"createdAt"`
}

type ProjectRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Completion struct {
	Event        string    `json:"event"`
	Timestamp    string    `json:"timestamp"`
	ThreadID     string    `json:"threadId"`
	TurnID       string    `json:"turnId"`
	Provider     string    `json:"provider"`
	Status       string    `json:"status"`
	ThreadStatus string    `json:"threadStatus"`
	Cwd          string    `json:"cwd"`
	ExitCode     int       `json:"exitCode"`
	Error        *string   `json:"error"`
	ErrorKind    ErrorKind `json:"errorKind,omitempty"`
	ErrorResetAt string    `json:"errorResetAt,omitempty"`
}

var (
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	uuidPattern   = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	optionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,255}$`)
	repoPattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)?$`)
)

func ValidID(id string) bool        { return idPattern.MatchString(id) }
func ValidMachineID(id string) bool { return uuidPattern.MatchString(id) }
func ValidProvider(p string) bool {
	switch p {
	case "codex", "pi", "agy", "claude", "cursor":
		return true
	}
	return false
}

// DisabledProviders lists providers that are temporarily disabled.
// Set SHIORI_DISABLED_PROVIDERS to a comma-separated list to override
// the default, which enables all providers.
var DisabledProviders = loadDisabledProviders()

func loadDisabledProviders() []string {
	raw, ok := os.LookupEnv("SHIORI_DISABLED_PROVIDERS")
	if !ok {
		return []string{}
	}
	list := []string{}
	for _, item := range strings.Split(raw, ",") {
		if item = strings.TrimSpace(item); item != "" && ValidProvider(item) {
			list = append(list, item)
		}
	}
	return list
}

// ProviderDisabled reports whether the provider is temporarily disabled.
func ProviderDisabled(provider string) bool {
	return slices.Contains(DisabledProviders, provider)
}

// ProviderDisabledError explains the temporary rejection to the user.
func ProviderDisabledError(provider string) error {
	return Invalid(provider + " is currently disabled")
}

// ErrJSONLRunnerNotAGY is returned when the JSONL CLI runner is asked to
// launch Antigravity. shiori run uses the ACP path for agy instead.
var ErrJSONLRunnerNotAGY = errors.New("the JSONL runner does not support agy; Antigravity runs through ACP")

func CLIProvider(p string) bool {
	return p == "codex" || p == "pi" || p == "claude" || p == "cursor"
}
func ValidModel(m *string) bool { return m == nil || optionPattern.MatchString(*m) }
func ValidSession(p string, id *string) bool {
	return ValidModel(id) && (id == nil || p != "pi" || uuidPattern.MatchString(*id))
}
func ValidMode(mode string) bool {
	switch mode {
	case "ask", "read_only", "allow_all", "inherit",
		"agy_plan", "agy_accept_edits", "agy_auto", "agy_turbo",
		"sandbox_read_only", "sandbox_workspace_write", "sandbox_danger_full_access", "tools_read_only",
		"claude_plan", "claude_accept_edits", "claude_auto", "claude_dont_ask", "claude_bypass",
		"cursor_ask", "cursor_plan", "cursor_sandbox", "cursor_force":
		return true
	}
	return false
}

// ValidModeForProvider reports whether mode is settable for the provider.
// Providers keep accepting the legacy ask / read_only / allow_all values as
// compatibility aliases; an unset project provider only accepts shared values.
func ValidModeForProvider(provider, mode string) bool {
	switch provider {
	case "agy":
		switch mode {
		case "inherit", "agy_plan", "agy_accept_edits", "agy_auto", "allow_all", "agy_turbo",
			"ask", "read_only":
			return true
		}
		return false
	case "codex":
		switch mode {
		case "inherit", "sandbox_read_only", "sandbox_workspace_write", "sandbox_danger_full_access",
			"ask", "read_only", "allow_all":
			return true
		}
		return false
	case "pi":
		switch mode {
		case "inherit", "tools_read_only", "ask", "read_only", "allow_all":
			return true
		}
		return false
	case "claude":
		switch mode {
		case "inherit", "claude_plan", "claude_accept_edits", "claude_auto", "claude_dont_ask", "claude_bypass",
			"ask", "read_only", "allow_all":
			return true
		}
		return false
	case "cursor":
		switch mode {
		case "inherit", "cursor_ask", "cursor_plan", "cursor_sandbox", "cursor_force",
			"ask", "read_only", "allow_all":
			return true
		}
		return false
	default:
		return mode == "inherit" || mode == "ask" || mode == "read_only" || mode == "allow_all"
	}
}

// DefaultPermissionMode is the mode used when a new draft has none.
func DefaultPermissionMode(provider string) string {
	return "inherit"
}

// DangerousPermissionMode reports whether mode disables sandboxing or bypasses
// all permission checks. Dangerous modes cannot be configured as provider defaults.
func DangerousPermissionMode(mode string) bool {
	switch mode {
	case "agy_turbo", "sandbox_danger_full_access", "claude_bypass", "cursor_force":
		return true
	}
	return false
}

// ValidDefaultPermissionMode reports whether mode is a valid non-dangerous
// canonical default permission mode for the provider.
func ValidDefaultPermissionMode(provider, mode string) bool {
	return ValidProvider(provider) &&
		ValidModeForProvider(provider, mode) &&
		!DangerousPermissionMode(mode) &&
		EffectivePermissionMode(provider, mode) == mode
}

func CanCreateRunDraft(mode string) bool {
	switch mode {
	case "read_only", "sandbox_read_only", "tools_read_only", "claude_plan", "cursor_ask", "cursor_plan", "agy_plan":
		return false
	default:
		return true
	}
}

// EffectivePermissionMode maps a stored mode to the value the runner uses.
// Legacy values stay "inherit" so existing threads follow each provider's
// default settings.
func EffectivePermissionMode(provider, mode string) string {
	switch provider {
	case "agy":
		switch mode {
		case "inherit", "ask", "read_only", "":
			return "inherit"
		case "agy_plan", "agy_accept_edits", "agy_auto", "allow_all", "agy_turbo":
			return mode
		}
		return "inherit"
	case "codex", "pi", "claude", "cursor":
		switch mode {
		case "inherit", "ask", "read_only", "allow_all", "":
			return "inherit"
		}
		if ValidModeForProvider(provider, mode) {
			return mode
		}
		return "inherit"
	default:
		return DefaultPermissionMode(provider)
	}
}

// AgyACPLaunchProfile returns the ACP process launch flag profile for an agy
// permission mode. Transitions that change this profile require restarting the
// live ACP process.
func AgyACPLaunchProfile(mode string) string {
	switch EffectivePermissionMode("agy", mode) {
	case "allow_all":
		return "allow_all"
	case "agy_turbo":
		return "agy_turbo"
	default:
		return "standard"
	}
}

// HandoffPermissionMode translates a parent thread's mode for a child thread on
// another provider. Dangerous modes are never copied automatically.
func HandoffPermissionMode(parentMode, fromProvider, toProvider string) string {
	return HandoffPermissionModeWithDefault(parentMode, fromProvider, toProvider, DefaultPermissionMode(toProvider))
}

// HandoffPermissionModeWithDefault translates a parent thread's mode for a
// child thread or provider switch, using defaultMode as the fallback for
// cross-provider transitions when the parent is not read-only/plan.
func HandoffPermissionModeWithDefault(parentMode, fromProvider, toProvider, defaultMode string) string {
	fallback := DefaultPermissionMode(toProvider)
	if ValidDefaultPermissionMode(toProvider, defaultMode) {
		fallback = defaultMode
	}
	if fromProvider == toProvider {
		if ValidModeForProvider(toProvider, parentMode) {
			return parentMode
		}
		return fallback
	}
	readOnly := func(provider string) string {
		switch provider {
		case "codex":
			return "sandbox_read_only"
		case "pi":
			return "tools_read_only"
		case "claude":
			return "claude_plan"
		case "cursor":
			return "cursor_ask"
		case "agy":
			return "agy_plan"
		default:
			return "inherit"
		}
	}
	fromReadOnly := false
	switch fromProvider {
	case "codex":
		fromReadOnly = parentMode == "sandbox_read_only"
	case "pi":
		fromReadOnly = parentMode == "tools_read_only"
	case "claude":
		fromReadOnly = parentMode == "claude_plan"
	case "cursor":
		fromReadOnly = parentMode == "cursor_ask" || parentMode == "cursor_plan"
	case "agy":
		fromReadOnly = parentMode == "agy_plan"
	}
	if fromReadOnly {
		return readOnly(toProvider)
	}
	return fallback
}

func ValidEffort(effort string) bool {
	switch effort {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
		return true
	}
	return false
}
func ValidRepoKey(key string) bool {
	if key == "" {
		return true
	}
	if !repoPattern.MatchString(key) {
		return false
	}
	for _, part := range strings.Split(key, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

// PublicApprovalModel hides unreviewed model IDs in approval history.
// Custom identifiers can contain secrets even when syntactically valid.
func PublicApprovalModel(model string) string {
	switch model {
	case "gpt-6-luna", "gpt-5.4-mini", "gpt-5.4", "claude-haiku-4-5", "claude-haiku-4-5-20251001",
		"haiku", "sonnet", "opus", "gpt-4.1-mini", "gpt-4.1-nano", "gpt-4o-mini", "gemini-2.5-flash", "gemini-2.5-flash-lite":
		return model
	default:
		return "redacted"
	}
}

func ValidTime(value string) bool {
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}

func ValidTimeJSON(value json.RawMessage) bool {
	var timestamp *string
	return len(value) == 0 || json.Unmarshal(value, &timestamp) == nil && (timestamp == nil || ValidTime(*timestamp))
}

func ValidEffortJSON(value json.RawMessage) bool {
	var effort *string
	return len(value) == 0 || json.Unmarshal(value, &effort) == nil && (effort == nil || ValidEffort(*effort))
}

func StringJSON(value string) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}

func StringValue(value json.RawMessage) *string {
	var result *string
	_ = json.Unmarshal(value, &result)
	return result
}

func ValidModelJSON(value json.RawMessage) bool {
	var model *string
	return len(value) == 0 || json.Unmarshal(value, &model) == nil && ValidModel(model)
}

func ValidDraft(d Draft) bool {
	return ValidProvider(d.Provider) && ValidModel(d.Model) && ValidEffortJSON(d.Effort)
}

func Timestamp(now time.Time) string { return now.UTC().Format("2006-01-02T15:04:05.000Z") }

func NewID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func ShortName(name string) string {
	runes := []rune(strings.TrimSpace(name))
	if len(runes) > 80 {
		runes = runes[:80]
	}
	return string(runes)
}

// UntitledDraftTitle is the default title for a draft without a prompt.
const UntitledDraftTitle = "Untitled draft"

func Title(prompt string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	if title := ShortName(first); title != "" {
		return title
	}
	return UntitledDraftTitle
}

func WorkDir(input string) (string, error) {
	name := strings.TrimSpace(input)
	if name == "~" || strings.HasPrefix(name, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		name = filepath.Join(home, strings.TrimPrefix(name[1:], "/"))
	}
	name, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(name)
	if err != nil || !info.IsDir() {
		return "", Invalid(fmt.Sprintf("Working directory does not exist: %s", name))
	}
	return name, nil
}

func WorkDirs(inputs []string, cwd string) ([]string, error) {
	result := []string{}
	seen := map[string]bool{cwd: true}
	for _, input := range inputs {
		if strings.TrimSpace(input) == "" {
			continue
		}
		dir, err := WorkDir(input)
		if err != nil {
			return nil, err
		}
		if !seen[dir] {
			seen[dir] = true
			result = append(result, dir)
		}
	}
	return result, nil
}

var (
	ErrInvalid  = errors.New("Invalid input")
	ErrNotFound = errors.New("Session not found")
	ErrReadOnly = errors.New("Sessions from other machines are read-only")
	ErrConflict = errors.New("The state changed before the operation could complete")
	ErrStorage  = errors.New("Could not confirm that state was saved")
)

type wrappedError struct {
	kind    error
	message string
}

func (e wrappedError) Error() string { return e.message }
func (e wrappedError) Unwrap() error { return e.kind }

func Invalid(message string) error  { return wrappedError{kind: ErrInvalid, message: message} }
func NotFound(message string) error { return wrappedError{kind: ErrNotFound, message: message} }
