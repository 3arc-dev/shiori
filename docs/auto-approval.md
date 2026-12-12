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

### Isolation and syntax decisions

Test/build execution must protect all existing source files and Git metadata from modification or destructive deletion, including inside the worktree. Only explicitly enumerated build outputs and isolated temporary directories may be written; an output path cannot alias existing protected files. Prove child processes cannot read secrets through inherited environment variables, inherited file descriptors, files, local sockets or other IPC. `internal/app/run.go` `providerEnv` and `internal/app/provider_env.go` `providerCLIEnv` can pass credentials, so the observed child environment and descriptors must be tested, not assumed sanitized. Block access to same-UID management sockets and verify actual enforcement. Controlled attempts at destructive deletion or modification of existing files, secret access, external transmission, outside writes or socket access are Phase 0 failures.

For local commit, protect existing worktree files and permit only the specific Git metadata updates required to create the commit. Inspect hooks, signing, helpers and configuration under the same restrictions. Linked worktrees may share common Git metadata with other worktrees: identify and constrain the precise shared object and ref updates and prove no unrelated worktree or shared configuration is changed. If that scope cannot be enforced, ask. An unverified provider/mode/operation combination is manual.

| Whole command syntax | Static approval | Model judgment | Manual |
| --- | --- | --- | --- |
| Simple literal command with known executable and arguments | Allowed only after whole-command mandatory guard and static match | Allowed only after guard, eligible candidate and gate | Otherwise |
| Pipeline or conditional chain | Only if every component and combined effects are independently proven by the whole-command guard, then existing rule matches | Only if the same proof and a registered exact whole invocation exist | Whenever any component or effect is unknown |
| Redirection, substitution, variable expansion, dynamic path, eval or encoded command | No if effects cannot be proven | No if effects cannot be proven | Yes when uncertain |
| Login shell, alias, function or wrapper | Only with verified initialization, executable identity and whole-command effects | Only with the same proof and registered exact invocation | Otherwise |

The guard analyzes the complete original generated command including all components, not only the individual strings matched by existing static rules. Parsing or enforcement uncertainty always asks. Existing static matching cannot prove safety on its own. This modifies existing pipeline and login-shell behavior when proof is absent; update `internal/app/approval_rules_test.go` `TestCodexApprovalRulesInActiveTurn` expectations and `docs/configuration.md` during implementation.

For judge candidates, register a distinct record binding project ID, canonical execution directory, operation classification, exact original invocation and verified conditions, including the Phase 0 evidence identity. Candidate registration merely permits model evaluation; it is not an automatic grant. Existing machine-wide `exactCommands` is a static allow rule that can skip the judge after guards and is never a substitute for candidate registration. Registration changes are local-only, versioned settings. Unknown or changed bindings ask.

Phase 0 evidence is owned by the local operator and stored in owner-local configuration as an explicit approved record, referencing test results and bound to provider, version, resolved executable identity and digest, effective sandbox/mode, request kind and operation class, plus relevant provider configuration fingerprint. The operator explicitly enables each passing record; a claimed Shiori `inherit` mode alone is insufficient evidence of effective isolation. At reservation, before HTTP, and before provider response, compare observed effective conditions to the record. Unknown, unobservable or mismatched conditions fail the gate. Version upgrades, binary replacement, configuration or effective-mode changes, evidence revocation or changed operation invalidate the record until reverified. Test all invalidation cases. A record does not itself create isolation or an approval channel.

## Current flow and integration

`internal/app/codex.go` `codexTurn.run` loads static rules then passes `len(t.approvals.commands) > 0` to `codexThreadParams`; `codexTurn.handle` repeats that condition before `commandPermission`. Resolve effective judge configuration and provider gate before thread start, set a common shell-approval flag when static rules exist **or** an eligible judge is enabled, and use it both in `codexThreadParams`'s `sandbox_approval` and `handle`. Preserve existing sandbox mode and all other granular policy values. Invalid settings must not grant approval: handle a received request manually. Test the four static-rule/judge combinations, project overrides and invalid configuration. If settings change after thread start, never claim the already negotiated provider policy changed; enable new routing on a subsequent turn if necessary.

