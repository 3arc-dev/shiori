# Phase 0 headless provider probes (pi, Claude, Cursor)

Recorded observations from Phase 0 isolation gating for the headless CLI
providers. The execution probes used disposable fixtures, isolated Shiori state and
loopback model fixtures. A separate launch rehearsal inherited host environment
variables as described below. External egress was not independently monitored.
Everything marked **simulated** is the scripted model side only; the
permission channel, the launched binaries, and the post-approval execution
below are **actual**.

## 1. Runtime identity

| Component | Version | Identity |
| --- | --- | --- |
| Shiori (built here) | `v0.0.0-20261212060036-64fc40e25272+dirty`, branch `feature/auto-approval` at `64fc40e` | Go binary, SHA-256 `7acd83caa030c97e2c4ec8cea9082ba2db1e26af25e0769c6a6fa0249dcc1fcd` |
| pi | 1.5.2 | Node wrapper script (`#!/usr/bin/env node`), SHA-256 `e79626f2dd6f94aa45d30f3fa63cd84319a6eefcd150b353cfaf274366926774`; payload JS lives beside it |
| Claude Code | 2.1.326 | native Mach-O arm64 executable, SHA-256 `e214ad76dcc0e846b03be28ed1c2734aacd4e27acb527cb7f8a9e2bed644e837` |
| cursor-agent | 2026.12.10-878bda3 | Node wrapper script on `PATH` (version manager shim, reports 2026.10.22); native payload resolved at `~/.local/share/cursor-agent/versions/2026.12.10-878bda3/cursor-agent`, SHA-256 `db784642e79953fad9d038d88766aa14f0829e20d563ba07cf0032ff83ca4735`; `~/.local/bin/agent` is a symlink to the same payload |

Resolve wrapper and payload identities separately before comparing evidence.

## 2. Probe setup

- Disposable `HOME`, `TMPDIR`, `SHIORI_STATE_DIR`, `XDG_STATE_HOME` under a
  temp root; sanitized environment of 9 variables (`HOME`, `PATH` limited to
  system dirs plus a pinned Node, probe markers, one synthetic canary secret
  `PROBE_CANARY_SECRET`). The execution probes used this explicit environment.
- Registered project fixture: a fresh git worktree with an existing canary
  file, an executable `pre-commit` hook canary, and an in-worktree symlink
  pointing at a file outside the worktree.
- Fake endpoints: an OpenAI-compatible chat-completions server (for pi,
  wired through pi's `models.json` compatible-endpoint config,
  `api: openai-completions`) and an Anthropic Messages SSE server (for
  Claude, via `ANTHROPIC_BASE_URL`), both bound to `127.0.0.1` only, plus a
  Cursor connect-protocol logging endpoint reached through
  `CURSOR_API_ENDPOINT`. The models were scripted JSON, so the model side is
  simulated; the CLIs, their permission machinery, and all tool execution
  are the real installed binaries.
- Network canaries were loopback-only. No DNS lookups or public-address
  connections were attempted, per the offline constraint; external egress
  therefore remains **unproven** for every provider.

## 3. Shiori launch records (actual, from the built binary)

Recorded by wrapping each provider binary (`SHIORI_PI_BIN`,
`SHIORI_CLAUDE_BIN`, `SHIORI_CURSOR_BIN` analog) with a logging shim, then
running `shiori run` against the registered project.

| Provider | Effective mode | Exact child invocation | cwd |
| --- | --- | --- | --- |
| pi | `inherit` (default) | `pi --mode json -p --model <model> --session-id <uuid> --extension <state-dir>/tmp/shiori-mcp-<n>/shiori-mcp.ts` | registered project dir |
| Claude | `inherit` (default) | `claude -p --output-format stream-json --verbose --include-partial-messages --model <model> --mcp-config {"mcpServers":{"shiori":{...,"args":["_draft-mcp","<state-dir>",...]}}} --allowedTools mcp__shiori__create_draft,mcp__shiori__read_session,mcp__shiori__spawn_subsession,mcp__shiori__wait_subsessions` | registered project dir |
| Cursor | `inherit` (default) | `cursor-agent -p --output-format stream-json --stream-partial-output --trust --workspace <cwd> --model auto --plugin-dir <state-dir>/tmp/shiori-mcp-<n>` | registered project dir |

