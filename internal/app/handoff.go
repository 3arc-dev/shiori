package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/state"
)

// These helpers build the handoff package, write the transcript, and capture Git status.
// They keep side effects separate so each operation can be tested independently.

const (
	handoffMaxPackageBytes  = 128 << 10 // total package bytes
	handoffMemoLimit        = 64000     // memo runes
	handoffPromptLimit      = 8000      // prompt runes per turn
	handoffAnswerLimit      = 32000     // answer runes per turn
	handoffKeepEnds         = 500       // runes to keep at each end
	handoffGitLimit         = 16000     // Git output runes
	handoffInstructionLimit = 8000      // next instruction runes
	handoffOmitMark         = "... [middle omitted]"
	handoffMemoTrimMark     = "... [memo truncated]"
	handoffGitTrimMark      = "... [truncated]"
	handoffToolTrimMark     = "... [truncated]"
	handoffTranscriptMax    = 4 << 20 // transcript bytes
	handoffToolFieldLimit   = 16000   // tool event input/output runes
	handoffGitCaptureLimit  = 64 << 10
)

// Rune limits keep the package readable. Byte limits keep it within the 128 KiB
// budget even when it contains CJK text.
type handoffLimits struct {
	section2    int // total bytes in section 2
	memoBytes   int
	promptBytes int
	answerBytes int
	gitBytes    int
	instrBytes  int
}

var handoffBaseLimits = handoffLimits{
	section2: 96 << 10, memoBytes: 20 << 10,
	promptBytes: 24 << 10, answerBytes: 64 << 10,
	gitBytes: 8 << 10, instrBytes: 8 << 10,
}

// MemoPrompt asks the current provider for a handoff memo.
func MemoPrompt(childProvider string) string {
	return "Prepare a handoff memo so another AI agent (provider: " + childProvider + ") can continue this session. " +
		"Answer with the memo only. Do not perform any other work. Include these sections:\n\n" +
		"1. Goal: What this session is trying to accomplish.\n" +
		"2. Decisions: Agreed approaches, designs, and names, with the reasons behind them.\n" +
		"3. Work completed: Implementations, fixes, and commits, with filenames and commit hashes when available.\n" +
		"4. Work remaining: Pending implementation, unverified changes, and known issues.\n" +
		"5. Cautions: Pitfalls, operations to avoid, and assumptions about the environment."
}