`codexTurn.commandPermission` validates metadata and currently calls `matchesApprovalCommand`, `autoApprove` or `queuePermission`. Insert the mandatory guard before static matches and classify before unresolved `queuePermission`. In `internal/app/acp.go` `acpTurn.permission`, after validating current prompt, tool and options with `acpApprovalCommand`, run the same order before `t.add`/`flush`; duplicate option IDs with different kinds are manual. `codexTurn.autoApprove`, agy static paths and MCP/turn paths must enforce the same mandatory guard. For supported third-party empty-form MCP approvals in `codexTurn.handle`, when the mandatory guard cannot approve, construct a sanitized manual request via `queuePermission` with the provider-supported accept/decline response. Unsupported forms or input requests retain the existing unsupported rejection. Regression-test static MCP matches, Computer Use turn reuse and Shiori MCP, including danger guard and unsupported forms. No judge for other request types.

Current supported interactive requests are Codex app-server and agy ACP. Pi, Claude and Cursor use headless CLIs without a Shiori answer channel; their modes and current limitations are in [providers](providers.md). Phase 0 checks all five, but a passing isolation check alone does not create an approval channel. `internal/app/ui.go` `UI.Answer`, `internal/cli/permission.go` `answerPermission`, and `internal/app/permission_socket.go` route manual answers to the execution owner. There is no `internal/daemon/`; serving is under `internal/cli/`, execution under `internal/app/`.

## Secrets and human review

Keep the raw provider request only in execution-owner memory, bounded to its lifetime; never persist it in the judging journal. Separate it from a sanitized projection used for history, UI, mobile API, logs and webhook. Filter `permission.title`, `command`, `commandCandidates`, option names, provider errors, and normal tool input/output at ingestion in `internal/provider/codex_appserver.go` `toolItem` and `internal/app/acp.go` `mergeToolCall`, as well as permission events. Apply the same boundary to all normal events, not only judge audit. Never rely on a regex to prove absence of all secrets: only allow structurally recognized safe fields and values; replace unclassifiable content with a fixed placeholder. Do not transmit a request to the model if confidentiality cannot be established or sanitization changes the operation being judged. No raw HTTP bodies, credentials, userinfo or free-form model reason in logs, history, prompts, webhooks, errors or mobile projections. Secrets must not appear in prompts; API credentials appear only in the authorization header of the verified destination.

**Decision:** initially masked requests are never approvable. The execution owner retains an opaque/masked state and enforces it in `UI.Answer`, the permission socket and provider answer handlers: ordinary `shiori answer`, local UI and remote approval attempts are rejected; deny or cancel remain available without revealing raw data. This avoids blind approval even if a client bypasses the UI. No reveal/confirmation operation is implemented in this release, so none is registered in LocalManagementService. Any future local-only reveal and confirmation-bound answer requires a separately specified same-UID LocalManagementService RPC, owner-side verification and updated migration inventory before use. Test local, CLI and remote bypass attempts and deny/cancel. Revise existing event ingestion and notification documentation, including raw events, and test secret-bearing commands, titles, IDs, options, tool inputs/outputs and failures through every path. This cannot retroactively sanitize already stored history.

## Configuration, project and credentials

In `local/config.json`, add `autoApprove.judge` with `enabled` (default false), preset or custom base URL, model, timeout, confidence threshold, machine-readable exclusion rules and credential reference, plus per-registered-project overrides. Preserve `autoApprove.mcp`, `commands` and `exactCommands`: `ApprovalSettings.compile` compiles the latter two into command rules, while `mcp` configures MCP approvals. `internal/cli/localconfig.go` `updateApprovalSettings` currently decodes and replaces the whole section; change it to locked, validated field-level merge. Both `approvalSettings.set` and `addExactCommands` in `internal/cli/serve.go` must preserve judge and unknown supported fields even for old clients; judge writes must preserve all three existing rule fields. Test concurrent and old-client updates.

Resolve one explicitly registered project on the execution owner against canonical real cwd and all additional directories, with each worktree explicitly registered and within its approved roots. `internal/state/projects.go` `ProjectMatcher.Find` may use git common directory or `repoKey` for display; never use that inference as authorization. No match, ambiguity, deleted/changed registration, outside additional directory or invalid override means manual. Missing override inherits global settings; explicit `enabled: false` disables; malformed overrides fail closed rather than inheriting.

