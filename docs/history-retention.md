# Physical retention of session history

**Physical deletion is on by default.** An expired archive can be purged on
the first sweep after updating. Back up history and upgrade every syncing PC,
including offline readers and relays, before starting the updated cores.
Older cores may reject replacement records or stop writing. Do not downgrade.

## Operation

Run `shiori retention-preview` on the owner before the first sweep. It reports
local archived sessions with published history as JSON. Check `archivedAt`,
`expiresAt` and any `blocked` reason. Preview does not run recovery or cleanup.
It shows eligibility even with purge disabled. Restore sessions you want to
keep before expiry. Local `shiori list`, `list --project` and `show` can run
a sweep, as can standalone `shiori serve`. A daemon's opt-out does not cover
these separate processes. Use only `retention-preview` for preflight.

For a staged upgrade, set both `SHIORI_HISTORY_PURGE=0` and
`SHIORI_HISTORY_COMPRESSION=0` on every updated PC before launching the app,
core or standalone CLI.

- Quit desktop apps and stop and uninstall existing daemons before replacing
  binaries. A desktop app can restart an old service definition automatically.
  Export both variables above in every CLI environment. Replace the binaries.
  If using a daemon, run `/path/to/updated/shiori daemon install` with both
  variables exported before opening the app. Use the updated executable
  explicitly because an older CLI on PATH may omit the switches. Starting an existing service reuses its saved environment.
- On macOS, avoid `scripts/install-mac.sh` during a staged rollout. It can
  restart an existing daemon and opens the app automatically. Shell exports
  alone do not configure Finder, Dock or LaunchServices. With no daemon,
  launch the built executable directly from the configured shell
  (`macos/build/shiori.app/Contents/MacOS/shiori`) every time.
- On Linux without a daemon, launch `shiori-gtk` directly from the configured
  shell every time. Avoid the desktop launcher and `shiori://` handler during
  rollout because they may start a private core without the shell exports.
- For external folder replication keep both switches off on all machines.
  With purge enabled, `history/.stfolder` or any state diagnostic (even a
  stray history file or a remote gap) blocks expiration of all published
  local archives, including logical deletion. Check `retention-preview`
  for blockers and `shiori doctor` for diagnostics. Resolve them before retrying.

Each switch independently enables its feature when unset or set to `1`.
Any other value, including an empty string, disables it.

With purge disabled or `SHIORI_ARCHIVE_RETENTION_DAYS` below 30, expiration
still deletes sessions logically. With physical retention enabled, blocked
sessions stay archived for a later check. Disabling purge prevents new local
purge markers but cannot cancel a committed purge or stop its replication.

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
Provide a read-only CLI preview of session IDs, dates and blockers. The owner alone
issues purge markers. Leave historical logical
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