// LegacyMemoPrompt matches drafts saved before the handoff instructions were translated.
// Resuming and canceling those handoffs still require an exact match.
func LegacyMemoPrompt(childProvider string) string {
	return "\u3053\u308c\u306f\u30cf\u30f3\u30c9\u30aa\u30d5\u306e\u6e96\u5099\u3067\u3059\u3002\u3053\u306e\u30b9\u30ec\u30c3\u30c9\u3067\u306e\u4f5c\u696d\u3092\u3001\u6b21\u306e\u62c5\u5f53\u8005\u304c\u5225\u306e AI \u30a8\u30fc\u30b8\u30a7\u30f3\u30c8\n" +
		"\uff08\u30d7\u30ed\u30d0\u30a4\u30c0: " + childProvider + "\uff09\u3067\u7d99\u7d9a\u3067\u304d\u308b\u5f62\u3067\u5f15\u304d\u7d99\u304e\u307e\u3059\u3002\u4ee5\u4e0b\u306e\u69cb\u6210\u3067\u300c\u5f15\u304d\u7d99\u304e\u30e1\u30e2\u300d\u3092\n" +
		"\u3053\u306e\u30bf\u30fc\u30f3\u306e\u56de\u7b54\u3068\u3057\u3066\u51fa\u529b\u3057\u3066\u304f\u3060\u3055\u3044\u3002\u307b\u304b\u306e\u4f5c\u696d\u306f\u3057\u306a\u3044\u3067\u304f\u3060\u3055\u3044\u3002\n\n" +
		"1. \u76ee\u7684: \u3053\u306e\u30b9\u30ec\u30c3\u30c9\u3067\u4f55\u3092\u9054\u6210\u3057\u3088\u3046\u3068\u3057\u3066\u3044\u308b\u304b\n" +
		"2. \u6c7a\u3081\u305f\u3053\u3068: \u65b9\u91dd\u30fb\u8a2d\u8a08\u30fb\u547d\u540d\u306a\u3069\u3001\u5408\u610f\u6e08\u307f\u306e\u5224\u65ad\u3068\u305d\u306e\u7406\u7531\n" +
		"3. \u3084\u3063\u305f\u3053\u3068: \u5b9f\u88c5\u30fb\u4fee\u6b63\u30fb\u30b3\u30df\u30c3\u30c8\u306e\u5185\u5bb9\uff08\u30d5\u30a1\u30a4\u30eb\u540d\u3084\u30b3\u30df\u30c3\u30c8\u30cf\u30c3\u30b7\u30e5\u304c\u3042\u308c\u3070\u6dfb\u3048\u308b\uff09\n" +
		"4. \u6b8b\u3063\u3066\u3044\u308b\u4f5c\u696d: \u672a\u5b9f\u88c5\u30fb\u672a\u691c\u8a3c\u30fb\u65e2\u77e5\u306e\u554f\u984c\n" +
		"5. \u6ce8\u610f\u70b9: \u6b21\u306e\u62c5\u5f53\u8005\u304c\u8e0f\u307f\u305d\u3046\u306a\u843d\u3068\u3057\u7a74\u3001\u5b9f\u884c\u3059\u3079\u304d\u3067\u306a\u3044\u64cd\u4f5c\u3001\u74b0\u5883\u306e\u524d\u63d0\n\n" +
		"\u51fa\u529b\u306f\u3053\u306e\u30e1\u30e2\u3060\u3051\u3067\u5b8c\u7d50\u3055\u305b\u3066\u304f\u3060\u3055\u3044\u3002"
}

// These reasons appear in the handoff package when there is no memo.
const (
	HandoffMemoReasonNoMemo    = "No handoff memo was created because --no-memo was specified. Use the recent turns and transcript below for context."
	HandoffMemoReasonParentAgy = "No handoff memo was created because the parent session uses agy, which does not support automatic memos. Use the recent turns and transcript below for context."
	HandoffMemoReasonEmpty     = "No handoff memo was created because the memo turn finished with an empty answer. Use the recent turns and transcript below for context."
)

// HandoffMemoReasonTurn explains why the memo turn failed or stopped.
// message summarizes the error event in up to 2,000 runes.
func HandoffMemoReasonTurn(status, message string) string {
	if status != "error" && status != "stopped" {
		status = "error"
	}
	if message == "" {
		return fmt.Sprintf("No handoff memo was created because the memo turn ended with status %s. Use the recent turns and transcript below for context.", status)
	}
	return fmt.Sprintf("No handoff memo was created because the memo turn ended with status %s (%s). Use the recent turns and transcript below for context.", status, message)
}

// HandoffMemo holds the memo text or, if it is empty, the reason it is missing.
type HandoffMemo struct {
	Text   string
	Reason string
}

// GitSnapshot captures Git status in the parent working directory. Note is empty
// on success, "norepo" outside a repository, or a single-line error.
type GitSnapshot struct {
	Note     string
	Status   string
	DiffStat string
}

// FetchGitSnapshot captures git status --porcelain and git diff --stat.
// It avoids full diffs because they can contain secrets. Call it outside the lock.
func FetchGitSnapshot(ctx context.Context, cwd string) GitSnapshot {
	status, statusErr := runGit(ctx, cwd, "status", "--porcelain")
	if statusErr != nil {
		var gitErr gitError
		if errors.As(statusErr, &gitErr) && strings.Contains(gitErr.stderr, "not a git repository") {
			return GitSnapshot{Note: "norepo"}
		}
		return GitSnapshot{Note: oneLineError(statusErr)}
	}
	diff, diffErr := runGit(ctx, cwd, "diff", "--stat")
	if diffErr != nil {
		return GitSnapshot{Note: oneLineError(diffErr)}
	}
	return GitSnapshot{Status: status, DiffStat: diff}
}

