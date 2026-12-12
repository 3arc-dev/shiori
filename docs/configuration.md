# Configuration

Shiori uses the agent CLI already installed on your machine. Choose one provider to get started. See its CLI documentation for account and authentication setup.

## Providers

For communication protocols, permission mappings, and session behavior, see [Provider interfaces](providers.md).

| Provider | Executable | Override |
| --- | --- | --- |
| Codex | `codex` | `SHIORI_CODEX_BIN` |
| Claude Code | `claude` | `SHIORI_CLAUDE_BIN` |
| Cursor | `cursor-agent` or `agent` | `SHIORI_CURSOR_BIN` |
| Pi | `pi` | `SHIORI_PI_BIN` |
| Antigravity | `agy` with ACP support | `SHIORI_AGY_BIN` |

Shiori also looks for Antigravity in Homebrew's standard executable directory and Cursor in `~/.local/bin`. Set `SHIORI_DISABLED_PROVIDERS` to a comma-separated list of provider IDs to disable them. Existing sessions remain available to read.

## Daemon environment

`shiori daemon` runs under launchd on macOS and systemd --user on Linux. The service does not inherit variables from your interactive shell. `shiori daemon install` writes `HOME`, `PATH`, the state directory, and a fixed list of non-secret settings (`SHIORI_*_BIN`, `CODEX_HOME`, `XDG_STATE_HOME`, and the disabled-provider and archive settings) into the plist or systemd unit. On Linux, install enables and starts the user service; uninstall disables and removes it. It does not copy provider credentials such as `CURSOR_API_KEY`.

If a Cursor run started by the daemon fails with `Authentication required` / `errorKind=auth`, the Cursor CLI has no credentials in that process. Run `agent login` in a terminal. That stores credentials for your user account, and the daemon can use them because the service sets `HOME`. Do not put the API key in the LaunchAgent plist or systemd unit.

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

The file is read when a provider CLI starts. It accepts `KEY=VALUE` lines, optional `export`, and `#` comments. Only these variables are loaded, and only when the process does not already have them: `CURSOR_API_KEY`, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `OPENCODE_API_KEY`, `GEMINI_API_KEY`, and `GOOGLE_API_KEY`. The path must be absolute. The file must be a regular file owned by the current user with mode `0600`. Symlinks, group or world permissions, and other variable names are rejected. A rejected file fails the run with `errorKind=internal` and does not include the file contents in the error. Completion hooks and git commands do not receive these variables.

## Permissions

Choose a permission mode per thread in the Mac app. A provider's default mode can be set under Settings or in the `defaultPermissionModes` object in `local/config.json`. The default is to inherit the provider's settings. Read-only and plan modes take precedence when starting a child, and bypass modes cannot be set as provider defaults.

For Antigravity, the available modes include inherited settings, plan, accept edits, auto, sandboxed approvals, and Turbo. Turbo skips permission prompts and runs without the Antigravity sandbox. Choose modes appropriate to the files and actions you are allowing.

Configure automatic approvals in Settings or with `autoApprove` in `local/config.json`. The Mac app and CLI use these rules on subsequent turns.

```json
{
  "autoApprove": {
    "mcp": [{ "server": "shiori", "tool": "read_session" }],
    "commands": ["git status --short"]
  }
}
```

- MCP rules for Codex match the exact server and tool name, but they are inert in this release: MCP tool approvals, Computer Use and user input requests have separate approval paths that are never auto-approved.
- Shell rules for Codex and Antigravity match the full command text using Go regular expressions. Every command in a pipeline or conditional list must match. Redirection, command substitution, and other unsupported syntax cannot be auto-approved; they are published as masked cards whose only exposed choices are denial.

Shell rules are evaluated by the mandatory whole-invocation guard, which is integrated into Codex and Antigravity shell approval handling and runs before static, MCP and turn-scoped approvals. The guard recognizes only exact `pwd`, `git status --short`, `git diff --no-ext-diff --no-textconv`, `go test ./...`, `go build ./...` and `git commit --no-edit` invocations, and a static or model-assisted decision additionally requires an enabled evidence record matching the observed provider, executable, sandbox and configuration; test, build and commit static rules also require an exact invocation, and model routing requires a registered candidate. In this release no production isolation observation is registered, so nothing is automatically approved and no request is sent to a model. Unrecognized commands — including pipelines, conditional chains and wrappers — are published as masked cards that expose only denial choices: a human cannot approve them, and a masked card without a denial option is cancelled. Only unmasked eligible commands permit a human allow choice. See [the design](auto-approval.md) for the required evidence and rollout gates.

