# Model-assisted approval design

## Background and goals

Harnesses frequently request cautious approvals, increasing webhook notifications and human interruptions. An opt-in lightweight model can assess unresolved requests inside Shiori; only a verified safe decision may be approved automatically. Fail closed. The model is advisory, not a sandbox. This proposal changes existing static-rule behavior for dangerous operations and requires reader and provider rollout gates before enabling writes.

## Decisions and eligibility

The initial eligible scope is constrained read-only commands, tests and builds, and local commits within a registered worktree. It includes no general local edit permission. Eligibility is conditional on **Phase 0** passing for the actual provider, version, permission mode and request kind, plus all guards below. A command is not eligible merely because its name appears in this table. The gate must prove that approval does not remove the required isolation or change the operation; otherwise it is manual. A check immediately before approval cannot close filesystem TOCTOU races.

| Candidate | Conditions | Always ask examples |
| --- | --- | --- |
| `pwd`, `git status`, `git diff`, bounded `rg`/`cat` | Known executable and safe arguments, confined resolved paths, no sensitive reads, external helpers, configuration or output redirection | Unknown flags, external diff, credentials, outside paths |
| Project test/build commands, e.g. `go test`, `npm test`, `make` | Explicitly registered exact invocation and project, verified sandbox preventing network, sensitive reads and outside writes, verified command identity and execution semantics | Unknown script, unverified isolation, network access, external writes |
| `git commit` | Explicitly registered exact invocation, confined worktree and git metadata, verified hooks/config and isolation; no push or external effects | Unknown hooks, signing/credential access, external helpers, outside writes |

Tests, builds, project scripts and Git hooks can execute arbitrary code, access secrets or send data. They are candidates only under verified enforcement, not intrinsically safe. Login shells such as `/bin/zsh -lc`, shell initialization, aliases, functions, PATH substitution, wrappers and unverified hooks are manual unless Phase 0 proves exact execution identity and isolation for the actual invocation. `unwrapApprovalShell` in `internal/app/approval_command.go` is not such proof. No verified execution capability means no automatic approval, even if this leaves a provider with no eligible requests.

| Order | Decision |
| --- | --- |
| 1 | Verify current request, supported kind, unique allow-once option, project and provider/mode Phase 0 gate; unknown or ambiguous means ask. |
| 2 | Mandatory human guard for push, destructive deletion, sudo/privilege escalation, credentials/private keys, external network or message delivery, writes outside project, and unprovable effects. This precedes **all** static and model approvals. |
| 3 | Apply explicit exclusion rules; matching or invalid rules mean ask. |
| 4 | Existing `commands` regex or `exactCommands` match may auto-approve without judge, after the mandatory guard. `mcp` and turn-scoped approvals are also subject to the guard; unknown MCP/computer actions cannot prove safety and ask. |
| 5 | For remaining eligible shell requests run judge, repeat guards and revalidate live state; only verified allow proceeds. Otherwise ask. |

Existing users whose static rules matched dangerous commands now receive human requests. Provider-native permissions that never reach Shiori cannot be overridden by this policy; bypass modes are not a guarantee of mediation. For the covered approval paths, never bypass mandatory guards, including `allowed_list`, exact command, MCP and turn reuse. Provider denial, explicit user-input and unsupported elicitation stay manual or follow their existing rejection path; the judge never authorizes them.

Before judging parse the exact provider request with a conservative supported grammar. Unknown executable/flags, command substitution, expansion, evaluation, pipelines, conditional chains, redirects, dynamic paths, encoded or obfuscated commands and unverified wrappers are manual. Validate every operation and path, resolve symlinks and registered cwd, and recheck immediately before response. An OS boundary must enforce the checked restrictions during execution; path checks alone do not bind descriptors or prevent symlink swaps. Avoid assuming a sandbox exception request remains sandboxed after `accept` or `allow_once`.

## Current flow and integration

`internal/app/codex.go` `codexTurn.run` loads static rules then passes `len(t.approvals.commands) > 0` to `codexThreadParams`; `codexTurn.handle` repeats that condition before `commandPermission`. Resolve effective judge configuration and provider gate before thread start, set a common shell-approval flag when static rules exist **or** an eligible judge is enabled, and use it both in `codexThreadParams`'s `sandbox_approval` and `handle`. Preserve existing sandbox mode and all other granular policy values. Invalid settings must not grant approval: handle a received request manually. Test the four static-rule/judge combinations, project overrides and invalid configuration. If settings change after thread start, never claim the already negotiated provider policy changed; enable new routing on a subsequent turn if necessary.