type gitError struct {
	err    error
	stderr string
}

func (e gitError) Error() string { return e.err.Error() }

func oneLineError(err error) string {
	var gitErr gitError
	if errors.As(err, &gitErr) && strings.TrimSpace(gitErr.stderr) != "" {
		return firstLine(gitErr.stderr)
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "git command not found"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "git command timed out"
	}
	return firstLine(err.Error())
}

func firstLine(text string) string {
	line := strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
	runes := []rune(line)
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes)
}

func runGit(ctx context.Context, cwd string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", append([]string{"-C", cwd}, args...)...)
	cmd.Env = providerEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Run(); err != nil {
		return "", gitError{err: err, stderr: stderr.String()}
	}
	return capString(out.String(), handoffGitCaptureLimit), nil
}

type HandoffPackageInput struct {
	Parent         domain.Thread
	ChildProvider  string
	Memo           HandoffMemo
	Turns          []domain.Turn // turns before the memo turn, in chronological order
	TurnsLimit     int           // 1–50
	Git            GitSnapshot
	TranscriptPath string
	Instruction    string
}

// BuildHandoffPackage assembles the child thread's first prompt. If it exceeds
// 128 KiB, it drops the oldest turns first. If it still exceeds the limit, it
// halves the individual limits and rebuilds the package.
func BuildHandoffPackage(input HandoffPackageInput) string {
	limits := handoffBaseLimits
	for {
		pkg := buildHandoffPackage(input, limits)
		if len(pkg) <= handoffMaxPackageBytes || limits.section2 <= 512 {
			return pkg
		}
		limits = handoffLimits{limits.section2 / 2, limits.memoBytes / 2, limits.promptBytes / 2,
			limits.answerBytes / 2, limits.gitBytes / 2, limits.instrBytes / 2}
	}
}

func buildHandoffPackage(input HandoffPackageInput, limits handoffLimits) string {
	limit := input.TurnsLimit
	if limit < 1 {
		limit = 1
	}
	if limit > len(input.Turns) {
		limit = len(input.Turns)
	}
	for count := limit; ; count-- {
		body, omitted := renderHandoffTurns(input.Turns, count, limits)
		pkg := assembleHandoffPackage(input, body, omitted, limits)
		if len(pkg) <= handoffMaxPackageBytes || count == 0 {
			return pkg
		}
	}
}

