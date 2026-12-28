# Provider interfaces

Shiori runs installed provider CLIs and translates their output into its own session events. This page describes the current implementation, not a promise that every CLI version supports every feature. For installation, credentials, defaults, and examples, see [Configuration](configuration.md).

## Comparison

| Provider ID | Executable (override) | Transport | Interactive approval | Active-turn instruction | Stop | Resume | Shiori MCP / subsessions |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `codex` | `codex` (`SHIORI_CODEX_BIN`) | `app-server`, newline-delimited JSON-RPC over stdio | Yes, for supported requests | `turn/steer` in the current turn | Cancel process group | `thread/resume` | App-server config |
| `agy` | `agy` (`SHIORI_AGY_BIN`) | ACP JSON-RPC over stdio | Yes, `session/request_permission` | Interrupt and start a new turn | `session/cancel`, then process termination if needed | `session/load`, with limited fallback | ACP session configuration |
| `claude` | `claude` (`SHIORI_CLAUDE_BIN`) | CLI stream JSON lines | PermissionRequest hook | Interrupt and start a new turn | Process group signals | `--resume` | `--mcp-config` and a per-run hook |
| `cursor` | `grok` (`SHIORI_GROK_BIN`) | CLI streaming messages JSON lines | PreToolUse plugin when configured | Interrupt and start a new turn | Process group signals | `--resume` | Temporary plugin (`.mcp.json`; hooks-only on daemon route) |
| `pi` | `pi` (`SHIORI_PI_BIN`) | CLI JSON lines | tool_call extension when configured | Interrupt and start a new turn | Process group signals | `--session-id` | Temporary extension; requires Pi MCP registration API |

`waiting_permission` is used for supported requests from all five providers. For Pi and Grok Build, Shiori installs pre-tool checks when a rule, an exclusion or session review applies at turn start. These checks can also prompt for calls that would normally run silently. The provider retains its own permission checks. Queued messages can also wait for a later turn. Explicitly steering a queued message on a non-Codex UI run cancels the current turn and starts the queued one after it stops. Codex uses an in-turn request, including for eligible queued subsession results.

For CLI providers and Codex, cancellation sends `SIGINT` to the process group, followed by `SIGTERM` after two seconds and `SIGKILL` after three seconds if needed. For agy, Shiori sends ACP `session/cancel` during a prompt and gives it three seconds before cancelling the process; process-group termination then follows. These mechanisms are implemented in [`internal/app/ui.go`](../internal/app/ui.go), [`internal/app/acp.go`](../internal/app/acp.go), and [`internal/runner/stop.go`](../internal/runner/stop.go).

## Common behavior

Each run uses the session's working directory. Provider session IDs are saved separately from the Shiori session ID. A same-provider follow-up resumes that provider session; changing providers starts a different provider session with recent Shiori conversation context. Events are normalized into text, thoughts, tool activity, usage, errors, and, where supported, permission requests. Unrecognized CLI JSON lines are retained as raw events. See [`internal/provider/provider.go`](../internal/provider/provider.go), [`internal/provider/codex_appserver.go`](../internal/provider/codex_appserver.go), and [`internal/app/acp.go`](../internal/app/acp.go).

The default permission mode is `inherit`. The legacy values `ask` and `read_only` resolve to `inherit` for all providers; `allow_all` resolves to `inherit` except for agy. These names should not be interpreted as the corresponding provider's explicit read-only or approval mode. Read-only and plan modes take precedence when selecting a subsession's mode; cross-provider handoffs otherwise use the destination default. The allowed values and mappings are defined in [`internal/domain/types.go`](../internal/domain/types.go).

Shiori starts a local stdio MCP server for a run and supplies it to each provider as described below. Its tools include `read_session`, `wait_subsessions`, and, when the run is eligible, `spawn_subsession` and `create_draft`. Availability depends on the run and permission mode; provider support does not guarantee the model will call a tool. Subsession results are queued back to the parent. For implementation and verification limits, see [Subsession design](subsession-design.md) and [verification](subsession-implementation-review.md).

Provider processes inherit Shiori's environment with `SHIORI_WEBHOOK_SECRET` removed. An optional daemon provider environment file supplies only allowlisted API keys when the inherited value is empty; see [Daemon environment](configuration.md#daemon-environment). Authentication itself is managed by the installed provider CLI or its environment. Binary overrides apply to provider execution and do not necessarily apply to separate quota readers.

## Model-specific reasoning effort

