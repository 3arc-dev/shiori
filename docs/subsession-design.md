# Shiori Subsession Design

Launch a subsession from a parent thread to delegate work. A subsession can use a different provider or model. In the macOS sidebar, subsessions are listed under their parent and collapsed by default. Opening a subsession gives the same controls as a regular thread: review the log, add instructions, stop it, or answer approvals. The parent conversation also shows each subsession's status with an Open action.

## Launching and fetching results

```mermaid
sequenceDiagram
    participant P as Parent thread
    participant M as shiori MCP
    participant W as Child run worker
    participant U as User

    P->>M: spawn_subsession
    M->>W: Start the saved subsession
    W-->>M: Launch accepted
    M-->>P: Child thread ID
    U->>W: Respond to the child's approval request
    W-->>P: Completion result to the parent's send queue
    U->>W: Open the child and add instructions
    W-->>P: Additional-turn result to the parent's send queue
```

### MCP contract

| Tool | Input | Return value |
| --- | --- | --- |
| `spawn_subsession` | `prompt` (required, up to 128 KiB), `request_id` (required, unique per launch within a parent turn), `provider`, `model`, `effort`, `title` (optional) | The child's full thread ID, short number, and launch state |
| `wait_subsessions` | `ids` (1–4 full thread IDs), `timeout_seconds` (0–30 seconds, default 20) | Returns each subsession's launch and run state in the `subsessions` array. Includes the first turn's ID once the turn has started, the response body on completion, and an error summary on failure |