func assembleHandoffPackage(input HandoffPackageInput, turnsBody string, omitted int, limits handoffLimits) string {
	var b strings.Builder
	title := input.Parent.Title
	if title == "" {
		title = domain.UntitledDraftTitle
	}
	fmt.Fprintf(&b, "Continue the work from session \"%s\" (ID: %s, provider: %s)\n", title, input.Parent.ID, input.Parent.Provider)
	fmt.Fprintf(&b, "in this session (provider: %s).\n", input.ChildProvider)
	b.WriteString("Read the handoff material below, then follow the instructions in the last section.\n\n")

	b.WriteString("## 1. Handoff memo from the previous provider\n")
	if input.Memo.Text != "" {
		b.WriteString(trimHeadCap(input.Memo.Text, handoffMemoLimit, limits.memoBytes, handoffMemoTrimMark))
		b.WriteString("\n")
	} else {
		reason := input.Memo.Reason
		if reason == "" {
			reason = HandoffMemoReasonNoMemo
		}
		b.WriteString(reason + "\n")
	}

	b.WriteString("\n## 2. Recent turns (verbatim, oldest first)\n")
	b.WriteString(turnsBody)
	if omitted > 0 {
		fmt.Fprintf(&b, "\n(See the transcript for %d earlier turns.)\n", omitted)
	}

	b.WriteString("\n## 3. Full transcript\n")
	b.WriteString("The following file contains every turn in the parent session, including prompts, answers, tool calls, and reasoning:\n")
	b.WriteString("  " + input.TranscriptPath + "\n")
	b.WriteString("Read it as needed for full tool output. If the file is unavailable, section 2 contains enough context to resume.\n")

	b.WriteString("\n## 4. Working directory status\n")
	fmt.Fprintf(&b, "cwd: %s\n\n", input.Parent.Cwd)
	switch {
	case input.Git.Note == "norepo":
		b.WriteString("The working directory is outside a Git repository.\n")
	case input.Git.Note != "":
		fmt.Fprintf(&b, "Could not retrieve Git status (%s).\n", input.Git.Note)
	default:
		b.WriteString("$ git status --porcelain\n")
		b.WriteString(trimHeadCap(input.Git.Status, handoffGitLimit, limits.gitBytes, handoffGitTrimMark) + "\n\n")
		b.WriteString("$ git diff --stat\n")
		b.WriteString(trimHeadCap(input.Git.DiffStat, handoffGitLimit, limits.gitBytes, handoffGitTrimMark) + "\n")
	}

	b.WriteString("\n## 5. Next instructions\n")
	b.WriteString(trimHeadCap(input.Instruction, handoffInstructionLimit, limits.instrBytes, handoffGitTrimMark) + "\n")
	return b.String()
}

// renderHandoffTurns renders the latest count turns in chronological order and
// returns how many turns were omitted to stay within the section limit.
func renderHandoffTurns(turns []domain.Turn, count int, limits handoffLimits) (string, int) {
	omitted := len(turns) - count
	selected := turns[len(turns)-count:]
	for {
		body := renderTurnsBody(selected, limits)
		if len(body) <= limits.section2 || len(selected) == 0 {
			return body, omitted
		}
		selected = selected[1:]
		omitted++
	}
}

func renderTurnsBody(turns []domain.Turn, limits handoffLimits) string {
	var b strings.Builder
	for index, turn := range turns {
		fmt.Fprintf(&b, "### Turn %d/%d (%s)\n", index+1, len(turns), turn.Status)
		b.WriteString("Prompt:\n")
		b.WriteString(trimMiddle(handoffPromptText(turn), handoffPromptLimit, handoffKeepEnds, limits.promptBytes, handoffOmitMark) + "\n")
		b.WriteString("Answer:\n")
		b.WriteString(trimMiddle(handoffTurnText(turn), handoffAnswerLimit, handoffKeepEnds, limits.answerBytes, handoffOmitMark) + "\n\n")
	}
	return b.String()
}

func handoffPromptText(turn domain.Turn) string {
	parts := []string{}
	if strings.TrimSpace(turn.Prompt) != "" {
		parts = append(parts, turn.Prompt)
	}
	images := 0
	for _, attachment := range turn.Attachments {
		if attachment.Text != "" {
			parts = append(parts, attachment.Text)
		}
		if len(attachment.Image) > 0 {
			images++
		}
	}
	if images > 0 {
		parts = append(parts, fmt.Sprintf("[Image attachments: %d]", images))
	}
	return strings.Join(parts, "\n\n")
}

func handoffTurnText(turn domain.Turn) string {
	var b strings.Builder
	for _, event := range turn.Events {
		if event["type"] == "text" {
			if text, ok := event["text"].(string); ok {
				b.WriteString(text)
			}
		}
	}
	return b.String()
}

