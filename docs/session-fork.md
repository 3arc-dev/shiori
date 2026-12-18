# Forking a conversation at a turn

**Proposal.** Start with a local, editable draft. A user who wants to try another answer selects **Fork before this prompt**, edits the copied prompt and sends it as a new session. **Fork after this reply** includes that exchange and leaves space for a new instruction. Both actions leave the original thread available.

## Feasibility

| Operation | Cost and boundary |
| --- | --- |
| Branch from visible text | Small. Shiori already stores ordered turns and creates independent drafts. The child starts with fresh provider state and a bounded excerpt. |
| Resume an exact provider checkpoint | Provider-specific. A session ID identifies an existing conversation. Reusing it can expose later turns or append to the original. Require a verified independent session ID at an exact turn before offering this option. |
| Remove turns in place | A history migration. The [history reader](../internal/state/history.go) replays sequenced changes, including start, events and finish. It has no truncate operation. Editing earlier files would invalidate replicas and leave local run and provider state inconsistent. |
| Restore files or undo tools | Separate work. A conversation does not capture uncommitted file contents, commands already executed or remote effects. Even a Git commit cannot restore all of those. |

The [handoff flow](../internal/app/handoff.go) supplies useful text formatting, but its completion step writes a transcript of the full parent and collects current repository status. Its [state checks](../internal/state/handoff.go) also reject a same-provider handoff. Reusing that flow unchanged would bypass the selected cutoff.

## First implementation slice

1. Add a pure Go preview builder next to the handoff renderer. Accept the source thread, a full turn ID and a boundary (before or after). Initially require an idle, locally owned source and a completed selected turn. Reject missing or ambiguous IDs. Resolve the boundary against the full stored thread, independent of UI pagination.
2. Slice **before** formatting. For turns A, B, C, choosing before B includes A and pre-fills the editable instruction with B's prompt. Choosing after B includes A and B. Neither includes C. Keep up to the last three completed exchanges in the slice. Reuse the handoff text-event extractor and size caps, and show an omission count. Use plain prompt text only. The existing handoff prompt helper also includes text attachments, so it needs a narrower input.
3. Present the exact excerpt as quoted history, with a separate instruction field. Exclude tool output, thoughts, approval records, attachments, source titles, summaries and transcript paths. Show the current working directory and explain that files still reflect their current state. A cutoff limits the supplied conversation context. A provider with file access can still read later changes.
4. On confirmation, recheck the source and boundary under the store lock. Reject a changed preview. Use the [new draft path](../internal/state/threads.go) with a fresh ID and the destination's normal permission defaults. Do not copy the provider session ID, approvals, pending prompts, execution owner or queue. Creating the draft makes no provider call. Only the ordinary Send action starts a run.

Keep the initial draft independent. A durable parent link would need a source turn ID and boundary, plus compatible readers across machines. Defer that schema change until the preview behavior is proven.

## Acceptance checks

- Put distinct sentinel strings in B's answer, C, tool events and attachments. Check both boundaries, the first turn, and a long excerpt truncated across multibyte text. Assert excluded strings never reach the serialized draft.
- Reject a running, deleted, remote or changed source without writing a draft. Cancelling preview must leave no new thread, transcript or provider invocation.
- With a fake provider, send a same-provider fork. Check that the first request starts a fresh session, that the parent still resumes with its original ID, and that neither the parent history nor the working files changed during draft creation.
