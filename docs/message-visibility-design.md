# Conversation message readability

## 1. Goals and design principles

This design compares the Shiori macOS conversation view with Codex Remote and the Codex desktop app, and with the Antigravity app and its `agy` provider. It sets out a staged plan for making conversations easier to read. The baseline below reflects the implementation when the plan was written.

### Design principles

- **Make long conversations easier to scan.** Prioritize improvements that apply across the major agent harnesses and help readers find relevant parts of long answers, code, changed files, and reasons a run is blocked.
- **Preserve history compatibility and size limits.** Follow the event types and required fields accepted by `validEvent` and the synchronization rules for immutable append-only batches and relative structured paths. Keep detail responses within the 64 MiB socket limit. The first release derives views from existing data and leaves the history schema unchanged. [History validation](../internal/state/history.go) · [State and sync](go-rewrite-design.md#3-state-and-sync) · [Socket protocol](../internal/socketapi/protocol.go)
- **Keep dependencies and complexity low.** Retain AppKit (`NSTextView`) and SwiftUI for rendering. Keep SwiftPM free of external dependencies and put pure functions in `ShioriCore` so they can be tested independently.
- **Preserve existing interactions.** Keep text selection across paragraphs and list items, Quick Look and web previews on link hover, and the font size preference. Retain support for indented code blocks and for rejoining fences split at the 15-second flush boundary. Keep pending approvals and `crit` reviews visible. [Link rendering](../macos/Sources/ShioriApp/MarkdownLinkText.swift) · [App settings](../macos/Sources/ShioriApp/ShioriApp.swift)

### Out of scope

- A full switch to `WKWebView`. Revisit it only if selection or search across tables, code, and prose becomes essential and a native prototype cannot meet the requirement.
- Accepting or rejecting individual diff lines from the conversation. Shiori manages threads and approvals.
- General syntax highlighting in the first phase. The initial scope covers a distinct code background and line styling for `diff` and `patch`. Revisit language coverage based on common languages and code volume.
- Rendering Mermaid diagrams or inline Markdown images, or rolling out the changes to the Linux GTK and legacy web UIs at the same time. [Legacy web UI](../src/ui.ts)

---

## 2. Baseline comparison with Codex and Antigravity

The comparison covers the conversation and change review views in Codex Remote and the Codex macOS app, and the chat and Review Pane in Antigravity.

| Area | Codex / Antigravity | Shiori baseline | Source |
| --- | --- | --- | --- |
| Heading, quote, and list hierarchy | Space before headings, a rule alongside quotes, and tight list spacing | No extra space before headings. Quotes use color and indentation. List items have the same 12 pt spacing as paragraphs. | [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift) |
| Inline code | A rounded background separates code from prose. | Inline code changes to a monospaced font and keeps the prose background. | [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift) |
| Code blocks | A distinct background, with red and green diff styling | Uniform monospaced text on the conversation background (`textBackgroundColor`) | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift) |
| GFM tables and thematic breaks (`---`) | Bordered tables and horizontal rules | The `default: return nil` branch in `markdownParagraphs` falls back to `.inlineOnlyPreservingWhitespace`, losing block formatting such as headings and lists elsewhere in the same fragment. | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift) · [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift) |
| Changed files and tool details | A list of changed files for completed turns, with access to details, command and file summaries, and patch diffs | Every tool uses `name [status]` and raw JSON, with no output height limit. A partial ACP `tool_call_update` can lose `title` and `rawInput` at completion. | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift) · [acp.go](../internal/app/acp.go) |
| Blocked runs and agent thoughts | States that require user action are prominent. Thoughts appear in a separate collapsible section with Markdown rendering. | Pending approvals and `crit` reviews have dedicated controls. Thoughts appear as plain monospaced text inside Activity. | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift) |
| Answer actions and search | A copy button at the end of the answer, usage or change summaries, and in-conversation search | The copy button is at the start of the answer. `⌘F` opens sidebar search only. | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift) · [ShioriApp.swift](../macos/Sources/ShioriApp/ShioriApp.swift) |
| Live updates and selection | Expanded sections and text selection survive updates. | Detail polling runs about once per second and recreates the whole `TurnCardView` whenever `.id(turnRenderIdentity)` changes. Calling `setAttributedString` on the same `NSTextView` also collapses selection to a caret at the end. | [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift) · [AppStore.swift](../macos/Sources/ShioriApp/AppStore.swift) · [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift) |