The Mac editor and handoff sheet show the levels available for the selected model. A new Mac session keeps the current effort when the model supports it. The model picker remembers the last effort sent with each recent provider and model. Other models start with the reported default. Existing drafts keep their supported selections. The **Default** option leaves the choice to the provider. Models without effort controls have no picker.

- Codex reports levels and defaults through `model/list` or its local model cache.
- Pi lists available models through a temporary RPC extension. It uses Pi's thinking helpers to apply per-model and global settings to the supported levels.
- When a Claude Code alias such as `opus` points to a versioned model, the picker shows the alias once and omits the matching fixed ID, including copies from Pi. Default remains a separate choice. Older versions remain selectable when listed separately. Shiori reads the applied effort after selecting each model in a temporary session. Additional IDs without capability information remain selectable.
- Grok Build lists models with `grok models`. Shiori reads the available levels and standard defaults for those IDs from `$GROK_HOME/agent-host/models_cache.json` (by default under `~/.grok`). Without matching metadata the model remains selectable and the picker stays hidden. The chosen effort is passed separately from the model ID.
- Antigravity encodes effort in model IDs. Shiori groups the listed variants, keeps Fast variants separate, and sends the exact selected ID. If there is no default or unsuffixed ID, Shiori prefers High, then Medium, then the first available level.

## Codex (`codex`)

Shiori launches `codex app-server`, initializes JSON-RPC, then sends `thread/start` or `thread/resume` and `turn/start`. Model, reasoning effort and fast tier are sent unchanged in the request. Additional directories are sent with the working directory as `runtimeWorkspaceRoots`. Images are written to temporary JPEG files and supplied as `localImage` inputs, including on `turn/steer`.

