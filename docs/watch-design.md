# Long polling local session events

Run `shiori watch [--since CURSOR] [--timeout 50s] [--types permission,turn_completed,turn_failed] [--project NAME] [--session ID]` over SSH on the host running Shiori. Use one local same-UID shiori.sock RPC per invocation, including plain serve. No remote RPC, webhook or mail changes.

The server maintains one shared projection of its own machine's immutable history. Workers and UI processes can publish independently, so an in-process update callback alone is insufficient. Lazily replay local batches in numeric order once, then read only the next canonical file(s) while clients wait (one shared check every 100 ms, no list or state.lock). Stop polling without waiters. Synchronize catch-up, high water and waiter registration. Capture a finite published boundary for each scan. Do not advance over unreadable records. Disconnect, shutdown and deadline must release waiters.

Assign consecutive int64 seq starting at one in batch/change/event order. Replaying the same durable history reconstructs the same numbers and last 1024 events after restart without a second write or a crash gap. Keep this projection stable across versions. Ignore imported histories. Emit permission on first pending request only, excluding decisions, updates and automatic approvals. Emit turn_completed or turn_failed from corresponding terminal changes, excluding cancellation. Build an explicit allowlist envelope with seq, type, sessionId, project (project name), timestamp (batch time), and for permissions only requestId and masked. Even masked requests carry only those two request-specific fields. Never expose prompt, command, path, result or raw events.

Return one JSON object with cursor (opaque encoded seq) and events (ascending array, even when empty). Omission starts at the high water at registration after catch-up. Apply exact filters together, OR within types. Return all available matches immediately, advancing through nonmatches too. On timeout (0 to 90s, zero for snapshot), return current cursor and [] with exit 0. Check retention before filtering. A position below oldest minus one gives JSON error cursor_expired and nonzero exit. Reject malformed or future cursors and invalid filters. To recover, snapshot a fresh cursor with timeout zero before list, reconcile current state, then resume from the snapshot and tolerate overlap. Fetch details via show --json.

Test replay including worker writes, stable restart, expiration boundary, masked data, repeated permission changes, filtering, concurrent waiters, deadline and cancellation. Exercise the compiled CLI against isolated state and a separate provider session.

## Review decisions

- Deduplicate pending permission entries by session, turn and history event ID, resetting on start and clearing on finish. Map finish statuses completed to turn_completed and error or needs_permission to turn_failed. Ignore stopped.
- Resolve current project names independently of sequence allocation from local Cwd via ProjectMatcher.Find at response time (null if absent). Resolve a requested name or ID via ResolveProject and compare IDs. Require a full session UUID.
- Share DialUI ownership, mode and peer checks with a named socket dialer. Register events.watch only on both named shiori.sock paths, use the waits pool, and close the client connection on cancellation.
