# Automatic compression of archived session history

Compression is on by default. Before starting an updated core,
[upgrade every reader](#compatibility-and-rollout) and check the
[physical deletion rollout](history-retention.md) for older syncing PCs.
Set `SHIORI_HISTORY_COMPRESSION=0` to stop new conversions. Unset or `1`
enables them. All other values, including an empty string, disable them.
Existing gzip files remain compressed. Reads always support both formats.

Keep one file per sequence at `history/<owner>/<20-digit-sequence>.json`.
Allow its contents to be either the original JSON or one gzip member containing
those exact bytes. Compress archived sessions in background maintenance.
Restoring a session appends the usual unarchive batch and needs no disk expansion.
The [history protocol](multi-machine.md#1-share-history) continues to exchange
plain JSON, including through a relay.

## Storage contract

A batch belongs to one session. Sequences from different sessions interleave
within an owner. The immutable unit is the original byte string at an
(owner, sequence), including whitespace, escapes and the final newline.
Compression must preserve that string, its length and its SHA-256. Never
round-trip through a JSON encoder. Preserve history version 1, sequence
numbers, file count, ownership and all existing transition checks.

Keeping the canonical name lets an atomic rename replace one representation
with the other. An open descriptor continues to read its original inode.
Directory scans, incremental replay, conflict detection, sparse tails,
watch boundaries and the no-overwrite append path retain one unambiguous
sequence entry. Separate gzip names would require agreement across all these
paths about missing and duplicate files during conversion and recovery.

The trade-off is that the suffix alone no longer identifies plain JSON.
Tools reading files directly must inspect the first two bytes. Compression saves
payload space only. It does not reduce inode count, bound replay time, encrypt
history or remove sensitive data. Deletion, retention policy, renumbering and
physical cleanup are separate work. Any offline rebuild must read both
representations and exclude concurrent maintenance.

## Selection and scheduling

- Start a pass asynchronously after startup reconciliation in
  [serve.go](../internal/cli/serve.go) and after the existing hourly archive
  and retention sweep. Use the serve context, serialize passes and
  cancel and join maintenance on shutdown. Do not delay serving requests or run compression inside the archive transaction.
  Manual archives, automatic archives, previously archived sessions and
  archives learned through sync are eligible at the next pass. A standalone
  CLI archive can remain plain until the next core run.
- During replay and append, retain the validated session ID alongside each
  [batch stamp](../internal/state/history_manifest.go). Use the immutable
  replay snapshot to select sequences by final session state, without parsing
  the whole history again or building an on-disk index. Include local and
  replicated owners, so hubs can save space independently. Only the owner
  appends logical changes. Skip owners with replay problems, suspended local
  writes, deleted or running sessions, and sessions without an archive time.
  Draft-only sessions have no batches.
- Consider batches of at least 4 KiB and at most `MaxBatchSize`
  (256 MiB). Keep smaller batches plain to avoid rewriting tiny metadata
  files. Skip existing gzip files. Keep the original if gzip fails to shrink
  it. Process one candidate at a time, checking cancellation between chunks
  and files. Reuse Go's standard gzip writer at a fixed fast level with no
  filename, path or timestamp metadata.
- Errors are maintenance warnings with owner, sequence and cause, without
  payloads. They cannot roll back an archive, stop unrelated reads or turn a
  successful sync into a failed one. Skip the affected owner after a storage failure,
  continue with other owners and retry on the next scheduled pass. No durable work queue
  or completion marker is needed.

## Reading and validating batches

Introduce one history-specific reader over a regular file opened through
the existing owner directory and no-follow checks. Detect gzip by magic
(`1f 8b`) on that descriptor. Valid UTF-8 JSON cannot start with those bytes.
Leave generic state files, network staging files and JSON decoding unchanged.

For gzip, use a buffered byte reader, disable multistream, consume the member
through EOF to verify its checksum and size, and require EOF on the underlying
buffered reader. Reject empty output, truncated streams, trailing bytes,
additional members and invalid headers. Never retry damaged gzip as JSON.
Bound compressed input and expanded output separately at `MaxBatchSize`,
using a one-byte overrun probe on output. Never allocate from the gzip trailer
or treat reaching a limit as successful EOF. Stream when hashing or copying.
For a known replay stamp, also bound expansion by its expected length plus
one. Existing oversized plain files remain locally replayable under the
current rules and ineligible for compression or sync. Preserve the exact
oversized length for plain files. Report excessive expansion as invalid
history without advertising a guessed length. Before allocating a replay
buffer for gzip, validate and count the decoded bytes, then rewind the same
descriptor. Watch and sync suffix reads check cancellation during both passes.

| Consumer | Required behavior |
| --- | --- |
| [Full and incremental replay](../internal/state/history.go), doctor and recovery | Decode before applying the existing strict batch checks. Record stamps from the decoded bytes. Stop at corruption with owner and sequence, preserving the valid prefix and local writer protection. |
| [Watch](../internal/state/watch.go) | Decode before validating and projecting each sequence. Conversion alone emits no event, changes no cursor and needs no update notification. |
| [Manifest and comparison](../internal/state/history_manifest.go) | Hash and count decoded bytes, including comparison-only sparse entries. Check replayed entries against their stamps, even on a warm cache. Preserve page bounds and writer-stop behavior. |
| `StreamBatch` | Verify length, checksum and replay digest before the first send, including direct requests. Rewind the same file and recreate the decoder for a second streaming pass. Keep logical offsets and 256 KiB chunk limit. Check cancellation and final EOF. Hold no state lock during network I/O. |
| [ReceiveBatch](../internal/state/history_sync.go) | Accept only the existing plain JSON wire format. Verify the staged bytes and apply them directly. Use the history reader for existing duplicates and the entire newly reachable suffix when filling a gap. Compare decoded bytes before publishing. Keep no-overwrite publication. |

For example, A archives and compresses sequence 7. B pulls the original
JSON, verifies it and later compresses its own copy. C can pull from B while
A is offline. A pulling its own namespace back from B sees equal stamps and
imports nothing. Different gzip encodings cannot cause a conflict. Different
JSON bytes still conflict even if they decode to the same values. No RPC,
protocol negotiation or per-peer compression state changes.

## Publication and crash recovery

1. Capture replay stamps and owner directory stamps together in one store
   read. Skip owners with diagnostics. Stage each candidate outside the lock
   in a private mode-0600 file in `local/sync-tmp` on the same filesystem.
   This keeps staging out of doctor and directory scans. Verify the source
   against the replay stamp, finish gzip, sync and close the staged file,
   then reopen and verify it through the compressed reader.
2. Under exclusive `state.lock`, check cancellation, the external sync marker,
   local writer suspension for local history, and both regular file identities
   with no-follow checks. Check the owner directory stamp and absence of the
   next sequence. Any append (including a restore or deletion) invalidates
   that owner's remaining work until the next pass. Cooperating writers never
   edit files in place. Refresh the directory stamp after our own rename under
   the lock. This avoids rescanning the directory for every sequence.
3. Atomically rename the verified file over that one canonical path and
   sync the owner directory before releasing the lock. This is the sole
   representation replacement path. Append and receive still reject existing
   destinations. Leave logical cache entries and replay stamps immutable.
   A changed directory stamp with unchanged sequence names is already
   compatible with incremental cache validation.
4. Remove the private temporary name on ordinary failure. Before rename,
   the original survives even on disk exhaustion. A crash can leave an
   orphan in local staging, outside doctor’s history scan. Never promote it on startup.
   After rename, a directory-sync failure leaves durability uncertain.
   Report it, do not roll back, and retry directory sync on the next pass
   even if no plain candidates remain. On filesystems supporting durable
   atomic replacement, recovery can see either complete representation.
   A crash between batches leaves a valid mixed session. No recovery step
   requires all batches to have been converted together.

A restore that wins the lock first cancels pending work for that session.
If conversion wins first, the restore reads through it and future turns append
plain batches. Re-archiving makes those new batches eligible. A read already
in progress can finish on the old inode, including a relay stream spanning
the rename. A corrupt committed file is never silently repaired or replaced
by maintenance. Pause the affected writer and sync, restore a verified copy
of the original logical bytes, then run `shiori doctor`.

## Compatibility and rollout

Plain state needs no migration. Upgrade and restart all processes sharing a state directory
together. Older local readers would report compressed files as invalid JSON.
Keep a backup before rollout. **Downgrading a state directory after
compression is unsupported.**
Peers with separate state directories can run different compression versions
over built-in sync as long as they understand the same batch schema.

External folder replication copies physical files and does not participate
in `state.lock`. Independent rewrites could create conflict copies. Skip
automatic conversion when `history/.stfolder` is present, retaining dual
reads. For all external folder tools, [disable both compression and physical
purge](history-retention.md#operation) on every computer sharing the folder. Daemon installation captures the variable, so
reinstall the daemon after changing it. Upgrade all folder readers before
copying compressed files. Keep the existing temporary and conflict exclusions.

## Verification plan

- Exercise old plain state, mixed and fully compressed fixtures, exact
  noncanonical whitespace, interleaved active sessions, handoffs, manual and
  automatic archives, a second pass, unarchive, append and re-archive.
  Compare cold replay, warm incremental reads, watch results and doctor.
- Compare manifests and streamed bytes before and after conversion. Test
  A → B → C with A offline for the second hop, owner round-trip, duplicate
  receive, a compressed suffix behind a gap, conflicting bytes, sparse
  comparison, cancellation and a rename between verification and send.
- Reject symlinks, bad CRC, truncation, extra members, junk, oversized
  expansion and compressed wire input. Check zero sends on failed preflight,
  correct replay boundaries and no publication on invalid suffixes.
- Exercise interruption before and after rename, failed writes and directory
  sync, a concurrent restore, a second compressor and a removed source.
  Reopen after each interruption and compare every logical digest. Confirm
  external-sync opt-out and unchanged archive retention.
- Run `mise exec -- go test ./...`. On the actual host use temporary isolated
  homes and `SHIORI_STATE_DIR` roots, synthetic sessions and a foreground
  core. Observe startup conversion of existing archives, restart, inspect
  history, restore and continue, and verify relay with isolated peers.
  Record disk savings, elapsed time and responsiveness during backfill.
  Do not touch live state, credentials or running user services.
