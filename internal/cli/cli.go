package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/release"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/update"
)

const help = `shiori — manage agent drafts and runs locally

Usage:
shiori projects [--json]
shiori projects add [--name NAME] [--cwd DIR] [--repo-key KEY]
                  [--additional-dir DIR | --add-dir DIR]... [--json]
shiori projects update NAME|ID [--name NAME] [--cwd DIR] [--repo-key KEY]
                  [--additional-dir DIR | --add-dir DIR]... [--clear-add-dirs] [--json]
shiori projects remove NAME|ID [--json]
shiori draft [--project NAME|ID] [--provider codex|pi|agy|claude|grok|cursor]
             [--model MODEL] [--effort off|minimal|low|medium|high|xhigh|max|ultra|persistent] [--fast | --no-fast]
             [--suggest-next | --no-suggest-next]
             [--permission-mode MODE] [--cwd DIR] [--session ID] [--additional-dir DIR | --add-dir DIR]... "prompt"
shiori run [--project NAME|ID] [--provider codex|pi|agy|claude|grok|cursor]
           [--model MODEL] [--effort off|minimal|low|medium|high|xhigh|max|ultra|persistent] [--fast | --no-fast]
           [--suggest-next | --no-suggest-next]
           [--permission-mode MODE] [--cwd DIR] [--session ID] [--additional-dir DIR | --add-dir DIR]...
           [--json] [--background | -b] [--notify] [--notify-webhook URL]
           [--on-done COMMAND] "prompt"
shiori handoff <ID> --provider codex|pi|agy|claude|grok|cursor --model MODEL
               [--effort off|minimal|low|medium|high|xhigh|max|ultra|persistent] [--fast | --no-fast] [--no-memo]
               [--turns N] [--new] [--cancel] [--json] "next instruction"
shiori subsession spawn --parent <ID> [--provider codex|pi|agy|claude|grok|cursor]
                        [--model MODEL] [--effort off|minimal|low|medium|high|xhigh|max|ultra|persistent]
                        [--suggest-next | --no-suggest-next]
                        [--title TITLE] [--request-id ID] [--json] "prompt"
shiori subsession wait <ID>... [--timeout SECONDS] [--json]
shiori watch [--since CURSOR] [--timeout 50s] [--types TYPES] [--project NAME_OR_ID] [--session ID] [--include-result]
shiori wait <ID> [--timeout SECONDS] [--return-on-permission] [--json]
shiori retention-preview
shiori list [--project NAME|ID] [--cwd DIR] [--archived] [--waiting] [--since TIME] [--limit N] [--json]
shiori archive --project NAME|ID
shiori archive --cwd DIR
shiori show <ID> --waiting --json
shiori show <ID> [--since TIME] [--last | --all | --json [--with-tool-logs]]
shiori rename <ID> [--json] "new title"
shiori answer <ID> <request-id> <option-id>
shiori status [--json]
shiori stop-stale ID TURN_ID [--confirm-worker-gone]
shiori doctor [--json]
shiori settings list | get KEY | set KEY VALUE
shiori config export [--include-approvals]
shiori config import [FILE|-] --confirm [--confirm-approvals] [--allow-review DEST]...
shiori suggest SESSION
shiori config assistant [--provider NAME --model MODEL --effort LEVEL] [--suggestions on|off] [--allow-suggestions PROVIDER] [--allow-review PROVIDER]
shiori config approvals
shiori config judge-key set PRESET HTTPS_URL | shiori config judge-key clear --confirm
shiori config test-approval [--project ID] [--allow-review PROVIDER]
shiori migrate --from <backup> --to <new-root> [--json]
shiori serve [--exit-on-stdin-close]
shiori daemon [install [--binary ABSOLUTE_PATH] | uninstall | start | stop | restart | status]
` + sharingUsage + `
shiori remote pair | enable-and-pair | pending | approve ID SCOPE [--all-projects] | deny ID
shiori remote ntfy-endpoint (read endpoint from stdin)
shiori remote devices | scope ID SCOPE | revoke ID
shiori remote allowed-projects | allow-project PROJECT_ID on|off
shiori remote handoff-writes status | disable | enable --all-readers-updated
Update all CLI, daemon and iPhone readers before enabling writes. After the first write, downgrades are unsupported. Disabling writes keeps existing events.
` + remoteHandoffUsage + `shiori remote targets [--json] | targets pair [NAME] | targets remove NAME
shiori remote sync [NAME [status|on|off|now]]
shiori remote projects --target NAME [--json]
shiori remote run --target NAME --project NAME|ID [--provider PROVIDER] [--model MODEL] [--effort EFFORT] [--permission-mode MODE] "prompt"
shiori remote show --target NAME SESSION_ID
shiori remote continue --target NAME SESSION_ID [--model MODEL] [--effort EFFORT] [--fast | --no-fast] "prompt"
shiori remote rewind --target NAME SESSION_ID TURN_ID
shiori remote undo-rewind --target NAME SESSION_ID
shiori remote answer --target NAME SESSION_ID REQUEST_ID OPTION_ID
shiori update access DEVICE_ID allow|revoke
shiori update --target NAME check|status|confirm ID|cancel ID|--version TAG [--when-idle] [--open]
shiori update [check | status [--watch] | confirm ID | cancel ID | recover | --version TAG [--when-idle] [--open]] [--json]
shiori settings get|set update.channel|update.checks [VALUE]
shiori --version | -V [--json]
shiori --help | -h | help

show --json omits tool input and output, raw events and thoughts by default.
Add --with-tool-logs to include all events.
Use "-" or omit the prompt to read from standard input.
Value options accept "--name value" and "--name=value". "--" ends option parsing.
Repeat --additional-dir or its alias --add-dir to include more directories.
--provider grok selects Grok Build (stored as cursor).
--permission-mode selects a provider-specific mode, e.g. inherit, cursor_ask,
cursor_plan, cursor_sandbox, or cursor_force. Omit it to keep the default or session setting.
`

