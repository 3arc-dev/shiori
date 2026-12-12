# Multi-machine sessions

This is a proposed design, not a description of features that are already available. It covers a single operator using trusted macOS and Linux machines. The goals are to browse shared session history, explicitly start work on a selected machine, and continue work on another machine without pretending that a running process can migrate. There is no Shiori-operated relay or distributed scheduler in this design.

History replication and remote execution both go through Shiori's own authenticated HTTPS gateway, so a standalone Shiori installation needs no external sync tool. Because Shiori cannot tell a private overlay network from an ordinary LAN, every non-loopback connection requires an explicit pairing performed by the operator. The two flows are kept apart: history sync is pull-only (a machine fetches batches it is missing), while remote execution commands are separate requests that change state on the target. A Tailnet or similar private overlay is the recommended deployment, but the protocol is designed as if the network were an untrusted LAN.

## Current behavior

The Go store already has a foundation for shared history. Each installation generates a random machine ID in `local/machine.json`. It publishes immutable, numbered JSON batches under `history/<machine-id>/`, serialized by a local lock and committed atomically. The reader replays each machine's sequence and validates the schema and state transitions. A thread belongs to its creating machine; other machines can read it but cannot mutate it. Gaps, conflicting files, invalid batches, and unsupported versions stop replay of the affected sequence; damaged local history also prevents local writes. Timestamps affect display order, not replay order. `shiori doctor` reports replay positions, history findings and missing or ambiguous local project mappings without changing history. A conflict in the local namespace or a batch claiming the local ID in another namespace warns of a possible duplicate identity; indistinguishable valid batches from two writers sharing an ID cannot be detected by this format. Drafts, project registrations, paths, provider session IDs, run records, and handoff records are local. See [storage and sync design](go-rewrite-design.md#3-state-and-sync) and [privacy](privacy.md#local-state).

