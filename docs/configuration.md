# Configuration

Shiori uses the agent CLI already installed on your machine. Choose one provider to get started. See its CLI documentation for account and authentication setup.

## Providers

| Provider | Executable | Override |
| --- | --- | --- |
| Codex | `codex` | `SHIORI_CODEX_BIN` |
| Claude Code | `claude` | `SHIORI_CLAUDE_BIN` |
| Cursor | `cursor-agent` or `agent` | `SHIORI_CURSOR_BIN` |
| Pi | `pi` | `SHIORI_PI_BIN` |
| Antigravity | `agy` with ACP support | `SHIORI_AGY_BIN` |

Shiori also looks for Antigravity in Homebrew's standard executable directory and Cursor in `~/.local/bin`. Set `SHIORI_DISABLED_PROVIDERS` to a comma-separated list of provider IDs to disable them. Existing sessions remain available to read.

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

- MCP rules for Codex match the exact server and tool name and apply to every argument the tool accepts. Computer Use and requests for user input have separate approval paths.
- Shell rules for Codex and Antigravity match the full command text using Go regular expressions. Every command in a pipeline or conditional list must match. Redirection, command substitution, and other unsupported syntax require manual approval.
- Shell rules apply across working directories, including requests to rerun commands outside the Codex sandbox. Automatic decisions are recorded in the session history.

For Codex models that use strict code mode, set `SHIORI_CODEX_COMPUTER_USE=1` in the Shiori process environment to opt into the corresponding Codex tool setting. It changes how that run exposes eligible third-party MCP tools as well as Computer Use.

## Completion webhooks

To send a notification after a CLI-initiated turn, pass `--notify` to `shiori run` and configure an endpoint in `local/config.json`. Use `--notify-webhook URL` to opt in and override the destination for that turn. A configured project endpoint takes precedence over the global endpoint. Project keys use the normalized repository key or the legacy absolute working directory.

```json
{
  "webhook": {
    "url": "https://example.invalid/shiori",
    "keychainService": "shiori-webhook",
    "projects": { "example/demo": "https://example.invalid/demo" }
  }
}
```

The sender uses `SHIORI_WEBHOOK_SECRET` or falls back to the configured macOS Keychain item. Store the token in the Keychain by supplying it interactively:

```sh
security add-generic-password -a "$USER" -s shiori-webhook -w
```

HTTPS is the standard transport. The Go CLI also accepts HTTP when the destination is a verified Tailnet IP and the connection can go directly from the local Tailscale IP. A notification failure does not change the run result. The optional destination override is kept locally until completion handling. See [what a webhook contains](privacy.md#network-access).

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
