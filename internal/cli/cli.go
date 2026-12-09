package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

const help = `shiori — ローカル専用のエージェント下書き・実行管理

使い方:
shiori projects [add|update|remove] [--json]
shiori draft [--project NAME|ID] [--provider codex|pi|agy|claude|cursor] [--thread ID] "prompt"
shiori run [--project NAME|ID] [--provider codex|pi|agy|claude|cursor] [--thread ID] [--json] [--background] [--notify] [--notify-webhook URL] "prompt"
shiori handoff <ID> --provider codex|pi|agy|claude|cursor --model <M> [--effort E] [--no-memo]
                  [--turns N] [--new] [--cancel] [--json] "次の指示"
shiori subsession spawn --parent <ID> [--provider P] [--model M] [--effort E]
                        [--title TITLE] [--request-id ID] [--json] "prompt"
shiori subsession wait <ID>... [--timeout 秒] [--json]
shiori wait <ID> [--timeout 秒] [--json]
shiori list [--project NAME|ID] [--cwd DIR] [--archived] [--json]
shiori show <ID> [--last|--all|--json]
shiori rename <ID> [--json] "新しい名前"
shiori answer <ID> <要求ID> <選択肢ID>
shiori --version
shiori status [--json]
shiori migrate --from <バックアップ> --to <新ルート>
shiori serve [--exit-on-stdin-close]
shiori daemon [install|uninstall|start|stop|restart|status]
shiori remote [pair|devices|revoke <deviceId>]
- またはプロンプト省略で標準入力を読む
`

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
		_, err := fmt.Fprintln(out, Version())
		return err
	}
	switch args[0] {
	case "migrate":
		return c.migrate(args[1:])
	case "status":
		return c.status(args[1:])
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
	case "_draft-mcp":
		return app.ServeDraftMCPWithSubagents(ctx, args[1:], in, out, launchSubagentWorker)
	case "agent-desk":
		fmt.Fprintln(stderr, "agent-desk は非推奨です。shiori を使ってください")
		return Run(ctx, args[1:], in, out, stderr)
	case "draft", "run", "projects", "show", "list", "wait", "handoff", "answer", "rename", "subsession":
	default:
		return fmt.Errorf("不明なサブコマンド: %s", args[0])
	}
	if len(args) > 1 && (args[1] == "--help" || args[1] == "-h") {
		_, err := io.WriteString(out, help)
		return err
	}
	switch args[0] {
	case "draft", "run":
		return c.draft(args[1:], args[0] == "run")
	case "handoff":
		return c.handoff(args[1:])
	case "subsession":
		return c.subsession(args[1:])
	case "answer":
		return c.answerPermission(args[1:])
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
		_, err := io.WriteString(c.out, "使い方: shiori rename <ID> [--json] \"新しい名前\"\n")
		return err
	}
	if len(opts.args) != 2 {
		return errors.New("スレッド ID と新しい名前を指定してください")
	}
	ref, title := opts.args[0], opts.args[1]
	if !domain.ValidThreadRef(ref) {
		return errors.New("スレッド ID が不正です")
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

// handoff は実行済みスレッドを別プロバイダの子スレッドへ引き継ぐ。
func (c *commandLine) handoff(args []string) error {
	opts, err := parse(args, "provider model effort turns", "fast no-fast no-memo new cancel json")
	if err != nil {
		return err
	}
	if opts.help {
		_, err := io.WriteString(c.out, "使い方: shiori handoff <親ID> --provider codex|pi|agy|claude|cursor --model <M> [--effort low|medium|high|xhigh|max] [--fast|--no-fast] [--no-memo] [--turns N] [--new] [--cancel] [--json] \"次の指示\"\n")
		return err
	}
	if len(opts.args) > 2 {
		return errors.New("引数は親スレッド ID と次の指示だけです")
	}
	if len(opts.args) == 0 {
		return errors.New("親スレッド ID を指定してください")
	}
	id := opts.args[0]
	if !domain.ValidThreadRef(id) {
		return errors.New("親スレッド ID が不正です")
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
			return errors.New("--turns は 1〜50 の数値で指定してください")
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
			return errors.New("破棄できる進行中のハンドオフはありません")
		}
		if err := c.store.Update(func(tx *state.Tx) error {
			return tx.HandoffCancel(id, app.MemoPrompt(active.Provider), time.Now())
		}); err != nil {
			return err
		}
		_, err := fmt.Fprintln(c.stderr, "ハンドオフを破棄しました")
		return err
	}
	plan, err := app.BeginHandoff(c.store, id, params)
	if err != nil {
		return err
	}
	if plan.Kind == state.HandoffPlanAlready {
		if !opts.flag("json") {
			_, err := fmt.Fprintf(c.stderr, "既にハンドオフ済みです: %s（やり直すには --new）\n", plan.ChildID)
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
		memo, err := app.ExecuteStartedCLI(c.ctx, c.store, started, nil, c.warn)
		if err != nil {
			stop()
			return err
		}
		stop()
		c.resumeSubagentQueues(memo)
	}
	result, err := app.CompleteHandoff(c.ctx, c.store, id, params, plan, memoTurnID)
	if err != nil {
		return err
	}
	if result.MemoFailed {
		fmt.Fprintf(c.stderr, "[shiori] 引き継ぎメモの作成に失敗したため、メモなしでパッケージを作成します: %s\n", result.MemoReason)
	}
	var generation uint64
	if err := c.read(func(tx *state.Tx) error {
		var err error
		generation, err = tx.DraftGeneration(result.Child.ID)
		return err
	}); err != nil || generation == 0 {
		return errors.New("子スレッドの下書き世代を取得できません")
	}
	stop := c.heartbeat(result.Child.ID)
	thread, err := app.ExecuteCLI(c.ctx, c.store, result.Child.ID, generation, c.warn)
	stop()
	if err != nil {
		return err
	}
	c.resumeSubagentQueues(thread)
	app.Complete(c.store, thread, "", c.warn)
	return c.runResult(thread, opts.flag("json"))
}

func (c *commandLine) open() error {
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	c.store, err = state.Open(root)
	if err != nil {
		return err
	}
	if c.store.FreshlyCreated() {
		fmt.Fprintf(c.stderr, "[shiori] 新しい状態ディレクトリを作成しました: %s\n", c.store.Root())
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
		sweepErr := errors.Join(tx.AutoArchive(time.Now()), tx.Sweep(time.Now(), state.ArchiveDays()))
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
		_, err := io.WriteString(c.out, "使い方: shiori migrate --from <バックアップ> --to <新ルート> [--json]\n")
		return err
	}
	if len(opts.args) != 0 {
		return errors.New("余分な引数があります")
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
	_, err = fmt.Fprintf(c.out, "移行完了: スレッド %d、ターン %d、プロジェクト %d、完了ログ %d、停止 %d\n",
		report.Threads, report.Turns, report.Projects, report.Completions, report.Stopped)
	return err
}

func (c *commandLine) draft(args []string, run bool) error {
	values := "project provider model effort cwd thread additional-dir"
	flags := "fast no-fast"
	if run {
		values += " on-done notify-webhook"
		flags += " json background notify"
	}
	opts, err := parse(args, values, flags)
	if err != nil {
		return err
	}
	if opts.help {
		_, err := io.WriteString(c.out, help)
		return err
	}
	if len(opts.args) > 1 {
		return errors.New("プロンプトは 1 つだけ指定してください")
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
		ID: opts.get("thread"), Cwd: opts.get("cwd"), AdditionalDirs: opts.values["additional-dir"],
		Draft: domain.Draft{Provider: opts.get("provider"), Prompt: prompt},
		Fast:  opts.fast,
	}
	if opts.has("thread") && !domain.ValidThreadRef(input.ID) {
		return errors.New("--thread の ID が不正です")
	}
	if opts.has("provider") && !domain.ValidProvider(input.Draft.Provider) {
		return errors.New("--provider は codex|pi|agy|claude|cursor のいずれかを指定してください")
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
	err = c.store.Update(func(tx *state.Tx) error {
		if input.ID != "" {
			resolved, err := tx.ResolveThreadID(input.ID)
			if err != nil {
				return err
			}
			input.ID = resolved
		}
		if input.ID != "" && input.Draft.Provider == "" {
			t, err := tx.Get(input.ID, nil)
			if err != nil {
				return err
			}
			input.Draft.Provider = t.Provider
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
			return errors.New("--provider codex|pi|agy|claude|cursor を指定するか --thread を指定してください")
		}
		var saveErr error
		thread, generation, saveErr = tx.SaveDraft(input, time.Now())
		return saveErr
	})
	if err != nil {
		return err
	}
	socketapi.Notify(c.store.Root())
	if !run {
		_, err := fmt.Fprintf(c.out, "shiori://thread/%s\n", thread.ID)
		return err
	}
	if opts.flag("background") {
		job := workerJob{ID: thread.ID, Generation: generation, Hook: opts.get("on-done"), Webhook: opts.get("notify-webhook"), Notify: opts.flag("notify")}
		if err := spawnWorker(job); err != nil {
			return err
		}
		if opts.flag("json") {
			return c.json(map[string]string{"threadId": thread.ID, "status": "running", "provider": thread.Provider})
		}
		_, err = fmt.Fprintf(c.out, "thread: %s\n", thread.ID)
		return err
	}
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
	c.resumeSubagentQueues(thread)
	app.Complete(c.store, thread, opts.get("on-done"), c.warn)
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
				fmt.Fprintf(c.stderr, "[shiori] running thread=%s elapsed=%ds\n", id, int(time.Since(start).Seconds()))
			}
		}
	}()
	return func() { ticker.Stop(); close(done); <-stopped }
}

func (c *commandLine) runResult(thread domain.Thread, asJSON bool) error {
	if len(thread.Turns) == 0 {
		return errors.New("スレッドはまだ実行されていません")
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
	fmt.Fprintf(c.stderr, "thread: %s\n", thread.ID)
	if turn.Status == "completed" {
		return c.writeBody(turnText(turn))
	}
	return formatTurnError(turn)
}

func formatTurnError(turn domain.Turn) error {
	if turn.Status == "needs_permission" {
		return errors.New("要承認: 許可が得られなかったため実行は完了していません")
	}
	kind, message, resetAt := resolveTurnError(turn)
	if turn.Status == "error" {
		if message != "" {
			if resetAt != "" {
				return fmt.Errorf("[%s] %s (resetAt: %s)", kind, message, resetAt)
			}
			return fmt.Errorf("[%s] %s", kind, message)
		}
		return fmt.Errorf("スレッドは error (%s) で終了しました", kind)
	}
	if message != "" {
		return errors.New(message)
	}
	if kind != "" {
		return fmt.Errorf("スレッドは %s (%s) で終了しました", turn.Status, kind)
	}
	return fmt.Errorf("スレッドは %s で終了しました", turn.Status)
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