// Keep the command synopses in sync with the top-level help.
func commandHelp(command string) string {
	var b strings.Builder
	b.WriteString("Usage: ")
	selected := false
	for line := range strings.SplitSeq(help, "\n") {
		if !strings.HasPrefix(line, " ") {
			selected = strings.HasPrefix(line, "shiori "+command+" ")
		}
		if selected {
			b.WriteString(line + "\n")
		}
	}
	b.WriteString("\n")
	b.WriteString(map[string]string{
		"settings": `List effective local preferences or read and change one key. Output is JSON.
Scope indicates sync eligibility, not whether a mirror is configured.
Example: shiori settings set autoArchive.hours 48`,
		"config": `Export local preferences as JSON or merge a backup from FILE or stdin.
Import requires --confirm and preserves omitted settings.
Use approvals to inspect local rules, review settings and key status.
--include-approvals includes rules and policy notes in a private backup.
--confirm-approvals accepts automatic grants, which can lift sandbox restrictions.
--allow-review consents to sending commands, tool names, arguments and policy
notes to one provider or HTTPS base URL. Repeat for each active destination.
Pipe keys and test commands on stdin. Tests never execute the command.
Example: shiori config export > preferences.json`,
		"watch": `Long-poll local events as JSON. Without --since, start at the current cursor.
Pass the returned cursor to --since, even after an empty response.
--timeout accepts 0 (snapshot) through 90s, default 50s.
--types accepts comma-separated permission,turn_completed,turn_failed.
Combine --project with --session (UUID, unique prefix or quoted '#ab').
--include-result adds shortId, finalText (4096 bytes), truncated and prUrls
only to turn outcomes. Default events omit reply text and tool logs.
Example: shiori watch --session '#ab' --since "$cursor" --include-result
Exit 0 includes timeouts. On cursor_expired (exit 1), snapshot and reconcile with list --waiting.`,
		"wait": `Wait for one session to finish, including time spent waiting for approval.
--timeout limits the wait in seconds. --json prints session state.
--return-on-permission exits 2 with status waiting_permission while the turn stays active.
Use watch for new events and list --waiting for currently blocked sessions.
Example: shiori wait '#ab' --return-on-permission --json
Exit 0 on completion, 1 on failure or timeout, 2 on an early approval return.`,
		"run": `Start a turn or continue a session with --session. Read the prompt from stdin with -.
--project selects a workspace. Repeat --additional-dir to grant extra directories.
Omit --permission-mode to preserve the provider or session default.
--background queues a text prompt for a running local --session without run overrides.
Otherwise it returns after launch. Use --json for structured output.
--notify requests a notification, --notify-webhook sets a URL and --on-done runs a command.
Example: shiori run --provider codex --background --json "Review the diff"`,
		"draft": `Save a prompt without starting a turn. Use --session to edit a draft.
Read stdin with - and repeat --additional-dir for extra directories.
Example: shiori draft --provider codex "Review the diff"`,
		"suggest": `Print the next prompt suggestion from the running daemon, if available. Does not edit or send the draft.`,
		"show": `Read a session by ID or unique prefix. Use --last for the latest reply or --all for history.
--json excludes tool logs, raw events and thoughts unless --with-tool-logs is set.
--waiting --json lists pending requests and excludes --since and --with-tool-logs.
Example: shiori show '#ab' --waiting --json`,
		"list": `List active sessions. Select archived sessions with --archived or pending approvals with --waiting.
Filter by project, directory or time and cap the row count with --limit.
Example: shiori list --waiting --json`,
		"archive": `Archive all matching local sessions. Skip read-only and already archived sessions.
--project also unregisters the project after archiving. --cwd matches the exact directory only.
If any matching session is running or waiting for approval, nothing changes.
Example: shiori archive --cwd .`,
		"answer": `Answer one pending approval. Get the current request and option IDs with show ID --waiting --json.
Recheck the request before retrying a lost response.
Example: shiori answer '#ab' req-1 allow_once`,
		"subsession": `Spawn a child under --parent. Reuse --request-id for retries.
Wait for first-turn results for one or more children. Use --timeout 0 to check immediately.
Example: shiori subsession spawn --parent '#ab' --json "Run tests"
Example: shiori subsession wait '#cd' --timeout 20 --json`,
		"projects": `List or manage projects. Repeat --additional-dir to add directories.
Example: shiori projects add --name demo --cwd .`,
		"rename": `Set a session title.
Example: shiori rename '#ab' "Review"`,
		"handoff": `Continue work with another provider. Use --turns to control context.
Example: shiori handoff '#ab' --provider codex --model MODEL "Continue"`,
	}[command])
	if command != "wait" && command != "watch" {
		b.WriteString("\nExit 0 on success, 1 on error.")
	}
	return b.String() + "\n"
}