---

## 3. Implementation phases

Start with improvements that fit the existing renderer and history data. Verify the removal of `.id(turnRenderIdentity)` independently.

- **Phase 1. Formatting and summaries using existing data**
  1. Keep a single `LinkTextView` for each non-code fragment. Improve heading spacing, list spacing, quote rules, inline code backgrounds, and separator paragraphs for thematic breaks. Fragments containing tables retain the existing whole-fragment fallback.
  2. Give `CodeBlockCard` a distinct background and style individual lines in `diff` and `patch` blocks.
  3. Add a copy button at the end of the answer. Keep the existing default of copying all answer text as raw Markdown. Show a turn summary with the available changed files or edit targets as plain text, failed tools, and usage. Apply the font size preference consistently.
  4. Derive tool summaries from existing data, with icons, command lines or target files, bounded output height, and patch diffs. First fix partial ACP `tool_call_update` merging, including immutable event construction, normalization of structured paths, and measurement of history batch sizes.
- **Phase 2. Stable live updates, thoughts, and progress**
  1. Remove `.id(turnRenderIdentity)`, preserve `LinkTextView` selection, and reevaluate hover after updates. Verify this independently through the real `ScrollView`, `LazyVStack`, and `AppStore` update path.
  2. Give thoughts their own collapsible Markdown view. Make reasons a run is blocked the priority of the running banner and show the latest checklist from existing raw agy `plan` notifications.
- **Phase 3. Follow-up features that require a design**
  1. Render standalone GFM tables, thematic breaks, and alerts once shared reference links and selection boundaries are defined.
  2. Group consecutive read and search operations in order of first appearance. Show interim and final response segments separately when the provider distinguishes them explicitly.
  3. Search within a conversation using `⌘F` and use `⇧⌘F` for thread search while a conversation is open.
  4. Automatically link file paths in backticks after checking the workspace boundary and resolving symlinks.

---

## 4. Phase 1 design

### 4.1 Typography and thematic breaks in one LinkTextView

For text outside fenced code blocks, continue to parse each non-code fragment as a whole and pass it to a single `LinkTextView` (`NSTextView`). Preserve drag selection across paragraphs and reference link resolution (`[label][ref]` with `[ref]: url`).

- **Headings (H1 to H6)**
  - Use three size tiers. Set H1 to bold `title2`, H2 to semibold `title3`, and H3 and lower to semibold `headline`.
  - Add `paragraphSpacingBefore` to headings after the first paragraph. Use 18 pt for H1 and H2 and 14 pt for H3 and lower, scaled to the configured font size. Set `paragraphSpacing` to 6 pt after each heading to keep it visually connected to the text that follows.
- **Lists**
  - Set `paragraphSpacing` to 4 pt between consecutive items and 12 pt after the last item. Scale the 4 pt spacing to the configured font size.
  - Render task list markers (`- [ ]` and `- [x]`) as `☐` and `☑`.
- **Blockquotes**
  - In `LinkTextView.drawBackground(in:)`, draw a 3 pt vertical accent rule at the left edge of each quoted paragraph and set the left indent to 14 pt.
- **Inline code**
  - Use a monospaced font at 0.92 times the prose size. Set a custom attribute such as `.shioriInlineCode` and draw a subtle rounded background beneath the selection in `drawBackground(in:)`. Use the equivalent of 6% black in light mode and 10% white in dark mode.