### Model-assisted approval settings

The local UI can configure `autoApprove.judge` independently of existing approval rules. It defaults to disabled, with a five-second timeout and a 0.95 confidence threshold. Project overrides are keyed by registered project ID; exclusions are regular expressions. Candidate and evidence records are local settings and do not themselves grant approval. Phase 0 verification and the remaining approval safeguards are required before model-assisted decisions can be enabled in practice. The settings interface does not itself send requests to a model; judging runs in the execution owner and, in this release, no request reaches a model because the guard has no verified isolation observation.

Judge credentials are managed on the owner machine through the local UI connection. The configuration stores an opaque reference bound to the exact preset and base URL; changing the global destination clears that binding. A project destination override cannot use a key bound to another destination. Settings responses never include keys or references. The configured indicator reports a matching stored binding without accessing the credential store; it does not verify that the credential remains available. A deletion error means the binding was cleared or replaced but the old credential may still exist in the credential store. A failed settings write after credential creation may leave an unused credential. Custom destinations require their own bound credential. External modifications do not participate in Shiori's state lock; changes are detected at validation boundaries, and data already transmitted cannot be recalled. See [the design](auto-approval.md) for the remaining rollout requirements.

### Status and outcome review

Status is a read-only enabled/available indicator on the Mac and, over the paired connection, on the iPhone Settings screen (no editing or key entry there). `available` is fixed to false in this release because no provider has passed verification, so judging stays inert even when enabled.

If a sent approval cannot be matched to a confirmed provider result, the thread shows an unknown-outcome banner instead of the normal crash-recovery resume actions. Review outcomes walks the unresolved requests one by one, shows the recorded state, and requires you to check the actual operation result before confirming each request; an unconfirmed request stays unresolved. These threads are excluded from bulk resume, and ordinary resume or dismissing the banner does not clear them. The session never restarts automatically.

Decided model audits and masked approval cards are sanitized in history and in the Mac and iPhone clients: masked cards carry no command and only denial options, model names outside the public allowlist are shown as redacted, and no model audit is written to history in this release.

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

The sender uses `SHIORI_WEBHOOK_SECRET` first, then the configured macOS Keychain item or Linux Secret Service item. Store the token in the Keychain by supplying it interactively:

```sh
security add-generic-password -a "$USER" -s shiori-webhook -w
```

On Linux, store the token interactively in an unlocked Secret Service keyring (the service attribute must match `keychainService`):

```sh
secret-tool store --label="Shiori webhook" service shiori-webhook
```

The user service needs access to the Secret Service D-Bus session and unlocked keyring. Missing `secret-tool` or an unavailable item leaves the secret unset.

HTTPS is the standard transport. The Go CLI also accepts HTTP when the destination is a verified Tailnet IP and the connection can go directly from the local Tailscale IP. The JSON uses `status: "waiting_permission"` for an approval request, with `permission.requestId`, `permission.title`, optional `permission.command`, and `permission.options` (option ID, name, and kind). A masked request includes `permission.masked: true` and only denial options. The top-level `cwd` is the thread working directory. Completion payloads retain their existing status and fields. Each request ID is attempted once per turn; delivery failures do not change the run result. Project paths and completion details can contain sensitive data, so configure only a trusted destination. Environment variables and provider metadata are not added to the payload. The optional destination override is kept locally until completion handling. See [what a webhook contains](privacy.md#network-access).

## Quota display

The Mac app's quota panel uses the bundled Ruby reader. Codex and Antigravity use their own tooling or locally available quota data. For Cursor, Shiori reads the optional Grok Bot cache at `$XDG_STATE_HOME/ai-quota/grokbot.json` (default `~/.local/state/ai-quota/grokbot.json`). It does not retrieve the Cursor credential or call the dashboard as a signed-in client.

OpenCode Go quota requests use the key in `local/config.json`, then `OPENCODE_API_KEY`, then the OpenCode CLI's credential file when neither explicit setting exists. Add or remove a key in the Mac quota panel or configure it as follows:

```json
{
  "opencodeGo": {
    "apiKey": "<OPEN_CODE_GO_API_KEY>"
  }
}
```

The key is used for quota checks. Pi manages model discovery and the credentials for running an agent. To use your own quota reader, set `SHIORI_QUOTA_BIN` to an executable that accepts `--json` and optional `--only TOOL`.