type commandLine struct {
	ctx        context.Context
	in         io.Reader
	out        io.Writer
	stderr     io.Writer
	store      *state.Store
	daemonMode bool
}

func Run(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer) error {
	c := commandLine{ctx: ctx, in: in, out: out, stderr: stderr}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, err := io.WriteString(out, help)
		return err
	}
	if args[0] == "--version" || args[0] == "-V" {
		if len(args) == 2 && args[1] == "--json" {
			return c.json(map[string]string{"version": Version(), "commit": release.Commit})
		}
		if len(args) != 1 {
			return errors.New("Usage: shiori --version [--json]")
		}
		_, err := fmt.Fprintln(out, Version())
		return err
	}
	if args[0] == "--release-identity" {
		_, err := fmt.Fprintln(out, release.Version, release.Commit, release.Target())
		return err
	}
	if (args[0] == "update" || args[0] == "settings") && slices.ContainsFunc(args[1:], func(arg string) bool { return arg == "--target" || strings.HasPrefix(arg, "--target=") }) {
		return c.peerUpdate(args)
	}
	if args[0] == "update" || len(args) > 2 && args[0] == "settings" && strings.HasPrefix(args[2], "update.") {
		return update.Command(ctx, args, out, Version())
	}
	if args[0] != "_serve-ui" && (args[0] != "daemon" || len(args) > 1) {
		gate, err := update.Enter(false)
		if err != nil {
			return err
		}
		if gate != nil {
			defer gate.Close()
		}
	}
	switch args[0] {
	case "migrate":
		return c.migrate(args[1:])
	case "status":
		return c.status(args[1:])
	case "retention-preview":
		if len(args) != 1 {
			return errors.New("Usage: shiori retention-preview")
		}
		root, err := state.DefaultRoot()
		if err != nil {
			return err
		}
		if _, err := os.Lstat(filepath.Join(root, "layout.json")); err != nil {
			return err
		}
		if err := c.openStore(); err != nil {
			return err
		}
		var entries []state.RetentionEntry
		if err := c.read(func(tx *state.Tx) error {
			var err error
			entries, err = tx.RetentionPreview(state.ArchiveDays())
			return err
		}); err != nil {
			return err
		}
		return c.json(entries)
	case "doctor":
		return c.doctor(args[1:])
	case "_provider-child":
		return runner.ProviderChild(args[1:])
	case "serve", "_serve-ui":
		return c.serve(args[1:], args[0] == "_serve-ui", false)
	case "daemon":
		return c.daemon(args[1:])
	case "remote":
		return c.remoteCommand(args[1:])
	case "_agy-child":
		return runner.ACPChild(args[1:])
	case "_run-worker":
		return c.worker(args[1:])
	case "_approval-hook":
		return app.ServeApprovalHook(ctx, args[1:], in, out)
	case "_draft-mcp":
		return app.ServeDraftMCPWithSubagents(ctx, args[1:], in, out, launchSubagentWorker)
	case "agent-desk":
		fmt.Fprintln(stderr, "agent-desk is deprecated. Use shiori")
		return Run(ctx, args[1:], in, out, stderr)
	case "stop-stale":
		return c.stopStale(args[1:])
	case "suggest", "settings", "config", "draft", "run", "projects", "show", "list", "archive", "watch", "wait", "handoff", "answer", "rename", "subsession":
	default:
		return fmt.Errorf("unknown subcommand: %s", args[0])
	}
	if len(args) == 3 && args[0] == "config" && (args[1] == "assistant" || args[1] == "export" || args[1] == "import" || args[1] == "approvals" || args[1] == "judge-key" || args[1] == "test-approval") && (args[2] == "--help" || args[2] == "-h") {
		args = []string{"config", args[2]}
	}
	if len(args) > 1 && (args[1] == "--help" || args[1] == "-h") {
		_, err := io.WriteString(out, commandHelp(args[0]))
		return err
	}
	switch args[0] {
	case "suggest":
		return c.suggest(args[1:])
	case "settings":
		return c.settings(args[1:])
	case "config":
		return c.configBackup(args[1:])
	case "draft", "run":
		return c.draft(args[1:], args[0] == "run")
	case "watch":
		return c.watch(args[1:])
	case "handoff":
		return c.handoff(args[1:])
	case "subsession":
		return c.subsession(args[1:])
	case "answer":
		return c.answerPermission(args[1:])
	case "archive":
		return c.archive(args[1:])
	case "rename":
		return c.rename(args[1:])
	case "projects":
		return c.projects(args[1:])
	default:
		return c.view(args[0], args[1:])
	}
}