Shiori-managed changes to config, project registry, candidate records, gate evidence and credential references must share a cross-process transaction/lock and monotonically increasing durable generation; adapt `Store.UpdateLocalConfig` and `Tx.saveProject` so the generation changes atomically with each managed mutation. External edits are not covered by that generation: read and compare validated content fingerprints for direct config/project changes and external credential identity/content, without persisting secret values. Process environments are immutable snapshots: a changed external environment is visible only to a new process; if a fresh authoritative credential value cannot be verified by the owner, fail closed and require restart or an explicit managed key. Use a keyed process-local fingerprint for secret comparison, never log or persist it. Reject unreadable or unstable snapshots. Do not assume the Shiori lock synchronizes external writers; require stable reads and compare at each boundary, and fail closed where an externally writable source cannot be made stable through send. Prefer managed credentials for enforceable ordering.

The state coordination API uses the existing cross-process state lock. Config updates, project saves and project removals first durably advance `local/judge-generation.json` under that lock; a failed subsequent write can consume a generation. Reservations fingerprint stable config and project reads with a random process-local key and can include an authoritative external credential identity supplied by the caller. `JudgeTransition` compares the reservation and runs only a short nonblocking transition under the lock; it must never wait for HTTP or perform network I/O. `WatchJudgeSnapshot` polls outside the HTTP operation and cancels its context on an observed change or read failure. The caller must cancel the watch when done, validate all effective settings and provider conditions at every boundary, and discard a result if the final transition fails. Polling does not observe an external edit that is restored between observations, and external writers do not participate in the lock; bytes already sent cannot be recalled. A process environment is not an authoritative refreshable credential source.

Revalidate the complete effective enabled flag, project registration, exclusions, candidate, provider gate, endpoint, credential binding and generation/fingerprints at reservation, immediately before starting HTTP and immediately before provider response. Serialize Shiori-managed changes with the HTTP-start and response transitions under the same cross-process coordination: if a managed change commits first, a queued request does not send; if HTTP starts first, cancel in-flight work when the change commits and discard its result. Already transmitted bytes cannot be recalled. Before responding, a committed change wins and forces manual fallback while live. Detect external changes at boundaries and cancel/discard when observed; external edits that race an already started send cannot be retroactively prevented, so explicitly warn about this limitation and do not claim atomicity with external writers. Test cross-process disable, queued key rotation, project deletion, direct edits, external auth changes and both orderings.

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

The total timeout starts when the execution owner accepts the request and includes queue wait, credential acquisition, HTTP and validation. An expired queued job never starts HTTP and falls back to manual. Test saturated queues and slow credential lookup. Invalid values disable judging rather than silently clamp. The process limit is not a machine-wide guarantee: independent CLI workers each have their own cap. Tests must cover concurrent workers. Explicitly document aggregate resource impact; a future machine-wide coordinator is not assumed.

## Lifecycle, recovery and notification

Generate a fresh `domain.NewID()` public request ID for every request across all turns and fresh opaque public option IDs for each option; retain provider request and option ID mappings only in owner memory, never in history, webhook, logs or progress records. Translate validated public choices back to provider IDs only for the matching live request. Test provider ID reuse across turns through CLI, UI and webhook, and secret-bearing provider identifiers. Reserve the provider request ID, Shiori request ID, turn ID and unique judging generation in the owner's pending registry **before** the HTTP call. Extend Codex `serverRequest/resolved`, turn cleanup and `t.pending`, and agy duplicate-ID detection, `t.permissions`, `buffer.ids` and `cancelPermissions` to cover judging as well as published requests. Supersession or provider cancellation invalidates the job; reuse cannot match a prior generation. Do not block the owner event loop.

```text
judging -> resolving -> resolved
    |          |
    |          +-> response-unknown (manual recovery)
    +-> manual-pending -> resolved
    +-> cancelled
```

Only the owner loop transitions state. Fallback to `manual-pending` permanently invalidates the model generation; a late allow is discarded, never races a human answer. Manual answer is accepted only for a published live pending request; stop cancels the HTTP context and invalidates it, with no new waiting notification. A timeout with a live request publishes manual pending once. Multiple requests have independent identities and bounded concurrency. Never automatically retry an ambiguous provider response.

