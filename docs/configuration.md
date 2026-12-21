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

On macOS, a saved path in **Settings → Provider CLIs → Provider Executables** takes precedence over the environment variable above. Clear the field and save to use the variable again. When both are unset, Shiori uses its usual executable search. Overrides live in `local/provider-paths.json` under the state directory and apply to new launches on that machine, including the daemon and CLI.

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

`shiori daemon` runs under launchd on macOS and systemd --user on Linux. The service does not inherit variables from your interactive shell. `shiori daemon install` writes `HOME`, `PATH`, the state directory, and a fixed list of non-secret settings (`SHIORI_*_BIN`, `CODEX_HOME`, `GROK_HOME`, `XDG_STATE_HOME`, and the disabled-provider and archive settings) into the plist or systemd unit. On Linux, install enables and starts the user service; uninstall disables and removes it. It does not copy provider credentials such as `XAI_API_KEY` or `CURSOR_API_KEY`.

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

Choose a permission mode per session in the Mac app. A provider's default mode can be set under Settings or in the `defaultPermissionModes` object in `local/config.json`. The default is to inherit the provider's settings. Read-only and plan modes take precedence when starting a child, and bypass modes cannot be set as provider defaults.

For Antigravity, the available modes include inherited settings, plan, accept edits, auto, sandboxed approvals, and Turbo. Turbo skips permission prompts and runs without the Antigravity sandbox. Choose modes appropriate to the files and actions you are allowing.

Use **Settings → Auto-approval** to edit global allow rules and additional project rules. Each line starts with a literal operation type (`shell`, `mcp`, or `tool`) and a space. The remaining Go regular expression must match the entire body of that operation. The Mac app and CLI use saved rules on subsequent turns.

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
- Every command in a pipeline or conditional list must match, including commands inside literal `bash -c` scripts. Dynamic expansion, redirection and directory changes require review. A broad shell rule can also authorize running outside the Codex sandbox.
- Local checks distinguish literal text from actions in common commands. A search such as `git log --grep push` and a title such as `gh pr create --title push` still need an allow rule or model approval. A merge such as `gh -R example/demo pr merge` always requires review. Unrecognized argument roles are checked conservatively.
- MCP operations use `mcp SERVER TOOL JSON`. The example accepts all arguments, including requests for approval history. Other tools use `tool NAME JSON`. Keys are sorted and unavailable arguments appear as `null`. Computer Use and requests for user input have separate approval paths.
- Existing exact commands, command expressions and MCP entries are converted to typed rules in the editor. Saving replaces the old lists. Global rules apply in every directory. Project additions require a unique project match.
- Shiori scans incoming approval arguments and decoded shell arguments locally with the built-in Gitleaks rules before automatic approval. A detection requires manual review, hides the arguments from approval history and excludes them from model review and suggestions. Detection is best effort. It does not sanitize the original provider session, user messages or all tool output.
- On Mac, **Recent approvals across all sessions** shows the latest 100 approval records, newest first. Use this list to edit one suggestion or generate a combined list from displayed manual approvals that do not match the current rules. Duplicate suggestions appear once. Suggestions can generalize IDs and file names, including Japanese names and names with spaces. File patterns preserve directories, suffixes and argument boundaries. For `cp -n` from a `shiori-desktop.XXXXXX` directory under `/tmp` or `/private/tmp`, the six random characters can vary. Executable paths stay literal.
- Shell suggestions can match different counts for `head`, `tail` and `git log`, print ranges for `sed -n`, search terms and context counts for `rg`, and branch names under the same prefix for `git switch -c`. A `git add` pattern can match one or more consecutive files in each listed directory with the same suffix. A `git commit` using only `-m` accepts one or more messages with arbitrary text, including trailers. Review the preview before saving.
- **Organize with AI** appears in the suggestion editor for multiple rules with an enabled, saved session review model and provider consent. It runs only on click. The displayed provider receives related, locally generated shell patterns (which can include paths and literal arguments) from the selection across sessions. The core skips secrets and excluded operations, and keeps custom edits, MCP calls, tool calls and denied records local. HTTP review endpoints do not support this action.
- The model returns groups of candidate IDs. Shiori builds the expressions locally. A grouped `git add` permits any combination and order of the listed directory and suffix pairs. Groups of `git diff`, `git log`, `rg`, `sed -n`, `head`, `tail` or `cut` preserve the original alternatives. A malformed grouping, lost match or newly matched denial in recent history leaves the draft unchanged. Inspect the changes or restore the original suggestions before adding them. Nothing is saved automatically.
- Review the patterns, previously denied matches and selected project before adding rules to the form and saving. Counts describe pattern matches only. Exclusions and runtime checks still apply.
- In a session, request `read_session` with `approvals: true` to review that session’s history and propose rules. The MCP tool cannot save settings.
- Provider-side decisions that never reach Shiori have no Shiori approval entry. Only new requests with structured approval records appear. Some model approvals omit command details for privacy.