func (c *commandLine) rename(args []string) error {
	opts, err := parse(args, "", "json")
	if err != nil {
		return err
	}
	if opts.help {
		_, err := io.WriteString(c.out, commandHelp("rename"))
		return err
	}
	if len(opts.args) != 2 {
		return errors.New("Specify the session ID and a new title")
	}
	ref, title := opts.args[0], opts.args[1]
	if !domain.ValidThreadRef(ref) {
		return errors.New("Invalid session ID")
	}
	if err := c.open(); err != nil {
		return err
	}
	var thread domain.Thread
	err = c.store.Update(func(tx *state.Tx) error {
		resolved, err := tx.ResolveThreadID(ref)
		if err != nil {
			return err
		}
		if err := tx.SetTitle(resolved, title, time.Now()); err != nil {
			return err
		}
		thread, err = tx.Get(resolved, nil)
		return err
	})
	if err != nil {
		return err
	}
	socketapi.Notify(c.store.Root())
	if opts.flag("json") {
		return c.json(thread)
	}
	_, err = fmt.Fprintf(c.out, "%s\t%s\n", thread.ID, thread.Title)
	return err
}

// handoff continues a thread that has already run in a child thread with a different provider.
func (c *commandLine) handoff(args []string) error {
	opts, err := parse(args, "provider model effort turns", "fast no-fast no-memo new cancel json")
	if err != nil {
		return err
	}
	if opts.help {
		_, err := io.WriteString(c.out, commandHelp("handoff"))
		return err
	}
	if len(opts.args) > 2 {
		return errors.New("Specify only the parent session ID and the next instruction")
	}
	if len(opts.args) == 0 {
		return errors.New("Specify a parent session ID")
	}
	id := opts.args[0]
	if !domain.ValidThreadRef(id) {
		return errors.New("Invalid parent session ID")
	}
	prompt := ""
	if len(opts.args) == 2 && opts.args[1] != "-" {
		prompt = opts.args[1]
	} else if !opts.flag("cancel") {
		bytes, err := io.ReadAll(c.in)
		if err != nil {
			return err
		}
		prompt = string(bytes)
	}
	if opts.has("turns") {
		if _, err := strconv.Atoi(opts.get("turns")); err != nil {
			return errors.New("--turns must be a number from 1 to 50")
		}
	}
	params := state.HandoffParams{
		Provider: opts.get("provider"), Model: opts.get("model"), Effort: opts.get("effort"),
		Fast: opts.fast != nil && *opts.fast, NoMemo: opts.flag("no-memo"),
		New: opts.flag("new"), Prompt: prompt, Turns: 5,
	}
	if opts.has("turns") {
		params.Turns, _ = strconv.Atoi(opts.get("turns"))
	}
	if err := c.open(); err != nil {
		return err
	}
	if err := c.read(func(tx *state.Tx) error {
		resolved, err := tx.ResolveThreadID(id)
		if err != nil {
			return err
		}
		id = resolved
		return nil
	}); err != nil {
		return err
	}
	if opts.flag("cancel") {
		var active state.HandoffRecord
		var found bool
		if err := c.read(func(tx *state.Tx) error {
			var err error
			active, found, err = tx.HandoffActiveRecord(id)
			return err
		}); err != nil {
			return err
		}
		if !found {
			return errors.New("No handoff is in progress to cancel")
		}
		if err := c.store.Update(func(tx *state.Tx) error {
			return tx.HandoffCancel(id, app.MemoPrompt(active.Provider), app.LegacyMemoPrompt(active.Provider), time.Now())
		}); err != nil {
			return err
		}
		_, err := fmt.Fprintln(c.stderr, "Handoff canceled")
		return err
	}
	plan, err := app.BeginHandoff(c.store, id, params)
	if err != nil {
		return err
	}
	if plan.Kind == state.HandoffPlanAlready {
		if !opts.flag("json") {
			_, err := fmt.Fprintf(c.stderr, "Handoff already completed: %s (use --new to start another)\n", plan.ChildID)
			return err
		}
		return c.read(func(tx *state.Tx) error {
			child, err := tx.Get(plan.ChildID, nil)
			if err != nil {
				return err
			}
			return c.json(child)
		})
	}
	var memo domain.Thread
	memoTurnID := plan.MemoTurnID
	if plan.Kind == state.HandoffPlanMemo {
		started, err := app.StartHandoffMemoCLI(c.store, id, plan.MemoGeneration)
		if err != nil {
			return err
		}
		memoTurnID = started.Run.TurnID
		if _, err := fmt.Fprintf(c.stderr, "memo turn: %s\n", memoTurnID); err != nil {
			return err
		}
		stop := c.heartbeat(id)
		memo, err = app.ExecuteStartedCLI(c.ctx, c.store, started, nil, c.warn)
		if err != nil {
			stop()
			return err
		}
		stop()
	}
	result, err := app.CompleteHandoff(c.ctx, c.store, id, params, plan, memoTurnID)
	if err != nil {
		return err
	}
	if memo.ID != "" {
		c.resumeQueues(memo)
	}
	if result.MemoFailed {
		fmt.Fprintf(c.stderr, "[shiori] Could not create the handoff memo. Building the package without it: %s\n", result.MemoReason)
	}
	var generation uint64
	if err := c.read(func(tx *state.Tx) error {
		var err error
		generation, err = tx.DraftGeneration(result.Child.ID)
		return err
	}); err != nil || generation == 0 {
		return errors.New("Could not get the child session's draft generation")
	}
	stop := c.heartbeat(result.Child.ID)
	thread, err := app.ExecuteCLI(c.ctx, c.store, result.Child.ID, generation, c.warn)
	stop()
	if err != nil {
		return err
	}
	app.Complete(c.store, thread, "", c.warn)
	c.resumeQueues(thread)
	return c.runResult(thread, opts.flag("json"))
}