Extend the existing durable owner-local `Run` record with a required, versioned approval-progress map, atomically persisted before judging starts. It records opaque IDs, generations, provider correlation references represented by nonreversible owner-local digests, and state, never raw commands, provider IDs or keys. A valid empty map means no unresolved approval; a missing field in a run created by the new format, missing/corrupt run, malformed entry or inconsistent history is unknown and blocks automatic recovery. Version old runs explicitly and fail closed if their approval status cannot be established. Require an atomic, durable update of this map before any external effect, and retain it until resolution; no separate optional journal whose existence cannot be proved.

Before responding record `resolving` and decision audit; distinguish decision persisted, response sent and outcome unknown. Correlate Codex `itemId` and agy `toolCallId` to the matching provider execution completion/result and the exact request in owner memory, with durable safe correlation tokens; an approval reply or turn finish alone is not proof of the operation outcome. If correlation is missing, ambiguous, lost on crash, or a completion event is missing, retain unresolved state and require human judgment. Never auto-resume, reapprove or resend an unknown operation. Allow marker removal only after a durable matching outcome or explicit human recovery decision.

Modify `internal/state/runs.go` `Recover`, `recoverRun` and `projectCompletion`: inspect and reconcile approval state before **every** normal run deletion, including the existing finish-recorded branch and non-running branch. Unresolved or inconsistent records block deletion and become `ManualRequired` via `internal/state/crash_recovery.go` `recordCrashInterruption`; `internal/app/ui.go` `autoResumeCrashed` must not restart them. Persist the manual recovery marker before any cleanup; missing expected run records must be detected against durable active-run ownership/index and block recovery, not be mistaken for no request. Test missing/corrupt run and progress state, lost completion events, finish saved immediately before crash, each persistence boundary, ambiguous provider response and explicit recovery, asserting no duplicate effects or responses.

Build a sanitized audit record before approval. If it cannot be safely constructed, publish manual pending. If durable persistence fails, do **not** add another event or respond: stop the turn and reconcile persisted state before manual recovery. `t.add` publishes into a buffer before `flush`, and `internal/state/store.go` `writeFile` can fail after publication during directory sync; an error is not proof that nothing was written. Stage records privately, reconcile by durable identifiers, and do not claim an approval was executed merely because a decision was stored. Distinguish decision recorded, response sent and outcome unknown in the audit.

For manual fallback `internal/app/ui.go` `saveOutput` calls `notifySavedPermissions` in `internal/app/permission_webhook.go`; `internal/state/webhook_notification.go` stores claims in `local/webhook-turns/`. Atomically recheck turn identity, live state and unresolved request before claim. Serialize stop and send-start with the owner; cancel any not-yet-started delivery on stop. A started network attempt cannot be recalled. Guarantee at most one **attempt** per request, not delivery: a crash after claim may lose notification. Auto approval suppresses only `waiting_permission` webhook, not `internal/app/complete.go` completion notifications. Apply the same live-request and stop/send-start serialization to mobile waiting notifications: `internal/app/mobile_notify.go` `enqueueSaved` and `internal/notify/notify.go` `Dispatcher.run` must revalidate before delivery and cancel queued unsent notifications. Started attempts cannot be recalled. Test zero waiting mobile notifications on auto approval, queued notification versus stop, duplicates, no `--notify`, `--notify` and `--notify-webhook`, multiple requests, failed send and subsessions; completion notifications remain independent.

## Audit, clients and multi-machine

Use the existing permission event as first choice: `autoApproved: true`, `autoApprovedReason: "model"`, sanitized command, fixed reason code, model, latency and timestamp, plus response outcome. `domain.Event` is a map and `internal/state/history.go` `validEvent` currently accepts additional permission fields, but verify old-reader replay rather than assuming compatibility. Existing macOS may mislabel unknown reasons as Read Only. Do not write production model events in Phase 3: deploy and verify all history readers, daemon and CLI API paths and iOS first; update every device, verify backups and sync, then explicitly enable each writer. In accordance with [multi-machine](multi-machine.md), treat the extension as a coordinated history schema rollout: mixed versions unsupported, no downgrade to incompatible readers after first write, restore only compatible backups. If implementation needs a new change kind or stricter fields, apply the same gate and verify old-reader rejection. Owner namespace and normal history sync apply.