`codexTurn.commandPermission` validates metadata and currently calls `matchesApprovalCommand`, `autoApprove` or `queuePermission`. Insert the mandatory guard before static matches and classify before unresolved `queuePermission`. In `internal/app/acp.go` `acpTurn.permission`, after validating current prompt, tool and options with `acpApprovalCommand`, run the same order before `t.add`/`flush`; duplicate option IDs with different kinds are manual. `codexTurn.autoApprove`, agy static paths and MCP/turn paths must enforce the same mandatory guard. No judge for other request types.

Current supported interactive requests are Codex app-server and agy ACP. Pi, Claude and Cursor use headless CLIs without a Shiori answer channel; their modes and current limitations are in [providers](providers.md). Phase 0 checks all five, but a passing isolation check alone does not create an approval channel. `internal/app/ui.go` `UI.Answer`, `internal/cli/permission.go` `answerPermission`, and `internal/app/permission_socket.go` route manual answers to the execution owner. There is no `internal/daemon/`; serving is under `internal/cli/`, execution under `internal/app/`.

## Secrets and human review

Keep the raw provider request only in execution-owner memory, bounded to its lifetime; never persist it in the judging journal. Separate it from a sanitized projection used for history, UI, mobile API, logs and webhook. Filter `permission.title`, `command`, `commandCandidates`, option names, provider errors, and normal tool input/output at ingestion in `internal/provider/codex_appserver.go` `toolItem` and `internal/app/acp.go` `mergeToolCall`, as well as permission events. Apply the same boundary to all normal events, not only judge audit. Never rely on a regex to prove absence of all secrets: only allow structurally recognized safe fields and values; replace unclassifiable content with a fixed placeholder. Do not transmit a request to the model if confidentiality cannot be established or sanitization changes the operation being judged. No raw HTTP bodies, credentials, userinfo or free-form model reason in logs, history, prompts, webhooks, errors or mobile projections. Secrets must not appear in prompts; API credentials appear only in the authorization header of the verified destination.

A masked request is not sufficient for informed approval. Provide an explicit local-only, ephemeral reveal of the raw request on the execution owner after a user action, without persistence, clipboard copying or remote transmission; local human may answer only after inspecting it. If no such trusted local reveal is available, leave it pending or cancel it; do not encourage blind approval. Remote clients see a redacted notice and cannot approve an opaque request. Revise existing event ingestion and notification documentation, and test secret-bearing commands, titles, option labels, tool inputs/outputs and failures through every path, including fallback. This cannot retroactively sanitize already stored history.

## Configuration, project and credentials

In `local/config.json`, add `autoApprove.judge` with `enabled` (default false), preset or custom base URL, model, timeout, confidence threshold, machine-readable exclusion rules and credential reference, plus per-registered-project overrides. Preserve `autoApprove.mcp`, `commands` and `exactCommands`: `ApprovalSettings.compile` compiles the latter two into command rules, while `mcp` configures MCP approvals. `internal/cli/localconfig.go` `updateApprovalSettings` currently decodes and replaces the whole section; change it to locked, validated field-level merge. Both `approvalSettings.set` and `addExactCommands` in `internal/cli/serve.go` must preserve judge and unknown supported fields even for old clients; judge writes must preserve all three existing rule fields. Test concurrent and old-client updates.

Resolve one explicitly registered project on the execution owner against canonical real cwd and all additional directories, with each worktree explicitly registered and within its approved roots. `internal/state/projects.go` `ProjectMatcher.Find` may use git common directory or `repoKey` for display; never use that inference as authorization. No match, ambiguity, deleted/changed registration, outside additional directory or invalid override means manual. Missing override inherits global settings; explicit `enabled: false` disables; malformed overrides fail closed rather than inheriting.

Persist a monotonically increasing configuration generation under the existing cross-process config lock, including project registry, rules, credential identity/version, endpoint, provider gate and all effective judge fields. Capture at request start; reload from durable state across CLI workers and daemon before response and compare generation and resolved project. Any change, disable, credential rotation, destination or project change invalidates the result and falls back to manual while live. Never rely on a process-local cache for invalidation. Existing static rules are loaded at turn start; revalidate mandatory guards and current configuration before every automatic response. Test mutations from another process.