func (c *commandLine) openStore() error {
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	c.store, err = state.Open(root)
	if err != nil {
		return err
	}
	if c.store.FreshlyCreated() {
		fmt.Fprintf(c.stderr, "[shiori] Created a new state directory: %s\n", c.store.Root())
	}
	return nil
}

func (c *commandLine) open() error {
	if err := c.openStore(); err != nil {
		return err
	}
	return c.reconcile()
}

func (c *commandLine) reconcile() error {
	if err := c.store.ReapOrphans(); err != nil {
		c.warn(err)
	}
	return c.store.Update(func(tx *state.Tx) error {
		if err := tx.Recover(time.Now()); err != nil {
			return err
		}
		sweepErr := tx.AutoArchiveAndSweep(time.Now(), state.ArchiveDays())
		// History diagnostics are emitted by the next read. Run diagnostics
		// exist only during reconciliation.
		for _, diagnostic := range tx.Diagnostics {
			if diagnostic.Kind == "run" || diagnostic.Kind == "subagent" {
				fmt.Fprintln(c.stderr, diagnostic)
			}
		}
		return sweepErr
	})
}

func (c *commandLine) json(value any) error {
	encoder := json.NewEncoder(c.out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func (c *commandLine) read(operation func(*state.Tx) error) error {
	return c.store.Read(func(tx *state.Tx) error {
		err := operation(tx)
		for _, diagnostic := range tx.Diagnostics {
			fmt.Fprintln(c.stderr, diagnostic)
		}
		return err
	})
}

func (c *commandLine) migrate(args []string) error {
	opts, err := parse(args, "from to", "json")
	if err != nil {
		return err
	}
	if opts.help {
		_, err := io.WriteString(c.out, "Usage: shiori migrate --from <backup> --to <new-root> [--json]\n")
		return err
	}
	if len(opts.args) != 0 {
		return errors.New("Unexpected arguments")
	}
	report, err := state.Migrate(opts.get("from"), opts.get("to"))
	for _, note := range report.Notes {
		fmt.Fprintln(c.stderr, note)
	}
	if err != nil {
		return err
	}
	if opts.flag("json") {
		return c.json(report)
	}
	_, err = fmt.Fprintf(c.out, "Migration complete: %d sessions, %d turns, %d projects, %d completion log entries, %d stopped runs\n",
		report.Threads, report.Turns, report.Projects, report.Completions, report.Stopped)
	return err
}

func (c *commandLine) draft(args []string, run bool) error {
	values := "project provider model effort cwd session additional-dir permission-mode"
	flags := "fast no-fast suggest-next no-suggest-next"
	if run {
		values += " on-done notify-webhook"
		flags += " json background notify"
	}
	opts, err := parse(args, values, flags)
	if err != nil {
		return err
	}
	if opts.help {
		command := "draft"
		if run {
			command = "run"
		}
		_, err := io.WriteString(c.out, commandHelp(command))
		return err
	}
	if len(opts.args) > 1 {
		return errors.New("Specify exactly one prompt")
	}
	var prompt string
	if len(opts.args) == 0 || opts.args[0] == "-" {
		bytes, err := io.ReadAll(c.in)
		if err != nil {
			return err
		}
		prompt = string(bytes)
	} else {
		prompt = opts.args[0]
	}
	input := state.DraftInput{
		ID: opts.get("session"), Cwd: opts.get("cwd"), AdditionalDirs: opts.values["additional-dir"],
		Draft: domain.Draft{Provider: opts.get("provider"), Prompt: prompt},
		Fast:  opts.fast, SuggestNext: opts.suggestNext,
	}
	if opts.has("session") && !domain.ValidThreadRef(input.ID) {
		return errors.New("Invalid ID for --session")
	}
	if opts.has("provider") && !domain.ValidProvider(input.Draft.Provider) {
		return errors.New("Choose codex, pi, agy, claude, grok, or cursor for --provider")
	}
	if opts.has("model") {
		model := opts.get("model")
		input.Draft.Model = &model
	}
	if opts.has("effort") {
		input.Draft.Effort = domain.StringJSON(opts.get("effort"))
	}
	if err := c.open(); err != nil {
		return err
	}
	var thread domain.Thread
	var generation uint64
	var queued domain.QueuedMessage
	var wakeAfter string
	err = c.store.Update(func(tx *state.Tx) error {
		if input.ID != "" {
			resolved, err := tx.ResolveThreadID(input.ID)
			if err != nil {
				return err
			}
			input.ID = resolved
			t, err := tx.Get(input.ID, nil)
			if err != nil {
				return err
			}
			if run && opts.flag("background") && !t.ReadOnly && (t.Running() || (t.Status == "idle" && len(t.QueuedMessages) > 0)) {
				if len(opts.values) != 1 || opts.fast != nil || opts.suggestNext != nil || opts.flag("notify") {
					return errors.New("Queued prompts only support --session, --background and --json")
				}
				// An idle backlog may have stalled after a restart or quota
				// check. Let a pending handoff finish creating its child first.
				if t.Status == "idle" && len(t.Turns) > 0 {
					_, active, err := tx.HandoffActiveRecord(t.ID)
					if err != nil {
						return err
					}
					if !active {
						wakeAfter = t.Turns[len(t.Turns)-1].ID
					}
				}
				thread = t
				queued, err = tx.Enqueue(t.ID, prompt, nil, time.Now())
				return err
			}
			if input.Draft.Provider == "" {
				input.Draft.Provider = t.Provider
			}
		}
		if opts.has("project") {
			projects, err := tx.Projects()
			if err != nil {
				return err
			}
			project, err := state.ResolveProject(projects, opts.get("project"))
			if err != nil {
				return err
			}
			input.RepoKey = project.RepoKey
			if !opts.has("cwd") {
				input.Cwd = project.Cwd
			}
			if !opts.has("additional-dir") && project.AdditionalDirs != nil {
				input.AdditionalDirs = *project.AdditionalDirs
			}
		}
		if input.Draft.Provider == "" {
			return errors.New("Specify --provider codex|pi|agy|claude|grok|cursor or --session")
		}
		if opts.has("permission-mode") {
			input.PermissionMode = opts.get("permission-mode")
			if input.PermissionMode == "" || !domain.ValidModeForProvider(input.Draft.Provider, input.PermissionMode) {
				return errors.New("Invalid --permission-mode for provider")
			}
		}
		var saveErr error
		thread, generation, saveErr = tx.SaveDraft(input, time.Now())
		if saveErr == nil && input.ID != "" && opts.has("permission-mode") {
			saveErr = tx.SetPermissionMode(thread.ID, input.PermissionMode)
			if saveErr == nil {
				thread, saveErr = tx.Get(thread.ID, nil)
			}
		}
		return saveErr
	})
	if err != nil {
		return err
	}
	socketapi.Notify(c.store.Root())
	if queued.ID != "" {
		if wakeAfter != "" {
			c.startQueue(thread.ID, wakeAfter)
		}
		if opts.flag("json") {
			return c.json(map[string]string{"sessionId": thread.ID, "status": "queued", "provider": thread.Provider, "messageId": queued.ID})
		}
		_, err = fmt.Fprintf(c.out, "queued: %s\nsession: %s\n", queued.ID, thread.ID)
		return err
	}
	if !run {
		_, err := fmt.Fprintf(c.out, "shiori://thread/%s\n", thread.ID)
		return err
	}
	params := cliRunParams{ID: thread.ID, DraftGeneration: generation, Hook: opts.get("on-done"), Webhook: opts.get("notify-webhook"), Notify: opts.flag("notify")}
	client, err := socketapi.DialUI(c.ctx, c.store.Root())
	if err == nil {
		defer client.Close()
		var result mutationResult
		if err := client.Call(c.ctx, "cli.run", params, &result); err != nil {
			return fmt.Errorf("daemon run for session %s failed, check shiori show before retrying: %w", thread.ID, err)
		}
		if result.ID != thread.ID || !domain.ValidID(result.TurnID) {
			return fmt.Errorf("invalid daemon reply for session %s", thread.ID)
		}
		if !opts.flag("background") {
			return c.waitDaemonTurn(client, result, opts.flag("json"))
		}
	} else {
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
			return err
		}
		if c.ctx.Err() != nil {
			return c.ctx.Err()
		}
		fmt.Fprintln(c.stderr, "[shiori] daemon unavailable, running directly")
		if !opts.flag("background") {
			return c.runDirect(thread, generation, opts)
		}
		job := workerJob{ID: thread.ID, Generation: generation, Hook: params.Hook, Webhook: params.Webhook, Notify: params.Notify}
		if err := spawnWorker(job); err != nil {
			return err
		}
	}
	if opts.flag("json") {
		return c.json(map[string]string{"sessionId": thread.ID, "status": "running", "provider": thread.Provider})
	}
	_, err = fmt.Fprintf(c.out, "session: %s\n", thread.ID)
	return err
}

type cliRunParams struct {
	ID              string `json:"id"`
	DraftGeneration uint64 `json:"draftGeneration"`
	Hook            string `json:"hook,omitempty"`
	Webhook         string `json:"webhook,omitempty"`
	Notify          bool   `json:"notify,omitempty"`
}

func (c *commandLine) waitDaemonTurn(client *socketapi.Client, target mutationResult, asJSON bool) error {
	stop := c.heartbeat(target.ID)
	defer stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var connectionErr error
	for {
		var thread domain.Thread
		err := c.store.Read(func(tx *state.Tx) error {
			var err error
			thread, err = tx.Get(target.ID, nil)
			return err
		})
		if err != nil {
			return err
		}
		i := len(thread.Turns) - 1
		for i >= 0 && thread.Turns[i].ID != target.TurnID {
			i--
		}
		if i < 0 {
			return fmt.Errorf("missing turn %s in session %s", target.TurnID, target.ID)
		}
		turn := thread.Turns[i]
		if turn.Status != "running" && turn.Status != "waiting_permission" {
			thread.Turns = thread.Turns[:i+1]
			return c.runResult(thread, asJSON)
		}
		if c.ctx.Err() != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := client.Call(ctx, "threads.stop", target, nil); err != nil {
				return fmt.Errorf("could not confirm stop for session %s: %w", target.ID, err)
			}
			return c.ctx.Err()
		}
		if connectionErr != nil {
			return fmt.Errorf("daemon disconnected, outcome unknown for session %s turn %s: %w", target.ID, target.TurnID, connectionErr)
		}
		select {
		case <-c.ctx.Done():
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(c.ctx, 3*time.Second)
			connectionErr = client.CheckConnection(ctx)
			cancel()
		}
	}
}