Update `internal/cli/mobile.go` `mobileEvent` to explicitly project safe `autoApproved`, reason code, model, latency, timestamp and outcome with bounds and truncation markers. Update `macos/Sources/ShioriShared/Models.swift` `AgentEventItem` decoding and equality; `macos/Sources/ShioriApp/ContentView.swift` must render model distinctly rather than falling back to Read Only. Update `ios/Sources/Views/ThreadConversationView.swift`, which currently filters permission activity, and `ios/Sources/Store/AppStore.swift` to show decided events while excluding them from answer cards. Test macOS and iOS decoding, localization, pending cards, event truncation, pagination, sync and reconnect. iOS `SettingsView.swift` displays only minimum sanitized effective status in English/Japanese; no edit or key entry.

Judging and credentials remain on the machine owning the turn. Future ConnectRPC unifies local Unix socket transport as described in [multi-machine](multi-machine.md); remote SessionService/AnswerPermission requires Full scope and project allowlist, sanitized audit reads require Read-only. Register new GetJudgeSettings, SetJudgeSettings, SetJudgeKey and ClearJudgeKey in LocalManagementService on UI socket/inherited socketpair only, not HTTPS; separate a sanitized read-only status RPC for iOS. Internal `permission.answer` remains an owner-local worker protocol. The current HTTPS gateway has no device scopes: test its existing authentication, local-only settings/key API exclusion, owner-side masked-answer rejection and sanitized reads now. After the separate ConnectRPC scope migration is implemented, test Full for answers, Execute and Read-only denial, project boundaries, and sanitized Read-only activity/status. Full scope is not a prerequisite for initial local feature release; remote behavior must satisfy the current gateway restrictions before release. Do not claim future scope enforcement exists today.

## Implementation phases and verification

0. **Isolation gate:** on real Codex, pi, agy, Claude and Cursor installations, record versions, exact request kind, mode, execution identity, cwd, actual command and sandbox after approval. Attempt controlled network, secret and outside-worktree access, symlink races, shell startup, scripts and hooks. Establish whether each candidate can be mediated and constrained; enable per provider/version/mode only with passing evidence. Unsupported channels remain unavailable. Repeat on upgrades that change these assumptions.
1. **Settings:** implement atomic merges, candidate registration, project and generation resolution, key binding/storage and local management UI. Update `macos/Sources/ShioriApp/SettingsView.swift`, `AppStore.swift`, `macos/Sources/ShioriShared/APIClient.swift` and `UILanguage.swift` for editing and English/Japanese labels. Test both languages, existing clients, destination switching and cross-process changes.
2. **Judge:** implement deterministic guards and bounded protocol. Mock HTTP tests cover envelope and inner JSON, duplicates/case/null, refusal, tool calls, empty/partial/oversized data, HTTP errors, timeouts, redirects, injections, credentials, path/shell cases and all fallbacks.
3. **Lifecycle:** integrate provider loops, private staging, recovery and webhook handling with test-only history writes. Race-test manual answer, stop, multiple requests, duplicate IDs, supersession, late replies, persistence failures and all crash boundaries; assert no duplicate side effects or notification on auto approval.
4. **Readers:** implement schema extension and projections, localized clients, local/remote access checks and reader-first migration. Update iOS `SettingsView.swift` and `AppStore.swift` plus shared `APIClient.swift` and `UILanguage.swift` for read-only status and English/Japanese display; test both languages and absence of editing.  Verify existing replay, old client behavior, truncation, synchronization, backups and downgrade restriction. No production writes yet.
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
| N1 | Decisions and eligibility; Isolation and syntax decisions; Implementation phases and verification |
| N2 | Lifecycle, recovery and notification |
| N3 | Configuration, project and credentials |
| N4 | Lifecycle, recovery and notification; Secrets and human review |
| N5 | Secrets and human review; Audit, clients and multi-machine |
| N6 | Current flow and integration |
| N7 | Isolation and syntax decisions; Configuration, project and credentials |
| N8 | Isolation and syntax decisions |
| N9 | Isolation and syntax decisions |
| N10 | Model protocol and limits |
| N11 | Lifecycle, recovery and notification |
| N12 | Audit, clients and multi-machine |
| N13 | Implementation phases and verification |
