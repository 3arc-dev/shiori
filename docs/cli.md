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

Use a full session ID or a unique short ID where a command accepts a session reference. With device sharing, include the owner prefix, for example `shiori show 'm#:a3'`. The CLI and MCP `read_session` resolve the ID only on the named machine in the local history. Unknown or conflicting prefixes and ambiguous short IDs fail. Unqualified references such as `'#:a3'` must be unique across machines.

## Commands

| Command | Purpose |
| --- | --- |
| `projects [--json]` | List registered projects as TSV or JSON. |
| `projects add`, `projects update NAME_OR_ID`, `projects remove NAME_OR_ID` | Manage projects. `add` and `update` accept `--name`, `--cwd`, `--repo-key`, and repeatable `--additional-dir` (alias `--add-dir`). `update` also accepts `--clear-add-dirs`. All three accept `--json`. |
| `draft [options] "prompt"` | Save an unsent draft without calling a provider. |
| `run [options] "prompt"` | Start or resume a turn. |
| `wait ID [--timeout SECONDS] [--return-on-permission] [--json]` | Wait for an active turn and return the result. |
| [`watch`](#watch-local-session-events) | Wait for local approvals or turn outcomes and print one JSON object. |
| `retention-preview` | Preview [physical history retention](history-retention.md) on this owner, including dates and blockers, without running cleanup. |
| `list [--project NAME_OR_ID] [--cwd DIR] [--archived] [--waiting] [--since TIME] [--limit N] [--json]` | List sessions. Use `--waiting` for local sessions awaiting approval. Archived sessions require `--archived`. |
| `archive --project NAME_OR_ID` | Archive local sessions matching the project, then unregister it. Use `projects remove` to keep sessions active. |
| `archive --cwd DIR` | Archive local sessions in that exact directory. Subdirectories and project registrations are unchanged. |
| `show ID [--since TIME] [--last\|--all\|--json [--with-tool-logs]]` | Show the last reply, all replies, or the session JSON. Use `show ID --waiting --json` for pending approvals only. Passing a turn ID identifies its owning session. |
| `rename ID [--json] "title"` | Rename a session. The title can be up to 80 characters. |
| [`stop-stale ID TURN_ID [--confirm-worker-gone]`](#stuck-approvals) | End a local approval wait after its worker exits. |
| `answer ID REQUEST_ID OPTION_ID` | Answer a pending Shiori approval. |
| `handoff ID [options] "prompt"` | Continue in a new session with another provider. |
| `subsession spawn --parent ID [options] "prompt"` | Run a child under an active local parent. |
| `subsession wait ID... [--timeout SECONDS] [--json]` | Read child status or wait for the first turn. |
| `status [--json]`, `--version` | Inspect the state root, instance information, or binary version. |
| [`settings list`, `settings get KEY`, `settings set KEY VALUE`](#inspect-and-edit-settings) | Read or edit preferences on this computer. |
| [`config approvals`, `config judge-key`, `config test-approval`](#configure-automatic-approval) | Inspect local rules, manage a review key and test a decision. |
| [`config export`, `config import`](#back-up-local-preferences) | Back up and restore selected local preferences. |
| `doctor [--json]` | Inspect provider availability and history replication diagnostics. |
| `serve [--exit-on-stdin-close]` | Start a read-only local Unix-socket service. |
| `daemon [install\|uninstall\|start\|stop\|restart\|status]` | Manage the optional daemon using launchd on macOS or systemd --user on Linux. |
| `remote sharing status`, `remote sharing enable NAME [PREFIX]`, `remote sharing rename NAME [PREFIX]`, `remote sharing disable`, `remote sharing cancel` | Manage the gateway, machine identity and unused codes. |
| `remote ntfy-endpoint` | Set the iPhone notification endpoint from stdin without printing it. |
| `remote enable-and-pair`, `remote pair` | Enable the gateway on a Tailscale address, or issue a new pairing code on an enabled daemon. |
| `remote pending`, `remote approve ID SCOPE [--all-projects]`, `remote deny ID` | Review the incoming request and decide locally. |
| `remote devices`, `remote scope ID SCOPE`, `remote revoke ID` | List devices and change or revoke access on the receiver. |
| `remote allowed-projects`, `remote allow-project PROJECT_ID on\|off` | List or change the target's project allowlist. |
| `remote targets [--json]`, `remote targets pair [NAME]`, `remote targets remove NAME` | Manage locally paired gateway targets. |
| `remote handoff NAME preview …`, `list`, `check`, `accept`, `send` | [Review and hand off a session](#continue-on-another-computer) using the local daemon. |
| `remote handoff-writes status`, `remote handoff-writes disable` | Inspect or turn off new incoming cross-computer handoffs on this daemon. |
| `remote handoff-writes enable --all-readers-updated` | Enable after updating **every** reader and verifying backups. A written link makes older readers incompatible. [Rollout](multi-machine.md#3-handoff-and-resume). |
| `remote sync [NAME [status\|on\|off\|now]]` | Inspect local sync status, opt in or out of automatic pulls, or pull once. |
| `remote projects --target NAME [--json]` | List projects registered on a target. |
| `remote run --target NAME --project NAME_OR_ID [options] "prompt"` | Start a target-owned session. |
| `remote show --target NAME SESSION_ID`, `remote answer --target NAME SESSION_ID REQUEST_ID OPTION_ID` | Inspect a target session or answer an approval. |
| `migrate --from OLD_ROOT --to NEW_ROOT [--json]` | Migrate legacy TypeScript state from a backup. |

For session arguments including `watch --session`, use the full ID or a unique UUID prefix of at least two characters, optionally prefixed with `#:` or `#`. Quote copied references in the shell, for example `shiori show '#:7a'`. `list --json` includes `shortId`, project information, timestamps, last turn status, and subsession links.

## Inspect and edit settings

Run these commands on the computer you want to inspect, for example in an SSH session on Linux. Quit the desktop app before editing so it cannot overwrite your changes with cached preferences. Reopen it to load changes.

```sh
shiori settings list
shiori settings get autoArchive.keep
shiori settings set autoArchive.keep 10
shiori settings set autoArchive.hours 48
shiori settings set linux.Language ja
shiori settings set linux.NotifyDraft false
shiori settings set linux.HiddenQuotas '{"codex":true}'
# On macOS
shiori settings set macOS.fontSize 15
shiori settings set macOS.hiddenQuotaTools '["codex"]'
```

All three commands return JSON keyed by the case-sensitive names below. For example, a fresh `settings get autoArchive.keep` returns `{"autoArchive.keep":{"value":5,"scope":"sync-opt-in"}}`. Missing settings show defaults. A custom theme or unsupported desktop value appears as `null` with scope `machine` because that value cannot be shared. A later pull may still replace an invalid value. Use plain text for strings, `true` or `false` for switches and JSON for lists and maps. Setting a list or map replaces that entire value.

- `machine` settings stay local. These include GTK preferences, provider visibility, daemon and mobile notification switches.
- `sync-eligible` means a [settings mirror](settings-sync.md) can copy that Mac preference, subject to font and theme restrictions.
- `sync-opt-in` covers the archive pair. Both computers must opt in. Changing one threshold preserves the other. Shiori keeps the newest **5** eligible sessions per working directory by default (1–1000) and requires **24** hours of inactivity (1–8760). Edits take effect at the next archive check.

Scope describes eligibility. These commands neither configure nor trigger sync. A later pull can overwrite mirrored settings. The [backup fields and storage locations](#back-up-local-preferences) below also apply here. In particular, changing `SHIORI_STATE_DIR` alone does not isolate desktop preferences. The `settings` commands exclude credentials, notification endpoints, private paths and approval rules.

## Configure automatic approval

Use `shiori config approvals` to see the local rules, effective global review defaults, project overrides and `keyConfigured`. Use [config import](#back-up-local-preferences) with a partial JSON object to change them. For example, replace `YOUR_MODEL` with a model available to your signed-in Codex CLI.

```sh
shiori config import --confirm --confirm-approvals --allow-review codex <<'JSON'
{"autoApprove":{"judge":{
  "enabled":true, "preset":"session", "provider":"codex", "model":"YOUR_MODEL",
  "effort":"low", "timeoutSeconds":30, "dangerThreshold":50
}}}
JSON
shiori config approvals
printf '%s\n' 'pwd' | shiori config test-approval --allow-review codex
```

**Only enable this for trusted projects.** Static rules can grant permission directly. Model review can send eligible commands, tool names, arguments and policy notes to external services. Either can lift sandbox restrictions. Review the file yourself. Every import containing `autoApprove` needs `--confirm-approvals`. When importing `judge`, repeat `--allow-review DEST` for every active destination after the merge, including inherited project destinations. Consent cannot come from a file.

- `autoApprove.patterns` replaces the complete global [rule list](configuration.md#model-assisted-approval-settings), including legacy rules. Use `[]` to clear it. Example: `["shell git status --short"]`.
- `autoApprove.judge` merges the supplied fields. Session review uses `provider` (`codex`, `claude` or `pi`) as the consent destination. Choose `model`, optional `effort`, `timeoutSeconds` (1–30), `dangerThreshold` (0–100, only lower scores allow), `prompt` (policy notes) and `exclusions` (regular expressions).
- Supplying `projects` replaces the entire override map keyed by project ID. Each entry can contain additional `patterns`, `enabled`, `model`, `prompt`, `exclusions`, timeout, threshold and HTTP destination overrides. Omitted fields inherit. Project notes append to global notes. Check project IDs on the receiving machine.
- `test-approval` evaluates one operation from stdin without executing it or granting permission. Add `--project ID` to test a registered project. With an active session reviewer, name the provider again to permit a possible model call. Inspect `route`, `allow`, `reason` and any danger score.
- For legacy HTTP review, set `preset` to `openRouter`, `opencodeGo` or `custom` (requires an HTTPS `baseURL`). Use the exact effective base URL for consent. The [HTTP evidence requirements](configuration.md#model-assisted-approval-settings) still apply. Evidence and candidate records stay local.

To disable global review, import `{"autoApprove":{"judge":{"enabled":false}}}` with both confirmation flags. Explicitly enabled projects still require consent. To disable all model review while retaining project rules, also set each project’s `enabled` to false in the full override map. Static rules remain independent.

Bind a key to the saved HTTP preset and URL using a pipe or private file. Terminal input and key arguments are rejected. Changing the global destination clears the binding. The status indicates a matching binding and does not check key availability.

```sh
shiori config judge-key set openRouter https://openrouter.ai/api/v1 < private-key-file
shiori config judge-key clear --confirm
```

## Back up local preferences

Quit the desktop app before restoring. Write to a separate file, inspect it, then confirm the merge.

```sh
shiori config export > preferences.json
shiori config import preferences.json --confirm
# Or read from stdin
shiori config import --confirm < preferences.json
```

To include [automatic approval](#configure-automatic-approval), run `shiori config export --include-approvals > private.json` with a restrictive umask. This adds effective rules and review settings including defaults, project IDs, destination URLs and free-form notes. Keep the file private. Shiori blocks export on detected secrets, but scanning cannot identify every sensitive string. Credentials, key references and consent are always excluded. Import accepts up to 1 MiB for backups containing `autoApprove` with `--confirm-approvals`.

By default the JSON object contains only explicitly saved preferences, including `false`. An empty export is `{}`. Import accepts up to 64 KiB and requires `--confirm` before or after the file name. Use `-` or omit the file name for stdin. Only supplied keys are replaced. Omitted and excluded settings on the destination are preserved.

- `daemon.enabled`, `mobileNotifications.enabled` and `mobileNotifications.includeProject` are booleans in `local/config.json`. Configure the destination endpoint before importing `mobileNotifications.enabled: true`.
- `autoArchive` contains both `keep` (1–1000) and `hours` (1–8760) from `local/auto-archive.json`. Import replaces that file with these two keys.
- On macOS, `macOS` reads the current user's `dev.3arc.shiori` app preferences independently of `SHIORI_STATE_DIR`. It includes `uiLanguage`, `fontFamily` (installed family or empty for system), `fontSize` (11–20), `themeMode`, built-in theme IDs (`dark`, `light`, `fixed`), `sessionShortcutPrefix` (A–Z), and the notification switches `notifyPermission`, `notifyCompletion` and `notifyDraft`. The first switch controls alerts about permission requests. It grants no permissions. Imported themes, favorites and recent themes stay on the destination. Export skips invalid settings, unavailable fonts and unreadable themes. Import accepts installed font family names up to 256 bytes or an empty string.
- `macOS.hiddenProviders` accepts a list of `codex`, `pi`, `agy`, `claude` and `cursor`. At least one provider must remain visible. `macOS.hiddenQuotaTools` accepts `codex`, `opencode`, `agy` and `grokbot`. Each list must contain unique entries.
- On Linux, `linux` reads `$XDG_CONFIG_HOME/shiori/desktop.json` (by default `~/.config/shiori/desktop.json`) independently of `SHIORI_STATE_DIR`. It includes `Language` (`system`, `en` or `ja`), `FontSize` (11–20), `FontFamily` (empty, generic or installed according to `fc-list`), `Light`, `Dark` and `Fixed` (built-in IDs, or an empty `Fixed` to follow the desktop), the legacy shortcut `Prefix` (a–z) and `NotifyPermission`, `NotifyCompletion` and `NotifyDraft`. `HiddenProviders` and `HiddenQuotas` are maps from the corresponding provider or quota IDs above to booleans. At least one provider must remain visible. Custom themes, favorites, recent models, project selections and free-form keyboard bindings remain local. Explicit bindings take precedence over the legacy prefix.

Default backups exclude credentials, API keys, webhooks, endpoints, approval rules, execution permissions, pairing information, project paths, session history and unlisted preferences. This manual backup does not change sync. Remove the platform-specific section before importing on another OS. Import rejects malformed JSON, duplicate keys, unknown or miscapitalized keys and invalid value types. Each store is written separately, so a write failure can leave earlier stores updated. Reopen the app to load the restored preferences. If the daemon is running, run `shiori daemon restart` after changing daemon or mobile notification settings.

## Wait for one session

`shiori wait ID` waits through pending approvals by default. Use `--timeout SECONDS` to bound the wait or `shiori wait '#7a' --return-on-permission --json` to return as soon as the CLI observes a pending approval. Exit 2 and JSON `"status":"waiting_permission"` mean the turn is still active. Inspect it with `shiori show '#7a' --waiting --json`, answer the request, then wait again. Completion exits 0. Failure, cancellation and timeout exit 1.

Use `watch` to follow new events across sessions and `list --waiting --json` to find sessions already blocked. Run `shiori COMMAND --help` for command options, examples and exit codes.

## Watch local session events

Run `shiori watch` as the same user on the host running the app, daemon, or `shiori serve`. From another machine, use SSH to run the command there. Each call polls the local socket once and excludes imported history.

```sh
cursor=$(shiori watch --timeout 0 | jq -r .cursor)
shiori list --waiting --json
shiori watch --since "$cursor" --timeout 50s --types permission,turn_failed
```

Omit `--since` to start at the current end of history. Pass the returned opaque `cursor` to the next call, even when `events` is empty. The cursor advances past filtered events. The timeout defaults to 50 seconds and accepts durations from `0` (snapshot) through `90s`. A timeout returns an empty array and exits successfully.

Combine `--project NAME_OR_ID` and `--session ID` to narrow the results. The comma-separated `--types` option matches any listed type and defaults to all three. A new pending approval emits `permission`. Turn outcomes emit `turn_completed` or `turn_failed`. Cancellations emit nothing.

Events arrive in ascending `seq` order with `type`, `sessionId`, `project` (current name or null), and `timestamp`. Permission events also include `requestId` and `masked`. Use `shiori show ID --waiting --json` for an array of pending requests in the current local turn. Match `requestId` before choosing an option. An empty array means nothing is pending. The output can contain commands and option details. Omit `--since` and `--with-tool-logs` in this mode. By default, watch omits prompts, commands, paths, results, and raw events.

Use `shiori watch --since "$cursor" --session '#7a' --include-result` to add `shortId`, `finalText`, `truncated`, and `prUrls` to `turn_completed` and `turn_failed` events for available turns. As with webhooks, the reply is limited to 4096 UTF-8 bytes and unique GitHub pull request URLs come from the full reply. Treat reply text as sensitive. Permission events stay unchanged. Deleted sessions have no reply details.

The host retains the latest 1,024 events across all filters. An expired cursor prints `{"error":"cursor_expired"}` on stdout and exits nonzero. First save a fresh cursor with `shiori watch --timeout 0`, then reconcile approvals with `shiori list --waiting --json` (use `shiori list --json` for turn outcomes). Resume from the saved cursor and tolerate overlap with the list.

## Connect two computers

Update both daemons and apps together and reopen the apps in [daemon mode](configuration.md#desktop-connection). Use a private Tailnet. The desktop and CLI share local registrations.

1. On the computer that owns the sessions, open **Settings → Device Sharing** and select **Share This Mac** or **Share This Computer**. Set a machine name and a unique [prefix](desktop.md) and turn on sharing. Choose **Add Device** and copy the URI. Canceling invalidates the unused code. Turning sharing off stops the gateway but keeps paired devices.
2. On the other computer, open **Device Sharing → Use Other Machines → Add Machine** and paste the single-use URI within five minutes. Keep it out of shell history and logs. The owner supplies the display name. Renames arrive on the next successful sync.
3. On the sharing computer, verify the request and choose **Allow** only for a trusted device. The name is self-reported. This grants access to all shared history, execution, file previews, queueing, stopping, archiving, approval answers and handoffs in every current and future registered project. Runs can inherit unrestricted provider permissions. Before enabling handoff writes for the first time, [update all readers and check backups](#continue-on-another-computer). Deny unexpected requests.
4. History sync starts automatically on the connecting computer. Choose **Refresh** on Mac or **Pull now** on Linux to pull again. For two-way sync, pair in the other direction too. **Disconnect** (**Remove** on Linux) forgets the local credential. Revoke the device on the sharing computer to end its access. Copies remain on the other machine.
5. Start a new session from the main window, choose the machine, project and provider, and review the prompt. The selected model, effort, Fast mode, and attachments travel with the prompt. The owner checks project access and permission mode. Open the synced session in the sidebar for replies and approvals. After an interrupted send, check the session ID before trying again. A draft can exist even if sending failed.

Existing devices retain their original restrictions. For limited access, use the [CLI](#remote-targets) or expand **Limit access** under the pending request on Linux. Choose allowed projects under **Project access and handoff settings**. Project restrictions do not apply to an all-project grant.

### Control an existing session on its owner

On Mac or Linux, open a synced session in the sidebar. The conversation, composer and approval cards use the same layout as local sessions. Check the computer in the header before sending. Select its name for connection details. While the session is selected, Shiori checks the owner about every two seconds. You can still browse the synced copy while the owner is offline.

- Pair this desktop directly with the session owner, even if you downloaded history from a hub. Keep one registration for that owner. A reverse pairing is only needed if the other computer should connect back.
- For project-limited devices, allow remote execution for the project on the owner and grant **Execute** or **Full**. Check the session's permission mode. Inherit uses the owner’s provider settings.
- Enter text and choose **Send** to continue the session. This leaves the owner's independent draft and attachments intact. On supported owners, choose a model, effort and Fast mode on an idle session with **Execute** or **Full** access. The available models come from the owner. During a supported run, choose **Queue** to add a message or stop the current run. **Full** also lets you answer pending approval requests. Review the command, reason and scope before choosing an option.
- With **Full** access and an empty queue, choose **Rewind to here** on a previous prompt. Edit the restored text and send to replace the conversation from that prompt, or choose **Undo rewind** to restore the previous draft. The pending rewind is visible on the owner. If the prompt exceeds the mobile preview limit, finish editing on the owner or undo the rewind. Rewinding does not undo changes to files.
- If the turn or execution settings change while you type, review the new state before using your text. After an interrupted operation, check the result on the owner before clearing the record. Shiori never automatically resends the operation.

The CLI accepts full session and turn IDs from `shiori remote show`. A continuation during a pending rewind commits the replacement.

```sh
shiori remote continue --target NAME SESSION_ID --model MODEL --effort high --fast "Review the changes"
shiori remote rewind --target NAME SESSION_ID TURN_ID
shiori remote undo-rewind --target NAME SESSION_ID
```

The session continues on its original computer. To start a separate session elsewhere, use [handoff](#continue-on-another-computer).

## Remote targets

Upgrade the daemon, CLI and apps together. Registrations created before receiver-side approval require pairing again. Keep the daemon on a trusted Tailnet. The following steps give one computer access to another.

Run `shiori remote sharing status` to inspect the gateway, name, prefix and handoff setting. Use `shiori remote sharing enable "My Laptop" l1` to start sharing without issuing a code or `shiori remote sharing rename "My Laptop" l1` to save just the identity. Omit the prefix to keep the existing one or pass an empty string to derive it from the name. Pipe an unused URI to `shiori remote sharing cancel` to invalidate only that code. Use `shiori remote sharing disable` to stop incoming connections while keeping device registrations.

1. On the receiver, start the daemon. Run `shiori remote enable-and-pair | cat` to opt in, or `shiori remote pair | cat` to renew the code. Transfer the single-line URI privately. It contains a one-use secret and a CA pin, and expires after five minutes.
2. On the client, run `shiori remote targets pair`, paste the URI into standard input and signal EOF. This uses the daemon, assigns a stable name and starts automatic history sync. To choose a local alias and leave sync off initially, use `shiori remote targets pair lab`. The client sends its configured machine name or hostname and waits for approval.
3. On the receiver, check `shiori remote pending`. Confirm that the request matches the computer you intended to pair. The display name is self-reported. Run `shiori remote approve ID read-only` or `shiori remote deny ID`. Use `execute` for session changes or `full` to also answer approvals. An explicit `shiori remote approve ID full --all-projects` grants access to every current and future project. Only the receiver can change scope. After a lost response, check `shiori remote devices`, revoke the same ID if issued, and request a new code.
4. To enable changes on a project, run `shiori remote allow-project PROJECT_ID on` on the receiver. Remote runs can inherit the receiver’s provider permissions, which may include unrestricted access. This applies to existing execution grants after an upgrade. Update the app and daemon together. Read access covers history outside the allowlist too. Turn a project grant off with `shiori remote allow-project PROJECT_ID off`. These flags apply only to project-limited devices. To remove a grant covering all projects, revoke the device or lower its scope. Returning to Full does not restore the all-project grant.

Local targets and tokens live under `local/`. The client records the scope at pairing. The receiver enforces its current grant on each operation. Removing a target only forgets the local credential. Run `shiori remote revoke DEVICE_ID` on the receiver to revoke it.

Choose a target and one of its registered projects with `shiori remote projects --target NAME`. Use `shiori remote run --target NAME --project PROJECT --provider codex "prompt"` to create and send a draft on that target. `--model`, `--effort`, and `--permission-mode` are optional; target-side project and permission checks still apply. The command prints the target and project before sending, and returns machine and session IDs. `remote show` returns the mobile session detail as JSON, including status, recent messages and approval information. For a lost send or approval reply, inspect the session before deciding what to do; the client does not retry either operation.

### Pull history from another computer

Both computers need a running daemon. The puller only needs an outgoing pairing at Read-only or higher. It need not open its own HTTPS listener. The grant includes **all shared history the receiver holds**, including copies from other computers. Pair only computers you trust to store and relay those records. Removal and revocation cannot recall copies.

```sh
shiori remote sync lab now
shiori remote sync lab on
shiori remote sync
shiori remote sync lab off
```

Automatic pulls start enabled for new desktop connections and unnamed CLI pairings. Named CLI targets start with automatic pulls disabled. Enable them separately on both sides for two-way replication. An always-on hub can pull from each computer and serve the copies while the originals are offline. A manual pull does not change the setting. Check the last success time, last error and number of new batches with `shiori remote sync lab status`. During a pull, the imported count shows new history batches received so far. Refresh to update it. When idle, it shows the last pull only. A pull with no new batches resets it to zero. Automatic pulls run on enable, daemon startup, changes, reconnect and every five minutes. A credential change requires pairing again and enabling sync on the new registration.

A sequence gap waits for the original. If a namespace stops, use `shiori doctor` and the [recovery instructions](multi-machine.md#synchronization-stop-conditions) on the affected computers. Never repair a conflict by renumbering, splitting, or overwriting batches. Retry with `shiori remote sync lab now` after verifying the originals. History never transfers draft files, device tokens or permission grants and never starts a session. An optional [one-way settings mirror](settings-sync.md) can fetch selected preferences alongside each pull. It requires separate enrollment on both computers.

### Continue on another computer

Update **every history reader**, including daemons and CLIs, and update the desktop and iPhone apps. Verify your backups. After the first shared handoff event, older readers cannot replay the history. On either desktop, confirm the one-time warning when choosing **Allow**. On Linux, you can also manage handoff writes under **Device Sharing → Share This Computer → Project access and handoff settings**. You can also run `shiori remote handoff-writes enable --all-readers-updated`. Disabling writes later preserves previous links. See the [rollout requirements](multi-machine.md#3-handoff-and-resume).

Open the source session and select a different machine in the header, or choose **Session Actions (…) → Hand Off** on Mac or **Hand off to another machine** on Linux. Select a destination project, review the preview, create the draft, then send it. You can also use the following commands. Replace the uppercase values with the full machine and session IDs from the source, the project ID on the target, then the fields returned by the previous step. Both computers need a running daemon. The target needs Execute or Full access for the sending device, with the chosen project allowed.

```sh
printf '%s\n' 'Review the remaining tests.' | shiori remote handoff lab preview OWNER_ID SESSION_ID PROJECT_ID codex sandbox_read_only 3
shiori remote handoff lab accept HANDOFF_ID DIGEST
shiori remote handoff lab send HANDOFF_ID DIGEST CHILD_ID GENERATION
```

Preview selects one to three recent turns. Finish or explicitly stop the source turn and clear any queue or rewind first. For a session replicated from a third computer, append `--snapshot` to use the last complete local copy. This can be stale. Preview stores an immutable copy on the sending computer and requests information about the target project. Check the complete prompt for sensitive material, omissions, and the intended instruction. Verify the target directories, permission mode, revision and working tree when available. Shiori never copies a checkout. Concurrent edits can conflict.

**Accept** transfers the reviewed package and creates a draft. Only **Send** starts the session. The JSON fields are `handoffId`, `digest`, `id` (child) and `draftGeneration`. The handoff ID stays the same across retries. After a lost reply or restart, open the saved handoffs or use these commands.

```sh
shiori remote handoff lab list
shiori remote handoff lab check HANDOFF_ID
```

Check reloads the saved prompt and asks the target for the receipt. With `missing` or `pending`, review the saved prompt before retrying **Accept** for the same ID. Only `accepted` with an unchanged draft offers **Send**. Check the child directly on the receiver for `changed`, `sent` or `deleted`. If the result is unknown, reconnect and check again. Do not start another handoff to recover a lost reply.

## Provider diagnostics

```sh
shiori doctor
shiori doctor --json
```

The report covers Codex, Grok Build, Pi, Antigravity, and Claude. It shows each executable path, its resolved path when available, its version, and any reason the executable or version could not be obtained. When the daemon is running, the report uses the daemon's environment and provider resolution settings, which can differ from the current shell's `PATH`. When the daemon is stopped, the report identifies its results as local and uses the CLI's environment instead. The Mac app's settings also show this information and offer a refresh button. The CLI also reports the local machine ID, replayed history sequences, gaps and damaged or unexpected files, with recovery guidance, and missing or ambiguous project mappings for remote sessions. History inspection is read-only. Duplicate identities without observable conflicts cannot be reliably detected.

## Next prompt suggestions

Run `shiori config assistant` to inspect the shared CLI model and the default for [prompt suggestions](configuration.md#assistant-model). Use a model ID available from your CLI login.

```sh
shiori config assistant --provider claude --model haiku --suggestions on --allow-suggestions claude
shiori suggest SESSION
shiori config assistant --suggestions off
```

Changing the provider for an enabled session reviewer also requires `--allow-review PROVIDER`. The suggestion consent covers recent prompts and replies. The two features have independent consent. Use `--effort LEVEL` for models with reasoning controls. `shiori suggest SESSION` asks the running daemon for a suggestion and prints nothing if none is available.

On `run`, `draft` and `subsession spawn`, use `--no-suggest-next` for unattended reviews or `--suggest-next` to explicitly enable suggestions for a session. MCP `create_draft` and `spawn_subsession` accept the optional boolean `suggest_next`. Omission follows the global preference on creation and preserves any existing override on continuation.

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

Local `run` uses the signed-in user's daemon when available, including over SSH.
Providers and `--on-done` hooks then use the daemon environment. Update the daemon
and CLI together. If the socket is missing or refuses a connection, the CLI
prints a diagnostic to stderr and runs directly. Other errors stop the command.
After a lost reply, check `shiori show ID` before retrying to avoid duplicate work.

The daemon owns approvals and completion notifications. Interrupting a foreground
wait requests a stop for that specific turn. A lost connection can leave the
turn running. After a crash the normal session recovery policy applies. A foreground
result covers the submitted turn, even if a queued turn starts immediately.
Completion hooks and notifications can finish after the CLI returns.
Run commands on the machine that owns the session. Synced copies stay read-only.

`run` also accepts:

- `--background` or `-b` starts a detached run and immediately returns its session ID. Use `wait` for the result.
- If a local session is running, waiting for approval, or idle with pending messages, `shiori run -b --session ID "follow up"` queues text for the next turn. Only `--json` can be added. It returns `status: "queued"` and a `messageId`. The queue advances after a successful turn. Foreground runs still require an inactive session. For sessions owned by another machine, use the desktop remote controls.
- `--json` returns structured output. For a background run, read the session ID from the initial JSON and pass it to `wait`.
- `--notify` or `--notify-webhook URL` opts into [approval and completion webhooks](configuration.md#completion-webhooks).
- `--on-done COMMAND` runs a local shell hook on completion, failure, or cancellation. The hook receives `SHIORI_SESSION_ID`, `SHIORI_TURN_ID`, `SHIORI_STATUS`, `SHIORI_SESSION_STATUS`, `SHIORI_EXIT_CODE`, `SHIORI_PROVIDER`, `SHIORI_EVENT_FILE`, and `SHIORI_ERROR_KIND`.

## Stuck approvals

After a daemon update, run `shiori status` on the owning computer. It inspects local `waiting_permission` turns before recovery. JSON output includes `permissionWaits` with `sessionId`, `turnId`, `worker`, and `socket` for each wait. A live worker can have an unreachable approval socket (`worker=alive socket=unreachable`).

If the socket is **reachable**, `stop-stale` refuses to stop the turn even when the run record is missing and you pass `--confirm-worker-gone`. If the socket is **unreachable** or **unknown**, use the worker status to decide what to do. Socket failure alone never ends a turn.

- **gone** — Run `shiori stop-stale ID TURN_ID` with the IDs shown by status.
- **unknown** — Check that the worker and provider child have both exited. Only then run `shiori stop-stale ID TURN_ID --confirm-worker-gone`.
- **alive** or **conflict** — The command refuses to stop a live worker or override conflicting records. Check the current session and local process records.

The command rechecks the waiting turn under the write lock, cancels pending permission events and records a stopped turn. It sends no approval or termination signal. You can then archive the session normally if its approval outcome is known. Missing run records or unresolved approvals retain the manual recovery block. Stopping the turn does not establish whether a tool ran.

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

For local sessions, `answer` uses the worker socket when present. If that socket is missing, it sends the answer through the running local daemon using the same approval endpoint as the GUI. It does not start a daemon or resend a submitted answer. After a lost reply or a [watch notification](#watch-local-session-events), check `shiori show ID --json` for the same pending request before acting. Another client may already have answered it.

An opted-in run sends at most one waiting webhook attempt per pending request and rechecks that it is unresolved before sending. For Codex runs, stopping cancels queued waiting notifications; a request already sent cannot be recalled. Delivery is not guaranteed, including after a failed attempt or a crash. Automatically approved requests do not send waiting notifications. Completion notifications are separate. A masked permission webhook includes `permission.masked: true` and only denial options.

A worker can outlive a daemon upgrade. For local approvals, Shiori checks the worker connection before sending your choice. If the ConnectRPC check fails, Shiori can still answer a pre-Connect worker that confirms its protocol on a verified private socket. Remote approvals require a current worker because older workers cannot check device access.

**Approval not sent** means the choice did not reach the worker. Check the running versions and inspect `shiori show ID --json`. If Shiori **could not confirm the result**, the worker may already have applied the choice. Check the session and tool effects before retrying. Shiori never automatically resends an answer.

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

The local `shiori` MCP server exposes `read_session`, `spawn_subsession`, `wait_subsessions`, and `create_draft` to supported providers. `read_session` can read another session by its full ID or a session reference such as `m#:a3`, including in plan or read-only modes. Draft creation is disabled in those modes. A subsession cannot launch another subsession. Pi needs a version with `registerMcpServer`, and Grok Build uses its regular MCP permission settings.