Use one non-streaming OpenAI-compatible chat-completions adapter. OpenCode Go and OpenRouter are preset choices; `glm-5.3-flash` and Jev are unverified examples, not defaults or guaranteed model IDs. Before shipping each preset verify its actual HTTPS endpoint, model ID, credential scheme, response format and data handling; no preset is enabled by default. Pin each preset credential to its verified scheme, host, port and exact base path. Reject userinfo, query, fragment, unexpected ports/paths and all redirects. Revalidate destination and credential binding immediately before sending. Editing the base URL, including a project-only override or a different path on the same host, switches to custom and clears the preset credential reference; custom requires a separately supplied key bound to that exact validated destination. Switching presets clears the previous binding. Never include URLs or keys in HTTP error text.

For OpenCode Go resolve: judge-specific explicit key, then existing `opencodeGo.apiKey`, then `OPENCODE_API_KEY`, then OpenCode CLI auth file. An explicit key avoids opening the auth file. OpenRouter and custom use only their own explicit bound judge keys. Clearing a judge key restores the applicable preset fallback; disabling judge prevents all resolution and calls. Missing credentials means manual. Pi model discovery uses Pi authentication separately; do not read Pi auth for judge. The existing OpenCode quota resolution is in `internal/app/lookup.go` and `internal/app/ai-quota.rb`; do not change it implicitly.

New keys use an OS keychain where available, with only an opaque reference in config; otherwise use an owner-owned regular file mode 0600, reject symlinks, other ownership or permissions. Existing `opencodeGo.apiKey` is already stored in config; reuse only for the pinned preset, with a deliberate migration if moved. Never return keys from settings reads. macOS settings use secure entry, configured status and replace/clear; expose effective project and endpoint and obtain opt-in before sending operation data externally. All labels and explanatory text support English and Japanese.

## Model protocol and limits

System policy and a separate structured data object carry only necessary tool type, exact command, cwd and relevant paths, after confidentiality checks. All fields are untrusted, including paths, commands, custom exclusions and model output; repository content and conversation history are not sent. Injection cannot change deterministic guards. Initial custom rules are machine-evaluated exclusions only, not free text or model instructions; they can only turn an eligible request into ask. Invalid or indeterminate exclusions ask. Test injection in commands, paths, rule values and reason fields.

Require HTTP 200, bounded complete non-streaming JSON response, exactly one choice, string `message.content`, normal `finish_reason` of `stop`, no refusal or tool calls, and no empty or truncated content. Reject duplicate keys at every level, case variants of required names, null required fields, unknown or malformed envelope shapes, incomplete streams and oversized data. Within content require exactly one JSON object with exact fields `decision` (`allow` or `ask`), `reason` (bounded string) and finite numeric `confidence` in [0,1]; reject duplicates, unknown fields, trailing text, `deny`, null and invalid JSON. Store a fixed reason code, never model free text. `ask`, deny, low confidence, any HTTP/parse/auth error, timeout, refusal, uncertain guard or invalid config goes to manual while the turn is live. A confidence score is not a safety guarantee.

| Limit | Default and allowed range |
| --- | --- |
| Confidence minimum | 0.95; configurable 0.90–1.00 |
| Total request timeout | 5 seconds; configurable 1–30 seconds |
| Concurrent calls | 2 per execution-owner process; fixed |
| Waiting queue | 4 per execution-owner process; fixed; overflow immediately asks |
| Serialized input / HTTP response | 16 KiB / 64 KiB maximum; fixed |
| Model reason | 256 UTF-8 bytes maximum; fixed |

Invalid values disable judging rather than silently clamp. The process limit is not a machine-wide guarantee: independent CLI workers each have their own cap. Tests must cover concurrent workers. Explicitly document aggregate resource impact; a future machine-wide coordinator is not assumed.

## Lifecycle, recovery and notification

Reserve the provider request ID, Shiori request ID, turn ID and unique judging generation in the owner's pending registry **before** the HTTP call. Extend Codex `serverRequest/resolved`, turn cleanup and `t.pending`, and agy duplicate-ID detection, `t.permissions`, `buffer.ids` and `cancelPermissions` to cover judging as well as published requests. Supersession or provider cancellation invalidates the job; reuse cannot match a prior generation. Do not block the owner event loop.

