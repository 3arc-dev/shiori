# Subsession Implementation and Verification

This document describes how to verify parent-child links, macOS display and navigation, and stopping a subsession worker. [Subsession design](subsession-design.md)

## Implementation

- The thread list, details, and CLI JSON expose `subagentFrom` and `subagentTo`. These fields project the child ID, originating turn and request IDs, launch status, and failure reason from `local/subagents/`. The list scans links together and reports corrupt records in diagnostics. History and local thread storage retain their existing formats.
- macOS shows subsessions below their parent, collapsed by default. It shows the child count and pending approvals or active runs on the parent, and the provider and status on each child. Search shows matching children with their parents. The row limit applies to top-level threads. A child appears at the top level when its parent is absent from the list.
- The originating turn in the parent conversation offers **Open** for the child. Opening the child from there or from the approval popover expands its parent and project. Launch failures appear with their reason in the parent conversation and are distinct from drafts.
- Child workers that run in a separate process have a dedicated stop socket. The UI sends the current execution and turn IDs, and the worker verifies both. The agy ACP instance ID is separate from the turn's execution ID. Socket owner, mode, and peer UID checks reuse the approval path.
- If the approval socket deadline races with the context deadline, retain both the error that the outcome is unknown and `context.DeadlineExceeded`.
- When Codex requests approval for `spawn_subsession` or `wait_subsessions`, match the current session and turn and show the per-call request in the existing approval UI. CLI users can respond with `shiori answer`. In the parent conversation, match the launch tool's `request_id` to the child link's `requestId` so the tool and the child share a row.
- Pi's read-only tool list includes Shiori history lookup, subsession launch, and waiting.

## Core Acceptance Checks

| Condition | Verification |
| --- | --- |
| A child finishes if the MCP process exits after the first turn is saved but before the response, even if the parent also stops | `TestSubagentSurvivesMCPExitAndOtherParentReadsFirstResult` uses a real worker and fake Pi, and kills MCP at a synchronization point after persistence. |
| Another parent can retrieve the first result, including after a follow-up to the child | The same test retrieves the result from a different parent's MCP process. |
| Losing the launch response leaves the worker running | Existing tests for a closed response pipe and a response timeout. |
| Concurrent reservations honor the four-child limit and concurrent replays of the same request reserve one child | `TestSubagentConcurrentReservationsAreBoundAndIdempotent` and `TestSubagentConcurrentReplayReservesOneChild`. |
| Losing the reserving MCP process frees a slot | Fill all four slots and stop one reserving process. Verify that a fifth request succeeds, and that the failed reservation records `failed` and a reason and replays the same result. |
| Recovery handles a parent exiting before launch, a run record without history, and saved history with an outdated link | `TestSubagentStartAndRecoveryMatchReservedTurn` recovers as `started` only when the first turn in history matches the reserved ID. |
| UI and CLI cannot start a reserved child, grandchildren are rejected, and corrupt records trigger diagnostics and reservation rejection | State package subsession tests. |
| Approval responses and output writes proceed while waiting, and the deadline returns the current running state | `TestWaitSubagentsFirstTurnAndPermission` checks immediate lookup, a one-second deadline, and the transition to waiting for approval. |
| Stop matches the execution and turn IDs and an old socket cannot stop a subsequent turn | `TestUIStopsOnlyMatchingWorkerRun` covers Pi and the agy ACP path. |
| Syncing just history to another machine makes the child available as an independent thread | `TestSubagentLinksAreReadOnlyProjectionsAndMachineLocal`. |

## Manual macOS Checks

Use a test build and a dedicated state directory with fake Pi and fake agy.

- Select the parent row independently of expanding its children. Check the child count and pending approval indicator while collapsed.
- Search for a child and verify that the parent and matching child appear together.
- Open a child from the parent's **Open** action and from the approval popover. Verify that the parent expands.
- Respond to two approval requests from a child in a separate process via the popover and let it finish.
- Stop a child waiting for approval. Verify that the approval UI closes and the child shows as stopped.
- Send a follow-up to the stopped child and let it resume and complete as a normal turn.
- Read the child's logs and its response to the follow-up.
- Verify that children start collapsed and that launch failures show their reason in the parent conversation. Verify that the matching launch tool and child share a row and that the row opens the child.

Swift model and rendering tests cover missing parents, row limits at the parent level, and live child status updates while the parent conversation is open.

## Provider Verification

Automated reservation tests cover all 25 ordered pairs across five providers in both read-only and normal modes. They check working directory and project inheritance, same-provider inheritance of model, reasoning effort, and Fast, explicit overrides, and cross-provider defaults and permission mapping. Runner tests cover Claude's permitted tools, Pi's extension, and Grok Build's plugin configuration. Note that on `grok` 2.x's daemon route (Cursor account login), `--plugin-dir` loads only hooks and does not load plugin `.mcp.json` servers, so per-run Shiori MCP delegation from Grok Build is unavailable on that route until `grok` supports plugin MCP servers there.

For live verification, launch a child in a test project, handle any required approvals, and retrieve its first result with the wait tool. Repeat with a read-only parent to verify that child permissions are inherited or mapped and that the child cannot delegate again.

## Verification Commands

```sh
mise exec -- go test ./... -count=1 -timeout=180s
mise exec -- go test -race ./internal/app ./internal/state ./internal/cli ./internal/provider ./internal/runner ./cmd/shiori -run 'Codex|Subagent|DraftMCP|Worker|PermissionSocket|UIAnswers' -count=1 -timeout=90s
mise exec -- go vet ./...
swift test --disable-sandbox --package-path macos
mise exec -- ruby macos/build_app.rb
```