### Reading a shell approval on Mac

The approval card separates the provider’s explanation of why it needs permission from the actions Shiori recognizes and the reason automatic approval stopped. Shiori shows a purpose when it recognizes one. Missing explanations are not guessed. The original command remains available for review.

For the first literal script path, Shiori can inspect a regular file up to 16 KiB in the working directory or its subdirectories. A short opening comment is labeled as the author’s description. Shell scripts use the shell parser. Python, Ruby, JavaScript and Perl use hints from common library calls. For user-owned scripts directly in the system temporary directory, only fixed action labels are shown. Unreadable, oversized or potentially sensitive scripts have no preview.

These hints can miss actions or describe code that never runs. They are a snapshot, not an execution guarantee. Shiori does not run a script to describe it or send its contents to the approval model. The displayed context is part of the session history and does not grant permissions.

### Model-assisted approval settings

Open **Settings → Auto-approval** on the Mac. Use **Save** to store the rules and model settings together. The default permission mode stays under Permissions & Approvals.

1. Choose **Session provider** and pick a model and, where supported, reasoning effort. The reviewer uses a separate one-shot Codex, Claude Code or Pi CLI invocation with tools disabled. The CLI must be installed and authenticated on the machine running the command. Grok Build and Antigravity are unavailable as reviewers.
2. Set any exclusions and policy notes. A project can override the enabled switch and exclusion list. Its policy notes follow the global notes. Use exclusions for mandatory manual review. Notes only influence model decisions.
3. Enable model review and confirm the destination. Shiori asks again when you re-enable review or change providers or API endpoints. Switching models within the same provider keeps your consent. Eligible commands, MCP and CLI tool names and arguments, and your notes leave the machine. A model can misclassify an operation, and accepting a request may lift sandbox restrictions. Only enable review for trusted projects.
4. **Test** evaluates the current draft without executing the command or saving changes. It may use your subscription. Start with a synthetic command like `git status --short`. For a push, select the registered project to check its current branch against open GitHub PRs. Save when ready and start a new turn.

Shiori uses the same rules for supported requests from Codex, Antigravity, Claude Code, Pi and Grok Build. Pi and Grok Build use [pre-tool hooks](providers.md) when approval rules, exclusions or session review are configured. The tools available to a session still depend on the provider and permission mode.

Try `mcp shiori read_session {"session":"#152"}` or `tool Read {"file_path":"README.md"}` in **Test**. Model review needs a structured tool identity, an object of arguments and an unambiguous request. Codex MCP review needs a call ID. Antigravity MCP review needs an explicit server and tool name. Display titles alone cannot trigger a model call. Missing arguments, recognized file body, prompt, credential and embedded command fields stay out of model review. A matching static rule can still apply. Tool names and argument keys follow the provider's spelling. Model-approved tool calls omit arguments in the audit.

Codex local shell requests can include a start time and a proposed policy amendment. Shiori only grants one-time approval. Unknown metadata and unverified environments require manual approval. A command in a temporary Git worktree can use the registered session project's rules when Git links both checkouts to the same repository and the worktree is not registered as another project. Shiori verifies the link again before sending a model decision, checks exclusions against both directories and evaluates pushes from the command directory. A separate clone with the same remote does not qualify.