func (c *commandLine) runDirect(thread domain.Thread, generation uint64, opts options) error {
	stop := c.heartbeat(thread.ID)
	defer stop()
	notification := webhookNotification(opts.flag("notify"), opts.get("notify-webhook"))
	started, err := app.StartCLI(c.store, thread.ID, generation, notification...)
	if err != nil {
		return err
	}
	socketapi.Notify(c.store.Root())
	thread, err = app.ExecuteStartedCLI(c.ctx, c.store, started, nil, c.warn)
	socketapi.Notify(c.store.Root())
	if err != nil {
		return err
	}
	app.Complete(c.store, thread, opts.get("on-done"), c.warn)
	c.resumeQueues(thread)
	return c.runResult(thread, opts.flag("json"))
}

func (c *commandLine) heartbeat(id string) func() {
	interval := 15000.0
	if raw := os.Getenv("SHIORI_HEARTBEAT_MS"); raw != "" {
		value, err := strconv.ParseFloat(raw, 64)
		if err == nil && value == 0 {
			return func() {}
		}
		if err == nil && !math.IsNaN(value) && value >= 1 && value <= float64(math.MaxInt64)/float64(time.Millisecond) {
			interval = value
		}
	}
	start := time.Now()
	ticker := time.NewTicker(time.Duration(interval * float64(time.Millisecond)))
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				fmt.Fprintf(c.stderr, "[shiori] running session=%s elapsed=%ds\n", id, int(time.Since(start).Seconds()))
			}
		}
	}()
	return func() { ticker.Stop(); close(done); <-stopped }
}

