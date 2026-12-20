# UI Behavior Carried Forward in the Go Migration

> **Design record, not the current protocol.** This table mapped the legacy HTTP API onto socket methods before and during the Go port. The default permission mode in the code is `inherit` for every provider, including Antigravity. The CLI can hand off and can launch Antigravity. Read `internal/socketapi` and `internal/cli` for the implementation.

Phase 1 uses existing tests to capture the behavior of the legacy HTTP API. The table maps that behavior to the socket methods proposed before the Go implementation was available. HTTP-specific authentication and SSE are outside the migration scope. Go tests verify the outcome and resulting state for the same operations and add ownership, draft generation, and UI-only connection constraints from the [Go migration design](go-rewrite-design.md).

| Socket operation | Expected results, rejections, and state transitions | Test reference |
| --- | --- | --- |
| `threads.createDraft/saveDraft/get` | Create and edit an empty draft and set its initial title. Reject invalid input and attempts to change the provider or cwd when continuing a thread. Preserve the title. | [Draft creation and editing](../test/server.test.ts#L455), [invalid input and continuation](../test/server.test.ts#L492) |
| `threads.send` | Reject empty input and archived threads. Of two concurrent sends, exactly one succeeds and the provider launches once. | [Empty input](../test/server.test.ts#L810), [duplicate send](../test/server.test.ts#L642), [archive](../test/server.test.ts#L1065) |
| `threads.send/answerPermission/stop` | A permission request from the fake ACP server waits for an answer. Answer multiple requests by ID and cancel unanswered requests on stop. A handoff child thread also starts only through the send action. | [Permission request](../test/agy.test.ts#L41), [multiple requests](../test/agy.test.ts#L128), [stop](../test/agy.test.ts#L350) |
| `threads.handoff` | Available only to the UI. Hand off a thread that has already run to a child draft with another provider. **For codex and pi only, this method automatically runs a turn on the parent to prepare a handoff note.** The synchronous handler waits for the note to finish. Stopping with `threads.stop` returns `conflict`, and retrying the handoff recovers it. Use `cancel: true` to discard an in-progress handoff. The method returns the child as a draft. The GUI then automatically calls `threads.send`, the sole entry point for starting the child. | Go tests `TestHandoffSocketSyncCancelStopAndConcurrency`, `TestHandoffCodexToPiWithMemo` |
| `threads.setPermissionMode` | Default to `read_only` for agy and `inherit` for codex and pi. Reject invalid values and persist valid changes. | [Permission modes](../test/server.test.ts#L832) |
| `threads.archive/unarchive/delete` | Persist archives and restores, and reject deletion while a run is active. | [Archive](../test/server.test.ts#L1065), [deletion rejected](../test/server.test.ts#L619) |
| `projects.list/add/update/remove` | Validate project settings and additional directories and carry them into drafts. | [Projects](../test/server.test.ts#L949), [additional directories](../test/server.test.ts#L1124) |
| `models.list/quota.get` | Return model and quota lookup results. | [List API](../test/server.test.ts#L949) |

The [webhook tests](../test/webhook.test.ts) establish the completion payload, secret isolation, and run outcome when delivery fails. Verify the constraints introduced by Go, including sync, ownership, and explicit user sends for agy, in phase 2 and later of the [migration design](go-rewrite-design.md#implementation-order-and-acceptance-criteria).

The [Linux GTK app](../linux/README.md) uses `threads.handoff` to prepare a child draft and `threads.send` with the returned draft generation to start the child after the user chooses **Hand off and send**.
