# Daemon-first CLI runs

An SSH login may lack access to the unlocked desktop keychain. Launch every
provider for local `shiori run` in the signed-in daemon's context when available.
The daemon must itself have access to the credentials and provider executables.

## Submission and ownership

Keep CLI input resolution and draft persistence (including project defaults,
session references and permission mode) in the shared store. Submit the exact
session ID and saved generation once over the same-UID DialUI connection.
Add a daemon-only LocalManagement RPC for CLI starts so that webhook options
and the executable completion hook never enter the HTTPS or read-only API.
Reuse the UI send transaction, quota checks, generation guard, ACP capacity
and active job registry. Bind notification settings at start and the hook to
the individual job. The daemon owns approvals, stop, queue progression and
completion. Hooks run with daemon environment in the session directory.
Watch continues to observe persisted events. Background returns after start.
Foreground keeps its heartbeat and reads the acknowledged turn from the store
until terminal, ignoring later turns. Completion side effects may finish later.

## Failure boundaries

Only missing socket/directory or connection refused during DialUI triggers
the existing foreground or detached worker path, with a diagnostic on stderr.
Reject permission, ownership, timeout and protocol errors. Never retry or
switch paths after connecting, even on a lost reply. Report the session ID
for inspection. A stale generation cannot consume a newer draft.

On foreground cancellation request threads.stop for the acknowledged turn
with a bounded independent context. Disconnect alone does not transfer ownership.
Daemon shutdown cancels jobs and existing recovery handles interrupted turns
after crashes, including eligible automatic continuations as separate turns.
The CLI never resubmits a draft. A foreground waiter must detect daemon loss
and report an unresolved run rather than wait indefinitely.

## Scope and checks

Foreign sessions remain read-only. Use the owner machine for execution, with
no implicit remote routing. Existing subsession reservations, result delivery
and handoff orchestration keep their own entry points. Continuing a locally
owned child uses the same generation guard as any other session.

Test successful foreground and background execution, continuation, notification
and hook delivery, refusal versus unsafe endpoints, lost responses, stop and
daemon loss. Exercise standalone execution in isolated state and compare SSH
and desktop authentication when a restricted SSH login is available.

## Review decisions

Use the acknowledged turn for text and exit status. JSON preserves the session
snapshot with turns through that turn, even if another turn has already started.
Check the original connection with a deadline between reads. On connection
failure read state once more before declaring the outcome unknown. Preserve
an explicit notify flag even when the webhook override is empty.