For shell commands, exclusions match the script, individual commands and working directories. Shiori rejects unsupported syntax, apparent secrets and unverified pushes before static approval or model review. A static match needs no model. Otherwise an enabled session reviewer can consider literal commands, pipelines and conditional lists in a uniquely registered worktree. Additional directories must be registered and approved for that project. The default policy favors routine tests, builds, local commits and PR creation. The default timeout is 30 seconds and minimum confidence is 0.95. Neither the checks nor the model can guarantee what a script, alias or hook will do.

For a direct Git push, use one explicit refspec such as `git push -u origin refs/heads/feature/example:refs/heads/feature/example`. The source must be the current branch. The same branch name must be used on `origin`, whose push URL must match the registered GitHub repository. Main, master, the known default branch, force pushes, deletions and mismatched refs require manual review.

- For a first push, Shiori accepts local evidence that the branch was created during this session and has no matching origin tracking ref. Git metadata alone cannot prove authorship or remote branch absence.
- For other pushes, including branches from previous sessions, Shiori uses the signed-in GitHub CLI (`gh`) to read the registered repository’s default branch and open PRs. It compares branch names locally. The PR must belong to the signed-in user and originate in the same repository. Drafts qualify. Forks, lookup failures and timeouts require manual review.
- After verification, a matching allow rule or a model approval is still required. Shiori checks the PR again after model approval. The settings test has no session creation time, so it requires an existing PR and never executes the push.

The Mac approval card shows the review summary and reason when the model asks for a human decision. Live reviews and previews request explanations in the reviewing Mac’s display language (English or Japanese). The app writes the resolved language to `local/approval-language` on startup and when display settings are saved. Without that preference, the reviewer follows the language of the policy notes. Existing explanations keep their original language. Local exclusions, missing credentials, invalid output, changed settings and timeouts can also require manual review. The explanation is advisory. Check the original command before approving.

The legacy OpenAI-compatible presets retain their separate evidence requirements and do not initiate model calls in a standard installation. The [original HTTP design](auto-approval.md) describes those requirements.

Judge credentials are managed on the owner machine through the local UI connection. The configuration stores an opaque reference bound to the exact preset and base URL; changing the global destination clears that binding. A project destination override cannot use a key bound to another destination. Settings responses never include keys or references. The configured indicator reports a matching stored binding without accessing the credential store; it does not verify that the credential remains available. A deletion error means the binding was cleared or replaced but the old credential may still exist in the credential store. A failed settings write after credential creation may leave an unused credential. Custom destinations require their own bound credential. External modifications do not participate in Shiori's state lock; changes are detected at validation boundaries, and data already transmitted cannot be recalled. See [the design](auto-approval.md) for the remaining rollout requirements.

### Status and outcome review

The paired iPhone displays read-only global status. Availability indicates an enabled session configuration. Use Test on the Mac to check the actual provider login and response.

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

The Mac app's quota panel uses the Go core's built-in quota reader. Codex, Antigravity, and Grok Build (`grok usage --json`) use their own tooling or locally available quota data. If live Grok Build usage is unavailable, Shiori falls back to the optional Grok Bot cache at `$XDG_STATE_HOME/ai-quota/grokbot.json` (default `~/.local/state/ai-quota/grokbot.json`).

OpenCode Go quota requests use the key in `local/config.json`, then `OPENCODE_API_KEY`, then the OpenCode CLI's credential file when neither explicit setting exists. Add or remove a key in the Mac quota panel or configure it as follows:

```json
{
  "opencodeGo": {
    "apiKey": "<OPEN_CODE_GO_API_KEY>"
  }
}
```

The key is used for quota checks. Pi manages model discovery and the credentials for running an agent. To use your own quota reader, set `SHIORI_QUOTA_BIN` to an executable that accepts `--json` and optional `--only TOOL`.