// trimMiddle keeps the first head runes and as much of the end as fits,
// replacing the middle with a marker to stay within the rune and byte limits.
func trimMiddle(text string, runeLimit, head, byteLimit int, mark string) string {
	runes := []rune(text)
	if len(runes) <= runeLimit && len(text) <= byteLimit {
		return text
	}
	limit := runeLimit
	if len(text) > byteLimit {
		// Scale down the rune limit when the text exceeds the byte budget.
		limit = runeLimit * byteLimit / len(text)
		if floor := head*2 + len([]rune(mark)); limit < floor {
			limit = floor
		}
		if limit > len(runes) {
			limit = len(runes)
		}
	}
	if len(runes) <= limit {
		return text
	}
	tail := limit - head - len([]rune(mark))
	if tail < 0 {
		tail = 0
	}
	return string(runes[:head]) + mark + string(runes[len(runes)-tail:])
}

// trimHead replaces the end of the text with a marker if it exceeds the rune limit.
func trimHead(text string, limit int, mark string) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	keep := limit - len([]rune(mark))
	if keep < 0 {
		keep = 0
	}
	return string(runes[:keep]) + mark
}

// trimHeadCap replaces the end with a marker to fit both the rune and byte limits.
func trimHeadCap(text string, runeLimit, byteLimit int, mark string) string {
	text = trimHead(text, runeLimit, mark)
	if len(text) <= byteLimit {
		return text
	}
	keep := byteLimit - len(mark)
	cut := 0
	for cut < len(text) && cut < keep {
		_, size := utf8.DecodeRuneInString(text[cut:])
		if cut+size > keep {
			break
		}
		cut += size
	}
	return text[:cut] + mark
}

func capString(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit]
}

// The transcript includes the conversation data already retained by the parent session.

type handoffTranscript struct {
	Version   int                     `json:"version"`
	ParentID  string                  `json:"parentId"`
	ChildID   string                  `json:"childId"`
	CreatedAt string                  `json:"createdAt"`
	Cwd       string                  `json:"cwd"`
	Provider  string                  `json:"provider"`
	Turns     []handoffTranscriptTurn `json:"turns"`
}

type handoffTranscriptTurn struct {
	TurnID string         `json:"turnId"`
	Status string         `json:"status"`
	Prompt string         `json:"prompt"`
	Events []domain.Event `json:"events"`
}

// WriteHandoffTranscript writes normalized events from every turn and returns the
// path used, adding a numeric suffix if the name already exists. Call it outside the lock.
func WriteHandoffTranscript(root, childID string, parent domain.Thread, now time.Time) (string, error) {
	transcript := handoffTranscript{
		Version: 1, ParentID: parent.ID, ChildID: childID,
		CreatedAt: now.UTC().Format(time.RFC3339), Cwd: parent.Cwd, Provider: parent.Provider,
		Turns: make([]handoffTranscriptTurn, 0, len(parent.Turns)),
	}
	for _, turn := range parent.Turns {
		transcript.Turns = append(transcript.Turns, handoffTranscriptTurn{
			TurnID: turn.ID, Status: turn.Status,
			Prompt: handoffPromptText(turn), Events: trimTranscriptEvents(turn.Events),
		})
	}
	data, err := marshalTranscript(transcript)
	if err != nil {
		return "", err
	}
	if len(data) > handoffTranscriptMax {
		// If the transcript still exceeds the limit, drop tool and raw events from the oldest turns first while keeping text and prompts.
		for i := range transcript.Turns {
			transcript.Turns[i].Events = stripHeavyEvents(transcript.Turns[i].Events)
			data, err = marshalTranscript(transcript)
			if err != nil {
				return "", err
			}
			if len(data) <= handoffTranscriptMax {
				break
			}
		}
		if len(data) > handoffTranscriptMax {
			return "", errors.New("Transcript is too large to hand off")
		}
	}
	path := uniqueTranscriptPath(state.HandoffTranscriptPath(root, parent.ID, now))
	if err := writeTranscriptFile(path, data); err != nil {
		return "", err
	}
	return path, nil
}

