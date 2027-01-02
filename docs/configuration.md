# Configuration

Shiori uses the agent CLI already installed on your machine. Choose one provider to get started. See its CLI documentation for account and authentication setup.

## Providers

For communication protocols, permission mappings, and session behavior, see [Provider interfaces](providers.md).

| Provider | Executable | Override |
| --- | --- | --- |
| Codex | `codex` | `SHIORI_CODEX_BIN` |
| Claude Code | `claude` | `SHIORI_CLAUDE_BIN` |
| Grok Build | `grok` (unified CLI 2.x) | `SHIORI_GROK_BIN` |
| Pi | `pi` | `SHIORI_PI_BIN` |
| Antigravity | `agy` with ACP support | `SHIORI_AGY_BIN` |

On macOS and Linux, a saved path in **Settings → Provider CLIs → Provider Executables** takes precedence over the environment variable above. Clear the field and save to use the variable again. When both are unset, Shiori uses its usual executable search. Overrides live in `local/provider-paths.json` under the state directory and apply to new launches on that machine, including the daemon and CLI.

Shiori also looks for Antigravity in Homebrew's standard executable directory and Grok Build in `~/.grok/bin` and `~/.local/bin`. Set `SHIORI_DISABLED_PROVIDERS` to a comma-separated list of provider IDs to disable them. Existing sessions remain available to read.

## Desktop connection

