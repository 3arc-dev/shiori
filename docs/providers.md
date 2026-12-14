# Provider interfaces

Shiori runs installed provider CLIs and translates their output into its own session events. This page describes the current implementation, not a promise that every CLI version supports every feature. For installation, credentials, defaults, and examples, see [Configuration](configuration.md).

## Comparison

| Provider ID | Executable (override) | Transport | Interactive approval | Active-turn instruction | Stop | Resume | Shiori MCP / subsessions |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `codex` | `codex` (`SHIORI_CODEX_BIN`) | `app-server`, newline-delimited JSON-RPC over stdio | Yes, for supported requests | `turn/steer` in the current turn | Cancel process group | `thread/resume` | App-server config |
| `agy` | `agy` (`SHIORI_AGY_BIN`) | ACP JSON-RPC over stdio | Yes, `session/request_permission` | Interrupt and start a new turn | `session/cancel`, then process termination if needed | `session/load`, with limited fallback | ACP session configuration |
| `claude` | `claude` (`SHIORI_CLAUDE_BIN`) | CLI stream JSON lines | No Shiori interactive approval | Interrupt and start a new turn | Process group signals | `--resume` | `--mcp-config` and `--allowedTools` |
| `cursor` | `cursor-agent` or `agent` (`SHIORI_CURSOR_BIN`) | CLI stream JSON lines | No Shiori interactive approval | Interrupt and start a new turn | Process group signals | `--resume` | Temporary plugin |
| `pi` | `pi` (`SHIORI_PI_BIN`) | CLI JSON lines | No Shiori interactive approval | Interrupt and start a new turn | Process group signals | `--session-id` | Temporary extension; requires Pi MCP registration API |

`waiting_permission` is used for supported Codex and agy requests. CLI providers can make their own headless permission decisions; Shiori does not relay interactive approvals for them. Queued messages can also wait for a later turn. Explicitly steering a queued message on a non-Codex UI run cancels the current turn and starts the queued one after it stops. Codex uses an in-turn request, including for eligible queued subsession results.

For CLI providers and Codex, cancellation sends `SIGINT` to the process group, followed by `SIGTERM` after two seconds and `SIGKILL` after three seconds if needed. For agy, Shiori sends ACP `session/cancel` during a prompt and gives it three seconds before cancelling the process; process-group termination then follows. These mechanisms are implemented in [`internal/app/ui.go`](../internal/app/ui.go), [`internal/app/acp.go`](../internal/app/acp.go), and [`internal/runner/stop.go`](../internal/runner/stop.go).

## Common behavior

Each run uses the thread's working directory. Provider session IDs are saved separately from the Shiori thread ID. A same-provider follow-up resumes that provider session; changing providers starts a different provider session with recent Shiori conversation context. Events are normalized into text, thoughts, tool activity, usage, errors, and, where supported, permission requests. Unrecognized CLI JSON lines are retained as raw events. See [`internal/provider/provider.go`](../internal/provider/provider.go), [`internal/provider/codex_appserver.go`](../internal/provider/codex_appserver.go), and [`internal/app/acp.go`](../internal/app/acp.go).

The default permission mode is `inherit`. The legacy values `ask` and `read_only` resolve to `inherit` for all providers; `allow_all` resolves to `inherit` except for agy. These names should not be interpreted as the corresponding provider's explicit read-only or approval mode. Read-only and plan modes take precedence when selecting a subsession's mode; cross-provider handoffs otherwise use the destination default. The allowed values and mappings are defined in [`internal/domain/types.go`](../internal/domain/types.go).

Shiori starts a local stdio MCP server for a run and supplies it to each provider as described below. Its tools include `read_session`, `wait_subsessions`, and, when the run is eligible, `spawn_subsession` and `create_draft`. Availability depends on the run and permission mode; provider support does not guarantee the model will call a tool. Subsession results are queued back to the parent. For implementation and verification limits, see [Subsession design](subsession-design.md) and [verification](subsession-implementation-review.md).