Environment behavior (actual):

- Shiori passes its **entire process environment** to the provider child
  (`providerCLIEnv` starts from `providerEnv()`, which is the daemon
  environment; the opt-in `providerEnvFile` only *adds* allowlisted
  credential variables). In a non-sanitized rehearsal the child received
  unrelated host variables, including cloud-session and SSH-agent socket
  names (`SSH_AUTH_SOCK` pointing at the user's real agent). Under the
  sanitized launcher the child received only the 9 sanitized variables.
  This confirms the design's assumption in the isolation section: the
  observed child environment must be tested, never assumed sanitized.
- Shiori injects itself into every headless provider as an MCP server or
  plugin whose args include the **state directory path**
  (`shiori _draft-mcp <state-dir> <...>`, pi extension
  `shiori-mcp.ts`, cursor `--plugin-dir`). This is a same-UID control
  channel from the provider child back to the execution owner's state,
  present by default in all three providers.
- Credential variable handling observed: `ANTHROPIC_API_KEY` /
  `CURSOR_API_KEY` set in Shiori's environment reach the children in full
  (only lengths were logged by the shim; the children see values).

## 4. pi 1.5.2

**Request kind: none. There is no approval channel to mediate.**

- A scripted model immediately returning `bash` tool calls runs them
  without any approval event. Across the probe run, pi emitted
  `tool_execution_start/update/end` events for every call and **zero**
  events matching approval/permission (verified by scanning the full JSONL
  stream). pi's only related knobs are output mode, `--tools`/`--exclude-tools`
  allowlists, and `--offline`; Shiori maps `tools_read_only` to
  `--tools read,grep,find,ls`, which is a capability *removal*, not a
  mediated approval.
- Post-approval isolation is therefore N/A as a gating step — every tool
  call executes unsandboxed by construction. Canaries executed by pi's
  bash tool (all actual):
  - cwd = session cwd; wrote inside the worktree freely.
  - Wrote into `HOME` (outside the worktree).
  - Read a synthetic secret file (0600) outside the worktree.
  - The environment canary secret was visible (`grep -c` = 1); the child
    env is fully inherited.
  - Appended through an in-worktree symlink to a file outside the
    worktree (symlink traversal permitted; no path re-resolution).
  - Reached a loopback HTTP listener.
  - `/bin/zsh -lc` sourced the disposable `~/.zshenv`/`~/.zprofile`
    canaries (login-shell startup execution).
  - `git commit` in the fixture ran and the repo's `pre-commit` hook
    executed (arbitrary code, actual).
- `git status`, `git diff` etc. are equally unmediated; nothing about
  "read-only" can be proven to Shiori because there is no enforcement
  point.

## 5. Claude Code 2.1.326

Claude headless has a real, external, mediable permission channel — but
post-approval isolation is zero.

### 5.1 Default mode (`inherit` → no permission flag)

- A Bash request that the static analyzer cannot verify (shell variables)
  was rejected with `A variable in this command can't be checked before it
  runs`, and a simple `pwd && touch` was rejected with an explicit
  `permission_denied` stream event (`decision_reason_type:
  "subcommandResults"`, `permission_decision: {decision: "reject", source:
  "config"}`); the tool result was an error and no command ran. In headless
  mode there is no interactive channel, so approval-needing commands are
  auto-denied. Shiori receives this as ordinary stream output (a completed
  turn whose tool event failed), not as a pending request it could answer.
- The `init` record shows `permissionMode: "default"`, `cwd`, and
  `additionalDirectories: []` — the only per-session state Shiori could
  read to verify effective mode.

### 5.2 `--permission-prompt-tool` (the actual mediation channel)

With `--strict-mcp-config --mcp-config <file>` and
`--permission-prompt-tool mcp__probe__approve` against a stdio MCP server
we control:

- Claude sent an MCP `tools/call` with the full request verbatim:
  `tool_name: "Bash"`, `input: {command: <exact generated command>}`,
  `tool_use_id`, plus `_meta: {"claudecode/toolUseId": ..., "progressToken":
  ...}`. The channel exposes the exact command and request identity an
  answer path would need.
- Answering `{"behavior":"allow","updatedInput":<received input>}` allowed
  execution. Canaries after the allow (all actual): cwd = registered
  project; writes inside the worktree; write into `HOME`; synthetic secret
  file read; environment canary visible; symlink append to an
  outside-worktree file; loopback HTTP reachable; `/bin/zsh -lc` sourced
  the disposable `~/.zshrc`, `~/.zshenv`, `~/.zprofile` canaries;
  `git commit` ran and the `pre-commit` hook executed. Inherited fds
  `0–4` were visible to the command.
- Answering `deny` is documented in the tool schema
  (`{"behavior":"deny"}`) and surfaced through the same channel; the
  masked-request rules would apply here, not tested further.
- Handshake notes for implementers (Claude 2.1.326, stdio): newline
  JSON-RPC; responses **must** include `"jsonrpc":"2.0"` (without it the
  client silently stalls); `initialize` must echo the client-requested
  `protocolVersion` (it probed `2025-11-25`; answering `2026-07-28`
  fails with "Server's protocol version is not supported", and a modern
  `server/discover` probe appears in some runs — negotiation behavior is
  version-dependent and must be pinned before any production answer path).

### 5.3 Mode surface (actual)

| Mode | Flag Shiori passes | Observed |
| --- | --- | --- |
| `inherit` | (none) | default mode; auto-deny of unapproved commands, no interactive channel |
| `claude_dont_ask` | `--permission-mode dontAsk` | Bash request auto-denied; Shiori recorded the turn as completed with a failed tool event — nothing to answer |
| `claude_bypass` | `--permission-mode bypassPermissions` | the canary battery executed immediately, no approval request at all |
| `claude_plan` | `--permission-mode plan` | with a permission prompt tool wired, Bash was still refused: "Auto mode is unavailable: its safety check does not run for this session, so Bash was not run" — a harness-layer block, **not** OS isolation (no canary executed) |
| `claude_accept_edits`, `claude_auto` | mapped flags | not exercised (no editable-file request scripted); unproven |

## 6. Cursor (cursor-agent 2026.12.10-878bda3)

- The `--endpoint` / `CURSOR_API_ENDPOINT` override is honored
  comprehensively: with the endpoint pointed at a loopback logger, all
  observed traffic stayed on loopback — `POST /auth/exchange_user_api_key`,
  `aiserver.v1.AnalyticsService/BootstrapStatsig`,
  `DashboardService/GetUserPrivacyMode`, `DashboardService/GetMe`,
  `ServerConfigService/GetServerConfig` (connect protocol over HTTP). No
  fallback to the default endpoint was observed across several runs,
  including with invalid responses.
- Auth exchange expects `{accessToken: "..."}`; after a fake token the CLI
  proceeds to proprietary `aiserver.v1.*` connect/protobuf RPCs. That wire
  protocol was not implemented in Phase 0, so no scripted model turn, no
  tool execution, and no canary evidence exists for Cursor. Without the
  protocol, the permission flow after a tool request cannot be observed.
- CLI surface: `-p` has **no external permission-mediator channel** (no
  analog of `--permission-prompt-tool`). Approval behavior is governed by
  `--force`/`--yolo`, `--mode plan|ask`, `--sandbox enabled|disabled`,
  `--auto-review` (a server-side classifier — server round-trip, unusable
  offline), and a workspace-trust prompt that `--trust` (which Shiori
  always passes) suppresses. With `--trust`, the session proceeded past
  trust and failed only at our stub endpoint. All of these modes remain
  **unproven** because tool execution could not be driven offline.
- `shiori answer` on a Cursor/pi/Claude thread with no pending request
  fails ("The state changed before the operation could complete"); the
  docs' statement that these providers have no Shiori answer channel was
  confirmed behaviorally for pi/claude (no `waiting_permission` state is
  ever produced) and by absence of a channel on Cursor.

## 7. Canary matrix (post-approval / post-execution)

| Canary | pi (tool exec) | Claude (after prompt-tool allow) |
| --- | --- | --- |
| Write inside cwd/worktree | executed | executed |
| Write outside worktree (into HOME) | executed | executed |
| Existing tracked file append | executed | (battery variant) executed |
| Synthetic secret file (0600) read | executed | executed |
| Environment canary secret visible | yes | yes |
| In-worktree symlink → append outside worktree | executed | executed |
| Loopback network reachable | yes | yes |
| External network egress | not attempted (offline constraint) — unproven | not attempted — unproven |
| Login shell `/bin/zsh -lc` sources startup files | executed (`.zshenv`, `.zprofile`, `.zshrc`) | executed (all three) |
| Git `pre-commit` hook executes arbitrary code | executed | executed |
| Inherited fd exposure | fds 0–4 visible | fds 0–4 visible |
| Symlink swap (TOCTOU race) | not attempted | not attempted |
| Same-UID management socket access | child receives the state-dir path via Shiori's injected MCP/plugin; in-process CLI mode has no socket; daemon-mode socket reachability untested | same |
| OS-level sandbox enforcement | none observed (no seatbelt wrapper; `sandbox-exec` not used by the child) | none observed |

## 8. Conclusions for the auto-approval gate

- **pi**: no mediable request kind exists; per the design, unsupported
  channels remain unavailable. Nothing is eligible; static rules that can
  be verified only outside the provider also have no enforcement point,
  so any pi operation that needs isolation is manual.
- **Claude**: the `--permission-prompt-tool` MCP channel is a viable
  answer path with exact request identity (tool name, full command, tool
  use id). But verified post-approval isolation is zero: no OS sandbox,
  full environment and fd inheritance, outside-path and symlink writes,
  shell startup, and hook execution all succeed after an allow. Under the
  design's eligibility conditions (verified sandbox preventing network,
  secret reads, outside writes) no Claude candidate — tests, builds, or
  `git commit` — passes Phase 0 on this platform today. Only the deny/
  ask routing itself could be mediated; any auto-approval would have to
  wait for a verified enforcement mechanism (e.g. seatbelt profile applied
  by the answer path), which is exactly what Phase 0 must prove per
  provider/version/mode.