On macOS and Linux, the desktop app reads `daemon.enabled` at launch. The CLI works independently of this setting. Finish active runs and quit the app. If the service is not installed, run `shiori daemon install` to install and start it. To connect the desktop app, edit `local/config.json` under the same [state directory](privacy.md#local-state) and reopen the app.

For a new file, use the following example. If the file exists, add or change only the nested `enabled` key and preserve other settings.

```json
{
  "daemon": {
    "enabled": true
  }
}
```

Keep the setting disabled or absent when running the app with its private core. Only one core can use a state directory at a time. See [Linux service setup and removal](../linux/README.md#core-and-local-data).

## Daemon environment

[Prepare history maintenance settings](history-retention.md#operation) before updating. Uninstall the existing daemon before replacing binaries. Then use the updated binary to install the daemon with the desired variables exported.

`shiori daemon` runs under launchd on macOS and systemd --user on Linux. The service does not inherit variables from your interactive shell. `shiori daemon install` writes `HOME`, `PATH`, the state directory, and a fixed list of non-secret settings (`SHIORI_*_BIN`, `CODEX_HOME`, `GROK_HOME`, `XDG_STATE_HOME`, `SHIORI_HISTORY_COMPRESSION`, `SHIORI_HISTORY_PURGE`, and the disabled-provider and archive settings) into the plist or systemd unit. On Linux, install enables and starts the user service; uninstall disables and removes it. It does not copy provider credentials such as `XAI_API_KEY` or `CURSOR_API_KEY`.

If a Grok Build run started by the daemon fails with `Not signed in` / `Authentication required` (`errorKind=auth`), the Grok Build CLI has no credentials in that process. Run `grok login` in a terminal. That stores credentials for your user account in `~/.grok/auth.json`, and the daemon can use them because the service sets `HOME`. Do not put the API key in the LaunchAgent plist or systemd unit.

To pass provider credentials without storing them in the plist, opt in with an env file that only your user can read:

```json
{
  "daemon": {
    "providerEnvFile": "/absolute/path/daemon.env"
  }
}
```

```sh
install -m 600 /dev/null /absolute/path/daemon.env
```

The file is read when a provider CLI starts. It accepts `KEY=VALUE` lines, optional `export`, and `#` comments. Only these variables are loaded, and only when the process does not already have them: `XAI_API_KEY`, `GROK_BUILD_API_KEY`, `CURSOR_API_KEY`, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `OPENCODE_API_KEY`, `GEMINI_API_KEY`, and `GOOGLE_API_KEY`. The path must be absolute. The file must be a regular file owned by the current user with mode `0600`. Symlinks, group or world permissions, and other variable names are rejected. A rejected file fails the run with `errorKind=internal` and does not include the file contents in the error. Completion hooks and git commands do not receive these variables.

## Permissions

Choose a permission mode per session in the Mac or Linux app. A provider's default mode can be set under Settings or in the `defaultPermissionModes` object in `local/config.json`. The default is to inherit the provider's settings. Read-only and plan modes take precedence when starting a child, and bypass modes cannot be set as provider defaults.

For Antigravity, the available modes include inherited settings, plan, accept edits, auto, sandboxed approvals, and Turbo. Turbo skips permission prompts and runs without the Antigravity sandbox. Choose modes appropriate to the files and actions you are allowing.

Use **Settings → Auto-approval** to edit global allow rules and additional project rules. Each line starts with a literal operation type (`shell`, `mcp`, or `tool`) and a space. The remaining Go regular expression must match the entire body of that operation. The desktop apps and CLI use saved rules on subsequent turns.

```json
{
  "autoApprove": {
    "patterns": [
      "shell git status( -sb)?",
      "shell pwd",
      "mcp shiori read_session .*",
      "tool Read [{]\"file_path\":\"/project/docs/[a-zA-Z0-9_-]+[.]md\"[}]"
    ]
  }
}
```

- Shell rules match a normalized command. For example, `git   "status"` matches `shell git status`. Both `cat a\ b.txt` and `cat "a b.txt"` become `shell cat 'a b.txt'`. Two arguments (`cat a b.txt`) stay distinct. An empty argument appears as `''`. Shiori preserves quoting on the executable name and runs the original command unchanged.
- Exclusions check both the submitted and normalized spellings. Existing regular expressions stay unchanged. If a pattern depends on specific spacing or quotes, check it against **Approval history** and adjust it to the normalized spelling.
- For static approval, every command in a pipeline or conditional list must match, including commands inside literal `bash -c` scripts. A broad shell rule can authorize execution outside the Codex sandbox.
- Session review can assess the full original command, including dynamic arguments, directory changes, substitutions, redirects, pipes and command lists. For example, `cd src && go test ./...` and `swift build >build.log 2>&1; tail build.log` can reach the reviewer. These examples cannot match static rules or generate suggestions. The model can still ask for manual approval if a destination or the effect of a command is unclear.
- Local checks distinguish literal text from actions in common commands. A search such as `git log --grep push` remains eligible. Git pushes, tag changes, cherry-picks, merges, rebases and resets go to session review when enabled, even with a broad shell allow rule. Otherwise they require manual approval. Creating or merging a PR with `gh` and sending patches with `git send-email` still require manual approval.
- MCP operations use `mcp SERVER TOOL JSON`. The example accepts all arguments, including requests for approval history. Other tools use `tool NAME JSON`. Keys are sorted and unavailable arguments appear as `null`. Computer Use and requests for user input have separate approval paths.
- Existing exact commands, command expressions and MCP entries are converted to typed rules in the editor. Saving replaces the old lists. Global rules apply in every directory. Project additions require a unique project match.
- Shiori scans incoming approval arguments and decoded shell arguments locally with the built-in Gitleaks rules before automatic approval. A detection requires manual review, hides the arguments from approval history and excludes them from model review and suggestions. Detection is best effort. It does not sanitize the original provider session, user messages or all tool output.
- Both desktop apps show the 100 most recent approval records across sessions, newest first. Use this list to edit one suggestion, review a selection or generate a combined list from displayed manual approvals that do not match the current rules. Duplicate suggestions appear once. The core skips individual operations already matched by saved global rules, including legacy rules. The preview compares whole requests with the current form and project additions. A partly covered request can still need editing when a project or unsaved pattern covers just one stage.
- Suggestions cover a small set of shell reads, including status, simple diffs and logs, numeric head and tail counts, print-only sed ranges, and scoped rg searches. File patterns preserve relative directories and selected source or documentation suffixes. Absolute paths, temporary paths outside the checkout, arbitrary tools, writes and process controls are omitted. A relative path can still follow a symlink. Review the preview before saving.
- **Organize with AI** appears in the suggestion editor for multiple rules with an enabled, saved session review model and provider consent. It runs only on click. The displayed provider receives related, locally generated shell patterns (which can include paths and literal arguments) from the selection across sessions. The core skips secrets and excluded operations, and keeps custom edits, MCP calls, tool calls and denied records local. HTTP review endpoints do not support this action.
- The model returns groups of candidate IDs. Shiori builds the expressions locally. Groups preserve the original alternatives. A malformed grouping, lost match or newly matched denial in recent history leaves the draft unchanged. Inspect the changes or restore the original suggestions before adding them. Nothing is saved automatically.
- Review the patterns, previously denied matches and selected project before adding rules to the form and saving. Counts describe pattern matches only. Exclusions and runtime checks still apply.
- In a session, request `read_session` with `approvals: true` to review that session’s history and propose rules. The MCP tool cannot save settings.
- Provider-side decisions that never reach Shiori have no Shiori approval entry. Only new requests with structured approval records appear. Some model approvals omit command details for privacy.

### Reading a shell approval on Mac and Linux

The approval card separates the provider’s explanation of why it needs permission from the actions Shiori recognizes and the reason automatic approval stopped. Shiori shows a purpose when it recognizes one. Missing explanations are not guessed. The original command remains available for review.

For the first literal script path, Shiori can inspect a regular file up to 16 KiB in the working directory or its subdirectories. A short opening comment is labeled as the author’s description. Shell scripts use the shell parser. Python, Ruby, JavaScript and Perl use hints from common library calls. For user-owned scripts directly in the system temporary directory, only fixed action labels are shown. Unreadable, oversized or potentially sensitive scripts have no preview.

These hints can miss actions or describe code that never runs. They are a snapshot, not an execution guarantee. Shiori does not run a script to describe it or send its contents to the approval model. The displayed context is part of the session history and does not grant permissions.

### Assistant Model

In **Settings → Assistant Model**, choose Codex, Claude or Pi, a model and optional reasoning effort. This selection also applies to session-based auto-approval. Existing session reviewers keep their selection. Legacy HTTP reviewers keep their own endpoint and model.

**Suggest the next prompt** is off by default. Enabling it asks for permission to send up to three recent prompts and replies to the selected provider, separately from approval review. Changing providers requires new consent. A session can explicitly override the default, but cannot grant consent. Turning off the default leaves previously authorized explicit overrides available.

When you view an idle session with an empty editor after a successful turn, the owner can generate a short follow-up using the CLI login. This uses model quota. The request excludes attachments, tool events and reasoning. The daemon shares the result in memory across clients. No suggestion is saved as a draft until you accept it. A timeout or an unclear next step can leave the field empty.

## Model-assisted approval settings

Open **Settings → Auto-approval** on Mac or Linux, or [configure and test automatic approval from the CLI](cli.md#configure-automatic-approval). Save the rules and model settings together, or edit the review threshold independently. Default permission modes have a separate settings section.

1. Choose **Session provider** and select a model in **Settings → Assistant Model**. The reviewer uses a separate one-shot Codex, Claude Code or Pi CLI invocation with tools disabled. The CLI must be installed and authenticated on the machine running the command. Grok Build and Antigravity are unavailable as reviewers.
2. Set any exclusions and policy notes. A project can override the enabled switch and exclusion list. Its policy notes follow the global notes. Use exclusions for mandatory manual review. Notes only influence model decisions.
3. Enable model review and confirm the destination. Shiori asks again when you re-enable review or change providers or API endpoints. Switching models within the same provider keeps your consent. Eligible commands, MCP and CLI tool names and arguments, and your notes leave the machine. A model can misclassify an operation, and accepting a request may lift sandbox restrictions. Only enable review for trusted projects.
4. **Test** evaluates the current draft without executing the command or saving changes. It may use your subscription. Start with a synthetic command like `git status --short`. Save when ready and start a new turn.

Shiori uses the same rules for supported requests from Codex, Antigravity, Claude Code, Pi and Grok Build. Pi and Grok Build use [pre-tool hooks](providers.md) when approval rules, exclusions or session review are configured. The tools available to a session still depend on the provider and permission mode.

Try `mcp shiori read_session {"session":"#152"}` or `tool Read {"file_path":"README.md"}` in **Test**. Model review needs a structured tool identity, an object of arguments and an unambiguous request. Codex MCP review needs a call ID. Antigravity MCP review needs an explicit server and tool name. Display titles alone cannot trigger a model call. Missing arguments, recognized file body, prompt, credential and embedded command fields stay out of model review. A matching static rule can still apply. Tool names and argument keys follow the provider's spelling. Model-approved tool calls omit arguments in the audit.

Codex local shell requests can include a start time and a proposed policy amendment. Shiori only grants one-time approval. Unknown metadata and unverified environments require manual approval. A command in a temporary Git worktree can use the registered session project's rules when Git links both checkouts to the same repository and the worktree is not registered as another project. Shiori verifies the link again before sending a model decision and checks exclusions against both directories. A separate clone with the same remote does not qualify.

For shell commands, exclusions match the script, individual commands and working directories. Apparent secrets, privilege escalation, direct transfers via tools such as `curl` and out-of-scope deletion require manual approval. Malformed or oversized shell input also stays manual. A static match needs no model. Otherwise an enabled session reviewer can assess the complete shell request in a uniquely registered worktree. Additional directories must be registered and approved for that project. The default policy favors routine inspection, tests, builds, targeted in-project edits and local commits. The default timeout is 30 seconds and the default danger threshold is 50. Neither the checks nor the model can guarantee what a script, alias or hook will do.

Two standalone cleanup commands can reach session review in a registered project. A literal `rmdir` directly under the system temporary directory (`/tmp` or its macOS equivalent `/private/tmp`) can remove only an empty directory. A non-forced `git worktree remove` there or one level deeper must target a linked worktree of the same repository, on a branch, with no untracked files including ignored files. Git still checks for local changes. The target and any intermediate directory below the temporary root must belong to the current user and disallow group and other writes. Targets containing registered projects or additional directories, symlink traversal, forced worktree removal and recursive `rm` stay manual. These exceptions never grant static approval.

The reviewer receives the original operation, directory scope (registered checkout, linked worktree or unknown), language instructions and effective policy notes. Shell review can also include the literal body of a shell wrapper, a flag for a verified temporary worktree removal and which of `go.mod`, `Package.swift`, `Makefile`, `package.json`, `Cargo.toml`, `Gemfile` and `buf.yaml` are regular files at the starting directory. Shiori reads no file contents for these markers. Shiori does not append prior messages, previous commands, the project name or the absolute directory. The command itself may include paths. Policy notes can clarify local conventions, for example which generated build artifacts are disposable. They cannot bypass local checks. A verified linked worktree counts as in scope just like the registered checkout. This describes only the starting directory. The default session prompt treats ordinary builds, tests, read-only searches and local commits as routine, including SwiftPM tests with `--disable-sandbox`, regeneration of derived bindings and creating a local topic branch with `git switch -c`. An unverified directory change can require manual review. Neither uncertainty nor running outside the sandbox alone implies high risk. Typical scores are 5 for source inspection, 15 for a routine build or test, 25 for a fresh temporary log, and 30 for stopping a known, restartable development server. Concrete risks such as lost work, unexpected uploads, paid actions or programs set to run again at login raise the score. These are examples, not guarantees. The default prompt suggests 35 for a bounded local cherry-pick or merge, 40 for a recoverable local topic rebase and 45 for a non-forced push of one explicit topic branch to the same branch on `origin`. The reviewer does not verify the remote URL or inspect outgoing commits. An unclear destination such as a bare `git push`, shared branches, force pushes and discarding edits warrant higher scores. Overrides that redirect a push or replace an executable warrant at least 85. At a threshold of 100 even a shared force push scored 95 can be approved automatically. Use exclusions for commands that must always require manual approval.

For comparable operations, location risk increases from the registered checkout to temporary directories, linked worktrees and finally other home paths. The default reviewer can approve bounded creation and edits to files created in the same operation. For example, a private local copy from temporary storage into a new home directory guarded by `mkdir "$dest" && cp -R ... "$dest/"` and verified without printing file contents (`diff -qr`) can be scored below 50. Secret access, private copies to shared or synced locations, and writes to user configuration or automatic execution paths such as `.zshrc` and `LaunchAgents` are high danger even for new files. Overwriting or deleting existing files in other home paths requires manual review. If the reviewer cannot establish that the destination is new, a possible overwrite should score at least 50. Local checks still apply.

During model review the session stays active. Shiori does not offer individual approval buttons until a manual decision is needed. You can stop the session while review is in progress. An automatic allow continues without a popup. A score at or above the threshold, invalid response, provider failure or timeout (1–30 seconds, default 30) presents the request inline in the selected local session or as a popup for another session running on that computer.

Set **Auto-approve below** from 0 to 100 globally or override it for a project. The model estimates how much harm the operation could cause, considering likelihood, scope and recovery cost. Shiori approves a valid score strictly below the threshold. At 50, 49 passes and 50 asks. Zero makes every model review manual. At 100 even a score of 99 can pass. Local stops and explicit static rules remain independent. The old minimum confidence setting is ignored.

Cards and popups show the danger score out of 100 and the threshold used for that review. Pending scores of **90 or above** get a red border and warning icon regardless of the configured threshold. Static decisions and failed reviews have no score. See the [danger scoring design](approval-danger.md) for examples and validation criteria.

Expand **Default prompt** in automatic approval settings to see the read-only template used by the selected reviewer. Session reviews insert global instructions followed by project instructions at `{{notes}}` and operation JSON at `{{operation}}`. HTTP reviews send the operation separately and omit additional instructions. Live reviews and previews use the reviewing desktop’s display language (English or Japanese). Both apps write the resolved language to `local/approval-language` on startup. The Mac app also updates it when display settings are saved. Restart the Linux app after changing languages. Without that preference, the reviewer uses English. Existing explanations keep their original language. Local exclusions, missing credentials, invalid output, changed settings and timeouts can also require manual review. The explanation is advisory. Check the original command before approving.

The legacy OpenAI-compatible presets retain their separate evidence requirements and do not initiate model calls in a standard installation. The [original HTTP design](auto-approval.md) describes those requirements.

Judge credentials are managed on the owner machine through the local UI connection or `shiori config judge-key`. The configuration stores an opaque reference bound to the exact preset and base URL; changing the global destination clears that binding. A project destination override cannot use a key bound to another destination. Settings responses never include keys or references. The configured indicator reports a matching stored binding without accessing the credential store; it does not verify that the credential remains available. A deletion error means the binding was cleared or replaced but the old credential may still exist in the credential store. A failed settings write after credential creation may leave an unused credential. Custom destinations require their own bound credential. External modifications do not participate in Shiori's state lock; changes are detected at validation boundaries, and data already transmitted cannot be recalled. See [the design](auto-approval.md) for the remaining rollout requirements.

### Status and outcome review

The paired iPhone displays read-only global status. Availability indicates an enabled session configuration. Use Test on the desktop to check the actual provider login and response.

If a sent approval cannot be matched to a confirmed provider result, the session shows an unknown-outcome banner instead of the normal crash-recovery resume actions. Review outcomes walks the unresolved requests one by one, shows the recorded state, and requires you to check the actual operation result before confirming each request; an unconfirmed request stays unresolved. These sessions are excluded from bulk resume, and ordinary resume or dismissing the banner does not clear them. The session never restarts automatically.

Approval history shows matched rule lines (global rules first, then project additions), or the review model, latency and reason when a model was consulted. The model decision and execution status are separate. A sent response does not prove the command finished. Manual requests can include the full command and an explanation.

Model approvals use fixed reason categories and recognized public model names. Custom model identifiers are hidden. Only a small set of normalized commands is recorded in full. For other commands, the audit shows recognized command names with `…` in place of private arguments. These partial descriptions are excluded from rule matching and suggestions. Older entries may lack these details.

For Codex models that use strict code mode, set `SHIORI_CODEX_COMPUTER_USE=1` in the Shiori process environment to opt into the corresponding Codex tool setting. It changes how that run exposes eligible third-party MCP tools as well as Computer Use.

## Completion webhooks

To send notifications when a CLI-initiated turn waits for approval and when it ends, pass `--notify` to `shiori run` and configure an endpoint in `local/config.json`. Use `--notify-webhook URL` to opt in and override the destination for that turn. A configured project endpoint takes precedence over the global endpoint. Project keys use the normalized repository key or the legacy absolute working directory.

```json
{
  "webhook": {
    "url": "https://example.invalid/shiori",
    "keychainService": "shiori-webhook",
    "projects": { "example/demo": "https://example.invalid/demo" }
  }
}
```

Completion notifications (including `completed`, `error` and `stopped`) include `finalText` when the turn produced reply text. This field contains the first 4,096 UTF-8 bytes at most, ending on a character boundary. If `truncated` is true, use `shiori show ID --json` and match `turnId` to retrieve the full reply. When present, `prUrls` lists distinct GitHub pull request URLs in order of appearance in the full reply, including links beyond the cutoff. Approval requests omit all three fields.

The sender uses `SHIORI_WEBHOOK_SECRET` first, then the configured macOS Keychain item or Linux Secret Service item. Store the token in the Keychain by supplying it interactively:

```sh
security add-generic-password -a "$USER" -s shiori-webhook -w
```

On Linux, store the token interactively in an unlocked Secret Service keyring (the service attribute must match `keychainService`):

```sh
secret-tool store --label="Shiori webhook" service shiori-webhook
```

The user service needs access to the Secret Service D-Bus session and unlocked keyring. Missing `secret-tool` or an unavailable item leaves the secret unset.

HTTPS is the standard transport. The Go CLI also accepts HTTP when the destination is a verified Tailnet IP and the connection can go directly from the local Tailscale IP. The JSON uses `status: "waiting_permission"` for an approval request, with `permission.requestId`, `permission.title`, optional `permission.command`, and `permission.options` (option ID, name, and kind). The top-level `cwd` is the session working directory. Approval and completion payloads identify the session with `sessionId` and report its state in `sessionStatus`. Each request ID is attempted once per turn; delivery failures do not change the run result. Approval titles, commands, project paths, and completion details can contain sensitive data, so configure only a trusted destination. Environment variables and provider metadata are not added to the payload. The optional destination override is kept locally until completion handling. See [what a webhook contains](privacy.md#network-access).

## Quota display

The desktop quota panels use the Go core's built-in quota reader. Codex, Antigravity, and Grok Build (`grok usage --json`) use their own tooling or locally available quota data. If live Grok Build usage is unavailable, Shiori falls back to the optional Grok Bot cache at `$XDG_STATE_HOME/ai-quota/grokbot.json` (default `~/.local/state/ai-quota/grokbot.json`).

OpenCode Go quota requests use the key in `local/config.json`, then `OPENCODE_API_KEY`, then the OpenCode CLI's credential file when neither explicit setting exists. Add or remove a key in the desktop quota panel or configure it as follows:

```json
{
  "opencodeGo": {
    "apiKey": "<OPEN_CODE_GO_API_KEY>"
  }
}
```

The key is used for quota checks. Pi manages model discovery and the credentials for running an agent. To use your own quota reader, set `SHIORI_QUOTA_BIN` to an executable that accepts `--json` and optional `--only TOOL`.