func (c *commandLine) runResult(thread domain.Thread, asJSON bool) error {
	if len(thread.Turns) == 0 {
		return errors.New("The session has not run yet")
	}
	turn := thread.Turns[len(thread.Turns)-1]
	if asJSON {
		if err := c.json(thread); err != nil {
			return err
		}
		if turn.Status == "completed" {
			return nil
		}
		return formatTurnError(turn)
	}
	fmt.Fprintf(c.stderr, "session: %s\n", thread.ID)
	if turn.Status == "completed" {
		return c.writeBody(turnText(turn))
	}
	return formatTurnError(turn)
}

func formatTurnError(turn domain.Turn) error {
	if turn.Status == "needs_permission" {
		return errors.New("Approval required: Permission was not granted and the run did not complete")
	}
	kind, message, resetAt := resolveTurnError(turn)
	if turn.Status == "error" {
		if message != "" {
			if resetAt != "" {
				return fmt.Errorf("[%s] %s (resetAt: %s)", kind, message, resetAt)
			}
			return fmt.Errorf("[%s] %s", kind, message)
		}
		return fmt.Errorf("the session ended with an error (%s)", kind)
	}
	if message != "" {
		return errors.New(message)
	}
	if kind != "" {
		return fmt.Errorf("the session ended with status %s (%s)", turn.Status, kind)
	}
	return fmt.Errorf("the session ended with status %s", turn.Status)
}

