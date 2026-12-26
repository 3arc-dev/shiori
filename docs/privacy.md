# Privacy and data flow

Shiori stores session state locally and has no Shiori-operated cloud service or telemetry. It is designed for one operator and devices they trust. Use operating-system permissions and the [provider's permission modes](configuration.md#permissions) to control access to project files.

## Local state

[Settings mirroring](settings-sync.md) is off by default. An enrolled desktop can read selected presentation preferences, desktop alert switches and, with additional opt-in, auto-archive thresholds. It cannot set approvals, choose models or change execution permissions.

Both the app and CLI use the state directory selected by `SHIORI_STATE_DIR`, an absolute `XDG_STATE_HOME` followed by `shiori`, or `~/.local/state/shiori`. Compare the state roots with `shiori status --json` when a CLI run does not appear in the app.

The directory contains:

- `history/` for session and turn history, including messages and tool output.
- `local/` for machine identity, projects, drafts, config, local handoff transcripts, and runtime records. Unsent remote instructions and their original turn and execution settings stay here across restarts, separately for each pairing. Clearing the text or receiving a successful send or queue response removes that input. Before sending a desktop session control request, Shiori writes a private record here with the target, operation, prompt or approval identifiers. It removes the record after success, a definite refusal or your explicit confirmation of an uncertain result. These records stay on this desktop.
- `events/` for completion records and, when remote access is active, the remote operation audit log.

The app automatically archives inactive sessions according to recency and project. Pinning a session in the Mac sidebar prevents automatic archiving on that Mac. If you manually archive a pinned session, the Mac app asks for confirmation. Archiving removes the pin, and restoring the session leaves it unpinned. Pins are stored in `local/pinned-threads.json` and do not sync to other machines. Expired archives and manually deleted sessions get a deletion marker. They disappear from normal queries, and prior data can remain in the append-only history. [Physical deletion](history-retention.md) is enabled by default for eligible archives at expiry (normally 30 days). Restoring an archive before expiry cancels the purge. Treat the state directory and backups as sensitive.

[Archived history compression](history-compression.md) also runs by default at startup and hourly. Gzip provides no confidentiality. Back up history and upgrade all readers and relays before starting updated cores. Downgrades after compression or purge are unsupported. To defer both changes, set `SHIORI_HISTORY_COMPRESSION=0` and `SHIORI_HISTORY_PURGE=0` for every core and CLI and reinstall any daemon with those settings.

The core communicates with the Mac and Linux apps over Unix sockets for the same operating-system user. Standalone `shiori serve` exposes read-only methods on a local socket but also runs compression and expiration. Local `list` and `show` can trigger expiration too. [Prepare each launch environment before upgrading](history-retention.md#operation). Local processes running as the same user can have access to Shiori state or approvals. The local MCP session reader can read across projects within that state directory.

Approval requests and tool events can contain sensitive text supplied by the provider, such as command lines, titles, option labels, and tool input or output. Shiori stores these events in local history so you can inspect and answer requests; provider request and option ID mappings remain in execution-owner memory during the turn. Treat the state directory and backups as sensitive.

## Network access

| Feature | Destination and data |
| --- | --- |
| Agent execution | The selected CLI may send prompts, attachments, or files it accesses to its provider. Shiori does not operate a relay for this traffic. |
| Live session controls | Opening a synced session can fetch recent turns and pending approvals directly from its paired owner. Instructions and approval choices go to that owner through the local daemon. Sent prompts become part of the owner's session history and can sync to peers. |
| Computer handoff | Preview stores the reviewed text and project details under `local/handoffs/outgoing/`. Acceptance copies the text into a private draft on the target. The parent and child IDs become part of shared history at acceptance. On send, the target provider receives the prompt and the prompt enters normal session history. Review the text before transferring it. |
| Provider handoff | The receiving agent gets recent conversation context and any handoff summary in its initial prompt. The full transcript file is stored locally and is available to the agent according to its permissions. |
| Quota and model updates | Shiori queries supported CLIs and local data sources. OpenCode Go quota checks contact OpenCode using the selected API key. [Provider configuration](configuration.md#quota-display) |
| Completion webhooks | An opted-in CLI run sends status, IDs, model and provider, and may include project, host, working directory, reply text (up to 4,096 UTF-8 bytes), GitHub pull request URLs from the full reply, error details, or approval request titles, commands and options, to the configured receiver. The token is sent in the authorization header. [Webhook setup](configuration.md#completion-webhooks) |
| Session approval reviewer | After consent, eligible shell commands, MCP and CLI tool names and arguments, a working-directory scope classification and your global and project review instructions go to the selected CLI provider. The preview can also send these data. Command arguments and review notes can contain secrets. The receiving computer stores manual review explanations in session history. [Approval settings](configuration.md#model-assisted-approval-settings) |
| [Paired computers](cli.md#connect-two-computers) | A paired computer can read and copy all shared history, including relayed copies. Automatic pulls are opt-in. Revocation prevents future access and cannot recall copies. Remote execution and permission answers require additional grants. |
| iPhone access | When enabled, paired devices can read session data and send supported requests to the paired Mac or Linux computer over HTTPS on the Tailnet or an explicitly configured private IPv4 LAN. [Pairing and revocation](iphone.md) |
| Optional iPhone notifications | Configured ntfy delivery sends event and session metadata to the specified endpoint. Project names are included only when enabled. [Notification setup](iphone.md#optional-notifications) |

Review logs and screenshots before sharing them. Reports can usually be reproduced with a sample project and synthetic prompts.