- **Thematic breaks and tables in Phase 1**
  - At baseline, `markdownParagraphs` returns `nil` for fragments with a `table` or `thematicBreak`. The `.inlineOnlyPreservingWhitespace` fallback loses headings, lists, and other block formatting in that fragment. [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift)
  - Foundation measurements showed that even with source position attributes enabled, table delimiter rows and rows of empty cells are absent from the `PresentationIntent` runs. The thematic break appears as `⸻` with no source position.
  - Render a `thematicBreak` as a separator paragraph within the same `LinkTextView`, keeping the link attributes already parsed for recognized paragraphs. Fragments containing a table continue to use the whole-fragment `.inlineOnlyPreservingWhitespace` fallback. Recovery of the original table text and native table rendering are covered by [Section 6.1](#61-standalone-markdown-blocks).

### 4.2 Code block backgrounds and diff styling

- Give the body of `CodeBlockCard` a subtle background distinct from the conversation surface (`.textBackgroundColor`) in both light and dark mode, for example `Color.primary.opacity(0.035)`.
- In `diff` and `patch` blocks, use a pale green background with green text for addition lines beginning with `+` and a pale red background with red text for removal lines beginning with `-`. Treat `+++` and `---` file headers separately from changed lines. Use the accent color for `@@ ... @@` hunk headers.
- Limit Phase 1 to diff and patch styling to keep the implementation dependency-free and easy to maintain.

### 4.3 Copying answers and summarizing turns

- **Copy at the end of the answer.** Keep the copy control within reach for long answers. By default it copies all answer text from the turn as raw Markdown, including interim responses.
- **Changed files, edit targets, and failures.** Show a compact summary across the turn so readers can scan the available files and failed tools without expanding each tool call.
  - For Codex, extract structured `path` values from completed `file_change` events (`status == "completed"`). Support both the App Server `input` array and the legacy JSONL `input.changes` array.
  - For ACP (agy), list a completed tool call as an **edit target** only when its input includes a path, including the uppercase `input.Path` key, and evidence of an edit such as `Target`, `Replacement`, or `Content`. Read tools can also contain `Path`. The existing `toolFileURLs` is unsuitable because it omits uppercase `Path` and opens absolute paths directly.
  - Exclude failed and running tools from successful change or edit-target counts and show a separate badge for failures. When older history lacks tool input, show the files that can be determined.
  - Deduplicate by path before generating display names. Show every entry as plain text in Phase 1 to avoid opening a file outside the workspace or a different file with the same path on a synchronized machine. Any future file-opening action needs the checks in [Section 6.4](#64-automatic-links-for-file-paths-in-backticks), including an empty `cwd`, absolute paths from the source machine, `..`, symlinks escaping the workspace, and differing checkouts on the receiving machine.
- **Accurate metadata.** `Turn` has no definitive finish timestamp, so show elapsed time only when measured. Some providers use `usage` to report context usage. Keep the meaning of the existing `UsageSummary.displayText` label (“Usage …”) across providers.
- **Consistent font sizes.** Replace direct `.font(...)` calls in places such as `turnDateDividerLabel`, `handoffLinkRows`, and `ToolFileView` with `.shioriFont(...)`.

### 4.4 Merging ACP updates and summarizing tool calls

#### Partial tool_call_update merging in the Go core

- At baseline, `tool_call` and `tool_call_update` notifications replace the entire `domain.Event`. A status-only completion notification can therefore discard `title` and `rawInput`. [acp.go](../internal/app/acp.go)
- `eventBuffer.clear()` drops `pending` while retaining event IDs and `startedAt`. `uiRun.publish` copies the event slice but shares each `Value` map. If published events share the merge map, later notifications can mutate snapshots the UI is reading and corrupt in-memory history. [run.go](../internal/app/run.go) · [ui.go](../internal/app/ui.go)
- Apply these merge rules.
  1. **Per-turn state and immutable snapshots.** Keep internal state in `acpTurn`, keyed by `toolCallId`. For every notification, construct a new `domain.Event` with deep-copied or immutable input and output values, then pass it to `t.add("agy:"+id, ...)`. Leave published events and nested values untouched.
  2. **Field-level merging**
     - `title` retains its previous value when the key is absent, `null`, or empty, and defaults to `"tool"` when no previous value exists. A nonempty string replaces it.
     - `status` retains its previous value when the key is absent, `null`, or empty. The initial defaults are `"pending"` for `tool_call` and `"running"` for `tool_call_update`.
     - `rawInput` retains its previous value when the key is absent or `null`. An object updates the previous value field by field. A non-object value replaces it.
     - Store `rawOutput` and `content` separately. An absent key preserves either value. An explicit `null` clears `rawOutput`. An explicit `null` or an empty array (`[]`) clears `content`. Publish non-nil `rawOutput` as `output` when available, otherwise extract text from the retained `content`.
  3. **Normalize structured paths.** Merging retains keys such as `rawInput.Path` through the completion notification. When saving, make known ACP structured path fields such as `Path`, `path`, and `file_path` relative to the workspace root. For paths outside the workspace, drop the structured path and retain only a display name.
  4. **Measure storage and response sizes.** Merging preserves schema compatibility. Large outputs can persist in multiple batches across flushes, so measure batch bytes and detail response sizes in the Phase 1 tests.

#### Tool summaries derived in ShioriCore

Add the pure function `summarizeToolEvent(_ event: AgentEventItem, cwd: String) -> ToolPresentation` to `ShioriCore`. Derive the view from the existing `name`, `status`, `input`, and `output` fields. Phase 1 cannot rely on ACP `kind` because the current event format does not transmit it to Swift.

- **Collapsed row.** Show an icon for command, edit, read, search, MCP, or other tools. Include a one-line summary with the command or target filename and a spinner, checkmark, or error icon for status.
- **Expanded row**
  - **Commands.** Show the command line and a copy button for output. Allow horizontal and vertical scrolling and cap the output height, for example at 320 pt.
  - **Edits with a patch.** For cases such as a Codex `file_change`, check the change kind and the format of the patch, including hunk headers. Display red and green lines and any available `+N / -M` counts for unified diffs, with a scrollable area capped at 360 pt. File additions and deletions may include the full file contents, which should be presented accordingly.
  - **Edit requests without a patch.** Show the before and after text or the content to be created in a summary labeled “Edit request”, including agy requests with `Target`, `Replacement`, or `Content`. Reserve final line counts and applied results for confirmed changes.
  - **Raw JSON.** Put the raw payload in a separate collapsed section at the bottom.

---

## 5. Phase 2 design

### 5.1 Verify the removal of the turn render identity independently

#### Baseline behavior

- While a turn runs, the macOS app polls thread details about once per second. `.id(turnRenderIdentity(turn))` recreates the entire `TurnCardView` whenever the render ID changes. [AppStore.swift](../macos/Sources/ShioriApp/AppStore.swift)
- `updateNSView` already calls `invalidateIntrinsicContentSize()`. The event row `ForEach` already uses `\.offset` as its key, and `AgentEventItem.==` excludes the UUID. [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift) · [Models.swift](../macos/Sources/ShioriShared/Models.swift)
- In AppKit testing, replacing attributed text with an appended version through `setAttributedString` on the same `NSTextView` collapsed the selection to a caret at the end. `updateNSView` also cancels hover on every update, so it must reevaluate hover if the pointer remains over a link.

#### Changes

- Remove `.id(turnRenderIdentity)` in a standalone change so it can be verified independently of other visual updates.
- Update `LinkTextRepresentable.updateNSView`.
  1. Capture the `selectedRange` and selected text before replacement. Call `setSelectedRange` if the same text is present at the same location in the new `NSAttributedString`.
  2. Reevaluate link hover using the current cursor location in the window after the update.
- Raise expansion state to the parent only if it needs to survive scrolling a view offscreen and back. If a specific view fails to redraw, limit forced recreation to that view.

### 5.2 Prioritize blocked runs and show thoughts and plans

- **Put required user actions first.** Keep states such as a pending approval (`PermissionRequestsView`) or a pending `crit` review (`RunningStatusBanner`) prominent. The running banner already shows the active command and elapsed time. During a thinking phase with no active tool, supplement it with the latest thought heading or its final line.
- **Give thoughts their own section.** Move thoughts out of Activity into a separate collapsible section. Render the contents using `MarkdownTextView` with secondary text color so headings and lists remain readable without dominating the conversation.
- **Show a checklist from existing agy plan notifications.** agy ACP notifications with `sessionUpdate: "plan"` already enter history as `raw` events through the default branch. Extract the latest plan from either a top-level `sessionUpdate` in `line` or the persisted JSON-RPC `params.update` shape. Render its checklist and exclude the plan event from `otherRaw`. This uses the existing history schema. [acp.go](../internal/app/acp.go)

---

## 6. Phase 3 design

### 6.1 Standalone Markdown blocks

Phase 1 uses one `LinkTextView`, renders thematic breaks as separator paragraphs, and falls back on whole fragments containing tables. Define the following behavior before recovering the original text of individual tables or adding native `Grid` tables, `Divider` rules, or alert cards.

1. **Share reference link definitions.** Extract `[id]: url` definitions from the whole document before parsing individual fragments, or project each block from the AST after parsing the full document. Keep link attributes for references such as `[Result][ref]` across thematic breaks or tables. If using original table text, first determine how to recover the source range including delimiter rows and rows of empty cells, and whether reference links inside cells are clickable.
2. **Parse boundary syntax correctly.** Cover Setext headings, indented fences within lists, and escaped pipes (`\|`).
3. **Define selection boundaries.** Limit where selection ends to natural boundaries such as code blocks, tables, and alerts. Keep the existing tests for indented fences, selection across paragraphs, and file and web links passing.

### 6.2 Activity order and response segments

- `eventBuffer` and history replay replace events with the same ID at the position where each event first appeared. As a result, `turn.Events` preserves first appearance order and cannot establish the exact order of tool completion and interim text. [run.go](../internal/app/run.go) · [history.go](../internal/state/history.go)
- Define the activity view for existing history as activity in order of first appearance. Combine only consecutive, completed read and search calls into a compact row.
- Continue joining text by the existing `steer` segments. If later work adds inline interim responses or an action to copy only the final answer, keep any open code fence intact across tool or thought boundaries. Identify the final answer only when the provider supplies an explicit attribute such as Codex `phase`. Legacy history and a final ACP text fragment alone cannot establish that distinction.

### 6.3 Conversation search and shortcuts

- When conversation search is available, assign `⌘F` to conversation search and `⇧⌘F` to sidebar thread search while a conversation is open. Without an open conversation, `⌘F` also opens thread search. [ShioriApp.swift](../macos/Sources/ShioriApp/ShioriApp.swift)
- Initially search user prompts and response text. Scroll directly to each match and highlight it.

### 6.4 Automatic links for file paths in backticks

- `markdownLinkTarget` resolves absolute paths, and Quick Look follows symlinks. A receiving machine may have no local project mapped to the original `cwd`. [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift)
- Enable automatic linking only when a mapped local workspace root exists. Resolve `..` and symlinks, then link only files whose resolved paths are within that root.

### 6.5 When to revisit the Go history schema

Phases 1 and 2 derive views from existing data. Before persisting new fields such as Codex `plan` snapshots or structured `diff` and `toolKind` data, meet all of these conditions.

1. **Replay with an older core.** Verify that the old `validEvent` accepts the new batches and subsequent sequence records without stopping replay. Use known event types and keep the type for a given event ID stable.
2. **Measure synchronization cost and response size.** Each immutable batch sealed on the 15-second interval can retain another version in `history/`. Measure the added serialized JSON bytes and resulting detail response sizes against the 64 MiB cap, and avoid duplicate storage.
3. **Keep structured paths workspace-relative.** Apply this rule to all new structured paths, including `diff.path`, `locations`, and patch headers. For a path outside the workspace, retain only an unlinked display name.

---

## 7. Design decisions

| Topic | Decision |
| --- | --- |
| Rendering | Retain AppKit and SwiftUI. Revisit `WKWebView` only if selecting or searching across tables, code, and prose becomes essential and a native prototype cannot meet that requirement. |
| Syntax highlighting | Start with a distinct code background and line styling for `diff` and `patch`. Defer general highlighting and external packages. |
| Copying from the end of an answer | Keep the default of copying all answer text in the turn as raw Markdown. Add an action for the final answer only if the provider explicitly identifies it. |
| Removing `.id(turnRenderIdentity)` | Verify the removal as an independent change. Raise expansion state to the parent only if it must survive scrolling offscreen and back. |
| Diff and plan data | Derive diffs from existing patches when rendering and extract agy plans from existing raw notifications. Revisit persisting new data only after meeting the conditions in [Section 6.5](#65-when-to-revisit-the-go-history-schema). |
| Search shortcuts | When conversation search ships, use `⌘F` for it and `⇧⌘F` for thread search while viewing a conversation. With no conversation open, `⌘F` also searches threads. |

---

## 8. Verification

### Phase 1 verification

- **Go tests (`go test ./...`)**
  - In `internal/app`, exercise the sequence from `tool_call` to a status-only update, a flush, an update with only `rawOutput` or `content`, and completion. Verify the same event ID, first appearance order, `startedAt`, input, output, and final status in live details and replayed history.
  - Verify that later notifications cannot mutate published `domain.Event` maps or nested input and output, and that cases such as `content: []` and `null` follow the merge rules.
  - Verify that a command may arrive after an empty first input and that `commandLoopGuard` counts an update with the same event ID only once. [loop_guard.go](../internal/app/loop_guard.go)
  - Verify that structured paths inside the workspace become relative and those outside retain only a display name. Measure the storage footprint of batches across flushes.
- **Swift tests (`swift test --package-path macos`)**
  - For `markdownAttributedText` and `markdownParagraphs`, cover heading spacing, list spacing, task lists, inline code attributes, and thematic break paragraphs. Verify that reference link `.link` attributes and selection across paragraphs survive on either side of a break in the same non-code fragment. Check that table fragments still fall back and that existing Setext heading, indented fence, file link, and web link cases still pass.
  - For `CodeBlockCard`, check `diff` and `patch` line classification, including actual changed lines that start with `+++` or `---` inside hunks.
  - For `summarizeToolEvent`, cover tool classification, both App Server and legacy JSONL Codex `file_change` events, and detection of unified diffs versus full file content on addition or removal. Verify that ACP `Path` by itself is treated as a read and that edit evidence such as `Target`, `Replacement`, or `Content` yields an edit request summary. Check that the turn summary excludes failed and running tools from its file list, deduplicates by path, displays every entry as plain text, and summarizes failures separately.
- **Visual verification**
  - Build with `mise exec -- ruby macos/build_app.rb`. Check quote rules, code backgrounds, spacing, and the file list in light and dark mode at 11 pt, 13 pt, and 18 pt.

### Phase 2 verification

Use the actual conversation scroll hierarchy and update path (`ScrollView`, `LazyVStack`, and `AppStore`) to verify all of these behaviors after removing `.id(turnRenderIdentity)`.

1. **Updates within one turn.** Text and height in `LinkTextView` update correctly from an empty response through the first render, appended text that wraps, and completion.
2. **Selection and hover.** Appending text preserves the selection when the selected text is unchanged. Link hover is reevaluated at the pointer's position after the update.
3. **Scrolling.** The view follows appended text when already at the bottom and preserves scroll position while the user reads earlier content.
4. **Layout and redisplay.** Returning to views that scrolled offscreen, resizing the window, and changing the font size preserve correct heights and complete rendering.
5. **Expanded sections.** Open tool and thought sections stay open through appends and polling updates.
