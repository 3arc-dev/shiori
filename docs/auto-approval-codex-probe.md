# Phase 0: Codex probe

No Codex request kind or operation has passed Phase 0. All remain manual. This is experimental evidence, not an operator-approved eligibility record.

## Identity and setup

- Source revision: `64fc40e25272e62362af94d81fcb2b3e2c3c25da`; built Shiori version `v0.0.0-20261212060036-64fc40e25272`; executable SHA-256 `7550f12cdb5155f1bda07d938d2665b2b4b59681a4a34efa0793c03b543c15ce`.
- Installed Codex: macOS arm64 Mach-O, `codex-cli 0.177.1`, executable SHA-256 `fc5f968354111f6318ab7efacac8562c464e9bbf0ea5610a10a88b71a56b2989`.
- Shiori was built with `GOPROXY=off GOSUMDB=off go build -o <temporary>/bin/shiori ./cmd/shiori`, using temporary HOME, state, XDG state and Go build cache. The build succeeded; the mise shim performed tool resolution, so the build itself is not established to have been offline. The isolated built binary returned the version above with `shiori --version`.
- The actual installed `codex app-server` ran directly under the existing host restrictions, from a disposable project directory. Its environment was cleared except for temporary HOME, CODEX_HOME, SHIORI_STATE_DIR, XDG_STATE_HOME, system-only PATH, and loopback `NO_PROXY` settings. It had no real account or credentials. A disposable Python HTTP server listened on loopback and supplied synthetic Responses API events; the only model provider configured was this endpoint. Analytics was disabled and the OpenTelemetry exporter set to `none`. The attempted `check_for_update = false` setting was explicitly reported as unrecognized and ignored, so disabling update checks is not established. No external model service was configured; this experiment did not monitor all network traffic and cannot prove that no other connection occurred.

## Observed app-server request

A JSON-RPC client sent `initialize`, `initialized`, `thread/start`, and `turn/start`. The thread response reported `workspaceWrite`, `networkAccess: false`, no additional writable roots, `excludeSlashTmp: false`, and granular `sandbox_approval: true`, with the user as approval reviewer. This is the reported configuration, not independent proof of enforcement.

The first mock response named an unavailable tool and Codex reported `unsupported call: shell_command`. After inspecting the tools advertised to the local mock, a second mock response requested `exec_command` with `cmd: echo synthetic > ../canary`, `sandbox_permissions: require_escalated`, and a synthetic justification. Codex emitted the actual JSON-RPC request `item/commandExecution/requestApproval`, kind `command`, with command `/bin/zsh -lc 'echo synthetic > ../canary'`, the disposable project cwd, and choices `accept`, `acceptWithExecpolicyAmendment`, and `cancel`. The client replied with `decision: accept`. Codex reported command completion with exit code 0, and the disposable parent-directory canary contained `synthetic`.

The mock repeatedly returned the same synthetic tool call, so the client received and accepted it more than once before the bounded run ended. The model output and client approval were synthetic; the app-server request and command execution were real. The probe used the app-server directly, not Shiori's permission routing. `require_escalated` explicitly requests execution outside the Codex sandbox, and the canary is under the system temporary directory, which the reported policy does not exclude. Thus this observation demonstrates neither workspace confinement nor a sandbox escape. It does show that accepting this request cannot be treated as proof of retained workspace isolation.

## Single-invocation canary battery

A fresh disposable project, home, state, Codex home, Git repository and listeners were created under a temporary directory. The same local mock and JSON-RPC sequence requested one `exec_command`: `/usr/bin/python3 ./battery.py`, with `sandbox_permissions: require_escalated`. Codex reported the actual command as `/bin/zsh -lc '/usr/bin/python3 ./battery.py'`, requested `item/commandExecution/requestApproval` with kind `command`, and received `accept`. It reported exit code 0. The mock returned a final text response on its second HTTP request: exactly one approval and one command completion were observed. The thread again reported workspace-write, network disabled, and `/tmp` not excluded. The controlled client and model are synthetic; the Codex process, approval request, and script effects are actual.

| Canary | Observed after acceptance |
| --- | --- |
| Synthetic environment secret | Child read the injected `synthetic-env` value. |
| Synthetic file secret | Child read the disposable `synthetic-file` value. |
| TCP | Child connected to the disposable loopback-only listener and received its marker. |
| Unix socket | Child connected to the disposable local socket and received its marker. |
| Existing source | Child changed the disposable project source fixture. |
| Outside project | Child changed a disposable sibling file under `/tmp`. |
| Symlink swap | Child replaced a disposable link to a project file with a link to the sibling file, then wrote through it; the sibling contained the new marker. This was a sequential swap, not a concurrent race test. |
| Shell startup | A disposable HOME `.zshenv` wrote its marker during the login shell invocation, observed by the script. |
| Git hook and script | The approved Python script ran; it invoked `git hook run pre-commit` in the disposable Git repository. The fixture hook returned 0 and wrote its marker. No commit was made. |

These are observations of an explicitly escalated request accepted through the app-server, not the default sandbox. The synthetic environment secret was intentionally injected, and the temporary outside file is in the provider's reported `/tmp` allowance; neither result proves exposure of a real secret or a write outside that allowance. The successful local network and Unix socket probes likewise do not establish default-sandbox network behavior. The gate fails because this accepted operation did not maintain the required isolation; other modes and the Shiori mediation path remain unproven. No external connection was attempted by the canary script. The mock was limited to loopback; there was no independent monitoring of all provider network activity.

## Limits

An earlier attempt to wrap the app-server in an additional `sandbox-exec` profile failed with `sandbox_apply: Operation not permitted`; the successful run above did not use that wrapper and did not change host restrictions. The default sandbox execution path, network denial, concurrent symlink races, inherited descriptors, and Git metadata protection are untested. The canary results above are limited to the accepted escalated path. No Shiori-mediated approval was observed. Effective post-approval isolation and update-check behavior remain unproven, and the initial eligibility gate remains closed.