App-server notifications become text and reasoning deltas, tool events, token usage, completion and errors. Shiori handles supported server-initiated approval and elicitation requests, including MCP and user input. The granular approval policy enables sandbox approval only when shell auto-approval rules are configured; rules, skill approval and permission escalation requests are disabled, while MCP elicitations are enabled. See [Permissions](configuration.md#permissions) for auto-approval behavior and the optional Computer Use setting.

| Mode | App-server `sandbox` |
| --- | --- |
| `inherit` | Omitted; provider setting applies |
| `sandbox_read_only` | `read-only` |
| `sandbox_workspace_write` | `workspace-write` |
| `sandbox_danger_full_access` | `danger-full-access` |

Shiori injects its MCP server as `mcp_servers.shiori` in the thread configuration. `turn/steer` uses the active thread and expected turn ID; it does not cancel that turn. The separate `codex exec --json` command builder exists in the code, but normal Shiori CLI and UI execution dispatches Codex through app-server.

## Antigravity (`agy`)

Shiori launches `agy acp --disable-telemetry`, adding `--add-dir DIR` for each additional directory. If no override is set, the executable resolver checks the standard Homebrew location before `agy` on `PATH`. ACP initialization advertises no client filesystem or terminal capabilities. Shiori sends `session/new` or `session/load`, optional `session/set_model` and `session/set_mode`, then `session/prompt`. A running UI ACP process can be reused. If loading is unsupported or the previous session is reported missing in the recognized forms, Shiori creates a new session; other load errors fail the run.

ACP `session/update` messages become text, thought, tool, usage, title and available-command events. `session/request_permission` is relayed to Shiori's approval interface. Image attachments are base64 JPEG prompt blocks and require the agent to advertise image support. The MCP server is supplied in `mcpServers` when creating or loading the session.

| Mode | Mapping |
| --- | --- |
| `inherit`, legacy `ask`, `read_only` | No explicit ACP mode |
| `agy_plan` | `session/set_mode` to `plan` |
| `agy_accept_edits` | `session/set_mode` to `accept-edits` |
| `agy_auto` | `session/set_mode` to `auto` |
| `allow_all` | Launch with `--sandbox --dangerously-skip-permissions` |
| `agy_turbo` | Launch with `--dangerously-skip-permissions`, without `--sandbox` |

Changing back to inherited mode restores the session's reported default mode, or `default` if none was reported.

## Claude Code (`claude`)

The base command is `claude -p --output-format stream-json --verbose --include-partial-messages`. Shiori adds `--model`, `--effort`, repeated `--add-dir`, and `--resume` when applicable. Plain prompts go to stdin; with images, `--input-format stream-json` is added and stdin contains a user message with base64 JPEG blocks and text.

`stream_event`, assistant, user and result records are converted to streamed text, thoughts, tool events, usage and errors. `inherit` adds no permission flag. The explicit mappings are `claude_plan` to `--permission-mode plan`, `claude_accept_edits` to `acceptEdits`, `claude_auto` to `auto`, `claude_dont_ask` to `dontAsk`, and `claude_bypass` to `bypassPermissions`.

Shiori passes an inline `--mcp-config` and installs a per-run `PermissionRequest` hook with `--settings`. Requests sent by Claude Code are checked against the shared approval rules and routed back through a private local socket. A missing or failed hook response from the core yields a denial. Tools Claude already allows do not trigger this hook. Shiori MCP tools keep their own permission checks.

## Grok Build (`cursor`)

The base command is `grok -p --output-format streaming-messages-json --include-partial-messages --no-auto-update --trust --cwd CWD`, with optional `--model`, `--reasoning-effort`, and either `--resume` or repeated `--add-dir`. Without an override (`SHIORI_GROK_BIN`), Shiori searches `grok` on `PATH`, then executable `~/.grok/bin/grok` and `~/.local/bin/grok`. Because unified `grok` rejects `--add-dir` together with `--resume`, Shiori passes `--add-dir` only when starting a new session; resumed sessions retain their original directories. Temporary JPEG image paths are listed in the stdin prompt and, on a new session, their parent directories are added with `--add-dir`.

The stream parser handles unified `grok`'s `streaming-messages-json` events (`system`, `stream_event`, `assistant`, `user`, `result`) as well as `stream-json` events (`thinking`, `tool_call`, `retry`, `assistant`, `result`, `error`). If Grok Build rejects a tool and produces neither another tool result nor answer text, Shiori reports an error. `inherit` adds no permission flag; `cursor_ask` maps to `--mode ask`, `cursor_plan` to `--permission-mode plan`, `cursor_sandbox` to `--always-approve --sandbox enabled`, and `cursor_force` to `--always-approve`. Legacy `cursor-agent` sessions that unified `grok` reports as missing (`No session found with ID`) keep their Shiori history intact and surface an explanation suggesting a new session or handoff.

When approval checks are active, Shiori adds `--no-leader` so the current run loads its own plugin. Its `PreToolUse` hook blocks a denied request or a hook failure. A Shiori allow decision still leaves Grok Build’s own checks in effect.

Shiori supplies its MCP server using a temporary plugin directory (`.mcp.json`, plus legacy `.cursor-plugin/plugin.json` and `mcp.json`) via `--plugin-dir`. Note that on `grok` 2.x's daemon route (Cursor account login), `--plugin-dir` currently loads only hooks and does not load plugin MCP servers; Shiori MCP tools and subsession delegation from Grok Build require a route where `--plugin-dir` loads `.mcp.json`. Grok Build authentication in a daemon may differ from an interactive shell; see [Daemon environment](configuration.md#daemon-environment).

## Pi (`pi`)

The base command is `pi --mode json -p --session-id ID`, with optional `--model` and `--thinking`. Shiori creates the initial session ID and reuses it for follow-ups. Additional directories are described in `--append-system-prompt`; this is prompt context rather than a filesystem permission grant. Images are temporary JPEG files passed as `@PATH` arguments. The prompt goes to stdin.

Pi message updates and tool execution records become text and tool events; errors and unrecognized records are also retained. `inherit` adds no tool restriction; `tools_read_only` adds `--tools read,grep,find,ls`. Shiori loads a temporary `--extension` that calls `registerMcpServer` when available. When approval checks are active, the same extension listens for `tool_call` and blocks execution on rejection or hook failure. Older Pi versions without that API leave other tools available but do not register this server. When an explicit read-only tool list is used, the read and subsession MCP tool names are appended to it.

## Quotas

The bundled quota reader is separate from the execution transports. Codex quota uses `codex app-server` and `account/rateLimits/read`, falling back to the most recent saved session quota if the live read fails. The agy reader checks its version (at least 1.1.11) and runs `agy -p /usage --output-format json`. Grok Build quota tries `grok usage --json` first and falls back to the optional Grok Bot cache if live usage is unavailable. OpenCode Go quota uses its configured key, environment key, or OpenCode CLI credentials, in that order, and calls the usage endpoint. Pi handles model discovery and execution authentication separately; the OpenCode Go quota is not a general Pi quota. See [Quota display](configuration.md#quota-display) and [`internal/app/quota.go`](../internal/app/quota.go).