The resident daemon owns its UI runs, approvals, and provider processes. Local clients use separate same-UID Unix sockets for read-only and UI methods. The opt-in HTTPS gateway serves `POST /pair`, `POST /rpc` (a versioned JSON-RPC envelope with a remote method allowlist), and `GET /health`, and uses TLS 1.3, a pinned Shiori CA, paired device bearer tokens, a remote method allowlist, and a Tailscale-bound address. Pairing starts only from a local management action, shows a short-lived single-use code together with the CA's SPKI SHA-256 fingerprint as a QR code or URI, limits failed attempts, stores only token hashes, and supports listing and revoking devices with an audit log. The current exchange issues a device token as soon as a valid code is presented; there is no receiver-side approval and a device has no scope. The target validates a registered project's real paths and permission mode at send time. The iPhone client and the Phase 2a remote CLI use this gateway. The CLI stores paired targets locally, lists target projects, starts drafts, inspects threads, and answers approvals. See [CLI remote targets](cli.md#remote-targets), [remote access](ios-remote-design.md), and [iPhone setup](iphone.md). Cross-OS deployment and verification remain for Phase 2, and gateway-based history sync, receiver-side pairing approval, and per-device scopes are not implemented yet. Devices paired under the current model are not migrated; see Phase 2b.

Current `shiori handoff` creates a new thread on the initiating machine, optionally asks the source provider for a memo, and supplies recent context and a local transcript reference to the new session. Its records and transcripts are local, and it starts the receiving session immediately. It is not a cross-machine handoff ([CLI reference](cli.md#handoff)).

## 1. Share history

| Approach | Advantages | Costs and decision |
| --- | --- | --- |
| Per-machine append-only batches replicated through the authenticated HTTPS gateway | Matches the implemented store; independent writers never share a sequence; reuses the existing TLS 1.3, CA pinning, and device tokens; no extra software or second pairing for OSS users | **Recommend.** Replication is eventual, not a distributed lock. A machine receives history only while it can reach a peer that holds it; an always-on paired machine can act as a hub (see Availability). |
| Per-machine append-only batches with an external folder sync tool | Continuous replication without both machines running Shiori at once | Requires installing, configuring, and securing another tool and its exclusions. Keep as an optional addition, not a requirement. |
| CRDT | Can merge some concurrent edits offline | Adds schema, merge and tombstone complexity; does not resolve competing provider execution or filesystem side effects. Unnecessary with one owner per thread. |
| Git | Auditable snapshots and familiar transport | Concurrent commits, merges, large histories and frequent batches make continuous replication cumbersome. Useful for explicit backups, not the live protocol. |
| A shared mutable database or one shared append file | Familiar single-store interface | Cross-host locks and partial writes are unreliable across hosts; conflicting writers can corrupt or overwrite state. Do not use. |

### Gateway-based replication

The initial version is **pull-only**. The puller initiates every connection, authenticates with its own device token, and fetches history that its peer holds; no API lets a peer write into another machine's `history/` directory. History pull uses new read-only, side-effect-free JSON-RPC methods (proposed names `history.manifest` and `history.getBatches`) added to the existing remote method allowlist and carried by `POST /rpc`, so it shares the current gateway route, TLS 1.3 transport, pinned CA, and per-device bearer tokens; a device needs at least the Read-only scope described below. A separate HTTP read endpoint would be a possible alternative, but it would add a route outside the current `/pair`, `/rpc`, and `/health` set without a functional benefit. Pushing batches to a peer is not part of the initial version; it is a possible later extension if hub operation shows a need (see Availability).

Pull sync and remote execution are separate flows, distinguished by method and scope rather than by HTTP verb. Remote commands such as `threads.send`, `threads.enqueue`, `threads.stop`, `threads.answerPermission`, and `threads.archive` are JSON-RPC requests carried by `POST /rpc` over the same HTTPS channel. They change state on the target, require at least the Execute scope (Full for approvals), and are audited. Pulling history never starts, resumes, or influences a run. The existing read-only RPC methods such as `threads.list` travel the same way, so what separates pull from commands is the direction of data flow and the absence of side effects on the peer. The full method-to-scope mapping is in [Device scopes](#device-scopes).

The history API exposes a manifest of the history namespaces a machine holds, each with its owner machine ID, the highest contiguous sequence, and batch hashes, and transfers committed batches by namespace and sequence range. A puller compares the manifest with its own replay positions and requests only missing batches. Sync transfers only committed `history/<machine-id>/<20-digit-number>.json` batches; temporary files, conflict copies, and unrelated files are never served or treated as history.

#### Receiving batches

A received batch is never written straight into `history/`. The receiver processes it in this order:

1. **Receive** the bytes into a temporary file in a staging directory on the same filesystem, outside `history/`, with a size limit.
2. **Validate** the temporary file: the namespace owner matches the manifest entry and is not the local machine ID; the sequence is the next contiguous one for that owner (otherwise keep it in staging until the gap fills); the content hash matches the manifest; the schema and version are supported; and its state transitions apply to the receiver's current replay state and respect thread ownership. This needs an entry point that checks a candidate batch against the current replay position without committing it.
3. **Commit** through the existing publish mechanism, which links the complete file to its final name without replacing an existing sequence. If the final name already exists with different bytes, report the conflict and do not overwrite.
4. **Clean up and replay**: remove the temporary file, then replay the namespace through the normal replay validation, which stays the final authority.

A batch that fails any check is discarded or quarantined outside `history/` and reported with the peer, owner, and sequence. A broken batch therefore never occupies a sequence number and cannot block or conflict with a later valid batch.

#### Manifest comparison

The initial version compares full manifests, which is simple and easy to verify. If history grows large enough to make this a bottleneck, optimize after measuring: in the normal case compare only each owner's highest contiguous sequence and a cumulative hash over its batch hashes, and fetch per-batch hashes for an owner only when those values differ. The batch format and replay rules do not change.

#### Conflicts, scheduling, and identity

Because each namespace is append-only and written by a single owner, replication does not need general bidirectional conflict resolution. If two copies of the same owner and sequence differ, or a batch arrives for a namespace that claims the local machine ID, the receiver reports the conflict instead of merging or choosing a copy. History sync has no low-latency requirement, so it runs at startup, on a periodic poll, and when a remote execution finishes. Each machine initializes its own state root and machine ID before receiving history. Never clone `local/machine.json` into a second active writer. The local `flock` coordinates processes on one machine only; it is not cross-machine fencing. If an identity is restored from backup, stop the old writer and reconcile its latest sequence before reuse; if uniqueness cannot be established, initialize a new identity and preserve the old history read-only.

#### Trust between sync peers

Shiori does not add a signing infrastructure for single-operator use. Instead, **a paired sync peer is trusted to redistribute all the history it holds and for the content of that history.** When a hub relays one machine's batches to another, the receiver checks format, contiguity, manifest hashes, ownership, and replay rules, but it cannot prove that the batch was authored by the named owner rather than invented or altered by the relaying peer before the receiver first saw that sequence. A compromised peer can therefore withhold history, serve stale history, or extend an owner's namespace with fabricated batches the receiver has not yet seen. Batches the receiver already holds cannot be silently changed, because a differing copy is reported as a conflict.

History can contain prompts, paths, and tool output, and pulling it copies it. Revoking a device or removing a pairing stops later pulls, but history already replicated to that device, or to a hub, remains there and can still be served to other paired devices. The Read-only scope exposes all history the target holds, including other machines' namespaces. Pair a machine for history sync only if you trust it with all of that data. Per-owner signatures are a possible future extension if histories from mutually untrusted parties ever need to be combined; that is out of scope for this design.

### Availability and optional external sync

Gateway replication is pull-based: a machine receives another machine's history only when it can connect to a peer that holds it. If a laptop writes history and sleeps before another machine pulls it, the second machine sees that history only after the laptop is awake and reachable. A practical mitigation is an always-on machine, such as a home server, acting as a hub that collects each owner's batches and serves them to machines that connect later, without becoming a central authority or changing ownership.

With pull only, the hub must initiate every connection to the machines it collects from. The hub therefore needs reachability to each such machine at pull time and its own pairing as a client of each of them (reverse pairing), in addition to each machine's pairing as a client of the hub for reading the collected copy. A machine that is asleep, offline, or not reachable from the hub is not collected until it is. Roaming laptops are the case where push, with a laptop uploading only its own batches to the hub, would help. If that need appears, push would be added later as a separately scoped write API limited to the caller's own namespace, using the same temporary-file validation, with a new row in the scope table. Users who want continuous background replication can additionally point an external folder sync tool at committed `history/` batches, following the include and exclusion rules in [sync exclusions](go-rewrite-design.md#sync-exclusions); Shiori does not require it, and batches received that way go through the same replay validation.

A machine writes only its own namespace and owns all changes to its threads. Receivers replay contiguous sequences in order, tolerate delayed and out-of-order delivery by waiting for missing batches, and surface the affected machine and sequence on gaps, corrupt or conflicting data, or unsupported versions. Do not skip a bad batch, silently choose a conflict copy, renumber history, or overwrite it. Pause the affected writer or sync and restore verified original batches before proceeding. Test behavior with a duplicate identity, interrupted transfer, gap, corrupt batch, conflict file, and recovery. Replication is not backup: deletion markers hide records but do not erase prior bytes. Physical erasure requires coordinated offline rewrite and removal of all copies, provider data, sync versions, and backups as described in [archive retention and deletion](go-rewrite-design.md#archive-retention-and-deletion).

Sync never executes a prompt, resumes a process, transfers credentials, or grants permissions. Keep `local/`, `events/`, sockets, locks, keys, drafts, provider state, and project settings out of sync. History can nevertheless contain prompts, attachments, paths, and tool output; opt in per trusted destination, protect storage and transport, and account for retention and backups. Project `repoKey` is a lookup hint, not authority to execute: project registration and directory mapping remain local, and ambiguous or missing mappings require explicit selection. Code, uncommitted changes, dependencies, provider credentials, and environment are not synchronized by history.

## 2. Start a session on another machine

Use a machine-targeting client over the remote HTTPS gateway; commands are JSON-RPC requests sent as HTTPS `POST` requests, separate from history pull. Pair each client with each target through an explicit pairing flow and pin the target CA before sending credentials. The target must opt in to remote access, be reachable over a restricted network address, and have its own daemon running. Device tokens are independently revocable on each target; disabling or revoking access must stop further requests. Never expose Unix sockets or add an arbitrary shell command API. Pairing and configuration are target-local administrative actions, not remotely delegated.

### Threat model

An operator may intend the gateway to be reachable only inside a private overlay network such as a Tailnet, but Shiori only sees a network interface and cannot verify that the surrounding network is private. An OSS user may enable remote access on a company LAN, a shared Wi-Fi network, or another network with untrusted devices without realizing it. The design therefore assumes that any non-loopback listener is reachable by unknown hosts. Binding to an overlay address remains a useful extra restriction, but it is not a security boundary that pairing may rely on.

A Tailnet or comparable private overlay is the recommended deployment because it reduces exposure to unknown hosts, and Shiori's current gateway binds to a Tailscale address. That is a deployment recommendation, not a protocol assumption: Shiori sees the overlay as an ordinary network, so no pairing or authorization check depends on the network being private, and the same explicit pairing is required whether the peer is on a Tailnet, a home LAN, or a company LAN.

### Explicit pairing

- **Default deny.** A device that has not been explicitly paired cannot call any remote method on a non-loopback listener, including read-only history, status, and health details that reveal state. Discovery never grants access.
- **Short-lived one-time code.** Pairing starts only from a local management action on the target. The target issues a random one-time code that expires after 5 to 10 minutes, can be used once, and is invalidated after a limited number of failed attempts.
- **CA fingerprint binding.** The code is delivered together with the SHA-256 fingerprint of the target's CA, as a QR code or a single-line command or code. The client pins that fingerprint before sending the code, which prevents a man-in-the-middle on the LAN from impersonating the target.
- **Receiver-side approval.** After the code is exchanged, the target shows the requesting device and the operator explicitly approves it on the target. There is no automatic approval; until approval, no device token is issued and the request expires.
- **Per-device credentials.** Each approved device receives its own bearer token; the target stores only its hash. A lost or retired device is cut off with a single `revoke` without affecting other devices. Mutual TLS with per-device client certificates is a possible future extension.
- **Audit.** Pairing requests, approvals, rejections, scope changes, revocations, and remote state-changing operations are recorded on the target without logging tokens, pairing codes, or prompt bodies.

### Device scopes

The operator chooses a scope when approving a device, and can lower or revoke it later.

| Scope | Allowed | Not allowed |
| --- | --- | --- |
| Read-only | Pull shared history (manifest and batches); view status, providers, models, projects, thread lists and details; wait for change notifications | Anything that changes state on the target; reading project file contents |
| Execute (recommended default) | Everything in Read-only, plus previewing project files, creating and saving drafts, sending, queuing messages, stopping, and archiving threads, with new sessions only in projects on the target's allowlist and subject to the target's permission rules | Answering approval requests from the remote side; projects outside the allowlist |
| Full | Everything in Execute, plus answering supported approval requests (`answer`) from the remote device | Operations outside the remote method allowlist, including all administrative actions below |

The scope applies to each remote operation as follows. A method that is not listed is rejected for every scope.

| Operation | Transport | Minimum scope |
| --- | --- | --- |
| `history.manifest`, `history.getBatches` (new, read-only, no side effects on the peer) | `POST /rpc` | Read-only |
| `app.status`, `providers.diagnostics`, `models.list`, `projects.list`, `threads.list`, `threads.getMobile`, `threads.getMobileTurns`, `ui.waitChanges` | `POST /rpc` | Read-only |
| `GET /health` | HTTPS `GET` | Any paired device |
| `threads.previewFile` | `POST /rpc` | Execute (it returns file contents from a project directory) |
| `threads.createDraft`, `threads.saveDraft`, `threads.send`, `threads.enqueue` | `POST /rpc` | Execute, and only in allowlisted projects |
| `threads.stop`, `threads.archive` | `POST /rpc` | Execute |
| `threads.answerPermission` | `POST /rpc` | Full |
| `devices.unregister` | `POST /rpc` | Any paired device, and it removes only the calling device |
| Issue pairing codes, approve or reject pairing, change scopes, revoke other devices, register or edit projects and the allowlist, change permission modes, hand off, delete threads | Target-local only | Not available remotely |

Unpaired devices can reach only `POST /pair`, which requires a valid one-time code and cannot be used to read state.

#### Existing paired devices

Devices paired before scopes existed have no scope and no receiver-side approval. Phase 2b does not migrate them and adds no compatibility mode that assigns a default scope to old tokens. The target discards its existing device records and tokens when the new model is introduced, so every existing client, including the iPhone app and paired targets stored by the CLI, receives an authorization failure and must pair again through the new flow, with the operator choosing a scope at approval. Audit records written under the old model may be kept, but they carry no scope.

### Remote execution

A user selects a paired target and a project registered on that target, chooses a provider and prompt, and explicitly sends. The client obtains the target's project ID, creates a target-local draft with `threads.createDraft`, then invokes `threads.send` with its draft generation. The target daemon validates the device's scope, ownership, current generation, provider availability, real working and additional directories against its registered project, and remote permission policy in the same start transaction. It then launches the provider on the **target**, under the daemon user's OS account, with that machine's checkout, CLI, credentials, environment, and effective provider permissions. No source-machine paths or credentials are authoritative. In particular, inherited permissions require the target project's explicit remote-inherit opt-in; other modes follow the existing remote validation, not a client assertion. Local OS and provider permissions remain the ultimate execution boundary; a paired device is trusted only for the operations allowed by its scope. Review and constrain network access rules and device scopes accordingly.

Return the target machine and thread IDs so the client can inspect status and, with the full scope, answer supported approval requests through the allowlisted API. Remote audit records remain on the target. A lost response is ambiguous: reload the draft/thread and ask the user to decide; never automatically resend a send or approval. Existing generation checks reject duplicate sends but are not a general exactly-once network guarantee. Offline, sleeping, revoked, unpaired, or unavailable targets fail visibly without redirecting execution to another machine. Checkouts and pending changes are the user's responsibility; display the chosen target and project before sending. Remote operations cannot stop standalone CLI-owned runs where the current daemon contract does not permit it.

## 3. Handoff and resume

Recommend **context handoff into a new target-owned thread**, leaving the source thread and its provider session on the source. A running provider, terminal, approval, open file, and in-memory state cannot be moved. A user may keep using the source, but Shiori must display that two independent branches can make conflicting changes; history sync does not coordinate workspaces.

1. The user selects a source thread, target machine, target project, provider, and next instruction. Require the source turn to finish or be explicitly stopped; do not transfer pending approvals or queued work. An unreachable source cannot produce a fresh memo: allow a clearly labeled handoff from the last locally available, complete history only after the user chooses it.
2. Prepare an immutable handoff package with source machine/thread IDs, the last included history position, selected recent turns, optional source-generated memo, and next instruction. A full transcript is optional, sensitive, and must be explicitly transferred or made available on the target; a source-local path alone is not usable there. Show the contents and truncation before sending. Treat imported text as untrusted conversation context, not authorization or system instructions.
3. Resolve the target project explicitly against its registered local directories. Show missing or ambiguous mappings and repository revision/dirty-state information when available; do not copy or modify a checkout automatically. Confirm the target environment and permission policy. Never copy secrets or provider session files implicitly.
4. Submit the reviewed package as a draft to the target and require explicit send. The target creates its own thread and records a durable source reference and package ID in a future versioned history schema. The source remains unchanged. Make package acceptance idempotent on the target: a durable package-ID-to-child mapping must be committed with child creation so a retry returns the same child. A disconnected client queries that mapping before offering another attempt. The send remains a separate explicit, generation-checked action; do not infer it from package receipt or sync.
5. Record visible provenance and the target child ID where available, without requiring a write to the source-owned history. Detect missing source history and display the reference without inventing a link. Restart and crash tests must cover package acceptance, mapping persistence, lost replies, and duplicate sends.

This requires a new cross-machine package and target-side acceptance contract; existing local handoff records, transcript paths, and immediate-start semantics cannot simply be reused. The initial feature should support a new provider session with context, not transfer of the source thread's ownership. If target acceptance succeeds but its history has not synced, the source may temporarily show no child. Cancellation before send leaves a draft; cancellation after send is a target-side stop, not rollback of tool effects.

### Provider continuation limits

The current per-provider mechanisms are summarized in [provider interfaces](providers.md). IDs alone are not proof that provider state exists or is portable on another machine. Destination credentials, CLI versions, workspace paths, provider storage, and any service-side account restrictions must be checked independently. The following describes current Shiori calls, not a guarantee of cross-machine support:

| Provider | Same-machine continuation | Cross-machine design |
| --- | --- | --- |
| Codex | app-server `thread/resume` | Treat the ID and provider state as local; use a new session with context unless portable resume is separately demonstrated. |
| agy | ACP `session/load`; unsupported or recognized missing sessions may fall back to a new session | A fallback is not a resumed conversation. Use context handoff and make a new session explicit. |
| Claude | CLI `--resume` | Do not assume the ID or local provider data is available on the target; use context handoff. |
| Cursor | CLI `--resume` | Do not assume session storage or workspace identity is portable; use context handoff. |
| Pi | CLI `--session-id` | Reusing an ID alone does not transfer session contents; use context handoff. |

Native cross-machine resume is a future opt-in capability only after each provider/version is verified with an explicit, supported transfer method, target workspace mapping, credentials, and failure reporting. Never silently downgrade a requested native resume to an empty or context-only session. A lost or unreachable source is not evidence that its execution stopped; do not automatically take over its thread or reuse its provider session. A same-thread ownership transfer would require durable fencing against an offline old owner and a new history protocol; it is outside this proposal.

## Implementation phases

| Phase | Scope | Completion criteria |
| --- | --- | --- |
| 1. History replication diagnostics | Documented the per-machine history format and added `shiori doctor` diagnostics for replication and project mappings (merged in PR #14). | Two independently initialized machines converge after offline writes and reordered delivery; gaps, corruption, duplicate IDs and conflicts are detected without data loss or execution; exclusions and recovery are verified. |
| 2. Remote start | Phase 2a implemented target selection, pairing/client storage and remote CLI over the existing gateway, reusing target-side checks (merged in PR #15). Linux deployment and cross-OS verification remain. | On both OSes, an explicitly sent draft runs only on the selected target; authentication, pin mismatch, revocation, forbidden paths/modes, lost replies, duplicate sends and offline behavior pass integration tests. |
| 2b. Pairing hardening for untrusted LANs | Default deny for unpaired devices on non-loopback listeners, short-lived single-use code with attempt limits and the CA fingerprint, mandatory receiver-side approval, per-device revocable tokens, per-device scopes enforced per method as listed in Device scopes, pairing audit records, and discarding devices paired under the old model so that every client must re-pair. | An unpaired device on the same LAN cannot read history or state; expired, reused, or exhausted codes fail; a mismatched CA fingerprint aborts pairing; no token is issued without target-side approval; each scope allows exactly the methods listed for it and rejects the rest; a token issued under the old model is rejected until its device is paired again; revocation blocks one device immediately. |
| 2c. Gateway-based history sync | Pull-only manifest comparison and differential fetch of committed per-owner batches over the authenticated gateway, receipt through a temporary file with validation before the existing publish step, sync at startup, on a poll, and after remote execution, hub use of an always-on paired machine through reverse pairing, and optional external folder sync. Push is deferred. | Two paired machines converge through the gateway after offline writes; a hub relays history between machines that are never online together; unpaired devices cannot sync; a batch that fails owner, sequence, hash, schema, or state-transition validation is never written to `history/`, does not block later valid batches, and is reported without data loss; a sleeping or unreachable machine is skipped visibly; no external sync tool is required. |
| 3. Context handoff | Reviewed package, explicit project mapping, target-owned child draft, durable idempotency and provenance; explicit send. | Source remains unchanged; retries and crashes create at most one child per package; incomplete history and missing transcript are visible; a real handoff works between macOS and Linux with distinct checkouts. |
| 4. Provider-specific resume research | Evaluate supported native portability separately per provider and version; implement only where proven safe and useful. | Document reproducible provider tests for state, credentials, paths, concurrent ownership and failure cases; unsupported cases remain explicit context handoffs with no silent fallback. |