```text
judging -> resolving -> resolved
    |          |
    |          +-> response-unknown (manual recovery)
    +-> manual-pending -> resolved
    +-> cancelled
```

Only the owner loop transitions state. Fallback to `manual-pending` permanently invalidates the model generation; a late allow is discarded, never races a human answer. Manual answer is accepted only for a published live pending request; stop cancels the HTTP context and invalidates it, with no new waiting notification. A timeout with a live request publishes manual pending once. Multiple requests have independent identities and bounded concurrency. Never automatically retry an ambiguous provider response.

Before starting judging, durably write an owner-local `local/` progress record keyed by thread/turn/request/generation, containing state and identifiers only, no raw command or key. Before responding, durably record `resolving` and decision audit; retain a durable unresolved marker through response transmission and until the provider outcome and execution are known. Track decision persisted, response sent and outcome unknown separately; a successful write to the provider pipe is not proof of execution outcome. Clear the marker only once the execution outcome is durably known or a human explicitly resolves recovery. On crash at any of these points, extend `internal/state/runs.go` `recoverRun` and `internal/state/crash_recovery.go` `recordCrashInterruption` to mark `ManualRequired`; `internal/app/ui.go` `autoResumeCrashed` must never resume, reapprove or replay it. Unreadable/corrupt/missing expected progress records also fail closed. Test crashes before/after every durable write, response and result, including an ambiguous response.

Build a sanitized audit record before approval. If it cannot be safely constructed, publish manual pending. If durable persistence fails, do **not** add another event or respond: stop the turn and reconcile persisted state before manual recovery. `t.add` publishes into a buffer before `flush`, and `internal/state/store.go` `writeFile` can fail after publication during directory sync; an error is not proof that nothing was written. Stage records privately, reconcile by durable identifiers, and do not claim an approval was executed merely because a decision was stored. Distinguish decision recorded, response sent and outcome unknown in the audit.

For manual fallback `internal/app/ui.go` `saveOutput` calls `notifySavedPermissions` in `internal/app/permission_webhook.go`; `internal/state/webhook_notification.go` stores claims in `local/webhook-turns/`. Atomically recheck turn identity, live state and unresolved request before claim. Serialize stop and send-start with the owner; cancel any not-yet-started delivery on stop. A started network attempt cannot be recalled. Guarantee at most one **attempt** per request, not delivery: a crash after claim may lose notification. Auto approval suppresses only `waiting_permission` webhook, not `internal/app/complete.go` completion notifications. Test no `--notify`, `--notify` and `--notify-webhook`, multiple requests, failed send, stop races and subsessions.

## Audit, clients and multi-machine

Use the existing permission event as first choice: `autoApproved: true`, `autoApprovedReason: "model"`, sanitized command, fixed reason code, model, latency and timestamp, plus response outcome. `domain.Event` is a map and `internal/state/history.go` `validEvent` currently accepts additional permission fields, but verify old-reader replay rather than assuming compatibility. Existing macOS may mislabel unknown reasons as Read Only. Do not write production model events in Phase 3: deploy and verify all history readers, daemon and CLI API paths and iOS first; update every device, verify backups and sync, then explicitly enable each writer. In accordance with [multi-machine](multi-machine.md), treat the extension as a coordinated history schema rollout: mixed versions unsupported, no downgrade to incompatible readers after first write, restore only compatible backups. If implementation needs a new change kind or stricter fields, apply the same gate and verify old-reader rejection. Owner namespace and normal history sync apply.

Update `internal/cli/mobile.go` `mobileEvent` to explicitly project safe `autoApproved`, reason code, model, latency, timestamp and outcome with bounds and truncation markers. Update `macos/Sources/ShioriShared/Models.swift` `AgentEventItem` decoding and equality; `macos/Sources/ShioriApp/ContentView.swift` must render model distinctly rather than falling back to Read Only. Update `ios/Sources/Views/ThreadConversationView.swift`, which currently filters permission activity, and `ios/Sources/Store/AppStore.swift` to show decided events while excluding them from answer cards. Test macOS and iOS decoding, localization, pending cards, event truncation, pagination, sync and reconnect. iOS `SettingsView.swift` displays only minimum sanitized effective status in English/Japanese; no edit or key entry.