func marshalTranscript(transcript handoffTranscript) ([]byte, error) {
	data, err := json.Marshal(transcript)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// trimTranscriptEvents limits tool event inputs and outputs to 16,000 runes each.
func trimTranscriptEvents(events []domain.Event) []domain.Event {
	result := make([]domain.Event, len(events))
	copy(result, events)
	for i, entry := range result {
		if entry["type"] != "tool" {
			continue
		}
		value := make(domain.Event, len(entry))
		for key, field := range entry {
			value[key] = field
		}
		for _, key := range []string{"input", "output"} {
			if field, ok := value[key]; ok && field != nil {
				value[key] = trimToolField(field)
			}
		}
		result[i] = value
	}
	return result
}

func trimToolField(field any) any {
	text := ""
	switch value := field.(type) {
	case string:
		text = value
	case nil:
		return nil
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return field
		}
		text = string(data)
	}
	if len([]rune(text)) <= handoffToolFieldLimit {
		return field
	}
	return trimHead(text, handoffToolFieldLimit, handoffToolTrimMark)
}

func stripHeavyEvents(events []domain.Event) []domain.Event {
	result := make([]domain.Event, 0, len(events))
	for _, entry := range events {
		switch entry["type"] {
		case "tool", "raw":
			continue
		}
		result = append(result, entry)
	}
	return result
}

func uniqueTranscriptPath(path string) string {
	if _, err := os.Lstat(path); err != nil {
		return path
	}
	base := strings.TrimSuffix(path, ".json")
	for i := 2; ; i++ {
		candidate := base + "-" + strconv.Itoa(i) + ".json"
		if _, err := os.Lstat(candidate); err != nil {
			return candidate
		}
	}
}

func writeTranscriptFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".shiori-tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

// ---- Handoff execution shared by the CLI and UI ----

// HandoffResult contains the completed handoff result.
type HandoffResult struct {
	Child      domain.Thread
	MemoTurnID string
	// MemoFailed is true when a memo turn was attempted and failed. It is false
	// when the memo was skipped due to --no-memo or an agy parent.
	MemoFailed bool
	MemoReason string // reason included in the package when MemoFailed is true
}

// BeginHandoff validates the request and reserves a handoff record. The caller runs the memo turn.
func BeginHandoff(store *state.Store, id string, params state.HandoffParams) (state.HandoffPlan, error) {
	var plan state.HandoffPlan
	err := store.Update(func(tx *state.Tx) error {
		var err error
		plan, err = tx.HandoffBegin(id, params, MemoPrompt(params.Provider), LegacyMemoPrompt(params.Provider), time.Now())
		return err
	})
	return plan, err
}

// StartHandoffMemoCLI calls StartCLI and records MemoTurnID in the same transaction.
func StartHandoffMemoCLI(store *state.Store, id string, generation uint64) (state.Started, error) {
	owner, err := runner.Identify(os.Getpid())
	if err != nil {
		return state.Started{}, fmt.Errorf("Could not determine when the calling process started: %w", err)
	}
	var started state.Started
	err = store.Update(func(tx *state.Tx) error {
		var err error
		started, err = tx.StartCLI(id, generation, owner, time.Now())
		if err != nil {
			return err
		}
		return tx.HandoffMemoStarted(id, started.Run.TurnID)
	})
	return started, err
}