func resolveTurnError(turn domain.Turn) (domain.ErrorKind, string, string) {
	return domain.ResolveTurnError(turn)
}

func turnDisplayBody(turn domain.Turn) string {
	return domain.FormatTurnBody(turn)
}

func turnText(turn domain.Turn) string {
	return domain.TurnText(turn)
}

func (c *commandLine) writeBody(body string) error {
	if body == "" {
		return nil
	}
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	_, err := io.WriteString(c.out, body)
	return err
}

func (c *commandLine) watch(args []string) error {
	opts, err := parse(args, "since timeout types project session", "include-result")
	if err != nil {
		return err
	}
	if opts.help {
		_, err = io.WriteString(c.out, commandHelp("watch"))
		return err
	}
	if len(opts.args) != 0 {
		return errors.New("watch accepts only options")
	}
	for key := range opts.values {
		if opts.get(key) == "" {
			return fmt.Errorf("specify a value for --%s", key)
		}
	}
	q := state.WatchQuery{IncludeResult: opts.flag("include-result"), Since: opts.get("since"), Timeout: 50 * time.Second, Project: opts.get("project"), Session: opts.get("session")}
	if opts.has("timeout") {
		q.Timeout, err = time.ParseDuration(opts.get("timeout"))
		if err != nil {
			return err
		}
	}
	if opts.has("types") {
		q.Types = strings.Split(opts.get("types"), ",")
	}
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	client, err := socketapi.DialNamed(c.ctx, root)
	if err != nil {
		return err
	}
	defer client.Close()
	var result state.WatchResult
	err = client.Call(c.ctx, "events.watch", q, &result)
	var rpcErr *socketapi.Error
	if errors.As(err, &rpcErr) && rpcErr.Code == "cursor_expired" {
		if _, writeErr := fmt.Fprintln(c.out, `{"error":"cursor_expired"}`); writeErr != nil {
			return writeErr
		}
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(c.out).Encode(result)
}
