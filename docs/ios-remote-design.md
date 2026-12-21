# Shiori iOS Remote Access and Resident Daemon Design

The native iPhone app connects to the Shiori daemon on a Mac or Linux computer to view sessions, answer approval requests, and send instructions. For installation and pairing, see [iPhone setup](iphone.md).

> The following is the original iPhone rollout design. For the current ConnectRPC transport, listener registrations, device scopes and cutover requirements, see [multi-machine sessions](multi-machine.md#transport-connectrpc). The old JSON-RPC endpoints have been removed.

## 1. Background, goals, and assumptions

### Goals

- **Privacy and authentication.** The phone connects directly to the Mac over the Tailnet. Shiori terminates TLS 1.3 on the Mac, and the phone verifies the server with public-key pinning. This direct connection carries session content. See [privacy and data flow](privacy.md) for provider requests and configured notifications.
- **Shared state through a resident core**: Run the Go core as a resident daemon (`shiori daemon`) so the macOS app and the iOS app share the same execution state (running turns, pending approvals, ACP reuse).
- **Reuse of existing assets**:
  - Reuse the Go core's existing JSON-RPC contract (`{v, id, method, params}`) for the remote transport.
  - Extract the model layer (`Models.swift` and friends) and the RPC layer (`APIClient.swift`) from `macos/Sources/ShioriCore` into `ShioriShared`, shared by macOS and iOS.
- **Staged rollout**: Start on-device verification before an Apple Developer contract (Personal Team, 7-day signing, external push as the notification substitute), in a form that can move to direct APNs and TestFlight / 1-year signing after enrolling.

### Operating assumptions

- The target macOS user is logged in to the GUI (`gui/<uid>` domain) and the Mac is not asleep.
- The Mac and the iPhone are on the same Tailnet, with Tailnet ACLs / grants restricting source and destination ports, and Tailscale Funnel disabled.

### Non-goals (outside the initial scope)

- Direct exposure to the internet (port forwarding, Funnel, a cloud relay server).
- Automatic wake while the Mac sleeps (Wake-on-LAN).
- Remote stopping of CLI-launched turns (`shiori run` / standalone workers), and cross-process sharing of ACP slots (keep ownership separate; extend later if needed).
- Remote changes to the permission mode or project settings, thread deletion or archiving, queued-item changes or immediate execution, handoffs, or fetching skills and quota.
- Auto-installing the daemon from the macOS app, one-click restarts, or in-house log rotation.
- A Linux daemon and systemd unit in the same pass (keep the structure Linux-compatible; implement and verify on macOS first).

---

## 2. Overall architecture

```mermaid
flowchart LR
  subgraph iPhone["iPhone (Shiori iOS / SwiftUI)"]
    IOSUI["iOS Views (Inbox / Detail / Composer)"]
    SHARED_I["ShioriShared (Models + APIClient)"]
    HTTP_T["HTTPTransport (URLSession + TLS Pin + Bearer)"]
    IOSUI --> SHARED_I --> HTTP_T
  end

  subgraph Mac["Mac (logged in at gui/<uid>)"]
    subgraph Daemon["shiori daemon (launchd resident / holds serve.lock)"]
      RGW["Remote HTTPS Gateway (Tailscale IP only / direct TLS 1.3)"]
      UISOCK["local/run/ui.sock (0600 / LOCAL_PEERCRED)"]
      ROSOCK["local/run/shiori.sock (0600 / read-only + ui.notify)"]
      CORE["app.UI + state.Store + Generation Broadcaster"]
      NOTIFY["Mobile Notification Dispatcher (async)"]
      RGW --> CORE
      UISOCK --> CORE
      ROSOCK --> CORE
      CORE --> NOTIFY
    end
    MACAPP["macOS shiori.app (ShioriShared + SocketTransport)"]
    CLI["shiori CLI (list / show / run / draft / answer)"]
    MACAPP --> UISOCK
    CLI --> ROSOCK
  end

  HTTP_T -- "HTTPS (TLS 1.3 + CA Pin) over Tailscale" --> RGW
  NOTIFY -- "optional: minimal notification payload" --> ExtPush["ntfy"]
  NOTIFY -.->|Proposed direct APNs| AppleAPNs["api.push.apple.com"]
```

### Three connection boundaries (least-privilege separation)

This inherits the principle from [docs/go-rewrite-design.md](./go-rewrite-design.md) §4: each connection type has its own method table, and permissions are never varied by request-body flags.

| Connection path | Address / type | Authentication and boundary | Allowed methods |
| --- | --- | --- | --- |
| Read-only socket (existing) | `local/run/shiori.sock` (`0600`) | `LOCAL_PEERCRED` / `SO_PEERCRED` (same UID) | Existing `readMethods` plus `ui.notify` only |
| Local UI socket (new) | `local/run/ui.sock` (`0600`) | `LOCAL_PEERCRED` / `SO_PEERCRED` (same UID) | All `uiMethods` plus local management methods (`remote.*`) |
| Remote HTTPS gateway (only when explicitly enabled) | Tailscale-IP-restricted `<ts-ip>:<port>` | TLS 1.3 with a shiori-own CA + **device Bearer token (required)** + Tailnet grants | Remote allowlist only (§4.4) |

### Threat model made explicit by introducing `ui.sock`

- The old design ([docs/go-rewrite-design.md](./go-rewrite-design.md) §4) treated malicious same-UID processes as out of scope, while limiting mutations to the native UI's inherited `socketpair`.
- With the daemon, mutations and local management methods (`remote.pair` / `remote.devices` / `remote.revoke`) move to `local/run/ui.sock` (a `0600` socket on a user-owned `0700` directory, checked with `LOCAL_PEERCRED` / `SO_PEERCRED`).
- This makes **trusting local processes that run as the same UID** an explicit assumption (`shiori.sock` stays read-only). If we later want to block blanket access from provider child processes and the like, leave room to add a launch-time secret to `ui.sock`.
- Adding an approval socket (`StartPermissionSocket`) to the existing UI-launched `agy` (`executeACP`) is not required here, because with the daemon `UI.Answer` handles both UI execution (internal channel) and CLI execution (per-process socket).

---

## 3. The Go core as a resident daemon (`shiori daemon`)

### 3.1 Lifecycle, concurrent connections, and ownership

- `shiori daemon` holds `local/locks/serve.lock` and manages `app.UI` (running turns, up to 4 idle ACP slots, approvals, stops).
- **Multiple simultaneous clients**:
  - On `ui.sock` and the remote gateway, a client disconnect does not end the daemon.
  - Separate the concurrency slots for `ui.waitChanges` waits, large reads, and short-lived controls (`threads.stop` / `threads.answerPermission` / `threads.send`), so waiting connections and detail fetching never block stops or approvals.
- **Shared store, separated execution ownership**:
  - Keep the existing contract of `shiori run` (foreground CLI and standalone workers): stdout, exit code, `--on-done`, standalone worker lifetime.
  - The daemon can directly control stops and ACP reuse only for **turns it launched itself**. CLI-launched turns remain viewable through the store, and their pending permissions can be answered via `UI.Answer` (through the approval socket), but they are excluded from `threads.stop`.
  - Expose `executionOwner` (`"daemon" | "cli" | "none"`), `canStop` (bool), and `canAnswerPermission` (bool) in API responses (`threads.list` and mobile details), so each UI can show exactly what the current owner allows.

### 3.2 `launchd` residency, a fixed environment, and shutdown

- On macOS, install as a user LaunchAgent in the `gui/<uid>` domain (`~/Library/LaunchAgents/dev.3arc.shiori.daemon.plist`).
- Initially, set up and update explicitly through the CLI (`shiori daemon install` / `uninstall` / `restart` / `status`).
- **Fixed execution environment**:
  - The plist points the binary at a stable absolute path (for example `/Applications/shiori.app/Contents/Resources/bin/shiori`, or an explicitly specified path).
  - Pin not just `PATH` but also `HOME`, the state root (`SHIORI_STATE_DIR` / `XDG_STATE_HOME`), and the required provider environment variables in the plist (or in `daemon.env` in `local/config.json`), and set `WorkingDirectory` to the home directory.
  - Set `KeepAlive` to `{"SuccessfulExit": false}` (restart only on abnormal exit), so a clean stop never enters a restart loop.
- **Shutdown sequence and grace**:
  - On `SIGINT` / `SIGTERM`, in order: stop accepting new mutating RPCs, then close the listeners and immediately cancel pending `ui.waitChanges` waits, then reap the existing process group (the up-to-8-second grace from [docs/go-rewrite-design.md](./go-rewrite-design.md) §5), then release `serve.lock`, and exit cleanly.
  - Set the LaunchAgent's `ExitTimeOut` well above the reaping grace (for example 20 seconds).
  - Update binaries in the order: stop, reap children, release the lock, swap the binary, restart.

#### Local operations in Phase 1

`shiori daemon install --binary /absolute/path/shiori` pins that binary, plus the current PATH, HOME, state root, and configured provider paths, into the LaunchAgent and starts it. It does not overwrite an existing current-label plist. Check the connection target and settings with `shiori daemon status`. To update, run `shiori daemon stop`, replace the binary, then `shiori daemon start`. `restart` reloads the same settings after stopping, and `uninstall` stops the running service and deletes the plist. `start`, `stop`, `restart`, and `status` also work with the previous `com.u1tnk.shiori.daemon` label when only its plist is installed. `install` and `uninstall` remove legacy Shiori LaunchAgents.

The daemon logs diagnostics with timestamps to `local/daemon.log` under the state root. At 1 MiB it moves the previous log to `local/daemon.log.1`. When a turn's completion handling fails, the thread ID, turn ID, and provider name identify the relevant lines.

To use it from the macOS app, add `"daemon": {"enabled": true}` to `local/config.json` under the state root. At launch, if the daemon socket is missing or the connection is refused, start the existing LaunchAgent with `shiori daemon start` and then wait up to 15 seconds for the socket to accept connections. Removing the setting, or setting it to `false`, returns to the legacy `socketpair` launch.

### 3.3 The macOS app's connection model and compatibility checks

- **Explicit switching (no implicit fallback)**:
  - Daemon use is explicit via a setting (for example `daemon.enabled: true` in `local/config.json`).
  - With the daemon enabled, the macOS app connects to `local/run/ui.sock` on its own absolute state root (matching `state.DefaultRoot()`). If the auto-start command succeeds, wait up to 15 seconds for the socket to accept connections. On connection failure, never silently fall back to `_serve-ui` (avoiding double launches and confusing errors from a daemon still starting, restarting, lock contention, or a state-root mismatch).
  - With the daemon disabled, launch the legacy `_serve-ui` (`socketpair`) as before.
- **Compatibility checks**:
  - Keep the existing protocol `v` check (`unsupported_version`) as the baseline compatibility check, and add `daemonInstanceId` and `capabilities: []string` to `app.status` (alongside the existing `stateRoot` and `version`) to detect available features.
  - The macOS app checks that the connected `stateRoot` matches its own, and shows a warning banner with the CLI restart command when the binary version differs.

### 3.4 Change notifications (`generation`): firing points and resync

- Today the `generation` counter only advances via `ui.notify`, so events inside the daemon do not move it. With the daemon, call a shared `bumpGeneration()` from **the points where changes are committed to the state store**:
  - Thread creation, draft saves, turn starts, persisted permission requests, turn completion / error / stop, archive changes, and external `ui.notify`.
  - Do not fire on every small output chunk; coalesce with a minimum interval (for example 1 second).
- Cover mid-run CLI worker progress and syncs from other machines with low-frequency refetching in foreground clients (for example every 15–30 seconds).
- Clients always take a fresh snapshot on connection start, on foreground return, and when `daemonInstanceId` changes (or `generation` rolls back).

---

## 4. Remote transport protocol and security

### 4.1 Network and direct TLS 1.3 termination (verifying the server's identity)

The plaintext loopback TCP forwarding of `tailscale serve` cannot prevent port takeover while the daemon is down (stealing the iPhone's pairing code or Bearer), nor `Tailscale-User-Login` spoofing by another local process, so it is not used. Instead, **the shiori daemon itself terminates TLS 1.3, and pairing pins the server CA**.

1. **Own CA and server certificate**:
   - On first remote activation, generate under `local/remote/` (`0700`) a local ECDSA P-256 root CA (`ca.key` `0600`, `ca.crt`) and a server leaf certificate signed by it (`server.key` `0600`, `server.crt`, with the Tailscale IP and MagicDNS name in the SAN, a 365-day validity, and automatic reissue with 30 days left).
   - Implement with the Go standard library only (`crypto/tls`, `crypto/ecdsa`, `crypto/x509`); add no external dependencies.
2. **Bind limited to the Tailscale interface**:
   - The remote listener is disabled by default. When enabled, bind only to the Tailscale interface IP given in `local/config.json` (an address in `100.64.0.0/10` or `fd7a:115c:a1e0::/48` that is actually assigned to a local interface). Refuse binds to `0.0.0.0`, `::`, LAN IPs, or loopback alone.
   - Force `MinVersion: tls.VersionTLS13`.
   - Allow only "my iPhone → my Mac's port" in the Tailnet ACLs / grants, and keep Funnel disabled.
3. **Server verification on the iPhone (pinning)**:
   - The pairing QR includes the SPKI SHA-256 fingerprint (`pin`) of the local root CA.
   - The iOS `URLSessionDelegate` handles `NSURLAuthenticationMethodServerTrust` by verifying that the certificate chain's root CA SPKI matches `pin`, then runs `SecTrustSetAnchorCertificates(trust, [pinnedCA])` + `SecTrustSetAnchorCertificatesOnly(trust, true)` + `SecTrustEvaluateWithError`.
   - Trust no system CA at all; a leaf reissued under the same CA needs no re-pairing. If another process steals the port while the daemon is down, it lacks `server.key` / `ca.key`, so the handshake is cut off immediately and neither the pairing code nor the Bearer token is ever sent.
   - The client stays pinned to the registered HTTPS origin and rejects HTTP redirects (3xx).

### 4.2 HTTP endpoints and the update strategy

Create no new REST API; carry the existing JSON-RPC contract (`{v: 1, id, method, params}` / `{v: 1, id, result | error}`).

| Endpoint | Purpose | Authentication and header constraints |
| --- | --- | --- |
| `POST /pair` | Exchange a one-time code for a device token | `Content-Type: application/json` required. One-time code check |
| `POST /rpc` | Existing JSON-RPC calls | `Content-Type: application/json` + `Authorization: Bearer <token>` required |
| `GET /health` | Liveness check (`{ok: true, daemonInstanceId}` only; no thread data) | `Authorization: Bearer <token>` required |

- **Common HTTP constraints**:
  - No cookie authentication. Never return CORS headers (`Access-Control-Allow-Origin` and the like).
  - Send `Cache-Control: no-store` on every response.
  - The iOS client disables the URL cache (`URLCache = nil`) and never puts the Bearer token in a URL, query, or log.
- **Foreground realtime updates**:
  - Only in the foreground, long-poll with at most one `POST /rpc` (`ui.waitChanges`) per device.
  - Server-side wait cap of 25 seconds (returns the current `generation` on timeout), 40-second timeout on the iOS client. On disconnect, cancel and reconnect with jittered exponential backoff.
  - No persistent background waiting on iOS (notifications do the waking).
- **Compression and the light mobile detail format (required in Phase 2)**:
  - Support `Accept-Encoding: gzip`.
  - The current `threads.get` returns the entire history and raw attachment data (including `raw` events), so design a light detail method for mobile from the start (`threads.getMobile`, or `view: "mobile"` on `threads.get`).
  - Light mobile detail contract:
    - Contents: thread metadata, `executionOwner` / `canStop` / `canAnswerPermission`, `draft`, `draftGeneration`, pending permission requests (the full `requestId` and options), the most recent N turns (default 3), and attachment metadata only (no image or large binary bodies).
    - Byte caps per single turn and per whole response before marshaling (for example 256 KiB per turn, 4 MiB per response); on overflow, drop the tail or oversized tool output and return `truncated: true`.
    - Fetch older turns with `threads.getMobileTurns`. Show attachment counts and types. The Mac fetches the full history with `threads.get`.

### 4.3 Device pairing, revocation, and audit

1. **Starting pairing (local management path only)**:
   - Run `shiori remote pair` on the PC (it calls `remote.pair` on `ui.sock`).
   - Generate a 32-byte random one-time code (kept in memory only, 3-minute expiry, single use) and show a QR with `shiori-pair://v1?url=https://<host>:<port>&pin=<ca-spki-sha256-b64url>&code=<code-b64url>`.
2. **Atomic exchange and rate limiting**:
   - `POST /pair` performs "verify code → consume code → generate device token → persist to `local/devices.json` (`0600`) via temp file + `fsync` + rename" inside a single mutex, strictly limiting issuance to once even under concurrent requests.
   - Separate attempt limits from QR expiry: failures incur graduated cooldowns (exponential backoff), but unrelated failed attempts do not immediately void the current code, so they cannot become a DoS (guide a reissue only after a set excess of attempts).
   - `local/devices.json` stores only the **SHA-256 hash** of the Bearer token (plaintext is returned exactly once, in the `/pair` response). iOS stores it in the Keychain (`kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly`).
3. **Verification, revocation, and audit**:
   - On every request, hash the `Authorization: Bearer` value and compare it with `subtle.ConstantTimeCompare`.
   - Provide `shiori remote devices` (list with last-seen time) and `shiori remote revoke <deviceId>` (via `ui.sock`).
   - **On revocation**: delete the device record, immediately cancel that device's outstanding `ui.waitChanges` wait, and reject further requests with `401`. Turns already accepted and committed before revocation are not auto-stopped (stop them explicitly from the PC if needed).
   - Log remote state-changing RPCs to `events/remote-audit.jsonl` as `{at, deviceId, method, threadId, turnId, resultCode}` (never log prompt bodies or tokens).

### 4.4 Remote allowed methods and runtime checks (initial minimal set)

| Category | Method | Contract and additional checks |
| --- | --- | --- |
| Read | `app.status`, `threads.list`, `threads.getMobile`, `projects.list`, `ui.waitChanges`, `models.list` | Forcing a model refresh stays local-only |
| Older turns | `threads.getMobileTurns` | Returns turns older than `beforeTurnId` in chronological order |
| Files | `threads.previewFile` | Fetch regular files up to 1 MiB from the working directory of a registered project, or from the thread's registered additional directories |
| Drafts | `threads.createDraft` | **Only with an explicit `projectId`** (any `cwd` / `additionalDirs` is rejected) |
| Drafts | `threads.saveDraft` | **`expectedDraftGeneration` required**. Matched against the current generation inside a transaction; a mismatch returns `conflict` |
| Send | `threads.send` | The saved response's `draftGeneration` must be fixed. **Run the remote runtime revalidation below inside the execution-commit transaction** |
| Queue | `threads.enqueue` | Match the daemon-owned execution and `turnId`; re-check remote permission both at enqueue time and at execution time |
| Stop | `threads.stop` | **`turnId` required**. Matched against the daemon-owned turn's `turnId` under the same lock as execution selection (a mismatch or CLI ownership returns `conflict`) |
| Approve | `threads.answerPermission` | Matched against the pending request by `(threadId, turnId, requestId, optionId)` |
| Archive | `threads.archive` | `id` only. Targets threads that are not currently executing and are owned by the connected Mac, applying the same retention period as the Mac |
| Device | `devices.registerPushToken`, `devices.unregister` | Take no `deviceId` argument; operate only on the device tied to the authenticated Bearer |
| Denied (`forbidden`) | `threads.setPermissionMode`, `threads.delete`, `threads.unarchive`, `threads.dequeue`, `threads.sendQueued`, `threads.steerQueued`, `threads.handoff`, `projects.add/update/remove`, `skills.list`, `quota.get` | Local only |

#### Remote runtime revalidation (inside the `threads.send` state transaction)

Never rely only on method names or the input checks done at creation; always revalidate the following inside the transaction that commits execution (this also applies to continuing a thread created by the CLI or edited on the Mac).

1. **Strict real-path checks**: Resolve the thread's `cwd` and every `additionalDirs` entry with `filepath.EvalSymlinks`, and require a match with the `cwd` / `additionalDirs` of a currently registered project (resolved the same way). Reject unregistered directories and escapes via symbolic links.
2. **Provider validity**: `domain.ProviderDisabled(provider)` must be false.
3. **Explicit permission-mode checks**:
   - Reject dangerous effective modes outright (`allow_all`, `agy_turbo`, `sandbox_danger_full_access`, `claude_bypass`, `cursor_force`). agy's `allow_all` passes `--sandbox --dangerously-skip-permissions`.
   - When the effective mode is `inherit`, the project must have `remoteAllowInherit: true` in `local/config.json`. Compatibility-value conversion follows `domain.EffectivePermissionMode`: for example, `ask` / `read_only` and non-agy `allow_all` become effective `inherit`. With an explicit effective mode, allow `sandbox_workspace_write`, `sandbox_read_only`, `agy_plan`, `agy_accept_edits`, `agy_auto`, `claude_plan`, `claude_accept_edits`, `claude_auto`, `cursor_ask`, `cursor_plan`, `cursor_sandbox`, `tools_read_only`.
   - Treat the provider's own sandbox strength as an operational assumption, independent of the work-path checks.

#### Concurrent operations and lost responses

- Confirm the outcome of `saveDraft` / `send` / `stop` / `answerPermission` / `archive` with a small `MutationResult` (`id`, `draftGeneration`, `turnId`, `status`), so a failed follow-up detail fetch does not count the change itself as failed.
- Never auto-resend a mutating request whose response was lost to a network drop or timeout. Always re-read the latest state and present it to the user.
- When starting a new turn from a remote queue entry, keep the unsent draft. Entries that fail permission revalidation stay in the queue, so later local entries can still proceed.

---

## 5. Mobile notification design (pre-contract → post-contract)

### Separation from the existing webhook, and privacy principles

- The existing [internal/webhook/webhook.go](../internal/webhook/webhook.go) sends a legacy payload containing `cwd`, the hostname, and error bodies; reusing it for external push would break the privacy requirements. Keep the existing webhook and `--on-done` hooks as they are, and **split out a dedicated mobile dispatcher (`internal/notify`) with its own payload**.
- The default mobile notification payload carries only minimal information:
  - A state kind (waiting for permission / work completed / error / ended needing approval)
  - Provider name, project name (omitted unless enabled in settings), `threadId`
  - Never include `cwd`, the hostname, prompts, response bodies, tool output, or error detail text.
- **State distinction and duplicate suppression**:
  - Distinguish `waiting_permission` (a pending request that can be answered now) from `needs_permission` (a turn that ended unanswered or denied), with separate notification wording and categories.
  - Approval-waiting notifications use the persisted `(threadId, turnId, requestId)` as an idempotency key, with a sent-record (in memory plus a light persistent cache), so restarts, syncs, and history replay never double-send.
- **Async isolation**: Sending happens on an async worker (bounded queue, short timeout) detached from the critical path of turn completion and approval-waiting transitions; a failure never affects the agent's execution state.

### ntfy delivery

- Personal Team builds cannot use the APNs entitlement, so send the minimal payload above to a single external push service (initially fixed to the **ntfy**-specific format).
- Set the click action to `shiori://thread/<id>`, so tapping the notification opens that thread's view in the iOS app (the URL scheme only selects a view; it never sends, approves, or changes the connection target).

### Proposed direct APNs delivery

- **No relay server of our own**: the Go core (`internal/apns`) sends directly to Apple's APNs.
- **Transport and signing**:
  - Use `net/http` (`ForceAttemptHTTP2: true` over TLS, with connection-pool reuse).
  - Sign the JWT (ES256) with the fixed-length 64-byte `R‖S` from **RFC 7518 §3.4** (each part 32 bytes, big-endian, zero-padded), base64url-encoded — not ASN.1 DER.
  - Do not regenerate the JWT every time; cache it in memory and refresh it every 45 minutes (within Apple's 20-to-under-60-minute limit). On `.p8` key rotation, detect the `keyId` change and regenerate immediately.
  - Store the `.p8` private key either in the macOS Keychain (`shiori-apns-key`) or, to work around Keychain access restrictions while the screen is locked, in a `0600` file (`local/remote/apns.p8`) — either is configurable.
- **Environment, registration generations, and unregistration**:
  - Development signing (`aps-environment: development`) sends to `api.sandbox.push.apple.com`; TestFlight / App Store (`aps-environment: production`) sends to `api.push.apple.com`.
  - `devices.registerPushToken` stores `{token, topic, environment, registeredAt, registrationGeneration}` for the authenticated device, and the iOS app re-registers its token on every launch.
  - On `410 Unregistered`, compare APNs's response `timestamp` with the `registrationGeneration` / `registeredAt` at send time; **if a newer registration has already replaced it, do not delete**.
  - On `400 BadDeviceToken`, log a diagnostic including any `topic` (bundle ID) or `environment` misconfiguration.
  - Headers: visible notifications set `apns-push-type: alert`, `apns-topic: <bundleId>`, and `apns-expiration` (1 hour for approval waits, 24 hours for completion).
  - If notification actions (approve / deny from the lock screen) are added later, require `UNNotificationActionOptions.authenticationRequired` (device unlock).

---

## 6. Swift code sharing and the iOS app design

### 6.1 The SwiftPM sharing boundary and Swift 6 concurrency

Extend the current [macos/Package.swift](../macos/Package.swift) to multiple platforms, keeping `ruby macos/build_app.rb` and `npm run test:macos` working.

```text
macos/Package.swift (platforms: [.macOS(.v14), .iOS(.v17)])
  products:
    - .library(name: "ShioriShared", targets: ["ShioriShared"])   ← iOS depends on this product only
    - .executable(name: "shiori", targets: ["ShioriApp"])
  targets:
    - ShioriShared (shared by macOS + iOS / Foundation only)
        ├─ Models.swift (existing models + light mobile detail models)
        ├─ SidebarProjectExpansion.swift
        ├─ APIClient.swift (RPCTransport · JSON-RPC validation · high-level API)
        ├─ MobileThreadDetails.swift (light mobile detail models)
        └─ MessageFormatting.swift (display formatting used by the models)
    - ShioriCore (macOS only / @_exported import ShioriShared)
        ├─ SocketTransport.swift (FD · 4-byte length framing · read loop · pending continuation map · ui.sock connection)
        ├─ ServerProcess.swift
        └─ PopoverSearchField.swift
    - ShioriApp (macOS app)
    - ShioriTests

ios/ (Xcode project / managed by XcodeGen project.yml)
  ├─ Package dependency: ../macos (product: ShioriShared only)
  ├─ Transport/HTTPTransport.swift (URLSession + CA pin verification + redirect rejection + Bearer + gzip)
  ├─ Auth/DeviceKeychain.swift & PairingScannerView.swift
  ├─ Store/IOSAppStore.swift
  └─ Views/ (InboxView / ThreadDetailView / ComposerSheet / PermissionCard / SettingsView)
```

- **Separation of duties and the Swift 6 contract**:
  - Move the file-descriptor and frame read/write code, plus the `pending` continuation map, out of the current `APIClient` into macOS's `SocketTransport`.
  - Fix the `RPCTransport` boundary on `Sendable` `Data`:
    ```swift
    public protocol RPCTransport: Sendable {
        func send(requestBody: Data) async throws -> Data
        func close() async
    }
    ```
  - Guarantee with unit tests for both `SocketTransport` / `HTTPTransport` that whichever of cancellation, `close()`, or EOF happens, each pending request completes **exactly once** (with a normal response or an error).
  - `APIClient.saveDraft` treats the `MutationResult.draftGeneration` in the save response as authoritative, and does not overwrite the generation from a later detail fetch.
  - Beyond the macOS build, verify with an iOS-simulator build that no AppKit or macOS-only APIs leak into `ShioriShared`.

### 6.2 iOS app screens (MVP)

Not a shrunken copy of the macOS screens: focused on one-handed review, approval, instructions, and stopping.

1. **Inbox (main screen)**
   - Three sections in priority order: **Needs attention** (`waiting_permission` / `needs_permission` / `error`), **Running** (`running`), **Recent updates** (`idle` / `draft` / `stopped`).
   - Connection status (connected / offline / re-authentication required) and a project filter at the top.
2. **Thread detail**
   - On `waiting_permission`, pin an approval card to the bottom of the screen (target operation, paths, option buttons).
   - Render the latest turn's body as Markdown from the light mobile detail, collapse tool runs, and show an omission note when `truncated: true`.
   - Threads with `canStop == true` show a stop button targeting the `turnId` (CLI-owned turns explicitly say they are running in the PC's CLI and cannot be stopped).
   - While waiting, send a follow-up from the bottom input bar (with iOS voice input).
3. **New thread sheet**
   - Pick a registered project (`projectId` required) → enter a prompt → save & send (or save the draft only).
4. **Settings and diagnostics**
   - QR-code pairing, the connected URL and PC version, push registration status, unpairing.
- Bundle ID: `dev.3arc.shiori.ios`, URL scheme: `shiori://thread/<id>` (view selection only).
- Signing and migration: Personal Team provisioning lasts 7 days, and TestFlight builds up to 90 days. When moving from a Personal Team to a paid team, do not assume Keychain inheritance; migrate by re-pairing.

---

## 7. Staged implementation plan

| Phase | Scope | Done when |
| --- | --- | --- |
| **Phase 0: on-device pre-verification** | Launch from a real `gui/<uid>` LaunchAgent, Keychain/TCC while the screen is locked, provider execution, and direct TLS 1.3 over the Tailscale IP with iOS `URLSession` pinning | The "Mac startup and reaping" basics in §8 are confirmed, along with the TLS pin path |
| **Phase 1: resident Go core daemon** | `shiori daemon` (`install/uninstall/restart/status`), `local/run/ui.sock`, `executionOwner` / `canStop` / `canAnswerPermission`, `generation` fired from committed changes, separated concurrency slots, `saveDraft` with `expectedDraftGeneration`, `stop` matching the `turnId`, explicit daemon connection in the macOS app plus compatibility diagnostics | `go test ./...` passes. Daemon-owned turns keep running after the macOS app quits, and reaping and lock release after clean and forced exits behave per spec |
| **Phase 2: remote HTTPS gateway + auth + light details** | Local CA/leaf TLS 1.3 direct termination (Tailscale-IP-restricted), `/pair` · `/rpc` · `/health`, atomic pairing, token-hash storage, instant revocation, audit log, remote allowlist, real-path and permission-mode revalidation at execution commit, the light mobile detail format, `internal/notify` (pre-contract external push, idempotency key) | Unit and integration tests cover authentication rejection, forbidden-method rejection, unregistered-path rejection, `inherit` and dangerous-mode rejection, concurrent edit / stop races, instant cut-off on revocation, and truncation of huge threads |
| **Phase 3: Swift sharing layer split** | Publish the `ShioriShared` library product, extract `RPCTransport`, split out `SocketTransport`, fixed generations in `saveDraft`, keep the existing macOS build and tests compatible | `npm run test:macos`, `ruby macos/build_app.rb`, and an iOS-simulator build of `ShioriShared` all pass |
| **Phase 4: iOS app MVP (pre-contract, Personal Team)** | The `ios/` project, `HTTPTransport` (CA pinning, redirect rejection), QR pairing, Inbox / detail / approve / reply / new / stop, external push + `shiori://thread/<id>` navigation | On a real iPhone over Tailscale: viewing, approving, replying, starting a new run, stopping, and conflict recovery all work |
| **Phase 5: direct APNs and distribution (post-contract, Apple Developer)** | Go core `internal/apns` (HTTP/2 + RFC 7518 ES256 JWT + registration-generation-aware `410` handling), `devices.registerPushToken`, development signing and TestFlight distribution | Approval-waiting and completion notifications reach a locked iPhone with no relay server, and tapping opens the thread |

---

## 8. Pre-implementation and per-phase on-device verification checklist

1. **Mac startup and reaping (Phase 0 / Phase 1)**
   - From a real `gui/<uid>` LaunchAgent, verify behavior right after login, while the screen is locked, after logout, and after waking from sleep.
   - Confirm each provider's (`codex` / `pi` / `agy` / `claude` / `cursor`) authentication, Keychain, TCC, binary path, and state root are in place.
   - With a running turn and an idle ACP held, try both a clean stop (`SIGTERM`) and a kill (`SIGKILL`), then match the sockets, child processes, and run records (`local/runs/`) after the restart.
2. **Connection boundaries and security (Phase 0 / Phase 2)**
   - On a test Mac with dummy credentials, verify the daemon being down or mid-update, unauthorized Tailnet devices, a different local UID, concurrent `/pair` exchanges, device revocation, an external `Origin`, and 3xx redirects.
   - **Pass condition**: even if another process steals the port while the daemon is down, the TLS pin check cuts it off, and the iPhone never sends a pairing code or Bearer.
3. **Multiple clients and conflict control (Phase 1 / Phase 2 / Phase 4)**
   - Across the Mac, iPhone, and CLI, verify concurrent draft edits (`expectedDraftGeneration` conflicts), a lost response right after a send (no auto-resend; reload), a stop right after a turn switch (`turnId` mismatch rejected), and simultaneous answers to the same approval.
   - Confirm the UI matches CLI-owned turns being answerable but not stoppable, and that old Mac app / old daemon combinations never start with a different state root.
4. **iPhone transport and load (Phase 4)**
   - Verify Wi-Fi ↔ cellular handoff, Tailnet reconnects, the screen locked, the app force-quit, and recovery from a Mac restart.
   - With a long single turn and an image-heavy history, measure the time until the approval card appears, bytes transferred, peak memory, and idle traffic frequency.
5. **Notifications and distribution (Phase 4 / Phase 5)**
   - Pre-contract: on a Personal Team device, open the target thread from an ntfy notification via `shiori://thread/<id>` (selection only, no actions).
   - Post-contract: with both development signing (sandbox) and TestFlight (production), verify visible notifications while locked, the behavior when notification permission is denied, token re-registration after a reinstall, races between `410` responses and re-registration, and opening expired notifications.

## 9. Phase 0 verification

On a Mac connected to Tailscale, run `scripts/phase0/tls-e2e.sh` (default port 14318, override with `--port PORT`). The Swift client checks TLS 1.3 and rejects redirects and a server with a different CA. The script also checks that the impostor receives no HTTP requests.

On the Mac, run `go run ./scripts/phase0/tlsprobe --mode serve --port 14318` and note the `url` and `caSpkiPin` from the startup JSON. Copy `scripts/phase0` to a temporary folder and run `SHIORI_PHASE0_ATS_HOST=<Mac's Tailscale IP> xcodegen generate` there. Sign the generated verification app for development and install it on an iPhone joined to the same Tailnet.

On iOS, add an ATS exception for the verification IP only, and validate the own CA with `URLSession`. The probe requires HTTPS and TLS 1.3, matches the destination and the CA's SPKI, and then evaluates the certificate with that CA as the only trust anchor.

Pass these launch arguments to the iPhone verification app:

| Launch argument | Expected result |
| --- | --- |
| `--url <url>/health --pin <caSpkiPin> --expect ok` | `PASS ok: status=200` |
| `--url <url>/redirect --pin <caSpkiPin> --expect reject-redirect` | `PASS reject-redirect: status=302` |
| `--url <url>/health --pin <caSpkiPin> --expect reject-tls` | `PASS reject-tls: CA SPKI pin mismatch` |

For the last case, stop the genuine server, start `--mode impostor` on the same port, and run against the genuine server's pin. Confirm `PHASE0_HITS=0` at exit.

## 10. Phase 2 HTTPS and device management

HTTPS is disabled initially. The first press of the Mac app's "show pairing QR code" action enables it on the spot and saves the setting. Without an explicit target, the Mac uses its Tailscale IPv4 address and port `4318`. To specify manually, set `remote` in `local/config.json` before the daemon starts. `dnsName` is the MagicDNS name to add to the certificate and is optional. Replace the placeholders with the target Mac's values.

```json
{"remote": {"enabled": true, "bind": "<TAILSCALE_IPV4>:4318", "dnsName": "<MAGICDNS_HOSTNAME>"}}
```

`shiori remote pair` shows a QR on the terminal and, over a pipe, returns the short-lived pairing URI. `shiori remote devices` lists devices, and `shiori remote revoke <deviceId>` revokes one. The QR and URI contain the pairing code. The `POST /pair` JSON accepts `code` and `name` and returns `device` and `token`. `GET /health` and `POST /rpc` require the Bearer token.

See the [remote allowed methods table](#44-remote-allowed-methods-and-runtime-checks-initial-minimal-set) for the methods `/rpc` permits. Mutations are recorded in `events/remote-audit.jsonl`. APNs token registration is Phase 5. While running, check the leaf certificate's expiry hourly, and keep the CA pin from launch after renewal.

Sends are matched against each registered project's working-directory and additional-directory settings. To send with the provider's inherited permission mode, enable the per-project remote-inherit option on the Mac. The same Mac settings area lists and revokes paired devices, and configures optional ntfy notifications, which take effect at the next daemon start and cover daemon-owned approval waits, completions, errors, and needs-approval exits, optionally including the project name. For the user-facing steps, see [iPhone setup](iphone.md).

## 11. iPhone app build and pairing

The steps for building and installing the iOS app, pairing it with the Mac, and opening a thread from a notification are maintained in [iPhone setup](iphone.md). During development, use the per-phase verification checklist in §8.