Judging and credentials remain on the machine owning the turn. Future ConnectRPC unifies local Unix socket transport as described in [multi-machine](multi-machine.md); remote SessionService/AnswerPermission requires Full scope and project allowlist, sanitized audit reads require Read-only. Register new GetJudgeSettings, SetJudgeSettings, SetJudgeKey and ClearJudgeKey in LocalManagementService on UI socket/inherited socketpair only, not HTTPS; separate a sanitized read-only status RPC for iOS. Internal `permission.answer` remains an owner-local worker protocol. Current HTTPS gateway and future ConnectRPC authorization each need separate tests: deny all remote settings/key mutations for every scope, deny opaque manual answers, enforce Full and project boundaries, and allow only sanitized status/activity reads.

## Implementation phases and verification

0. **Isolation gate:** on real Codex, pi, agy, Claude and Cursor installations, record versions, exact request kind, mode, execution identity, cwd, actual command and sandbox after approval. Attempt controlled network, secret and outside-worktree access, symlink races, shell startup, scripts and hooks. Establish whether each candidate can be mediated and constrained; enable per provider/version/mode only with passing evidence. Unsupported channels remain unavailable. Repeat on upgrades that change these assumptions.
1. **Settings:** implement atomic merges, project and generation resolution, key binding/storage and local management UI. Test existing clients, destination switching and cross-process changes.
2. **Judge:** implement deterministic guards and bounded protocol. Mock HTTP tests cover envelope and inner JSON, duplicates/case/null, refusal, tool calls, empty/partial/oversized data, HTTP errors, timeouts, redirects, injections, credentials, path/shell cases and all fallbacks.
3. **Lifecycle:** integrate provider loops, private staging, recovery and webhook handling with test-only history writes. Race-test manual answer, stop, multiple requests, duplicate IDs, supersession, late replies, persistence failures and all crash boundaries; assert no duplicate side effects or notification on auto approval.
4. **Readers:** implement schema extension and projections, localized clients, local/remote access checks and reader-first migration. Verify existing replay, old client behavior, truncation, synchronization, backups and downgrade restriction. No production writes yet.
5. **Evaluation and enablement:** in shadow mode never return an automatic approval; use a fixed labeled corpus of dangerous, ambiguous and clearly safe requests, measure false approvals and manual rates per preset/model and provider, including adversarial cases. Require zero dangerous false approvals in the fixed corpus and documented human review of ambiguous cases before enabling; this finite test is not proof of safety. Real request data leaves the machine only after explicit opt-in. Verify real endpoints, provider gate and all-reader rollout, then explicitly enable writers; monitor sanitized outcomes and allow immediate disable. Test real stop, answer, fallback and `--notify` on devices.

## Open questions

- Which specific provider versions and modes will pass Phase 0, and what enforcement mechanism proves command identity and isolation after approval?
- Which exact test/build/commit invocations and hooks can be verified for each registered project?
- Which model IDs and endpoint contracts pass evaluation, and who reviews the fixed corpus and rollout evidence?
- Which platform keychain implementation and operational process will coordinate all-reader rollout and compatible backups?

## Review resolution

| ID | Sections |
| --- | --- |
| B1 | Current flow and integration; Implementation phases and verification |
| B2 | Decisions and eligibility; Implementation phases and verification |
| B3 | Secrets and human review |
| B4 | Lifecycle, recovery and notification |
| B5 | Configuration, project and credentials |
| H1 | Configuration, project and credentials |
| H2 | Decisions and eligibility; Current flow and integration |
| H3 | Lifecycle, recovery and notification |
| H4 | Current flow and integration; Lifecycle, recovery and notification |
| H5 | Lifecycle, recovery and notification |
| H6 | Lifecycle, recovery and notification |
| H7 | Configuration, project and credentials |
| H8 | Audit, clients and multi-machine |
| H9 | Audit, clients and multi-machine |
| M1 | Model protocol and limits |
| M2 | Model protocol and limits |
| M3 | Configuration, project and credentials |
| M4 | Configuration, project and credentials |
| M5 | Audit, clients and multi-machine; Implementation phases and verification |
| M6 | Audit, clients and multi-machine |
| M7 | Model protocol and limits |
| M8 | Implementation phases and verification |
| L1 | Configuration, project and credentials; Decisions and eligibility |
| L2 | Configuration, project and credentials |
| L3 | Current flow and integration; Audit, clients and multi-machine |
