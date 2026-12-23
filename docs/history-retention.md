# Physical retention of session history

Design for upgraded desktop cores. Install readable gzip support first. Upgrade all
readers and relays before enabling compaction. Old cores compare immutable bytes,
so an old owner could stop writing on a mismatch. Do not downgrade.

## Operation

Run `shiori retention-preview` on the owner before opting in. It reports local
archived sessions with published history as JSON. Check `archivedAt`,
`expiresAt` and any `blocked` reason. The preview does not run recovery,
archive sessions, expire them or enable deletion. It shows eligibility even
with the switch off. Restore any session you want to keep before expiry.

Set `SHIORI_HISTORY_PURGE=1` on the owner before starting the core or installing
the daemon. Set it for standalone CLI processes on that owner too, since a
command that runs the sweep without it can still issue a logical delete.
With the switch off (default), or with `SHIORI_ARCHIVE_RETENTION_DAYS` below
30, expiration keeps its existing logical behavior. With physical retention
enabled, blocked sessions stay archived for a later check. An already expired
archive may be purged at the first check. Removing the switch prevents future
markers and cannot cancel a committed purge.

Background maintenance runs at startup and hourly. Offline copies can retain
content until they sync and run maintenance. Use built-in history sync only.
A purge removes content from session history files. It does not securely erase
storage blocks or remove independent copies such as handoff transcripts.
The terminal marker retains the fork source ID when applicable so its history
remains protected after replay.

## Decision and recovery window

Keep the existing owner sweep. Default expiry is 30 days from the most recent
archive. Unarchive before expiry to cancel it. Re-archive starts over. Never
physically purge earlier than 30 days even with a shorter logical retention.
Provide a read-only CLI preview of session IDs, dates and blockers. Opt in on
the owner only, with a local environment switch. Leave historical logical
deletes alone. Pin the source of every replayed fork (including deleted
children) and local unsent fork. Skip running, queued, unreaped, inconsistent,
or foreign sessions. Recheck under the writer lock. No recovery after purge.
Backups, provider logs and other independent copies are outside this policy.

## Durable deletion and replication

When enabled and eligible, include an explicit purge marker in the ordinary
terminal delete batch. Sync the delete durably before replacing any content.
Keep that terminal batch forever. Replace each preceding batch of this session
by a deterministic JSON receipt with owner, sequence, session ID, original byte
length and SHA-256. Write atomically at the same path, fsync the directory and
never reuse numbers. Verify original bytes against replay before replacement.
Resume unfinished work on subsequent maintenance. Never compact from a peer's
manifest claim alone. Only act in that owner's namespace after replaying the
terminal marker. Peers are trusted history relays as in existing sync.

Continue to advertise and transfer actual logical bytes (after decompression).
At comparison accept an original/receipt mismatch only when deriving the exact
receipt from the original yields the other side's digest and length, in either
direction. Never overwrite a receipt with the original. A divergent original
still conflicts. A stale replica pulls the terminal event, then compacts its
own copy. A fresh machine downloads receipts. A relay may serve either form
during convergence. No special connection to the owner is needed.

Replay a receipt as a reserved, hidden session. Mixed receipts and original
batches must work in any order after a crash or a change of source mid-pull.
A receipt alone never authorizes rewriting other files. Preserve the other
sessions in the prefix. Invalidate stale caches across processes when replacing
files. A concurrent transfer with changed bytes must fail validation and retry
on the next pass without stopping the owner. Test both comparison directions,
relay and offline peers, conflicting bytes, forks, expiry, interrupted compaction,
warm cache and replay from scratch.

## Review decisions

Derive the receipt from the validated replay stamp (session ID, original length,
digest) and owner and sequence, without reading large files under the lock.
Use one canonical version-1 batch with a single receipt change, fixed timestamp,
decimal length and lowercase hex digest, and the writer's final newline.
A receipt must re-encode exactly. Record both representations in the stamp,
never modifying a previously published slice element. Compare both forms in
manifest inspection, owner checks (including the final writer-stop recheck),
duplicate receive and sparse suffix validation. A warm original stamp may
verify its derived receipt after a committed purge. This equivalence avoids
using directory mtime as evidence of an append-only prefix. Serve only receipts
after a purge marker even if physical replacement is still pending. Verify the
on-disk representation first. A manifest snapshot from before the marker may
verify a concurrent exact receipt replacement. Concurrent transfers can fail
their digest check and retry, never label this transition as corruption.

A receipt reserves the session ID and owner, discards partial content and sets
deleted visibility. Continue decoding and stamping the same session's old
suffix without applying it until the canonical terminal purge. Reject later
writes. Keep a distinct terminal state. A purge without preceding receipts
requires a valid archive at least 30 days old. On each replica, wait for the
terminal before replacing anything. Verify bytes outside the write lock,
recheck identity and authorization under lock and replace one file at a time.

Do not issue markers if local drafts cannot be enumerated and parsed, the
writer is stopped, history has diagnostics, external folder sync is detected,
or retention is shorter than 30 days. Protect pending local work, recovery,
handoff and fork dependencies. Use the same eligibility function in preview
and sweep. Manual deletion never authorizes compaction. Physical replacement
runs during background maintenance, including for replicated deletes even if
that replica has not enabled issuing markers. CLI-only peers wait until serve.