// CompleteHandoff reads the memo result, snapshots Git status, writes the transcript,
// builds the package, and creates the child. Pass an empty memoTurnID when no memo was needed.
func CompleteHandoff(ctx context.Context, store *state.Store, id string, params state.HandoffParams, plan state.HandoffPlan, memoTurnID string) (HandoffResult, error) {
	var parent domain.Thread
	if err := store.Read(func(tx *state.Tx) error {
		var err error
		parent, err = tx.Get(id, nil)
		return err
	}); err != nil {
		return HandoffResult{}, err
	}
	memo, turns := handoffMemoAndTurns(parent, params, memoTurnID)
	if turns == nil {
		return HandoffResult{}, fmt.Errorf("Memo turn not found: %w", domain.ErrConflict)
	}
	git := FetchGitSnapshot(ctx, parent.Cwd)
	now := time.Now()
	transcriptPath, err := WriteHandoffTranscript(store.Root(), plan.ChildID, parent, now)
	if err != nil {
		return HandoffResult{}, err
	}
	pkg := BuildHandoffPackage(HandoffPackageInput{
		Parent: parent, ChildProvider: params.Provider, Memo: memo, Turns: turns,
		TurnsLimit: params.Turns, Git: git, TranscriptPath: transcriptPath, Instruction: params.Prompt,
	})
	var child domain.Thread
	if err := store.Update(func(tx *state.Tx) error {
		var err error
		child, err = tx.HandoffCreateChild(id, transcriptPath, pkg, time.Now())
		return err
	}); err != nil {
		return HandoffResult{}, err
	}
	return HandoffResult{Child: child, MemoTurnID: memoTurnID,
		MemoFailed: memoTurnID != "" && memo.Text == "", MemoReason: memo.Reason}, nil
}

// handoffMemoAndTurns returns the memo result and the turns before the memo turn.
// It returns nil turns if the memo turn is missing.
func handoffMemoAndTurns(parent domain.Thread, params state.HandoffParams, memoTurnID string) (HandoffMemo, []domain.Turn) {
	if memoTurnID == "" {
		if params.NoMemo {
			return HandoffMemo{Reason: HandoffMemoReasonNoMemo}, parent.Turns
		}
		return HandoffMemo{Reason: HandoffMemoReasonParentAgy}, parent.Turns
	}
	for index, turn := range parent.Turns {
		if turn.ID != memoTurnID {
			continue
		}
		text := strings.TrimSpace(handoffTurnText(turn))
		switch {
		case turn.Status == "completed" && text != "":
			return HandoffMemo{Text: handoffTurnText(turn)}, parent.Turns[:index]
		case turn.Status == "completed":
			return HandoffMemo{Reason: HandoffMemoReasonEmpty}, parent.Turns[:index]
		default:
			return HandoffMemo{Reason: HandoffMemoReasonTurn(turn.Status, memoErrorMessage(turn))}, parent.Turns[:index]
		}
	}
	return HandoffMemo{}, nil
}

func memoErrorMessage(turn domain.Turn) string {
	messages := []string{}
	for _, event := range turn.Events {
		if event["type"] == "error" {
			if message, ok := event["message"].(string); ok {
				messages = append(messages, message)
			}
		}
	}
	runes := []rune(strings.Join(messages, "\n"))
	if len(runes) > 2000 {
		runes = runes[:2000]
	}
	return string(runes)
}

// ---- UI handoffs over the inherited UI connection ----

// UIHandoffParams is the threads.handoff request.
type UIHandoffParams struct {
	ID       string
	Provider string
	Model    string
	Effort   string
	Fast     bool
	NoMemo   bool
	Turns    int
	NewChild bool
	Cancel   bool
	Prompt   string
}

// UIHandoffResult is the threads.handoff response.
type UIHandoffResult struct {
	ID              string `json:"id"`
	MemoTurnID      string `json:"memoTurnId,omitempty"`
	MemoFailed      bool   `json:"memoFailed,omitempty"`
	DraftGeneration uint64 `json:"draftGeneration,omitempty"`
}