- `spawn_subsession` waits only until the launch is accepted. Because the shiori MCP runs as a child process of the harness, running the child extends and reuses the launch path of the [CLI background worker](../internal/cli/worker.go). The worker receives the state root and the child draft's generation. The child can outlive the GUI, the parent turn, and the MCP process.
- `wait_subsessions` returns the current result as soon as any target has an approval request or reaches a terminal state; otherwise it waits up to the specified time. A timeout of 0 seconds is an immediate poll. On timeout it still returns child state, and the child keeps running. The parent can drop completed IDs and wait again. Each state read releases the file lock so pending output saves and approval responses go through.
- Return values are JSON. States are `starting`, `running`, `waiting_permission`, `completed`, `stopped`, `error`, `needs_permission`. `waiting_permission` means an approval request is actually waiting for a response; `needs_permission` means the subsession ended without getting approval. Cap the response body of the overall result at 64 KiB and mark the response when it is truncated.
- `wait_subsessions` returns the result of the delegated first turn. On the same machine, any other parent thread can fetch it by specifying the child's ID. Use it for short rendezvous or immediate polling. There is no need to hold up work until the child finishes, or to poll repeatedly.
- Tool listing and invocation use the existing [shiori MCP](../internal/app/draft_mcp.go) and each provider's connection path. Connection checks also cover Claude's allowlist, Pi's MCP support, and each provider's tool response format. For follow-up work, [send a new turn to the existing child](cli.md#subsessions). [Provider-specific MCP configuration](../internal/runner/draft_mcp.go)

### Child configuration and launch authority

| Item | Initial specification |
| --- | --- |
| Work scope | The child inherits the parent's working directory, additional directories, and project association. The parent writes the task itself in `prompt`. The child starts in a fresh provider session |
| Provider and model | Within the same provider, omitted settings are inherited from the parent. Selecting a different model resets the effort to its default unless explicitly set. With a different provider, an omitted model or effort uses that provider's defaults. Disabled providers and malformed settings are rejected before launch; model errors returned by the target provider surface as the child's failure |
| Launch origin | On both macOS and the CLI, top-level threads expose `spawn_subsession` from the start |
| Execution permissions | Use the same `HandoffPermissionModeWithDefault` as the handoff feature. Within the same provider, the child inherits the parent's effective settings. With a different provider, read-only and planning modes explicitly set on the parent are mapped to the target provider's corresponding mode. Otherwise, use `defaultPermissionModes` from `local/config.json` (per-provider default permission modes, dangerous modes disallowed; `inherit` when unset) |
| Limits | Depth of 1. Up to 4 delegated first turns in flight per parent thread, counting children that are preparing to launch, running, or waiting for approval. When the limit is reached, return the reason via the tool. Turns the user later sends to a child follow the usual execution controls |

Match the running local parent against the thread ID and execution instance passed to the MCP process, and record the parent's turn ID at launch. Even when a provider uses a persistent process, distinguish the execution instance from the current turn. [Caller matching](../internal/state/threads.go) · [Handoff permission conversion](../internal/domain/types.go)

A read-only parent can still delegate investigation to a read-only child. When the child requests approval, use the existing approval path tied to the child's thread and let the user respond. When multiple children are trusted to edit in the same working directory, the parent assigns each a separate set of files. Working-directory isolation is left for follow-up work.

## Persistence and recovery

- Store `local/subagents/<childID>.json` with the parent ID, parent turn ID, child's first turn ID, `request_id`, request fingerprint, reservation state and failure details, creation time, and the identity of the MCP process that made the reservation. One record per child link is the source of truth; the parent's child list is derived from it. Conversations, results, and approval state come from the usual thread and run records.
- The list and detail APIs return the parent ID together with the child ID and originating turn ID as optional fields. As with handoffs, `history/` and `local/threads/<ID>.json` keep their existing format. Links are machine-local, so on synced copies the child appears as an independent thread. [Handoff link storage](../internal/state/handoff.go)
- Perform the parent liveness check, limit check, and ID reservation inside the state lock. Assign the child's thread ID and the ID for its first turn, and store them in the reservation. Resending the same request with the same parent turn and `request_id` returns the reserved child; a different payload is an error. Worker launch and response waiting happen outside the lock. The first start of a reserved child goes through the common state handling, restricted to the worker path. A failed child can be resumed as a regular thread. Inside the state lock, the worker verifies the reservation is still valid, consumes the draft generation exactly once, and saves the first turn under the reserved IDs.
- The worker takes over execution once it saves the first turn to history. For subsessions, a later response-write failure does not cancel the worker, and the caller never signals the worker to stop over a lost response. When the launch state is unknown, poll the same subsession ID. Existing regular CLI launch behavior is unchanged.
- When a worker launch is known to have failed before the first turn is saved — for example a `cmd.Start()` error — retake the state lock and confirm the same reservation is still `reserved` and the child's history has no turns. Then store `failed` with the failure details and give the slot back. Show the failure in the parent conversation, and return the same child's failure if the same request is resent.
- On recovery, and at the limit check for the next launch, match the reserved child thread ID and first-turn ID against the head turn of the history inside the state lock. If they match, restore `started` regardless of whether the parent or the reserving MCP has ended. If only run records remain, treat the history as unsaved. If a head turn exists with a different ID or the history cannot be read, leave diagnostics and keep the reservation. If the child's history has no turns and the parent turn or the reserving MCP is confirmed to have ended, store `failed` with the details and give the slot back. [State lock](../internal/state/store.go) · [Run record recovery](../internal/state/runs.go)
- List views record diagnostics for corrupt entries and show the other children. During limit checks and reservations, if a malformed `.json` entry (including a directory) cannot be tied to a parent, reject new reservations so the limit is never undercounted, and return the diagnostics needed for repair. Corruption that identifies the parent but leaves the state or count undetermined rejects that parent's new reservations. A failed scan also rejects new reservations.

## macOS display and navigation

- The parent's sidebar row shows an expand button and the child count. Even while collapsed, it indicates whether any children below are running or waiting for approval. Selecting the parent row opens the parent conversation; the expand button only toggles the child display.
- Child rows show the title, provider, and run state. Search also covers children and shows matched children together with their parents. Moving there from an approval popup or the parent conversation also expands the parent. The existing row limit applies to top-level rows.
- In the parent conversation, show the child on its originating turn. When it pairs with the MCP launch tool row, merge them into the same row. Every provider can render the row from the link and the originating turn ID; do not infer the ID from the tool's output text.
- Child approvals use the existing popup. Because the worker runs in a separate process from the UI core, approvals use the existing Codex and agy socket path. Stopping a child extends the current `UI.Stop` to match the target run ID and turn ID and cancel the worker's execution. Turns the user later starts on the same child use the existing stop path. [Approval and stop entry points](../internal/app/ui.go)

## Parent stop, notifications, and history handling

| Item | Initial specification |
| --- | --- |
| Parent completion or stop | Children keep running whether the parent turn ends by completion, failure, or stop. The user can stop each running child individually |
| Archive and delete | Apply the existing operations to parent and child independently. When the parent drops off a list the child still belongs to, show the child at the top level |
| Result delivery | Push completion, failure, and stop of the child's first and additional turns to the parent's send queue via the existing `turn.finished`. Child approvals are handled in the existing UI |
| Sending in the parent | For a running Codex parent, send only the result items in order via turn/steer. With other providers, wait until the current turn ends. If the parent is waiting, send from the head of the queue. While stopped or in an error state, hold results and wait for the user to resume |
| Notifications | Reflect the delegated first turn's state in the parent conversation and sidebar. Webhook completion notifications apply to the parent and to child turns started manually |
| CLI and other UIs | Make MCP launch and result retrieval work from the CLI as well. The first parent-child tree implementation is macOS. Display improvements for the harness's built-in subagents are a separate feature |

Results delivered to the parent include the child's thread ID, turn ID, terminal state, and response or error. The child's output goes into JSON, and the parent is asked to summarize and integrate it per the original request. Do not resend completion logs already delivered. Record the queued result item's ID in the start turn or steer event so a leftover queue item after saving is not resent. When the parent's queue cannot be updated, keep results in `local/subagent-results/` and restore them to the queue during state recovery.

## Implementation order and acceptance criteria

1. **Core and MCP**. With the fake provider, confirm a new parent thread lists `spawn_subsession` and can launch a child from the first turn. Confirm that ending the parent's MCP after the first turn is saved but before the response still lets the child complete, that another parent can fetch its result, and that a lost response does not stop the child from the worker or caller side. Reproduce both a leftover run record only and saved history with an unupdated link, and confirm the latter recovers to `started` even after the parent and MCP have ended. Confirm that when the MCP or the parent turn ends right after reservation and before worker launch, the failure is recorded and the freed slot can launch the next child. Confirm corrupt records and `.json` directories show up in list diagnostics and do not undercount the limit for new reservations. Confirm resends and concurrent launches cause no double launch or limit overrun. Confirm a child's request to launch a grandchild is rejected. [Existing queue execution tests](../internal/app/queue_test.go)
   - While the parent and MCP are running, make the worker's process launch fail. Confirm the reserved slot is freed immediately, a resend of the same request returns the same child ID with the failure, and a different request can still launch.
   - Confirm that before the worker launches, a reserved child cannot be started through the normal UI or CLI paths. On recovery, confirm only head turns matching the reserved IDs return to `started`, and turns with different IDs show up in diagnostics.
2. **macOS**. Verify the default collapse, navigation from search and approvals, and transitions from the parent conversation. On a real machine, exercise worker approvals and stops, resume after stop, log viewing, and additional instructions to the child.
3. **Cross-provider verification**. With each valid provider, pass the MCP tool listing, launch, and wait, and confirm the child's permission settings match the handoff conversion. Cover inheritance within a provider, conversion of read-only modes to a different provider, and fallback to normal settings. On the old core and another machine, confirm the same child's history opens as a regular thread.
