# Shiori's Go Migration Design

> **Design record, not the user guide.** Current behavior is the [README](../README.md), the [CLI reference](cli.md), and the code. This document is behind the tree in at least these ways:
>
> - There is no Linux GTK app and no `cmd/shiori-gtk` target. See [linux/README.md](../linux/README.md).
> - `shiori run` can launch Antigravity over ACP from the terminal (`ExecuteACPCLI`). It does not only save a draft.
> - Providers include Claude Code and Grok Build, not only Codex, Pi, and Antigravity. See [configuration](configuration.md#providers).
> - A new draft defaults to permission mode `inherit`, not `read_only`.
> - `shiori draft` prints `shiori://thread/<id>` for every provider. A foreground `shiori run` prints the reply, not that URL.

## 1. Migration Scope

This design records the migration of the TypeScript CLI, provider execution manager, and state store to the Go `shiori` binary. The CLI can create drafts, browse threads, and run codex or pi without starting a server. The SwiftUI app on macOS and the Go and GTK4 app on Linux communicate with the Go core over Unix sockets. On both platforms, the migration removes the browser UI, its HTTP listener, launch secrets, cookies, CSRF protections, Origin and Host validation, and SSE. Shiori bundles UI assets locally and uses no telemetry, analytics, or external CDN. Configured completion webhooks and network traffic from provider CLIs continue to work.

**Only a person selecting Send in the native UI can launch an agy ACP process or start or resume its session.** The CLI commands `draft`, `run`, and `run -b` save agy drafts. The internal worker also rejects agy. Sync, recovery, reconnection, and opening a link cannot start or resume a session. Shiori never adds `--dangerously-bypass-approvals-and-sandbox` to codex arguments. Each provider CLI manages its own authentication files.

An internal worker is the process that detaches from the parent CLI under `run --background` (`run -b`) and handles the run and its completion.

The migration excludes choosing or deploying a sync tool, delegating runs to another host, transferring thread ownership, syncing provider session files, and redesigning the SwiftUI app. The TypeScript CLI, server, and tests are the baseline for existing behavior. [CLI](../src/cli.ts) · [Server](../src/server.ts) · [Tests](../test/)

## 2. Core and Compatibility Settings

| Package | Responsibility |
| --- | --- |
| `cmd/shiori`, `internal/cli` | Arguments, input and output, exit codes, foreground execution, and internal worker startup |
| `internal/domain`, `internal/state` | Types and validation for threads, turns, drafts, events, and projects, plus storage, reads, and migration |
| `internal/app`, `internal/socketapi` | State operations shared by the CLI and UI, separate paths for CLI runs and UI sends, and socket request handling |
| `internal/runner`, `internal/provider` | Process startup, stopping, and reaping, argv and stdin, codex and pi JSONL, and agy ACP |
| `internal/webhook` | Local settings, secret lookup, and completion notifications |

For display, combine history with local state and include the owning machine and read-only status. Preserve the CLI JSON contract, including camelCase, timestamps, when to use `null` or omit a field, arrays, and status names. Retain existing event types, `availableCommands`, legacy raw events, and tool input and output. Keep the provider fixed when continuing a thread. A new UI draft inherits the project's `defaultPermissionMode` and uses `read_only` when the project has no setting. The UI handles permission mode changes. Trim whitespace from working paths, expand `~` and `~/`, and check that the directory exists before launch.

Validate model and session IDs again before constructing argv and reject values beginning with `-`. Keep the existing UUID constraint for pi session IDs. Pass external commands as argv. Continue to evaluate an explicit CLI `--on-done` hook in the shell.

| Purpose | Environment override | Default |
| --- | --- | --- |
| codex | `SHIORI_CODEX_BIN` | `codex` on PATH |
| pi | `SHIORI_PI_BIN` | `pi` on PATH |
| agy | `SHIORI_AGY_BIN` | Executable `/opt/homebrew/bin/agy`, then `agy` on PATH |
| Quota | `SHIORI_QUOTA_BIN` | Run the Go core's bundled `ai-quota.rb` with `ruby` |

## 3. State and Sync

### Layout and Ownership

Resolve the state root in order from `SHIORI_STATE_DIR`, an absolute `XDG_STATE_HOME/shiori`, and `~/.local/state/shiori`. The new layout is identified by `layout.json`. Generate a machine UUID on first use, independent of the hostname.

```text
shiori/
  layout.json
  local/
    machine.json
    projects.json                 # repoKey, working paths, and defaults
    config.json                   # Webhook settings
    allowed-commands.json         # Retained for legacy data
    threads/<id>.json             # Drafts, local settings, and session IDs
    runs/<id>.json                # turnId, run owner, and cwd for completion logs
    children/<instanceId>.json    # Run owner and child identities, including idle ACP processes
    locks/{state,serve}.lock
    run/shiori.sock               # Read-only socket for regular serve mode
  events/completions.jsonl
  history/
    <machineId>/00000000000000000001.json
    <machineId>/00000000000000000002.json
```

Sync only `history/`. Each machine appends solely to the directory for its own ID. Threads owned by other machines are read-only. Both the UI and CLI validate ownership before sending, adding a draft, answering a permission request, stopping, archiving, or deleting. To continue work on another machine, create a new thread. Keep `local/machine.json` local to each machine. After restoring a backup with the same machine ID, verify that there is one writer. Run the first migration once on the machine that owns the authoritative legacy history. Other machines set up their own machine IDs and local settings, then receive the converted history through sync.

Use `owner/repo` as the `repoKey` for GitHub (`github.com`) and `host/owner/repo` for other hosts. When registering a project, normalize HTTPS and SSH forms of the Git origin, lowercase the host, and strip a trailing `.git`. Discard credentials and the full URL. Keep the display name and existing project UUID locally and continue to accept `--project NAME|ID`. Configure the mapping explicitly on each machine if there are multiple candidates or no origin. Work outside Git remains supported, and users can view history with no key or no local registration. A synced thread without a local project registration has an empty `cwd` and a `null` `project`. Resolve the launch `cwd` and `additionalDirs` from local registrations and inputs.

Keep absolute paths out of structured history fields. Prompts and tool output can still contain working paths or sensitive information, so users must explicitly choose where sync runs and what destinations receive copies. Validate the schema of received data and use it only for display. Keep local settings, drafts, session IDs, webhook settings and secrets, run metadata, locks, and completion JSONL outside the sync scope.

### History Persistence and Recovery

- History consists of immutable UTF-8 JSON files with `version`, `machineId`, `seq`, `threadId`, `at`, and `changes`. Keep draft-only threads local. Record the thread and its input in history when the first turn starts. Append updates such as title changes, archives, restores, and deletions. An agy `session_info_update` can replace only an empty title or the default untitled-draft title. Trim the supplied title and record up to 80 characters in history.
- Buffer run output in memory, then commit a batch when presenting a permission request, before applying an answer, and when the turn ends. For long turns, commit every 15 seconds while there are pending updates. Merge tool output and permission event updates by event ID for display. The last batch includes the completion record. For UI runs, the core can display its in-memory output while the batch is pending. For CLI runs in another process, the UI displays output through the last committed batch. A crash can lose uncommitted output after that batch. Incremental appends preserve intermediate permission requests and progress in long runs without rewriting the entire turn each time.
- Serialize writes from the CLI, workers, and core with `flock` on `local/locks/state.lock`. Under the same lock, reread state, ownership, and draft generation, then choose the sequence number after the last committed batch. Write a temporary file named `.shiori-tmp-<random>` in the same directory. Hold the lock through the file `fsync`, a rename that cannot overwrite an existing path, and the parent directory sync. Allocate sequence numbers at commit time. Wait for providers, send socket responses, and dispatch webhooks outside the lock. Preserve the lock file's inode.
- Readers apply sequence numbers per machine and rebuild state from committed files at startup. Stop at the first gap, corrupt file, unsupported version, sequence conflict, or invalid transition, and show the valid range and the affected machine and sequence. Report gaps and wait for the missing original file or a valid restored copy before continuing. If the local machine's history is affected, stop writing, pause sync, and restore from a valid copy. Preserve corrupt settings and drafts for recovery. Keep the existing list order of descending `updatedAt` with ID as the tiebreaker. Clock skew can affect display order. Replay and conflict detection use sequence and state, independent of timestamps.
- Prepare the local run record before committing the turn start. Store the draft generation in the start record to prevent duplicate sends. Discard preparations that have no start record. For unfinished turns whose runner has disappeared, record `stopped` and cancel outstanding permissions after confirming that the child has been reaped. If cleanup cannot be confirmed, report the issue and block another send for that run. If a write fails during a run, stop it and save `error` when possible. Recovery leaves providers stopped.
- Preserve the paths and line formats for `events/completions.jsonl` and `SHIORI_EVENT_FILE`. Only the machine that ran the turn appends its completion, enriching the history completion record with the run's cwd and using the same state lock. Recovery fills in missing entries by `(threadId, turnId)` and retains the run record until the append completes. Set aside any partial trailing line and preserve complete lines. Sync and recovery backfill never re-run webhooks or hooks.

### Sync Exclusions

Give the sync tool only committed `history/<machineId>/<20-digit-number>.json` files. Configure exclusions on each machine. With Syncthing, use `history/` as the sync root and place the following `.stignore` at that root on every machine. Exclude in-progress and conflict files before the include rule. [Syncthing ignore patterns](https://docs.syncthing.net/users/ignoring.html)

```text
.shiori-tmp-*
*.sync-conflict-*
!/*/[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9].json
**
```

Before syncing for the first time, use two temporary folders to verify that committed files transfer, and that temporary, conflict, and arbitrary non-history files stay local in both directions. At startup, report nonnumeric names and unexpected files in machine directories, and read only valid history files. Exclude the sync tool's own root metadata from diagnostics. Treat a local conflict file as a conflict at the corresponding sequence number.

### Archive Retention and Deletion

Manual deletion and archive expiration append a deletion marker and hide the thread from regular lists, details, and links. Handle draft-only threads locally. Keep the core's retention sweep at startup and hourly during operation, the 30-day default, and the `SHIORI_ARCHIVE_RETENTION_DAYS` override. A sweep can only append markers for archived threads owned by the local machine that have no active run. Mark expired threads from other machines in the UI and retain them even if the owner goes offline permanently. Hide them after receiving the owning machine's marker through sync.

For physical deletion, stop all writers and sync processes, then work offline. Rebuild the history with new sequence numbers in a separate sync folder, omitting every record for the affected thread. Verify that the remaining threads can be reconstructed, then switch all machines to the new folder. Unregister the old folder to prevent it from being synced again. Remove affected data separately from the old history, local drafts, completion logs, provider history, sync version history, and backups under your control. Ask the owners of any other copies to delete them. Routine retention sweeps perform logical deletion only.

## 4. Unix Sockets and Send Authorization

| Startup path | Connection and permitted operations |
| --- | --- |
| Native UI | The UI creates an unnamed `AF_UNIX/SOCK_STREAM` socketpair and passes only one end to the core as its stdin file descriptor. Both sides use their end bidirectionally. UI mutations use this connection exclusively. UI mode exposes no listener path. |
| Regular `shiori serve` | Opens a named socket with mode `0600` in a user-owned `0700` directory. It serves thread lists, thread details, and project lists only. It rejects direct send requests even from the same UID. |
| CLI and internal workers | Access the local store directly. They provide no command to send UI operations or arbitrary methods and cannot connect to the UI. The CLI execution path rechecks and rejects agy immediately before launch. |

Codex Computer Use approval is an exception. `shiori answer` can answer on a `0600` socket dedicated to the running thread. The core checks the UID, thread, turn, pending request ID, and selected option. A process with the same UID can answer on this socket, so the design assumes that the user's processes are trusted. The regular `serve` socket stays read-only.

At connection time, the core and UI use the kernel's peer credentials (`LOCAL_PEERCRED` on macOS and `SO_PEERCRED` on Linux) to check that the peer UID matches their own. A socketpair's credentials come from the UID at creation. The UI closes its copy of the unused end immediately after launch and keeps providers and other children from inheriting the connection FD. The core detects a UI disconnect through EOF and starts shutdown. The threat model excludes malicious programs with the same UID that imitate or automate the UI. UI authentication by parent PID, start time, or code signature and distribution signing are outside the requirements. [XNU peer credential implementation](https://github.com/apple-oss-distributions/xnu/blob/main/bsd/kern/uipc_usrreq.c) · [Linux unix(7)](https://man7.org/linux/man-pages/man7/unix.7.html)

Both modes hold the same state root's `serve.lock`. For the named socket in regular `serve` mode, check the parent directory's owner and mode and any existing path's type and owner. Reject symlinks. Remove a stale socket only while holding the lock and after confirming that the socket is unreachable. If the path exceeds the socket path limit, tell the user how to specify a shorter state root. Stop regular `serve` before starting the UI if it is running.

Bind `threads.send` exclusively to the explicit Send action in each UI. Draft saves, selection changes, link opens, sync, and permission answers never call it. The core uses separate method allowlists for the inherited FD and the read-only listener. Request-body flags cannot change permissions. Sending requires a saved draft generation. Verify ownership, active-run status, and generation under the state lock, and consume the generation once. Return `conflict` for mismatches or duplicates. After a failure or disconnect, reload state and leave send and permission answer retries to the user. The UI's Send action enforces that a person initiated the operation.

### Messages and UI Updates

Frames contain a 4-byte big-endian length followed by UTF-8 JSON. Requests use `{v,id,method,params}`. Responses use `{v,id,result}` or `{v,id,error:{code,message}}`. Validate `v` on each request. The first read request after startup checks the connection and version, so there is no separate `hello`. Match responses by request ID so sends and permission answers can proceed while model and quota requests are pending. Serialize writes and set read and write deadlines. Close the connection on an invalid length or mid-frame EOF. Limit requests to 1 MiB and responses to 64 MiB. Return a small `response_too_large` error for oversized details. The UI keeps the list loaded and shows why the detail could not be fetched and how to use `shiori show <ID> --json`. Preserve saved history. Mutation responses include the ID, result, and only required fields such as draft generation.

Regular `serve` clients use the same 1 MiB request limit, 64 MiB response limit, and `response_too_large` error. Polling clients keep at most one request of each kind in flight and fetch details for active runs roughly once a second.

- Thread methods are `threads.list/get/createDraft/saveDraft/send/stop/setPermissionMode/answerPermission/archive/unarchive/delete`. Project methods are `projects.list/add/update/remove`. The first version polls the list and selected thread details. It polls active runs and permission requests roughly once a second. Keep at most one identical read in flight and discard stale responses that would overwrite a newer selection or an edit in progress. The next poll reflects drafts saved by the CLI and history received through sync.
- `models.list` retains the existing cache and explicit `refresh` option. Cap `agy models` and `pi --list-models` discovery at 15 seconds and 1 MiB of output each. `agy models` only queries the available models. `quota.get` limits `ai-quota --json` to 20 seconds and 1 MiB of output. On failure, return `unavailable`, the equivalent of the previous HTTP 503.

## 5. Process Management

### Startup, Stop, and Cleanup

1. Before accepting a send or CLI run, check ownership, input generation, and valid working paths. Reject active, archived, or deleted threads and empty prompts. Commit the start record before launching a provider or sending to an existing ACP process. The background parent receives confirmation through a dedicated pipe and exits. The worker continues after the terminal disconnects. `wait --timeout` stops only the wait.
2. To start a provider, launch the Go binary as an internal child and have it wait on a start-permission pipe. The parent sets `SysProcAttr{Setpgid: true, Pgid: 0}`, so Go calls `setpgid(0, 0)` in the child after fork and before the first exec. This avoids a race with setting the group from the parent after launch. The parent verifies and saves the child's PID, PGID, start identity, and UID alongside the runner's identity in local state. It grants permission once exit monitoring is ready. After receiving permission, the child uses exec to replace itself with the target binary while retaining the same PID and PGID. EOF before permission or a persistence failure causes the child to exit before starting the provider. The pipe keeps the provider from starting during the gap between spawning the child and persisting its PID, when a placeholder alone cannot identify the child. [Go child startup on macOS](https://go.dev/src/syscall/exec_libc.go) · [Linux](https://go.dev/src/syscall/exec_linux.go)
3. Read stdout and stderr concurrently. Keep unknown JSONL or ACP output as raw events. As before, retain the last 16,384 characters of provider stderr and include up to the last 2,000 formatted characters in errors such as abnormal exits.
4. To stop codex or pi, send `SIGINT` to the group, `SIGTERM` at 2 seconds, and `SIGKILL` at 3 seconds. For agy, cancel outstanding permission requests and send `session/cancel`, followed by `SIGTERM` at 3 seconds and `SIGKILL` at 5 seconds if termination is still needed. All timings are measured from the start of the stop operation. Handle stop requests, timers, and finalization in one path so repeated Ctrl-C or stop requests persist the result and reap processes once. Use kqueue `EVFILT_PROC/NOTE_EXIT` on Darwin and `waitid(WNOWAIT)` on Linux to detect a leader's exit before reaping it. If grandchildren hold a pipe open, apply a finite read deadline and clean up the process group. Reap the leader with `Wait` after handling the group.
5. On SIGINT, SIGTERM, or UI socket EOF, the core stops accepting sends and cleans up the runs and idle ACP processes it started. Regular `serve` removes its own socket on exit. Independent CLI and worker processes manage their own runs. After an abrupt shutdown, recovery at the next launch or CLI operation only cleans up records whose runner is gone or has been replaced and whose child UID, start identity, and PGID still match. If the group leader is gone and its identity cannot be verified, report the issue without signaling. Recheck identity before sending signals to numeric PIDs or PGIDs. Cleanup guarantees exclude grandchildren that move into their own group.

### ACP and Permissions

Reuse ACP processes for a thread when the permission mode and additional directories match. Keep the limit of four resident processes and a five-minute idle timeout. If startup reaches the limit, clean up the oldest idle ACP process. If every slot is active, return `capacity`, the equivalent of the previous HTTP 429. Leave retries to the caller. Retain child identities while idle. If restarting is necessary, try `session/load` only on the next explicit UI send. If the method is unsupported or the session is unknown, create a new session as part of that same action. Treat communication errors as failures. Use `acp --disable-telemetry`. Limit `read_only` to reads within the scope permitted by existing checks. In `ask` mode, a person answers each request ID. Retain the UI warning and agy-only `--sandbox --dangerously-skip-permissions` flags for `allow_all`. Legacy allowlists and synced records never grant automatic approval.

### Process Identity

- On Darwin, use the process start time in seconds and microseconds, PID, UID, and PGID from `golang.org/x/sys/unix.SysctlKinfoProcSlice("kern.proc.pid", pid)`. The slice wrapper distinguishes an empty result from a denied lookup and avoids cgo. The single-result wrapper converts an empty result to EIO. Darwin process identity omits a boot identifier. [Go sysctl wrapper](https://github.com/golang/sys/blob/master/unix/syscall_darwin.go)
- On Linux, combine the start tick from field 22 of `/proc/<pid>/stat` and `/proc/sys/kernel/random/boot_id` with the PID, UID, and PGID. The command name can contain spaces and parentheses, so count fields from after the last closing parenthesis. On either OS, send a signal only if the lookup confirms the identity. [Linux kernel proc implementation](https://github.com/torvalds/linux/blob/master/fs/proc/array.c)

## 6. CLI, Webhooks, and Cutover

### Retained Behavior and Changes

- Keep `projects [--json]` with `add/update/remove`, `draft`, `run`, `wait`, `list`, `show`, `serve`, and the `agent-desk` deprecation notice. Preserve the CLI forms `--key=value`, `--`, stdin via `-` or an omitted argument, `--additional-dir`, `--clear-*`, `--fast/--no-fast`, and `-b`.
- Verify codex and pi success output and the `thread: <ID>` line, the full thread on JSON success, the background response `{threadId,status,provider}`, `updatedAt/lastTurnStatus/project` in `list --json`, `show --last/--all/--json`, TSV output, and empty stdout plus exit code 1 on errors. `SHIORI_HEARTBEAT_MS` controls the `run` and `wait` heartbeat on stderr. The default is 15 seconds and `0` disables it. Preserve the `--on-done` environment variables. Replace the optional `runnerStartedAt` with the OS-specific process start identity and have clients treat it as an opaque string.
- On both OSes, `draft` and agy `run` (including `--json`) print a single `shiori://thread/<id>` line on stdout. Opening the link selects the thread. To open an old HTTP link, take the ID from its trailing `#/thread/<id>` and use it in the new URL or pass it to `shiori show <ID>`. At cutover, update URL parsing, generation, and help in integrations such as bots.
- Replace the `serve` startup `open:` URL with a readiness message containing the socket path. Remove `--port`, `--launch-secret-stdin`, and `SHIORI_PORT`. When an old argument is used, provide migration guidance. Keep `--exit-on-stdin-close` in regular `serve` mode. On Linux, stop and disable the legacy systemd user service before starting the UI, then switch to launching the GtkApplication from the desktop.
- Resolve webhook URLs in order from `--notify-webhook`, the configured `repoKey` entry, the legacy cwd entry, and the global setting. Move settings to `local/config.json`. Prefer `SHIORI_WEBHOOK_SECRET`. On macOS, fall back to the existing Keychain service, which defaults to `shiori-webhook` and can be configured. Keep the secret out of provider processes, model discovery, quota commands, and hooks.
- After committing a completion, send a JSON POST with Bearer authentication. Allow up to two attempts of two seconds each and reject redirects. The payload fields are `threadId/turnId/status/threadStatus/exitCode/provider/model/project/cwd/host/finishedAt`. Keep prompts, responses, and secrets out of the payload, and keep the secret and URL out of logs. A notification failure leaves the turn result and CLI exit code unchanged. [TypeScript webhook implementation](../src/webhook.ts)

### Implementation Order and Acceptance Criteria

| Phase | Verification |
| --- | --- |
| 1. Compatibility baseline | Run the TypeScript CLI as a subprocess to compare its input, output, exit codes, and state transitions with Go. Carry the legacy UI's success, rejection, and state transition cases over to the socket interface. Reuse the fake CLIs, fake ACP, and webhook receiver. |
| 2. State and sync | Use a temporary root to test migration and recovery with the legacy `agent-desk` layout, active and permission-pending runs, archives, legacy events, and malformed JSON. Verify concurrent writes, gap diagnostics and recovery when the original file arrives, rejection of mutations from other machines, retention sweeps for local threads only, deleted threads staying hidden, and sync ignores. Add more text chunks to a long fake turn and verify that the number of sequence files grows only with commit boundaries. Record history load time and file count. |
| 3. Execution and notifications | Start by changing codex and pi shutdown to staged signals, with SIGINT up front, SIGTERM at 2 seconds, and SIGKILL at 3 seconds. Launch fake codex, pi, agy, and quota commands through environment overrides. Verify startup and continuation, permission requests and answers, mode changes, capacity, stderr, CLI background runs, waiting and hooks, and webhook payloads and failures. On both OSes, kill the parent before and after granting start permission. Verify that the provider cannot launch before permission and that recovery can clean it up from the stored identity after permission. Cover PID reuse, unknown identities, stopping grandchildren, persistence failures, and duplicate stops. |
| 4. Both UIs | In SwiftUI and GTK4 with temporary state, display a CLI draft, start and resume a fake agy session exactly once each through explicit Send actions, answer a permission request, and reject duplicate sends. Verify that the start and resume counters do not increase through CLI commands, internal workers, direct send requests to the regular socket, links, polling, inbound sync, or restarts. Check rejection of connections from another UID, cleanup when the UI disconnects, diagnostics when long history hits the response limit, and absence of an HTTP listener. |
| 5. Cutover | Rehearse conversion, reconciliation, and rollback with synthetic data. Switch real data only after the source machine passes the checks below. Update distribution and launch settings for the CLI and native UIs, along with the README, usage guides, and integrations. Explain that both OSes are moving away from the browser UI, regular `serve` becomes read-only, and deletion is logical. |

### Migrating Legacy State

1. On the source machine, shut down the TypeScript app, service, and workers cleanly, and stop any scheduled writers and sync tools. Clean up remaining processes from the TypeScript side. Copy the entire state root into a private directory on the same machine and compare counts, modes, and hashes. Keep the old binary and launch settings as well. If the old default directory is `agent-desk`, use it as the source.
2. Convert into an empty sibling directory with `shiori migrate --from <backup> --to <new-root>`. Preserve IDs, every history event, archive timestamps, drafts, projects, local session IDs for resuming, and completion logs. Omit PIDs, locks, and old server metadata. Mark remaining active or permission-pending runs as `stopped` and cancel their outstanding permissions. Report corrupt entries, missing entries, and paths that cannot be mapped. Finalize `layout.json` after reconciliation and keep the original backup.
3. Point the CLI and UI at the same new root with `SHIORI_STATE_DIR` and run the checks below. If moving to the default path, move the old root aside and rename the new one on the same filesystem. Go prints migration guidance when it sees the TypeScript layout. Enable the first sync after the checks pass.
4. If the checks fail, stop Go and sync, move the new state root aside, and restore the previous root, executable, and launch settings. Complete the cutover decision before submitting any new provider runs. Keep state generated by Go in the directory moved aside. Before reusing a Go machine ID, reconcile the sequence numbers in sync with the restored copy.

The cutover is ready when all of the following checks pass.

- The old and new lists match for thread IDs, counts, and archive status. Thread details match for turns, permissions, and tool output. Previously reported unexpected omissions or corruption have been resolved.
- On the source machine, the native UI opens a test draft saved by the CLI, and the CLI can read back the edits. Phase 4 covers both operating systems. Delete the test draft after verification.
- The completion JSONL retains all complete existing lines and accepts exactly one new synthetic completion line. Converting or opening legacy history triggers neither hooks nor webhooks.

## 7. Native UIs

### macOS

`ServerProcess` uses `Process` to launch the Go binary bundled in Resources and passes one end of the socketpair. Preserve the provider PATH, development and test override `SHIORI_SERVER_DIR`, stderr capture, startup timeout, and retry screen. Keep the public `APIClient` interface and Codable types where possible. Internally, use Darwin socket FDs and `DispatchIO` from an actor. Connect and handle I/O off the main thread. On app exit, close the FD and wait for the core to finish cleanup. Remove Swift's own child-process discovery, the bundled Node runtime, and `SHIORI_NODE`. Register the URL scheme in Info.plist and validate and select IDs in `onOpenURL`.

### Linux

The target is rolling Arch Linux with Omarchy. The minimum GTK4 version is 4.14 because gotk4's branch 4 supports it and Arch's GTK4 package was 4.24.2 when this design was written. [Arch GTK4 package](https://archlinux.org/packages/extra/x86_64/gtk4/) · [gotk4 version support](https://github.com/diamondburned/gotk4#versions)

Build `shiori-gtk` as a separate Go binary and limit GTK4 and cgo to the UI build. The `shiori` core runs on machines without GTK4. Use `gotk4` for its GTK4 Go bindings and examples covering lists, text editing, and dialogs without custom cgo wrappers. Although `puregotk` avoids cgo, its maintainers describe it as experimental. `gotk3` targets GTK3. Verify lists, text buffers, permission dialogs, and shutdown against the target distribution's GTK4 before pinning the dependency. [gotk4](https://github.com/diamondburned/gotk4) · [GTK4 examples](https://github.com/diamondburned/gotk4-examples) · [puregotk](https://github.com/jwijenbergh/puregotk) · [gotk3](https://github.com/gotk3/gotk3)

`shiori-gtk` starts the core and communicates through the Go socket client. Handle socket I/O outside the GTK main loop and dispatch UI updates back to it. A `.desktop` URL handler accepts `shiori://thread/<id>` and selects the target in the existing window or after the app launches.

Both UIs provide draft and thread lists, history, send and stop, permission answers, project settings, model selection, and quotas. For threads owned by another machine, show the owner and disable mutations.