// Handoff handles a UI handoff synchronously and runs memo turns for codex and pi.
// It returns the child as a draft, which the GUI starts via threads.send.
func (u *UI) Handoff(ctx context.Context, p UIHandoffParams) (UIHandoffResult, error) {
	if p.Cancel {
		var active state.HandoffRecord
		var found bool
		err := u.store.Update(func(tx *state.Tx) error {
			var err error
			active, found, err = tx.HandoffActiveRecord(p.ID)
			if err != nil || !found {
				return err
			}
			return tx.HandoffCancel(p.ID, MemoPrompt(active.Provider), LegacyMemoPrompt(active.Provider), time.Now())
		})
		if err != nil {
			return UIHandoffResult{}, err
		}
		if !found {
			return UIHandoffResult{}, domain.Invalid("No handoff is in progress to cancel")
		}
		return UIHandoffResult{ID: p.ID}, nil
	}
	if err := u.Lookup.checkQuota(p.Provider, &p.Model, time.Now()); err != nil {
		return UIHandoffResult{}, err
	}
	params := state.HandoffParams{Provider: p.Provider, Model: p.Model, Effort: p.Effort,
		Fast: p.Fast, NoMemo: p.NoMemo, Turns: p.Turns, New: p.NewChild, Prompt: p.Prompt}
	plan, err := BeginHandoff(u.store, p.ID, params)
	if err != nil {
		return UIHandoffResult{}, err
	}
	if plan.Kind == state.HandoffPlanAlready {
		return UIHandoffResult{}, fmt.Errorf("Already handed off to %s. Use --new to start another handoff: %w", plan.ChildID, domain.ErrConflict)
	}
	memoTurnID := plan.MemoTurnID
	if plan.Kind == state.HandoffPlanMemo {
		job, err := u.startHandoffMemo(p.ID, plan)
		if err != nil {
			return UIHandoffResult{}, err
		}
		memoTurnID = job.started.Run.TurnID
		select {
		case <-job.done:
		case <-ctx.Done():
			// The UI recovery path handles committed turns if the request disconnects.
			return UIHandoffResult{}, ctx.Err()
		}
		// Return an error when threads.stop interrupts the turn.
		var parent domain.Thread
		if err := u.store.Read(func(tx *state.Tx) error {
			var err error
			parent, err = tx.Get(p.ID, nil)
			return err
		}); err != nil {
			return UIHandoffResult{}, err
		}
		for _, turn := range parent.Turns {
			if turn.ID != memoTurnID {
				continue
			}
			if turn.Status == "stopped" {
				return UIHandoffResult{}, fmt.Errorf("The handoff memo was interrupted. Run the handoff again to continue without a memo: %w", domain.ErrConflict)
			}
			break
		}
	}
	result, err := CompleteHandoff(u.ctx, u.store, p.ID, params, plan, memoTurnID)
	if err != nil {
		return UIHandoffResult{}, err
	}
	var generation uint64
	if err := u.store.Read(func(tx *state.Tx) error {
		var err error
		generation, err = tx.DraftGeneration(result.Child.ID)
		return err
	}); err != nil {
		return UIHandoffResult{}, err
	}
	return UIHandoffResult{ID: result.Child.ID, MemoTurnID: memoTurnID,
		MemoFailed: result.MemoFailed, DraftGeneration: generation}, nil
}

// startHandoffMemo starts and registers the memo turn using the same flow as Send.
func (u *UI) startHandoffMemo(id string, plan state.HandoffPlan) (*uiRun, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.active[id] != nil {
		return nil, domain.ErrConflict
	}
	var started state.Started
	err := u.store.Update(func(tx *state.Tx) error {
		t, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if err := u.Lookup.checkQuota(t.Provider, t.Model, time.Now()); err != nil {
			return err
		}
		started, err = tx.StartUI(id, plan.MemoGeneration, u.owner, time.Now())
		if err != nil {
			return err
		}
		return tx.HandoffMemoStarted(id, started.Run.TurnID)
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(u.ctx)
	job := &uiRun{started: started, cancel: cancel, done: make(chan struct{}), permissions: make(chan permissionAnswer), mobile: u.mobile}
	u.active[id] = job
	u.jobs.Add(1)
	go u.execute(ctx, job, nil, nil)
	return job, nil
}
