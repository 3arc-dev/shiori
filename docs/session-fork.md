# Forking a conversation at a turn

**Design proposal.** Use **Fork from here** on a completed assistant reply to explore another direction. For example, after discussing two designs and implementing one, fork from the comparison to discuss the other. The new conversation includes the comparison and excludes the later implementation discussion. Both threads still see the current files, including any implementation already on disk.

## User flow

1. Open a child draft under the original thread in the sidebar. Mark it as a fork so it is distinguishable from delegated subsessions. Keep the original available for continued use.
2. Show the entire conversation through the selected reply as ordinary messages. Draw a divider immediately after that reply and focus an empty composer. The inherited messages remain visible regardless of how the model receives context.
3. Default to the provider and model used for the selected reply. Allow changes before sending. Show the destination and how history will be shared, particularly when changing providers.
4. Start the provider only on **Send**. Later messages in either thread stay independent. Fork never edits an earlier prompt, truncates history, restores files, creates a worktree or undoes tool effects.

## Context on first send

Resolve the selected Shiori turn ID against the full stored conversation, including any inherited prefix. Cut **after** that reply before rendering, counting or exporting anything. Never use sidebar titles, summaries or transcript paths derived from later turns.

- **Native fork.** Prefer the same provider's independent session through the exact reply when supported for the chosen model. Preserve the context the provider retains, including tool results where available. Verify the new session ID differs from the source. Never resume or roll back the parent. Do not also inject a text copy.
- **Full conversation.** For a provider change, an unsupported operation or a missing boundary mapping, start a fresh session with all user prompts and assistant replies through the cutoff, in order and labeled by role. Keep the new instruction separate. Exclude raw events, tool output, thoughts, approvals and attachment payloads from this text export.
- **Input limit.** If the full text plus the new instruction and request overhead exceed the available input budget, write the complete scoped text to a private local file for this child. Include the most recent exchanges that fit and the file reference. Tell the user that the model may consult earlier messages on demand. If the destination cannot read the file or the export fails, keep the draft and explain the problem. Never silently drop earlier messages.

The cutoff controls what Shiori supplies. A provider can still inspect the shared working directory. A native fork inherits any compaction already performed by that provider.

## Provider evidence and enablement

These are interface checks on installed versions. No live model fork has been verified. A session-level fork is useful at the tip only if the provider can guarantee that the tip still matches the selected reply.

| Shiori provider | Evidence | Proposed path |
| --- | --- | --- |
| Codex 0.177.1 | `codex app-server generate-ts` defines `thread/fork` with `threadId` and inclusive `lastTurnId`. The turn must no longer be in progress. | First native candidate. Capture the provider turn ID from `turn/started` in the [app-server client](../internal/app/codex.go) and pair it with the provider thread ID. Verify the returned history ends at that turn. |
| Claude Code 2.1.326 | `--resume` with `--fork-session` creates a new ID. The CLI parser also recognizes `--resume-session-at` and requires `--resume`. | Test the combination in print mode with a final assistant message UUID. Verify inclusion of that message and exclusion of later messages before enabling. |
| Pi 1.5.2 | `pi --help` offers `--fork <path\|id>` for a session. No reply selector is advertised there. | Use text for historical replies until an exact entry can be selected in the headless flow. |
| Cursor / Grok Build 2.0.21 | Unified `grok --help` offers `--fork-session` on resume. Legacy `cursor-agent` 2026.10.22 advertises resume. Neither help output establishes an exact cutoff. | Use text unless an independent fork at the requested reply is verified for the active binary. |
| Antigravity 1.5.15 | `agy --conversation` resumes a conversation. Shiori uses the [ACP client](../internal/app/acp.go), where restoring a session does not establish a fork. | Use text until ACP exposes a verified independent fork through a reply. |

Check the installed adapter's capabilities before using these paths. The [CLI command builder](../internal/provider/provider.go) currently constructs ordinary runs and resumes. An unrecognized cutoff option must never turn into a fork of the latest state. Stop on an ambiguous launch failure to avoid sending the instruction twice.

## State and integration

- Record the provider, model, session ID and provider-specific boundary for each completed reply when available. The current [turn and thread types](../internal/domain/types.go) cannot establish this mapping from the thread's current session alone. Never infer a provider turn ID from a Shiori ID or a turn count.
- Use the [draft path](../internal/state/threads.go) with a fresh child ID, the same working directory and normal destination permissions. Keep the source thread ID and inclusive turn ID with the draft. Revalidate the selection under the store lock. Do not copy pending work, approvals or execution ownership.
- Persist the fork relationship in the child's [append-only history](../internal/state/history.go). Resolve the inherited prefix for display and subsequent forks without replaying parent actions. Keep the cutoff fixed when the parent advances. Update all history readers before enabling new records. Verify the relationship and divider after sync and restart.
- Reuse assistant text extraction from [handoff](../internal/app/handoff.go). Its current transcript writer includes events from every turn and has a size cap. A fork export must take only the selected prefix and preserve its entire conversation text. Keep the file local to the executing machine.

## Acceptance checks

1. Fork after B in A, B, C. Check that B appears once, C never appears in supplied context or the file, and the composer starts empty. Repeat at the first reply, beyond a UI page and in a fork of a fork.
2. Change provider or model before sending. Check the final destination, independent session IDs and normal permission defaults. Creating a draft makes no provider call. The parent can still resume with its original ID.
3. For each native adapter, put a distinct tool result before B and a sentinel after B. Verify the child retains the earlier result, excludes the sentinel and leaves the parent intact. Test missing IDs and unsupported versions with the text path.
4. Test a conversation longer than three exchanges both within budget and over budget. Compare the exported text with the full prefix, including multibyte text. Test inaccessible files and verify the UI still shows the full prefix.
5. Confirm that forking leaves working files untouched. Continue both threads, restart and sync, then verify the sidebar relationship, divider and independent suffixes.
