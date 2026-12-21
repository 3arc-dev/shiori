# CLI and automation

Build the Go CLI from the repository root with `mise exec -- go build -o shiori ./cmd/shiori` (or `go build -o shiori ./cmd/shiori` with Go on PATH). The examples use `shiori` on PATH. Substitute `./shiori` when running from the build directory. To run an agent, install and sign in to its [CLI](configuration.md#providers).

`shiori --help` lists every command and the options the binary accepts. This page explains behavior, defaults, and examples.

```sh
shiori projects add --name demo --cwd "$PWD"
shiori draft --project demo --provider codex "Summarize the project layout."
shiori list --project demo --json
```

The draft appears in the Mac app when it uses the same [state directory](privacy.md#local-state). To execute a new turn directly from the CLI:

```sh
shiori run --project demo --provider codex "Explain how to run the tests."
printf '%s\n' 'Summarize the build instructions.' | shiori run --project demo --provider codex -
```

## Commands

| Command | Purpose |
| --- | --- |
| `projects [--json]` | List registered projects as TSV or JSON. |
| `projects add`, `projects update NAME_OR_ID`, `projects remove NAME_OR_ID` | Manage projects. `add` and `update` accept `--name`, `--cwd`, `--repo-key`, and repeatable `--additional-dir` (alias `--add-dir`). `update` also accepts `--clear-add-dirs`. All three accept `--json`. |
| `draft [options] "prompt"` | Save an unsent draft without calling a provider. |
| `run [options] "prompt"` | Start or resume a turn. |
| `wait ID [--timeout SECONDS] [--json]` | Wait for an active turn and return the result. |
| [`watch`](#watch-local-session-events) | Wait for local approvals or turn outcomes and print one JSON object. |
| `list [--project NAME_OR_ID] [--cwd DIR] [--archived] [--since TIME] [--limit N] [--json]` | List sessions. Archived sessions require `--archived`. |
| `show ID [--since TIME] [--last\|--all\|--json [--with-tool-logs]]` | Show the last reply, all replies, or the session JSON. Passing a turn ID identifies its owning session. |
| `rename ID [--json] "title"` | Rename a session. The title can be up to 80 characters. |
| `answer ID REQUEST_ID OPTION_ID` | Answer a pending Shiori approval. |
| `handoff ID [options] "prompt"` | Continue in a new session with another provider. |
| `subsession spawn --parent ID [options] "prompt"` | Run a child under an active local parent. |
| `subsession wait ID... [--timeout SECONDS] [--json]` | Read child status or wait for the first turn. |
| `status [--json]`, `--version` | Inspect the state root, instance information, or binary version. |
| `doctor [--json]` | Inspect provider availability and history replication diagnostics. |
| `serve [--exit-on-stdin-close]` | Start a read-only local Unix-socket service. |
| `daemon [install\|uninstall\|start\|stop\|restart\|status]` | Manage the optional daemon using launchd on macOS or systemd --user on Linux. |
| `remote pair`, `remote devices`, `remote revoke DEVICE_ID` | Pair, list, or revoke [remote devices](iphone.md). |
| `remote targets [--json]`, `remote targets pair NAME`, `remote targets remove NAME` | Manage locally paired gateway targets. |
| `remote projects --target NAME [--json]` | List projects registered on a target. |
| `remote run --target NAME --project NAME_OR_ID [options] "prompt"` | Start a target-owned session. |
| `remote show --target NAME SESSION_ID`, `remote answer --target NAME SESSION_ID REQUEST_ID OPTION_ID` | Inspect a target session or answer an approval. |
| `migrate --from OLD_ROOT --to NEW_ROOT [--json]` | Migrate legacy TypeScript state from a backup. |

The `watch --session` option requires a full UUID. For other session arguments, use the full ID or a unique UUID prefix of at least two characters, optionally prefixed with `#:`. Quote copied references in the shell, for example `shiori show '#:7a'`. `list --json` includes `shortId`, project information, timestamps, last turn status, and subsession links.

## Watch local session events

Run `shiori watch` as the same user on the host running the app, daemon, or `shiori serve`. From another machine, use SSH to run the command there. Each call polls the local socket once and excludes imported history.

```sh
cursor=$(shiori watch --timeout 0 | jq -r .cursor)
shiori watch --since "$cursor" --timeout 50s --types permission,turn_failed
```

Omit `--since` to start at the current end of history. Pass the returned opaque `cursor` to the next call, even when `events` is empty. The cursor advances past filtered events. The timeout defaults to 50 seconds and accepts durations from `0` (snapshot) through `90s`. A timeout returns an empty array and exits successfully.

Combine `--project NAME_OR_ID` and `--session FULL_UUID` to narrow the results. The comma-separated `--types` option matches any listed type and defaults to all three. A new pending approval emits `permission`. Turn outcomes emit `turn_completed` or `turn_failed`. Cancellations emit nothing.

Events arrive in ascending `seq` order with `type`, `sessionId`, `project` (current name or null), and `timestamp`. Permission events also include `requestId` and `masked`. Use `shiori show ID --json` for details. Watch omits prompts, commands, paths, results, and raw events.

The host retains the latest 1,024 events across all filters. An expired cursor prints `{"error":"cursor_expired"}` on stdout and exits nonzero. First save a fresh cursor with `shiori watch --timeout 0`, then reconcile current sessions with `shiori list --json`. Resume from the saved cursor and tolerate overlap with the list.

## Remote targets

On the target, enable remote access and obtain a short-lived pairing URI with `shiori remote pair | cat`. Transfer the URI securely and supply it on standard input to `shiori remote targets pair NAME`; avoid placing it in shell history. The client pins the URI's CA before sending the code. Target records and device tokens remain under `local/`, outside history sync. Removing a local target does not revoke the device on the target: use `shiori remote revoke DEVICE_ID` there.

Choose a target and one of its registered projects with `shiori remote projects --target NAME`. Use `shiori remote run --target NAME --project PROJECT --provider codex "prompt"` to create and send a draft on that target. `--model`, `--effort`, and `--permission-mode` are optional; target-side project and permission checks still apply. The command prints the target and project before sending, and returns machine and session IDs. `remote show` returns the mobile session detail as JSON, including status, recent messages and approval information. For a lost send or approval reply, inspect the session before deciding what to do; the client does not retry either operation.

## Provider diagnostics

```sh
shiori doctor
shiori doctor --json
```

The report covers Codex, Grok Build, Pi, Antigravity, and Claude. It shows each executable path, its resolved path when available, its version, and any reason the executable or version could not be obtained. When the daemon is running, the report uses the daemon's environment and provider resolution settings, which can differ from the current shell's `PATH`. When the daemon is stopped, the report identifies its results as local and uses the CLI's environment instead. The Mac app's settings also show this information and offer a refresh button. The CLI also reports the local machine ID, replayed history sequences, gaps and damaged or unexpected files, with recovery guidance, and missing or ambiguous project mappings for remote sessions. History inspection is read-only. Duplicate identities without observable conflicts cannot be reliably detected.

## Run and draft options

- `--project NAME_OR_ID` uses the registered working directory and additional directories.
- `--provider codex|pi|agy|claude|grok|cursor` selects the provider. Both `grok` and `cursor` select Grok Build. JSON and saved sessions use `cursor`. A resumed session supplies the provider when the option is omitted.
- `--model MODEL` selects the model. Pi uses `provider/model`. Codex and Claude use their CLI default when no model is set. A resumed session retains its saved model selection.
- `--effort off|minimal|low|medium|high|xhigh|max|ultra|persistent` sets reasoning effort where supported. Use a level supported by the selected model. Grok Build passes the choice separately with `--reasoning-effort` (`off` maps to `none`). For agy, specify the full model ID including its effort suffix.
- `--fast` and `--no-fast` set Codex Fast mode.
- `--permission-mode MODE` selects the same mode as the Mac app. Omit it to keep the provider default for a new session or the saved mode for an existing session. `inherit` uses the provider's own settings. The other modes are:
  - Grok Build: `cursor_ask` (ask mode), `cursor_plan` (plan mode), `cursor_sandbox` (always-approve with sandbox enabled), `cursor_force` (always-approve).
  - Codex: `sandbox_read_only`, `sandbox_workspace_write`, `sandbox_danger_full_access`.
  - Pi: `tools_read_only`.
  - Claude: `claude_plan`, `claude_accept_edits`, `claude_auto`, `claude_dont_ask`, `claude_bypass`.
  - Antigravity: `agy_plan`, `agy_accept_edits`, `agy_auto`, `allow_all`, `agy_turbo`.
- `--cwd DIR` sets the working directory. Repeat `--additional-dir DIR` or `--add-dir DIR` to include additional directories.
- `--session ID` continues an existing session or saves a draft for it.

Omit the prompt or use `-` to read it from stdin. Codex, Pi, Claude, and Grok Build runs use their provider CLI. Antigravity uses ACP, including when launched from the terminal.

`run` also accepts:

- `--background` or `-b` starts a detached run and immediately returns its session ID. Use `wait` for the result.
- `--json` returns structured output. For a background run, read the session ID from the initial JSON and pass it to `wait`.
- `--notify` or `--notify-webhook URL` opts into [approval and completion webhooks](configuration.md#completion-webhooks).
- `--on-done COMMAND` runs a local shell hook on completion, failure, or cancellation. The hook receives `SHIORI_SESSION_ID`, `SHIORI_TURN_ID`, `SHIORI_STATUS`, `SHIORI_SESSION_STATUS`, `SHIORI_EXIT_CODE`, `SHIORI_PROVIDER`, `SHIORI_EVENT_FILE`, and `SHIORI_ERROR_KIND`.

## Output and approvals

Use `--json` where available in scripts. Read `sessionId` from background runs, remote runs, subsession results, and entries in `subagentTo`. The status report uses `sessions`, `ownSessions`, `otherSessions`, `archivedSessions`, and `activeSessions` for counts.

For incremental polling, use `shiori list --since 2h --limit 10 --json`. Sessions are ordered by most recent update. The positive integer limit applies after all filters. Both `list` and `show` accept an inclusive RFC3339 timestamp such as `2026-12-19T15:00:00+09:00` or a positive duration such as `30m` or `2h` before the current time. Neither command reads or changes GUI read counts.

- `list --since` compares session `updatedAt`.
- `show ID --since 30m --all` selects whole turns by `sentAt`. A turn sent before the cutoff is excluded even if it finished later. The default view shows the last matching reply. JSON also filters queued messages by `createdAt` and drafts by session `updatedAt`.
- `show ID --json` keeps text, errors, permissions (including request and option IDs), status and usage events. It omits tool input and output, raw events and thoughts by default. Prompts and attachments remain.
- Use `show ID --json --with-tool-logs` for all events. Scripts that previously read tool logs from `show ID --json` need this flag. Both forms support `--since`.

Successful foreground runs return exit code 0. Without `--json`, the last reply goes to stdout and the session ID to stderr. Failure, cancellation, or timeout returns a nonzero exit code. Use `--json` for structured state, including error information. During a wait, a heartbeat goes to stderr every 15 seconds by default. Set `SHIORI_HEARTBEAT_MS` to change the interval or to `0` to suppress it. Completion records are appended to `events/completions.jsonl` under the state directory.

A Grok Build run is recorded as a sandbox error when it reports a rejected tool, no other tool result, and no answer. A rejection alongside an answer or another tool result does not by itself determine the outcome.

For a pending Shiori approval, use `shiori show ID --json` or the current webhook to find the pending request and its option IDs. Pass the chosen option to `shiori answer ID REQUEST_ID OPTION_ID`. Request and option IDs are fresh for each request; automation must not use fixed values such as `accept` or `decline`. Unrecognized commands, including pipelines, conditional chains and wrappers, are masked: they cannot be approved, only denied, and they are cancelled when no denial option exists. See [permissions](configuration.md#permissions) for the optional Codex Computer Use environment setting.

An opted-in run sends at most one waiting webhook attempt per pending request and rechecks that it is unresolved before sending. For Codex runs, stopping cancels queued waiting notifications; a request already sent cannot be recalled. Delivery is not guaranteed, including after a failed attempt or a crash. Automatically approved requests do not send waiting notifications. Completion notifications are separate. A masked permission webhook includes `permission.masked: true` and only denial options.

## Handoff

Handoff creates a new session with another provider while preserving the original session. Specify the receiving provider and model. A step that asks the source agent for a handoff summary is enabled by default when supported. Use `--no-memo` to skip it. The receiving prompt includes recent turns, any summary, a reference to a local transcript, repository status where available, and the next instruction.

```sh
shiori handoff '#:a3' --provider claude --model opus --effort high \
  "Continue the review from the current state."
```

- `--turns N` selects 1–50 recent turns. The default is 5. The package is limited to 128 KiB.
- Omit `--effort` to let the receiving provider choose its default.
- Repeating a completed handoff reuses the existing result. Use `--new` to create another child or `--cancel` to clear an in-progress handoff before retrying.
- The receiving session starts immediately. Handoff records and transcript files stay under `local/handoffs/` on the initiating machine.

## Subsessions

Use an active local parent to launch a child and receive its result. A child inherits the parent's working directory. Permission modes are inherited or mapped according to the receiving provider.

```sh
shiori subsession spawn --parent '#:a3' --json "Find the cause of the failing test."
shiori subsession wait '#:b7' '#:c9' --timeout 20 --json
```

`spawn` also accepts `--provider`, `--model`, `--effort`, `--title`, and `--request-id`. Use the same request ID and options to retry an identical request during the same parent turn. The JSON response includes `sessionId`, `status`, and `shortId` when available.

`wait` accepts one to four IDs. The timeout is 0–30 seconds, with a default of 20. A timeout of 0 returns immediately. The `subsessions` JSON array reports each child's first turn, even after the parent finishes or the child receives another prompt.

To retry a failed child or give it follow-up work, send a new turn to the existing session. Omit `--provider` to reuse the child's provider.

```sh
shiori run --session '#:b7' --background "Check the work already on disk, then continue the test investigation."
```

The follow-up result is queued for the parent. For the current turn of the child, use `shiori wait '#:b7' --json`.

## Local MCP

The local `shiori` MCP server exposes `read_session`, `spawn_subsession`, `wait_subsessions`, and `create_draft` to supported providers. `read_session` can read another session by its full or short ID, including in plan or read-only modes. Draft creation is disabled in those modes. A subsession cannot launch another subsession. Pi needs a version with `registerMcpServer`, and Grok Build uses its regular MCP permission settings.
