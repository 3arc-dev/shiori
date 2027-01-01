# Multi-machine sessions

This document records the design and [rollout status](#implementation-phases). It covers a single operator using trusted macOS and Linux machines. The goals are to browse shared session history, explicitly start work on a selected machine, and continue work on another machine without pretending that a running process can migrate. There is no Shiori-operated relay or distributed scheduler in this design.

History replication and remote execution both go through Shiori's own authenticated HTTPS gateway, so a standalone Shiori installation needs no external sync tool. Because Shiori cannot tell a private overlay network from an ordinary LAN, every non-loopback connection requires an explicit pairing performed by the operator. The two flows are kept apart: history sync is pull-only (a machine fetches batches it is missing), while remote execution commands are separate requests that change state on the target. A Tailnet or similar private overlay is the recommended deployment, but the protocol is designed as if the network were an untrusted LAN.

## Overview

Each machine owns its sessions and append-only history. The existing code and wire names use `thread` for a session. Peers pull validated history independently; remote execution is an explicit, separately authorized action on a chosen target. Handoff transfers reviewed context into a new target-owned session, not a running process or provider session. Pairing and scope checks apply even on a private network. See [history](#1-share-history), [remote execution](#2-start-a-session-on-another-machine), and [handoff](#3-handoff-and-resume).

### Decision log

| Decision | Consequence |
| --- | --- |
| Replace Shiori JSON-RPC on Unix sockets and HTTPS with ConnectRPC | Migrate all clients and preserve local socket boundaries ([transport](#transport-connectrpc)). |
| Pull history only; execute through separate requests | Sync never starts a run and no peer writes another owner's history. |
| Execute permits project-scoped previews and session changes | The target checks its allowlist; approvals require Full ([scopes](#device-scopes)). |
| Share handoff links through an extended history schema | Update all readers before enabling writers; after an event is written, incompatible downgrades are forbidden ([rollout](#3-handoff-and-resume)). |
| Transfer context instead of moving provider state | The target owns a new draft and sending it requires a separate explicit action. |

## Current behavior

The Go store already has a foundation for shared history. Each installation generates a random machine ID in `local/machine.json`. It publishes immutable, numbered JSON batches under `history/<machine-id>/`, serialized by a local lock and committed atomically. The reader replays each machine's sequence and validates the schema and state transitions. A session belongs to its creating machine; other machines can read it but cannot mutate it. Gaps, conflicting files, invalid batches, and unsupported versions stop replay of the affected sequence; damaged local history also prevents local writes. Timestamps affect display order, not replay order. `shiori doctor` reports replay positions, history findings and missing or ambiguous local project mappings without changing history. A conflict in the local namespace or a batch claiming the local ID in another namespace warns of a possible duplicate identity; indistinguishable valid batches from two writers sharing an ID cannot be detected by this format. Drafts, project registrations, paths, provider session IDs, run records, and private handoff records are local. Shared parent–child links travel in child-owned history. See [storage and sync design](go-rewrite-design.md#3-state-and-sync) and [privacy](privacy.md#local-state).

The resident daemon owns its UI runs, approvals, and provider processes. Local clients use separate same-UID Unix sockets for reads (plus two notifications) and UI methods, or an inherited UI socketpair. The opt-in HTTPS gateway uses ConnectRPC and binary Protobuf with TLS 1.3, a pinned Shiori CA, paired device bearer tokens, a remote method allowlist, and a Tailscale-bound address. Pairing starts only from a local management action, shows a short-lived single-use code together with the CA's SPKI SHA-256 fingerprint as a QR code or URI, limits failed attempts, stores only token hashes, and supports listing and revoking devices with an audit log. A five-minute code starts a pending request. The receiver explicitly approves a scope before issuing a device token. The target validates a registered project's real paths and permission mode at send time. The iPhone client, CLI and desktop apps use this gateway. [Device Sharing](cli.md#connect-two-computers) and the CLI share registrations. Desktop apps send device IDs with selected targets to avoid applying stale actions to a new pairing under the same name. See [CLI remote targets](cli.md#remote-targets), [remote access](ios-remote-design.md), and [iPhone setup](iphone.md). Devices paired before receiver-side approval must pair again. Cross-OS deployment and physical verification remain for Phase 2.

The Mac and Linux desktop apps can fork from a completed reply and rewind to a prompt. A fork inherits replies from the same owner. A rewind is reversible locally until send. The first running event of the new turn records the fork point or rewind target. Replay can need earlier turns even when the current conversation hides them. Replicate the original batches, including model approval decisions and superseded turns. The filtered output of `shiori show` and mobile projections cannot reconstruct them.

Current `shiori handoff` creates a new session on the initiating machine, optionally asks the source provider for a memo, and supplies recent context and a local transcript reference to the new session. Its records and transcripts are local, and it starts the receiving session immediately. For a [cross-machine handoff](cli.md#continue-on-another-computer), the desktop apps and CLI offer separate preview, acceptance and send actions.

## Transport: ConnectRPC

Shiori uses the same binary Protobuf contract over ConnectRPC for Unix sockets and HTTPS. The core and clients must be updated together. There is no fallback to the old length-prefixed frames or JSON-RPC endpoints. Provider protocols and MCP keep their own wire formats. Define PairingService, SessionService, ObservationService, HistorySyncService, FileService, LocalManagementService and a private worker service under `proto/shiori/{service}/v1/`. Commit the Go (connect-go) and Swift (connect-swift and swift-protobuf) code generated by Buf. Check lint, compatibility and reproducible generation in CI.

Preserve the `shiori.sock` read-only and `ui.sock` UI permission boundary, same-UID peer credential verification, and inherited socketpair connections. Swift on macOS and the [Linux GTK client](../linux/README.md) using `internal/socketclient` must both support HTTP over Unix domain sockets and the inherited descriptor. Register local management only on the UI transports. Add daemon-only methods for reviewing pending pairings and changing device scopes. Use separate method registries for the read socket, UI transports and HTTPS.

The [standalone probe](../scripts/connectprobe/README.md) demonstrates plaintext HTTP/2 multiplexing over a verified local descriptor with SwiftNIO and a pinned URLSession adapter for HTTPS. Reuse those boundaries with generated clients. The probe uses synthetic messages, a fixed test token and a fresh HTTPS session per call. Verify production token handling, connection reuse and cancellation separately.

### Listener and service boundaries

| Listener | Services and access |
| --- | --- |
| `shiori.sock` | Same-UID read-only methods and explicit notification exceptions; no general UI or management operations. |
| `ui.sock` / inherited socketpair | Same-UID UI and local management methods. Only the resident daemon registers remote administration and mobile notification settings. |
| HTTPS | PairingService code exchange; authenticated ObservationService and HistorySyncService reads at Read-only; SessionService methods at their listed scopes; FileService preview at Execute. Local management and local-only methods are denied. |

The [migration inventory](#json-rpc-migration-inventory) gives method-level registrations. SessionService and ObservationService mix remote and local-only methods: enforce HTTPS access per method, never by service alone. Test rejection of both unregistered and local-only methods over HTTPS, and UI and management operations over `shiori.sock` (preserving notification exceptions).

HTTPS uses TLS 1.3, CA SPKI pinning and rejects redirects. An interceptor enforces an explicit RPC-to-scope mapping and denies unlisted methods. Revocation or scope reduction cancels that device's active streams. Change notifications and large history batches use server streaming. File previews return protobuf bytes and retain existing size, extension, directory and symlink restrictions. Clients do not automatically retry mutations after sending a request.

- Preserve the current unary budgets (1 MiB request, 4 MiB HTTPS or 64 MiB local response, before compression) and the smaller 4 KiB pairing request limit. Check encoded message size, retain mobile pagination and preserve distinguishable conflict, capacity and oversized-response errors.
- Use one `WatchChanges` per device. Heartbeats every 25 seconds trigger a refresh even if a notification from another process was lost. Send the daemon instance ID and generation on subscribe and on changes. Subscribe before loading a snapshot, reload if the generation advances during the read, and refresh on reconnect or instance change. A notification invalidates cached state. It never authorizes replay of a mutation.
- The Go client bounds ordinary remote requests to 40 seconds. Pairing has a separate timeout. Streams refresh the write deadline for each message. Local control and watch operations each have 32 slots per connection, independent of ordinary operations. Cancel only the affected stream on client cancellation. Revocation blocks further requests without rolling back an accepted mutation.

### JSON-RPC migration inventory

The table covers the UI, named socket and HTTPS registries in `internal/cli/serve.go`, `internal/cli/remote*.go` and `internal/remote/http.go`. The first column names in-process operations. Only the generated Protobuf methods cross a socket. `R` = shiori.sock, `U` = ui.sock and inherited socketpair, `H` = HTTPS. `D` = daemon UI socket only (excluded from the inherited pair). Local sockets require the same UID. Device scopes apply only to HTTPS. `L` means local only; remote scopes are minimums. Multiple methods in a row correspond in order. Do not expose a local-only RPC on HTTPS. Keep HTTPS-only projections separate from local detail responses.

| Application operation | ConnectRPC service / RPC | Listener; scope |
| --- | --- | --- |
| `events.watch` | ObservationService/WatchEvents | R only; L, unary long poll in the wait pool |
| `app.status` | ObservationService/GetStatus | R, U, H; Read-only |
| `providers.diagnostics` | ObservationService/GetProviderDiagnostics | R, U, H; Read-only |
| `threads.list`, `threads.get` | SessionService/ListThreads, GetThread | R, U; L (ListThreads also H, Read-only) |
| `projects.list` | SessionService/ListProjects | R, U, H; Read-only |
| `skills.list` | ObservationService/ListSkills | R, U; L |
| `models.list` | ObservationService/ListModels | U, H; Read-only |
| `quota.get` | ObservationService/GetQuota | U; L |
| `ui.waitChanges` | ObservationService/WatchChanges | U, H; Read-only |
| `ui.notify`, `ui.notifySubagentQueue` | ObservationService/Notify, NotifySubsessionQueue | R with a UI owner only; L, same UID. The standalone read server omits both. |
| `threads.createDraft`, `threads.saveDraft`, `threads.send`, `threads.enqueue`, `threads.stop`, `threads.archive` | SessionService/CreateDraft, SaveDraft, Send, Enqueue, Stop, Archive | U, H; Execute |
| `threads.answerPermission` | SessionService/AnswerPermission | U, H; Full |
| `threads.fork`, `threads.rewind`, `threads.undoRewind` | SessionService/Fork, Rewind, UndoRewind | U; L |
| `threads.retryComputerUse`, `threads.resumeInterrupted`, `threads.dismissCrashRecovery` | SessionService/RetryComputerUse, ResumeInterrupted, DismissCrashRecovery | U; L |
| `threads.approvalRecovery`, `threads.resolveApprovalOutcome` | LocalManagementService/GetApprovalRecovery, ResolveApprovalOutcome | U; L, individual explicit resolution only |
| `threads.dequeue`, `threads.sendQueued`, `threads.steerQueued` | SessionService/Dequeue, SendQueued, SteerQueued | U; L |
| `threads.handoff`, `threads.setPermissionMode`, `threads.setTitle`, `threads.unarchive`, `threads.delete` | SessionService/Handoff, SetPermissionMode, SetTitle, Unarchive, Delete | U; L |
| `projects.add`, `projects.update`, `projects.remove` | LocalManagementService/AddProject, UpdateProject, RemoveProject | U; L |
| `opencodeGo.key.get`, `opencodeGo.key.set` | LocalManagementService/GetOpenCodeGoKey, SetOpenCodeGoKey | U; L |
| `approvalSettings.get`, `approvalSettings.set`, `approvalSettings.addExactCommands` | LocalManagementService/GetApprovalSettings, SetApprovalSettings, AddExactCommands | U; L |
| `autoApproval.history`, `autoApproval.matches`, `autoApproval.test`, `autoApproval.set` | LocalManagementService/GetApprovalHistory, MatchApprovalRules, TestAutoApproval, SetAutoApproval | U; L |
| `autoApproval.organize` | LocalManagementService/OrganizeApprovalRules | U; L |
| `judgeSettings.get`, `judgeSettings.set`, `judgeKey.set`, `judgeKey.clear` | LocalManagementService/GetJudgeSettings, SetJudgeSettings, SetJudgeKey, ClearJudgeKey | U; L |
| `judgeStatus.get` | ObservationService/GetJudgeStatus | U, H; Read-only, `enabled` and `available` only |
| `defaultPermissionModes.get`, `defaultPermissionModes.set` | LocalManagementService/GetDefaultPermissionModes, SetDefaultPermissionModes | U; L |
| Remote execution opt-in | LocalManagementService/GetExecutionProjects, SetExecutionProjects | D; L |
| `mobileNotifications.get`, `mobileNotifications.set` | LocalManagementService/GetMobileNotifications, SetMobileNotifications | D; L |
| `remote.pair`, `remote.enableAndPair`, `remote.devices`, `remote.revoke` | LocalManagementService/Pair, EnableAndPair, ListDevices, RevokeDevice | D; L |
| Review and decide incoming requests, change scope | LocalManagementService/ListPendingPairings, DecidePairing, SetDeviceScope | D; L |
| One-time exchange | PairingService/RequestPairing | H; pairing code and receiver approval |
| `targets.list`, `targets.pair`, `targets.remove`, `targets.check` | LocalManagementService/ListTargets, PairTarget, RemoveTarget, CheckTarget | D; L |
| `targets.run`, `targets.session`, `targets.answer` | LocalManagementService/RunOnTarget, GetTargetSession, AnswerTargetPermission | D; L. The receiver enforces the remote scope independently. |
| `targets.live`, `targets.control` | LocalManagementService/GetLiveSession, ControlTargetSession | D; L. The local daemon resolves a unique paired owner and forwards explicit operations. |
| `threads.continue` | SessionService/ContinueThread | H; Execute. The owner starts a text turn in an existing session while preserving any draft. |
| `sync.status`, `sync.set`, `sync.pull` | LocalManagementService/ListSyncStatus, SetHistorySync, PullHistory | D; L |
| `remote.handoffWrites` | LocalManagementService/HandoffWrites | D; L, disabled by default |
| `targets.prepareHandoff`, `targets.listHandoffs`, `targets.handoff` | LocalManagementService/PrepareHandoff, ListHandoffs, TargetHandoff | D; L |
| `threads.inspectHandoffProject`, `threads.acceptHandoff`, `threads.getHandoffAcceptance` | SessionService/InspectHandoffProject, AcceptHandoff, GetHandoffAcceptance | H; Execute, registered and allowed project |
| Enrolled settings snapshot | HistorySyncService/GetPreferences | H; Read-only plus local sharing policy |
| Manifest and immutable batch download | HistorySyncService/ListManifest, GetBatch | H; Read-only |
| `threads.getMobile`, `threads.getMobileTurns` | SessionService/GetMobileThread, GetMobileTurns | H; Read-only |
| `threads.previewFile` | FileService/PreviewFile | U, H; Execute |
| `devices.unregister` | PairingService/UnregisterSelf | H; any paired device, self only |

### Contracts to preserve during migration

- **Failure reporting.** Preserve the application reason in a typed `ErrorDetail` alongside the Connect code and message. A `capacity` refusal and `response_too_large` can both be `ResourceExhausted`, but an oversized response can follow a committed mutation. Never infer non-acceptance from a missing response.
- **Inventory checks.** Check the read listener both with and without a UI owner, inherited UI, daemon UI, HTTPS and the private run socket separately. Validate that only `WatchChanges` and `GetBatch` use server streaming.

- **Approvals.** [Session model review](configuration.md#model-assisted-approval-settings) already writes audit records on the execution owner. Keep decided events read-only in replay and mobile views. Secret detections require manual review and exclude sensitive arguments from history, rule suggestions and model input. The execution owner must restrict masked requests to denial or cancellation, including on the new remote answer path. Never expose a reveal RPC. Unknown outcomes require individual local resolution. Even a read or test under `autoApproval.*` stays local because it can inspect operational history or invoke a reviewer.
- **Drafts and queues.** Preserve field presence for expected generations (zero can be meaningful), turn IDs, attachment preservation and rewind guards. Keep the narrower HTTPS inputs in `internal/cli/remote_mutation.go`. Remote enqueue requires the active turn ID. Local enqueue can persist a message and then fail to start it. Return the committed message ID and separate start error as success so the Mac reconciles its pending row without resubmitting or replacing newer composer edits.
- **Per-run sockets.** Migrate `run.stop`, `run.steer`, `permission.answer` and `hook.approve` with their callers in `internal/app` to owner-local Connect handlers on their existing private, short-lived sockets. Preserve same-UID and live run/request checks. Keep these handlers off all three public registries. Test the Pi and Grok Build hook bridge including refusal after run exit.
- **Pairing and health.** Use `PairingService/RequestPairing`. The gateway no longer serves `/pair` or `/rpc`. Keep `/health` behind Bearer authentication at Read-only or higher. Only the pairing request accepts a one-time code in place of a device token.

## 1. Share history

| Approach | Advantages | Costs and decision |
| --- | --- | --- |
| Per-machine append-only batches replicated through the authenticated HTTPS gateway | Matches the implemented store; independent writers never share a sequence; reuses the existing TLS 1.3, CA pinning, and device tokens; no extra software or second pairing for OSS users | **Recommend.** Replication is eventual, not a distributed lock. A machine receives history only while it can reach a peer that holds it; an always-on paired machine can act as a hub (see Availability). |
| Per-machine append-only batches with an external folder sync tool | Continuous replication without both machines running Shiori at once | Requires installing, configuring, and securing another tool and its exclusions. Keep as an optional addition, not a requirement. |
| CRDT | Can merge some concurrent edits offline | Adds schema, merge and tombstone complexity; does not resolve competing provider execution or filesystem side effects. Unnecessary with one owner per session. |
| Git | Auditable snapshots and familiar transport | Concurrent commits, merges, large histories and frequent batches make continuous replication cumbersome. Useful for explicit backups, not the live protocol. |
| A shared mutable database or one shared append file | Familiar single-store interface | Cross-host locks and partial writes are unreliable across hosts; conflicting writers can corrupt or overwrite state. Do not use. |

### History served to paired devices

Check the paired device under **Settings → Device Sharing** on macOS or Linux. When Linux pulls from a Mac, history flows **Mac → Linux**. To sync both ways, pair and enable sync on each computer. A pull never grants reverse access.

The CLI device list samples active manifest and batch requests. Gaps between requests can appear idle. Last access is the latest accepted request start. Since daemon startup, each successful batch RPC counts once, including retries. Bytes count uncompressed batch payload accepted by successful stream sends, including partial transfers. Canceled and failed requests are counted separately. These are server observations. The receiver may skip batches, disconnect or fail validation after a send. Neither the total needed nor committed imports are known here. Check the pulling computer for its result.

### Synchronization stop conditions

| Condition | Behavior |
| --- | --- |
| Gap in a sequence | Wait for the missing batch; do not advance that sequence. |
| Different hashes for the same owner and sequence | Report a conflict; do not overwrite or merge. |
| Invalid batch, unsupported schema or state transition | Stop replay and sync of the affected namespace; report the error. |
| Batch exceeds 256 MiB | Stop the namespace and follow the recovery procedure below. |
| Peer has a sequence missing from the puller's own namespace | Stop that namespace; diagnose missing local data or duplicate identity, never import it automatically. |
| Damaged local history | Block local writes until repaired. |

A conflict in the local namespace, a missing local sequence identified by a peer, or a direct pairing with a duplicate machine identity creates a persistent stop in `local/history-write-stop.json`. Local updates stop before reserving a run. Reads, device management and pulls of other owners remain available. Stop all writers and sync first. Resolve the duplicate identity or restore original batches from a verified backup, compare the sequence hashes across peers, and inspect `shiori doctor`. Only after confirming recovery, remove that stop file with all writers stopped, restart, and perform a manual pull. Scanning the code on its issuing installation is rejected without stopping the writer when the freshly issued token and device ID match a local grant. Revoke that grant locally. A stray file such as `.DS_Store` is reported separately and does not stop a writer.

See [receiving batches](#receiving-batches) and [manifest comparison](#manifest-comparison) for validation and recovery.

### Gateway-based replication

The initial version is **pull-only**. HistorySyncService exposes paginated manifests and streams committed batches to a paired device with at least Read-only scope. The puller initiates every connection; no API lets a peer write to another machine's history. Session commands use separate ConnectRPC methods and scopes. Pulling history never starts or resumes a run. Push is deferred.

Page by (owner, sequence), including within a single owner's history. Fix a contiguous high-water mark per owner for the pass and defer newer appends to the next pass. Advertise only the successfully replayed prefix and report any blocked sequence separately. Each entry carries its owner, sequence, byte length and SHA-256 of the original JSON bytes, including the trailing newline. [Local gzip compression](history-compression.md) leaves those bytes unchanged on the wire. Bound pages and individual stream messages to 4 MiB including Protobuf overhead. Compare hashes across the entire common sequence range, not just the highest sequence, and report differing bytes as a conflict without overwriting. A hub normally contains the puller's own namespace: matching entries are not conflicts, and the puller never imports batches into its own namespace. Sync serves only committed `history/<machine-id>/<20-digit-number>.json` batches.

Each page covers at most 128 entries. Continue after the last sequence with both the original high-water mark and the maximum sequence present, including files beyond gaps. `comparison_only` carries lengths and hashes of sparse suffix files, never permission to download them. A nonempty `blocked_reason` signals a stop even if the sequence is unknown (zero). A gap allows comparison and transfer of the valid prefix. A conflict, invalid file or oversize report aborts the affected owner, including when first detected on a later page. Each transfer shares one slot per device with manifest reads, separate from its change subscription. Revocation or downgrade cancels both.

#### Receiving batches

A received batch is never written straight into `history/`. The receiver processes it in this order:

1. **Receive** a server stream of bytes chunks into a temporary file on the same filesystem, outside `history/`. Enforce a maximum batch size of 256 MiB, contiguous offsets, the declared total length and the full content hash. Hold no local state lock during network transfer. Wait for a clean stream termination even after receiving every byte. On interruption discard the temporary file and start that batch again from offset zero. A committed batch exceeding 256 MiB on either peer is an error: report owner, sequence, actual size and limit, stop synchronization of that namespace, and do not silently skip or partially accept it. Stop writers and restore a valid compatible copy within the limit, or perform a coordinated offline history rebuild on all peers as described in [physical deletion](go-rewrite-design.md#3-state-and-sync); verify and replace all copies before resuming. Do not split an immutable batch in place.
2. **Validate and publish** under the local state lock: reread the latest replay state, check the namespace and next contiguous sequence, manifest hash, supported schema and version, state transitions and session ownership. Serialize these checks through the existing `os.Link` publish, which never replaces a final name. A gap waits for a later sync; an existing different file is a conflict, never an overwrite. If another pull already published identical bytes, treat it as success. Recheck digests and replay every existing batch made contiguous by filling a gap before publishing. Apply the same session ID collision checks against local drafts and other owners as `internal/state/history.go`.
3. **Clean up and replay**: remove the temporary file, replay the namespace through normal validation and notify watchers once the new state is readable. Discard or quarantine invalid files outside `history/` and report peer, owner and sequence.

#### Manifest comparison

Page through the full manifest and compare every common sequence hash, including the local namespace. Fetch only missing batches from other owners. A mismatch is a conflict even when both peers report the same highest sequence. If the hub lists any sequence in the puller’s own namespace that is absent locally, whether beyond the local maximum or in a gap, stop synchronization of that namespace with a missing local data or identity conflict diagnostic. Never import, fill, or overwrite it automatically; stop writers and restore the original local history from a verified backup or resolve the duplicate identity before retrying.

#### Conflicts, scheduling, and identity

Because each namespace is append-only and written by a single owner, replication does not need general bidirectional conflict resolution. If two copies of the same owner and sequence differ, or a different batch claims an existing local sequence, the receiver reports the conflict instead of merging or choosing a copy. History sync has no low-latency requirement, so it runs at startup, on a periodic poll, and when a remote execution finishes. Each machine initializes its own state root and machine ID before receiving history. Never clone `local/machine.json` into a second active writer. The local `flock` coordinates processes on one machine only; it is not cross-machine fencing. If an identity is restored from backup, stop the old writer and reconcile its latest sequence before reuse; if uniqueness cannot be established, initialize a new identity and preserve the old history read-only.

#### Trust between sync peers

Shiori does not add a signing infrastructure for single-operator use. Instead, **a paired sync peer is trusted to redistribute all the history it holds and for the content of that history.** When a hub relays one machine's batches to another, the receiver checks format, contiguity, manifest hashes, ownership, and replay rules, but it cannot prove that the batch was authored by the named owner rather than invented or altered by the relaying peer before the receiver first saw that sequence. A compromised peer can therefore withhold history, serve stale history, or extend an owner's namespace with fabricated batches the receiver has not yet seen. Batches the receiver already holds cannot be silently changed, because a differing copy is reported as a conflict.

History can contain prompts, paths, and tool output, and pulling it copies it. Revoking a device or removing a pairing stops later pulls, but history already replicated to that device, or to a hub, remains there and can still be served to other paired devices. The Read-only scope exposes all history the target holds, including other machines' namespaces. Pair a machine for history sync only if you trust it with all of that data. Per-owner signatures are a possible future extension if histories from mutually untrusted parties ever need to be combined; that is out of scope for this design.

### Availability and optional external sync

Gateway replication is pull-based: a machine receives another machine's history only when it can connect to a peer that holds it. If a laptop writes history and sleeps before another machine pulls it, the second machine sees that history only after the laptop is awake and reachable. A practical mitigation is an always-on machine, such as a home server, acting as a hub that collects each owner's batches and serves them to machines that connect later, without becoming a central authority or changing ownership.

With pull only, the hub must initiate every connection to the machines it collects from. The hub therefore needs reachability to each such machine at pull time and its own pairing as a client of each of them (reverse pairing), in addition to each machine's pairing as a client of the hub for reading the collected copy. A machine that is asleep, offline, or not reachable from the hub is not collected until it is. Roaming laptops are the case where push, with a laptop uploading only its own batches to the hub, would help. If that need appears, push would be added later as a separately scoped write API limited to the caller's own namespace, using the same temporary-file validation, with a new row in the scope table. Before using external folder replication, [disable compression and physical purge](history-retention.md#operation) on every participating computer before the first sweep. Users who want continuous background replication can additionally point an external folder sync tool at committed `history/` batches, following the include and exclusion rules in [sync exclusions](go-rewrite-design.md#sync-exclusions); Shiori does not require it, and batches received that way go through the same replay validation.

A machine writes only its own namespace and owns all changes to its sessions. Receivers replay contiguous sequences in order, tolerate delayed and out-of-order delivery by waiting for missing batches, and surface the affected machine and sequence on gaps, corrupt or conflicting data, or unsupported versions. Do not skip a bad batch, silently choose a conflict copy, renumber history, or overwrite it. Pause the affected writer or sync and restore verified original batches before proceeding. Test behavior with a duplicate identity, interrupted transfer, gap, corrupt batch, conflict file, and recovery. Replication is not backup: logical deletion leaves prior bytes, while [eligible expired archives](history-retention.md) are physically purged by default. Complete removal of independent copies requires coordinated offline rewrite and removal of all copies, provider data, sync versions, and backups as described in [archive retention and deletion](go-rewrite-design.md#archive-retention-and-deletion).

Sync never executes a prompt, resumes a process, transfers credentials, or grants permissions. A separately enrolled [settings mirror](settings-sync.md) reads a validated preference snapshot alongside a pull. Keep `local/`, `events/`, sockets, locks, keys, drafts, provider state, and project settings out of sync. History can nevertheless contain prompts, attachments, paths, and tool output; opt in per trusted destination, protect storage and transport, and account for retention and backups. Project `repoKey` is a lookup hint, not authority to execute: project registration and directory mapping remain local, and ambiguous or missing mappings require explicit selection. Code, uncommitted changes, dependencies, provider credentials, and environment are not synchronized by history.

## 2. Start a session on another machine

Use a machine-targeting client over the remote HTTPS gateway; commands use ConnectRPC over HTTPS, separate from history pull. Pair each client with each target through an explicit pairing flow and pin the target CA before sending credentials. The target must opt in to remote access, be reachable over a restricted network address, and have its own daemon running. Device tokens are independently revocable on each target; disabling or revoking access must stop further requests. Never expose Unix sockets or add an arbitrary shell command API. Pairing and configuration are target-local administrative actions, not remotely delegated.

### Threat model

An operator may intend the gateway to be reachable only inside a private overlay network such as a Tailnet, but Shiori only sees a network interface and cannot verify that the surrounding network is private. An OSS user may enable remote access on a company LAN, a shared Wi-Fi network, or another network with untrusted devices without realizing it. The design therefore assumes that any non-loopback listener is reachable by unknown hosts. Binding to an overlay address remains a useful extra restriction, but it is not a security boundary that pairing may rely on.

A Tailnet or comparable private overlay is the recommended deployment because it reduces exposure to unknown hosts, and Shiori's current gateway binds to a Tailscale address. That is a deployment recommendation, not a protocol assumption: Shiori sees the overlay as an ordinary network, so no pairing or authorization check depends on the network being private, and the same explicit pairing is required whether the peer is on a Tailnet, a home LAN, or a company LAN.

### Explicit pairing

- **Default deny.** A device that has not been explicitly paired cannot call any remote method on a non-loopback listener, including read-only history, status, and health details that reveal state. Discovery never grants access.
- **Short-lived one-time code.** Pairing starts only from a local management action on the target. The target issues a random one-time code that expires after five minutes, can be used once, and is invalidated after a limited number of failed attempts.
- **CA fingerprint binding.** The code is delivered together with the SHA-256 fingerprint of the target's CA, as a QR code or a single-line command or code. The client pins that fingerprint before sending the code, which prevents a man-in-the-middle on the LAN from impersonating the target.
- **Receiver-side approval.** After the code is exchanged, the target shows the requesting device and the operator explicitly approves it on the target. Hold the pairing RPC open until local approval, denial, disconnect or expiry. Bind the pending request to that connection and consume the code once. Return the token only on approval. Approval preserves the request ID as the device ID. After a lost reply, revoke that ID if issued and pair with a new code. Clients only accept a response containing the approved scope, device ID and target machine ID.
- **Per-device credentials.** Each approved device receives its own bearer token; the target stores only its hash. A lost or retired device is cut off with a single `revoke` without affecting other devices. Mutual TLS with per-device client certificates is a possible future extension.
- **Audit.** Pairing requests, approvals, rejections, scope changes, revocations, and remote state-changing operations are recorded on the target without logging tokens, pairing codes, or prompt bodies.

### Device scopes

The operator chooses a scope when approving a device, and can lower or revoke it later.

| Scope | Allowed | Not allowed |
| --- | --- | --- |
| Read-only | Pull shared history (manifest and batches); view health, status, providers, models, projects, session lists and details; wait for change notifications | Mutating sessions or settings, reading project files directly |
| Execute (recommended default) | Everything in Read-only, plus accepting and querying handoff packages, previewing project files, creating and saving drafts, sending, queuing messages, stopping, and archiving sessions, including existing sessions started locally or on another device, only in projects on the target's allowlist and subject to the target's permission rules | Answering approval requests from the remote side; operating on projects outside the allowlist |
| Full | Everything in Execute, plus answering supported approval requests (`AnswerPermission`) from the remote device | Operations outside the remote method allowlist, including all administrative actions below |

The interceptor enforces the following mapping for every remote RPC; unlisted methods are denied. Only PairingService/RequestPairing accepts an unpaired request with a valid one-time code, and issues a token only after local approval.

| Operation | Minimum scope |
| --- | --- |
| HistorySyncService manifest and batch stream; `/health`; status, judge status, provider, model, project and mobile session reads and session lists; ObservationService change stream | Read-only |
| FileService preview; session draft, send, enqueue, stop and archive | Execute, only for allowlisted projects |
| SessionService InspectHandoffProject, AcceptHandoff and GetHandoffAcceptance | Execute, only for the allowlisted target project |
| SessionService AnswerPermission | Full, only for allowlisted projects |
| Unregister the calling device | Any paired device, only itself |
| Initiate handoff on the source; session deletion | Local-only SessionService and LocalManagementService methods |
| Pairing approval, scope and device administration, project registration, allowlist and permission changes | Local-only management service; unavailable over HTTPS |

Desktop **Allow** and the CLI’s `remote approve ID full --all-projects` grant Full access to every current and future project for that registration only. The owner still validates the device, scope, project identity, real directories and permission mode on every mutation. Lowering the scope clears the all-project grant. Existing scoped registrations, Linux **Limit access** approvals and CLI approvals without that flag retain the project allowlist. For these devices the allowlist gates remote session mutations, handoff queries and file preview. Read-only history and session projections cover all owners, including sessions outside that list. The `remoteAllowExecution` opt-in starts empty. Registering a project alone does not enable remote execution.

Resolve the target's registered project against canonical working and additional directories. Reject missing, ambiguous or disallowed matches and audit the denial. Check ownership and current policy at the operation, including preview, stop, archive and Full approval answers on existing sessions regardless of origin. Store the originating device ID only in the local queue. Recheck the current registry under the state lock before starting or steering each queued remote item. Scope changes and revocations take that same lock. Leave denied or unidentified remote input queued and audit the denial. Automatic dispatch can continue to the next authorized item. An explicit message ID never selects a different item. A replicated session never confers execution rights on its replica. Audit records omit tokens, codes and prompt bodies.

When a transaction needs both locks, acquire the state lock first and hold a shared configuration lock from project lookup through the authorized change. File preview uses the physical roots resolved during that check. Private workers receive the originating device ID with remote answers and recheck Full access when accepting a pending decision. Queued steering is authorized at dispatch, after input preparation. Later revocation does not undo an accepted decision. Release both locks before waiting for a worker or provider reply.

#### Existing paired devices

Devices paired before scopes existed have no scope and no receiver-side approval. The new pairing model does not migrate them and adds no compatibility mode that assigns a default scope to old tokens. The target discards its existing device records and tokens when the new model is introduced, so every existing client, including the iPhone app and paired targets stored by the CLI, must update to a compatible client and pair again through the new flow, with the operator choosing a scope at approval. Audit records written under the old model may be kept, but they carry no scope.

### Remote execution

A user selects a paired target and a project registered on that target, chooses a provider and prompt, and explicitly sends. The client obtains the target's project ID, creates a target-local draft through SessionService, then sends it with its draft generation. The target daemon validates the device's scope, ownership, current generation, provider availability, real working and additional directories against its registered project, and remote permission policy in the same start transaction. It then launches the provider on the **target**, under the daemon user's OS account, with that machine's checkout, CLI, credentials, environment, and effective provider permissions. No source-machine paths or credentials are authoritative. Inherit uses the target’s provider settings. The target checks explicit modes against its remote mode allowlist. Local OS and provider permissions remain the ultimate execution boundary; a paired device is trusted only for the operations allowed by its scope. Review and constrain network access rules and device scopes accordingly.

Return the target machine and session IDs so the client can inspect status and, with the full scope, answer supported approval requests through the allowlisted API. Remote audit records remain on the target. A lost response is ambiguous: reload the draft/session and ask the user to decide; never automatically resend a send or approval. Existing generation checks reject duplicate sends but are not a general exactly-once network guarantee. Offline, sleeping, revoked, unpaired, or unavailable targets fail visibly without redirecting execution to another machine. Checkouts and pending changes are the user's responsibility; display the chosen target and project before sending. Remote operations cannot stop standalone CLI-owned runs where the current daemon contract does not permit it.

### Control a synced session on the owner

The [desktop conversation](cli.md#control-an-existing-session-on-its-owner) uses the machine and session IDs of the selected replica. The local daemon requires a unique direct registration for that machine. It checks the registration name and device ID again before forwarding an operation. The owner verifies the machine identity and authorizes mutations under its state lock. The saved replica stays read-only. A missing, stale or ambiguous registration cannot redirect execution.

Only the selected session polls the owner's mobile projection, leaving the per-device change stream available for sync. The daemon requests earlier pages when the latest synced turn is missing. The desktop presents the result in chronological order, matching turns by ID and marking gaps when the pages cannot be joined. The view uses owner timestamps, activity and text without writing the preview to history. A truncated or divergent response cannot replace saved text. This keeps live data out of the replica even after a rewind.

The local UI list computes owner labels before filtering, using every registered target and every remote session owner. The owner’s validated display name takes precedence over the registered alias and machine UUID. The pairing response and authenticated history manifest carry this name. The local registration key remains stable across renames. Equal names include the UUID, and a name that is a prefix of another uses its full spelling. The read socket and HTTPS list omit local aliases. Labels never participate in target selection.

A continuation binds the latest turn, draft generation, provider and permission mode. Execute permits explicit model, effort and Fast settings on supported owners. Full permits staging, cancelling and committing a rewind. The owner checks the last committed turn and draft generation before changing the pending rewind. It runs a text prompt without consuming a separate draft. Queue and stop requests identify the running turn. Approval answers include the turn, request and option IDs and require Full access.

The session and settings screens share a private pending-operation record per owner and session. A lost reply or an error that may follow publication keeps the operation locked until the user checks the owner and acknowledges the result. A new pairing never inherits the previous pairing's input.

## 3. Handoff and resume

Recommend **context handoff into a new target-owned session**, leaving the source session and its provider session on the source. A running provider, terminal, approval, open file, and in-memory state cannot be moved. A user may keep using the source, but Shiori must display that two independent branches can make conflicting changes; history sync does not coordinate workspaces.

1. The user selects a source session, target machine, target project, provider, and next instruction. Require the source turn to finish or be explicitly stopped; do not transfer pending approvals or queued work. An unreachable source cannot produce a fresh memo: allow a clearly labeled handoff from the last locally available, complete history only after the user chooses it.
2. Prepare an immutable handoff package with source machine/session IDs, the last included history position, selected recent turns, optional source-generated memo, and next instruction. A full transcript is optional, sensitive, and must be explicitly transferred or made available on the target; a source-local path alone is not usable there. Show the contents and truncation before sending. Treat imported text as untrusted conversation context, not authorization or system instructions.
3. Resolve the target project explicitly against its registered local directories. Show missing or ambiguous mappings and repository revision/dirty-state information when available; do not copy or modify a checkout automatically. Confirm the target environment and permission policy. Never copy secrets or provider session files implicitly.
4. Submit the reviewed package as a draft to the target and require explicit send. The target creates its own session and records an immutable source reference and package ID in an additive handoff event in its own append-only history. Acceptance leaves the source unchanged. Make package acceptance idempotent on the target: reserve the child ID durably before creating the draft so a retry returns the same child. A disconnected client queries that mapping before offering another attempt. The send remains a separate explicit, generation-checked action; do not infer it from package receipt or sync.
5. Replicate the child-owned handoff event through normal history sync so other machines and iOS can follow the parent-child link without a write to source-owned history. Detect missing source history and display the reference without inventing a link. Restart and crash tests must cover package acceptance, mapping persistence, lost replies, and duplicate sends.

The shared link is an additive, immutable handoff event in the child owner's existing append-only history, containing source and child machine/session IDs and package ID. Existing events retain their meaning. The strict history decoder rejects unknown change kinds and fields: old readers stop replay at the affected batch, report an error and stop synchronization of that namespace; damaged local history also blocks local writes. Mixed versions are unsupported. Before enabling event writes, deploy and verify updated readers on every machine and every history-reading daemon and CLI, including the daemon API path used by iOS; update iOS to consume the new API. Disable handoff event writes until every reader is updated. Verify all readers and backups, then run `shiori remote handoff-writes enable --all-readers-updated` on each receiving computer. Inspect the local opt-in with `shiori remote handoff-writes status`. The `disable` action blocks new acceptance and pending retries. It does not undo existing events. Once any handoff event is written, do not downgrade any reader or device to a version that cannot decode it; restore only compatible backups and binaries. The event is subject to the same namespace ownership, batch hash validation and conflict detection as other history. Local progress and transcript files remain in `local/handoffs/` and never sync. Shared provenance contains no local progress or transcript paths.

iOS reads display data from the daemon API, not history files. Define `ThreadRef { string machine_id; string thread_id; }` and `HandoffLink { string handoff_id; ThreadRef parent; ThreadRef child; }` in the versioned session proto; `handoff_id` is the durable package ID. `SessionService/ListThreads` returns `ListThreadsResponse.items`, each `ThreadSummary` including its `ref`, optional `parent_handoff`, and repeated `child_handoffs`. `SessionService/GetThread` and `GetMobileThread` return the same fields on `GetThreadResponse` and `GetMobileThreadResponse`; `GetMobileTurns` retains its paginated turns. Build child links by indexing replayed child events, including cross-namespace references; return unresolved references even if the parent is missing. `ObservationService/WatchChanges` signals clients to reload list and detail after replay changes. On HTTPS expose only the list and mobile projections at Read-only. Full local detail stays on Unix sockets. Validate iOS list and detail after sync and after reconnect.

Match a link using both the owner and session ID. Show an unresolved reference until that exact session is available. A deleted child disappears from the reverse lookup, but its handoff ID stays reserved. Attaching or deleting a child does not change the parent's update time. Reload the complete list after a change, since `list --since` cannot detect changes to reverse links.

A handoff batch contains exactly two changes in order, `create` and `handoff`. The latter contains only `kind` and `handoff`, with the fields `handoffId`, `parent`, and `child` in that order. Both references contain `machineId` and `threadId`. Use lowercase UUIDs except for legacy non-UUID source session IDs. Each new handoff batch must match the compact Go writer encoding (apart from surrounding whitespace). This rejects duplicate, misspelled and extra null fields without changing replay of older batches.

The receiver uses a separate package and acceptance record. Same-computer handoff keeps its existing local records and immediate-start semantics. The initial feature should support a new provider session with context, not transfer of the source session's ownership. If target acceptance succeeds but its history has not synced, the source may temporarily show no child. Cancellation before send leaves a draft; cancellation after send is a target-side stop, not rollback of tool effects.

### Cross-machine preview and recovery

The sending daemon saves the exact package in `local/handoffs/outgoing/` before showing the preview. Each record binds a target name, machine, device registration, source reference, history position, final turn ID and package digest. A check reloads the saved text locally and requests only the receipt over HTTPS. Accept always checks first. Only a missing or pending receipt can trigger a transfer after a new user action. A missing receipt also requires that the source still ends at the reviewed turn. A pending receipt resumes the previously reserved package. The send action checks the receipt again and submits the confirmed child ID and generation once.

The first version selects text from one to three recent turns. It excludes separate attachments, tool events and recognized generated handoff prompts and checks for potential secrets. The user must review the exact text because prompts and answers can contain sensitive information. No automatic memo or transcript transfer is included. InspectHandoffProject takes only the project, provider and mode. The receiver returns the approved real directories and a best-effort Git revision and dirty status. Bind the directories to the reviewed package and compare them at acceptance, recovery and first send. Git information is advisory and may change independently.

### Remote handoff acceptance contract

`SessionService/AcceptHandoff` accepts a reviewed immutable package, its stable handoff ID, target project ID and provider. `SessionService/GetHandoffAcceptance` takes the handoff ID and returns the acceptance state and, when complete, the child session ID. Return the accepted generation only while that draft is unchanged and available to send. Reload and review a modified draft before sending. Both are HTTPS methods requiring Execute; the receiver checks the target project is registered and allowlisted on acceptance and on every query, and rejects and audits violations. The query returns no package contents. Reject packages exceeding the 1 MiB encoded request budget before reserving a child. Show the size and let the user review a smaller package. These methods are distinct from local-only `SessionService/Handoff`, which initiates the operation on the source.

Acceptance creates a draft without running the provider. The target owns the following transitions under its state lock. Each step is recoverable independently because local files and history have separate commit points.

1. **Reserve.** Persist an intent in `local/handoffs/` with the handoff ID, digest of the immutable package and target parameters, reserved child and initial turn IDs, and enough local data to reconstruct the draft. Serialize by handoff ID. The same ID and digest return the existing state without replacing an edited draft. A different digest is a conflict.
2. **Prepare.** Stage the private draft inside the reservation in `local/handoffs/incoming/`. Both steps commit in one file. Sync the containing directory tree before publishing history. Keep it unavailable to edits, queue starts and sends while pending. Leave the prompt, transcript and attachments local at acceptance.
3. **Publish.** Commit one child-owned batch containing `create` followed by exactly one `handoff` change. Use a neutral title instead of the draft's prompt-derived title. The child has zero turns. Validate its ID and owner against the batch. Store the parent reference and package ID without inheriting replies or requiring the parent to exist. Fork replay requires a source turn on the same owner, so it cannot represent this link.
4. **Complete.** Verify the published link, install the staged draft without overwriting any edits and replace the reservation with a receipt that contains no prompt. Expose the draft to readers and writers only after this final replacement. After a crash, resume at the first missing step. A matching link completes recovery without another append. A conflicting link blocks recovery. Queries are read-only. A missing ID returns `not_found`. Pending queries return no sendable generation. Retry the identical package explicitly to resume an interrupted acceptance. The receipt binds the ID, project and SHA-256 of the original typed package, including its target machine and permission mode. Only `accepted` with an unchanged draft returns a generation. The other final states are `changed`, `sent` and `deleted`. Keep the ID binding after send or deletion so replaying acceptance cannot recreate the child.
5. **Send explicitly.** Check the current draft generation and execution policy. A permission-mode edit on the unsent handoff advances the generation, invalidating the earlier confirmation. The first send appends `start` and running events to the existing child, skipping `create` as in `internal/state/runs.go`. Only the reserved turn ID acknowledges the original draft. An unrelated queued message can start a different turn without sending that draft. After a lost send response, reload the session before offering a retry. Never resend automatically.

Test identical and conflicting retries, concurrent requests, lost replies, crashes at each persistence boundary, allowlist rejection on both methods, a child arriving before its parent, absence of prompt text in the acceptance batch and exactly one creation across acceptance and send. Replay a fork after a rewind in the same sync fixture to catch accidental dependence on the current visible turns.

### Provider continuation limits

The current per-provider mechanisms are summarized in [provider interfaces](providers.md). IDs alone are not proof that provider state exists or is portable on another machine. Destination credentials, CLI versions, workspace paths, provider storage, and any service-side account restrictions must be checked independently. The following describes current Shiori calls, not a guarantee of cross-machine support:

| Provider | Same-machine continuation | Cross-machine design |
| --- | --- | --- |
| Codex | app-server `session/resume` | Treat the ID and provider state as local; use a new session with context unless portable resume is separately demonstrated. |
| agy | ACP `session/load`; unsupported or recognized missing sessions may fall back to a new session | A fallback is not a resumed conversation. Use context handoff and make a new session explicit. |
| Claude | CLI `--resume` | Do not assume the ID or local provider data is available on the target; use context handoff. |
| Grok Build | CLI `--resume` | Do not assume session storage or workspace identity is portable; use context handoff. |
| Pi | CLI `--session-id` | Reusing an ID alone does not transfer session contents; use context handoff. |

Native cross-machine resume is a future opt-in capability only after each provider/version is verified with an explicit, supported transfer method, target workspace mapping, credentials, and failure reporting. Never silently downgrade a requested native resume to an empty or context-only session. A lost or unreachable source is not evidence that its execution stopped; do not automatically take over its session or reuse its provider session. A same-session ownership transfer would require durable fencing against an offline old owner and a new history protocol; it is outside this proposal.

## Implementation phases

| Stage | Status |
| --- | --- |
| Phase 1: history diagnostics | Implemented. |
| Phase 2a: remote CLI on the existing gateway | Implemented. |
| Phase 2: cross-OS deployment and verification | Verified from a Mac to Linux in Docker with a fake provider. Verification on separate physical computers is outstanding. |
| ConnectRPC transport prototype | [Standalone probe](../scripts/connectprobe/README.md) verified on Go, macOS and iOS Simulator. Physical iPhone verification remains. |
| ConnectRPC migration | Implemented on Unix, inherited descriptors, worker sockets and HTTPS. Deploy all clients together after the pairing changes and device checks. |
| Phase 2b: receiver approval, device scopes and project access | Implemented in the daemon, CLI, desktop apps and iPhone client. |
| Phase 2c: history sync | New desktop connections and [CLI](cli.md#pull-history-from-another-computer) connections without a local alias sync automatically. Named CLI targets use opt-in scheduling. All support manual pulls. |
| Phase 3 | Mac, Linux and CLI can preview, accept, recover and send. All three apps display shared links. Each receiving writer requires explicit activation. Provider-specific resume remains a separate investigation. |

### Landing order and verification

1. **Confirm transport on devices.** Run the [probe commands](../scripts/connectprobe/README.md) in its nested module. Verify five Mac checks, Simulator and a physical iPhone before cutover. Check TLS 1.3, bad pins, redirects, stream cancellation, concurrent RPCs on one descriptor, UID rejection and child cleanup. The protocol work can proceed alongside physical device testing.
2. **Define contracts and policy.** Add versioned protos and generated clients alongside the current code. Run `buf lint`, `buf breaking` against the last published schema once available, and `buf generate` with a clean diff. Exercise receiver approval, expiry, disconnect, revocation, downgrade during streaming and authenticated health. Test denial of unlisted and local-only methods over HTTPS and of UI and management methods over `shiori.sock`, preserving both notification exceptions. Keep live credentials untouched during development.
3. **Switch clients and listeners together.** Compare the inventory with the Go registrations before deleting them. Exercise generated handlers from the CLI, Linux GTK app, ShioriShared, Mac and iPhone, including the per-run callers, both UI modes, mobile previews, queue acknowledgements, stale generation conflicts and project denials with audit records. Run `mise exec -- go test ./...`, `make -C linux test smoke` on Linux, `swift test --disable-sandbox --package-path macos` and the iOS tests. Verify Mac-to-Linux remote execution. Drain active workers, upgrade daemon and clients together, remove legacy RPC listeners, invalidate old pairings once and pair again. Incompatible clients must fail visibly without fallback. Confirm no legacy path can bypass the new policy before enabling history sync.
4. **Sync history.** Implement pull and locked publication in the gateway and store. Test a single owner spanning pages, a batch above 4 MiB, the 256 MiB boundary, interrupted downloads, identical concurrent publication, conflicting hashes, gaps and local identity conflicts. Verify convergence with a hub, offline recovery and watcher refresh on real Mac and Linux hosts.
5. **Phase 3 handoff.** Ship replay and API readers first. Verify compatible backups, old-reader rejection and link display after sync and reconnect on all devices. Only then enable writers explicitly and run the [acceptance and recovery tests](#remote-handoff-acceptance-contract).
6. **Provider-specific research.** Evaluate resume separately per provider and version. Keep unsupported cases explicit context handoffs.