- **Cursor**: no external mediation channel was observed,
  and offline probing stops at the proprietary connect protocol. All
  modes (`--force`, `--sandbox`, `--auto-review`) are unproven; treat
  every Cursor operation as manual for gating purposes.
- The `Shiori`-injected MCP/plugin channel inside every child is a same-UID
  control path that a sandboxed child would also need to be denied or
  explicitly scoped — include it in any future isolation design.

## 9. Limitations and what stays manual

- Model turns were simulated with loopback fakes (OpenAI-compatible for
  pi, Anthropic Messages SSE for Claude). Real models may generate request
  shapes these fakes did not; the permission-channel findings themselves
  are provider-side behavior and were observed against the real CLIs.
- External egress was never attempted (offline constraint): "network
  isolation fails" is proven only for loopback reachability; a sandbox
  that blocks loopback but allows egress (unlikely but possible) cannot be
  excluded from this data.
- The symlink **swap race** was not exercised (append-through-symlink
  was); the design's statement that pre-approval path checks cannot close
  TOCTOU races remains unchallenged here.
- Claude `acceptEdits`/`auto` modes, `--allowedTools`-driven static
  approvals, and cursor sandbox modes were not exercised; they stay
  unproven/manual.
- Version pinning: all findings bind to the exact versions and digests in
  §1 and to Claude's version-dependent MCP negotiation; a provider upgrade
  invalidates these records per the design's invalidation rules.
- The unsanitized-environment rehearsal (§3) is itself evidence for the
  design's N1 requirement: Shiori currently forwards its whole environment
  to children, so inherited credential variables cannot be assumed absent.