Provider processes inherit Shiori's environment with `SHIORI_WEBHOOK_SECRET` removed. An optional daemon provider environment file supplies only allowlisted API keys when the inherited value is empty; see [Daemon environment](configuration.md#daemon-environment). Authentication itself is managed by the installed provider CLI or its environment. Binary overrides apply to provider execution and do not necessarily apply to separate quota readers.

## Model-specific reasoning effort

The Mac editor and handoff sheet show the levels available for the selected model. New sessions and model changes start with the reported default. Existing drafts keep their supported selections. The **Default** option leaves the choice to the provider. Models without effort controls have no picker.

- Codex reports levels and defaults through `model/list` or its local model cache.
- Pi lists available models through a temporary RPC extension. It uses Pi's thinking helpers to apply per-model and global settings to the supported levels.
- Claude Code reports levels for aliases and their resolved models during initialization. Shiori reads the applied effort after selecting each model in a temporary session. Additional IDs without capability information remain selectable.
- Antigravity and Grok Build encode effort in model IDs. Shiori groups the listed variants, keeps Fast variants separate, and sends the exact selected ID. If there is no default or unsuffixed ID, Shiori prefers High, then Medium, then the first available level.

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

Shiori passes an inline `--mcp-config` and an `--allowedTools` list for its MCP tools. `create_draft` is included only when the permission mode allows it. Headless execution has no Shiori approval response channel.

## Grok Build (`cursor`)

The base command is `cursor-agent -p --output-format stream-json --stream-partial-output --trust --workspace CWD`, with optional `--model`, repeated `--add-dir`, and `--resume`. Without an override, Shiori searches `cursor-agent` on `PATH`, executable `~/.local/bin/cursor-agent` and `~/.local/bin/agent`, then `agent` on `PATH`. Temporary JPEG image paths are listed in the stdin prompt and their parent directories are added with `--add-dir`.

The stream parser converts assistant and thinking output, tool calls, results and errors. If Grok Build rejects a tool and produces neither another tool result nor answer text, Shiori reports an error. `inherit` adds no permission flag; `cursor_ask` maps to `--mode ask`, `cursor_plan` to `--mode plan`, `cursor_sandbox` to `--force --sandbox enabled`, and `cursor_force` to `--force`.

Shiori supplies its MCP server using a temporary plugin directory and `--plugin-dir`. Grok Build authentication in a daemon may differ from an interactive shell; see [Daemon environment](configuration.md#daemon-environment).

## Pi (`pi`)

The base command is `pi --mode json -p --session-id ID`, with optional `--model` and `--thinking`. Shiori creates the initial session ID and reuses it for follow-ups. Additional directories are described in `--append-system-prompt`; this is prompt context rather than a filesystem permission grant. Images are temporary JPEG files passed as `@PATH` arguments. The prompt goes to stdin.

Pi message updates and tool execution records become text and tool events; errors and unrecognized records are also retained. `inherit` adds no tool restriction; `tools_read_only` adds `--tools read,grep,find,ls`. Shiori loads a temporary `--extension` that calls `registerMcpServer` when available. Older Pi versions without that API leave other tools available but do not register this server. When an explicit read-only tool list is used, the read and subsession MCP tool names are appended to it.

## Quotas

The bundled quota reader is separate from the execution transports. Codex quota uses `codex app-server` and `account/rateLimits/read`, falling back to the most recent saved session quota if the live read fails. The agy reader checks its version (at least 1.1.11) and runs `agy -p /usage --output-format json`. Grok Build uses the optional Grok Bot cache; the bundled reader does not make an authenticated Grok Build dashboard request. OpenCode Go quota uses its configured key, environment key, or OpenCode CLI credentials, in that order, and calls the usage endpoint. Pi handles model discovery and execution authentication separately; the OpenCode Go quota is not a general Pi quota. See [Quota display](configuration.md#quota-display) and [`internal/app/ai-quota.rb`](../internal/app/ai-quota.rb).
