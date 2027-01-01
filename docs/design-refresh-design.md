# Session list and conversation design refresh

> **Design note · Proposed · macOS first.** Based on the [December 20 design audit](https://github.com/3arc-dev/shiori/blob/6e71a3f88ab2d98e516eeb27107c0f4943ee13e4/docs/design-audit-2026-12-20.md), checked against [main at e14713e](https://github.com/3arc-dev/shiori/tree/e14713e6cc5cbbcc275acced8d3dfab7d0e18aac). The [desktop guide](desktop.md) describes the shipping behavior.

**Start by keeping every running session on one line.** Someone reading an answer while three other sessions run should be able to locate a pending decision, see where the next arrow key will go and keep typing without losing their place. The tree shows which sessions need attention. The selected conversation shows what the agent is doing. The composer shows what the next submission will do.

## Design principles

| Reference | Adopt | Leave out |
| --- | --- | --- |
| Linear | Use a near-black canvas in the dark reference view, small steps in gray for surfaces and aligned secondary text. Reserve color for meaning. | A flat issue list, a colored label for every property or a fixed dark appearance across themes. |
| Zed | Keep editor density, keyboard navigation, crisp focus boundaries and the user's Base16 palette. Preserve space for code and prose. | A new Vim mode, mandatory monospace prose or another theme format. |
| Warp | Make execution, decisions and outcomes recognizable by shape and text. Keep a command and its output together. | A terminal grid, a card around every reply or a live console in every row. |

Preserve the [project tree](images/macos-subsessions.jpg), pins, collapsible families, subsessions, forks and handoffs. Keep several projects visible at once. A new status never introduces a separate sort order, a forced switch to the busy session or a new dashboard.

## Session list

### One baseline per session

Keep the existing [sidebar](../macos/Sources/ShioriApp/ContentView.swift) widths of 250, 290 and 420 pt (minimum, preferred and maximum). The following sketch shows aligned slots at a generous width. Brackets stand for symbols. The selected row has a fill even while the composer has focus.

```text
▾ tiny-tasks
  ▾   [run]     Define task model   2    #:e1
        • [run]     Trace task creation  #:55
          [hand]    Review edge cases    #:71   Awaiting Approval
      [slashed] Import fixtures          #:4b   Stopped without approval
    • [done]    Plan shortcuts           #:52   4m
▸ api-server                             [run] 1    [hand] 1
```

- Keep disclosure, indentation and pin controls in their existing hierarchy. Within each depth, reserve the 7 pt unread dot and a small symbol slot even when empty. Size the row once per font setting from the tallest single-line title, symbol or label plus common insets. Center the contents on that line. Polling, hover and transitions between states must leave neighboring baselines and hit areas in place for a fixed font, depth and order. Existing updatedAt sorting can still move rows.
- Give the title the flexible width. Align the monospaced `#:ID` and a trailing field for relative update time or an attention label. For a run, leave the time field empty. Keep PR1’s subtle spinner, switching to static `arrow.triangle.2.circlepath` with Reduce Motion. Remove the second line, running-only bold weight, tint and border. Only selection fills the row. Use semibold for selection or unread. Show the command and elapsed time in the selected session's existing activity area.
- Under pressure, drop provider and lineage text first, then relative time and redundant status text, then the ID as a unit. Preserve the tree, unread dot, status symbol and an identifiable title, truncating it last. Never shrink the font or wrap the row. Expose the full title, ID, relationship and localized state to accessibility and in the opened session. Keep ID copying in the context menu.

### What each mark means

Use the existing [session and turn fields](../macos/Sources/ShioriShared/Models.swift). Resolve the first matching condition in this order. Use the same primary mark for parents, subsessions and detail.

| Priority and condition | Mark and label | Next action |
| --- | --- | --- |
| 1. Unknown approval outcome | Warning triangle, Review approval outcome | Verify the individual outcome before offering normal recovery. |
| 2. Manual recovery required | Restart arrow, Manual recovery required | Use the recovery controls, even when the underlying status is stopped. |
| 3. `waitingPermission` | `hand.raised.fill`, Awaiting Approval | Inspect outstanding requests. |
| 4. `running` | PR1 spinner or static fallback, Running in header | Inspect activity. |
| 5. `needsPermission` | `hand.raised.slash.fill`, Stopped without approval | Explain the termination. Where writable, send another instruction and answer a new request. |
| 6. `error` | `exclamationmark.circle.fill`, specific error when known | Inspect the cause. |
| 7. `stopped` | `stop.circle`, Stopped | Inspect the stopped turn. |
| 8. `draft` | Pencil, Draft | Edit the draft. |
| 9. `idle` with explicit last turn `completed` | `checkmark`, Completed and relative time | Read the result. Use lastTurnStatus in summaries and the latest turn in detail. |
| 10. Other `idle` | Time only in the tree, Idle in detail | Enter an instruction. |

Unread, archive and read-only access are independent. Reading clears only the dot. An unread finished turn can coexist with an error, a missing permission or the next run. Keep the archive section, search mark and retention details. Suppress live actions and badges in archives but retain failure and recovery reasons. Explain the lock on read-only sessions.

Count sessions hidden by disclosure within the filtered tree. A closed project covers the entire matching tree. A closed parent covers only its hidden descendants, never itself. Fully expanded trees have no aggregate badges. Keep total child count separate. Show independent running, waiting, stopped-without-approval and unread indicators. Drop running first under pressure. Count read-only sessions too. Preserve compact exceptions, unread navigation, permission notifications for both permission states, distinct mobile notification types, iPhone attention filtering and archive eligibility.

Follow core snapshots. One answer can leave more pending. Denial can pass through running before termination. A new turn never revives old requests. Model evaluation creates no new state. Model and allowlist approvals alone produce no hand, count, popup or waiting notification. Show only outstanding manual requests after fallback or alongside automatic history. Remove answered requests on refresh without a minimum display time.

Keep symbol shapes intact under truncation. Include localized state and next steps in VoiceOver and tooltips, with text in headers and explanation banners. Share completion, precedence, symbol names, translations and unanswered request detection in ShioriShared. Keep colors, motion, layout, disclosure and Inbox sections platform-specific.

## Conversation and composer

Keep the title, copyable ID, state and session actions in the header. Keep right-aligned prompts, left-aligned answers, selectable text and code copy controls. Leave a reader's scroll position alone when a tool updates. A prompt awaiting submission keeps its clock and **Sending** label until acknowledged. It must remain distinguishable from a queued message and a running tool.

### Activity belongs to the turn

Use the existing `RunningStatusBanner` at the conversation tail as the one place for live elapsed time. Show a short command or a progress summary, monospaced digits and a disclosure control. If waiting for review, show the eye and instructions even when collapsed. With Reduce Motion, use the static run symbol and skip animated transitions.

Expand the status area **in place** by keyboard or pointer to show progress and tool history in event order. Give each tool one compact summary with its outcome and command or target. Keep a failure visible when collapsed. Expansion reveals labeled, selectable **Command** and **Output** blocks, bounded scrolling, Copy Output and existing diff or file details. Keep raw data behind its own disclosure. Preserve open blocks and text selection through polling. After completion, the turn retains its tool history. See [message visibility](message-visibility-design.md).

### Protect the last answer

Start from the current compact threshold (detail height below **700 pt**) and the **120 pt** conversation minimum. Keep one instance of the editor and one scrollable area for variable controls. Collapse secondary content before it pushes the transcript or submit action out of view.

| Area, top to bottom | Default | Under height pressure |
| --- | --- | --- |
| Pending requests and warnings | Show the current request, reason and choices above the editor. Keep permission risks and blocking errors visible. | Keep a visible request heading and count. Scroll long messages and additional requests within the available space. Keep the current choices reachable without expanding model or queue settings. |
| Queue | Omit when empty. Show count, paused state and **Send Next** when applicable. Let each message expand to its text, attachments and actions. | Start folded to the count and paused state with the same action. Opening a message never removes or submits it. |
| Model and quota | Show provider, model, supported options and quota. Keep the working directory and initial model selection explicit on new drafts. | Fold follow-up options into a provider/model summary with a disclosure. On new drafts fold only secondary options such as effort and speed. Keep quota outside the disclosure. |
| Prompt and action row | Keep attachment and skill controls, permission mode, **Stop** or **Keep Draft** when applicable, and **Send** or **Queue**. | Keep the editor and action row outside the scrolling controls. Use a single attachment summary with count and access to inspect or remove items. Retain the permission mode and explicit submit verb. |

Preserve the draft, caret, attachments and expanded item across refreshes and resizing. Keep **Add to Current Run** distinct from **Interrupt and Send** according to provider capability. Maintain existing disabled states and the ability to type the next prompt during submission.

**Compact layout review (PR5).** Keep the request count, permission risk and an exhausted quota above the scrolling controls. A long command can otherwise scroll the only explanation out of sight. Keep request details and choices first in that scroll view. Present attachment previews from a count button so inspecting a file never grows the editor. When resizing down with a queue item open, keep its parent disclosure open too. Changing window height must not recreate the text view.

### Approval choices

Count unanswered requests separately from waiting sessions. One waiting session can have two requests and zero locally actionable choices. Enable responses only for writable, unarchived sessions with an answerable, unsent request. Discard stale detail responses after resolution.

Keep the selected session's live request inline and suppress its duplicate popup by request identity. Other sessions can show a compact popup with project, session, provider, the scrollable request and **Open**. A popup must never take typing focus. Use attention color on the hand and heading. Give equivalent allow and deny actions the same bordered weight in both locations, with explicit scope and no default approval on Return.

Keep quick actions limited to the existing typed `allow_once` and `reject_once` choices. Open the session for broader or untyped options. Keep allowlist editing a separate, explicit review and save. Dismissing the popup only hides it. Denying answers the request. While an answer is in flight, show progress and disable duplicate responses. Resolved, expired and automatically answered events remain history. Preserve the [store's permission checks](../macos/Sources/ShioriApp/AppStore.swift).

## Keyboard focus

**Fill identifies the selected session. A 2 pt inset outline identifies the keyboard target.** Draw the outline as an overlay, without changing layout or intercepting clicks. Use the native focus ring where it already works. Only the current receiver in the key window gets a ring.

| Receiver | Visible cue | Effect of the next key |
| --- | --- | --- |
| Session list | Outline around the scrolling list below the filter, even when selection is offscreen. | Plain ↑ / ↓ moves between visible sessions and keeps list focus. |
| Sidebar filter (⌘F) | Outline and caret in the search field. The selected session retains its fill. | Return applies the edited filter. The list does not consume arrows. |
| [Session switcher](../macos/Sources/ShioriApp/SessionSearchView.swift) (prefix → Space) | Focused query field and a separate highlight for the candidate. Hide the underlying focus ring. | Return applies edits. Arrows change the candidate. Return again opens it. Cancel returns to the previous receiver if still available. |
| [Composer](../macos/Sources/ShioriApp/PromptEditor.swift) | Outline on the editor while its AppKit text view is first responder, including when empty. | Preserve native editing, IME composition, skill completion and empty-prompt history. A focused toolbar control gets its own ring instead. |

Drive the list and filter from their existing SwiftUI focus state and the editor from actual first-responder changes. A focus request, selection update or polling refresh is insufficient evidence of focus. Preserve the configurable prefix and [current shortcuts](desktop.md#keyboard-shortcuts).

## Tokens for the changed surfaces

Derive semantic colors beside [EditorPalette](../macos/Sources/ShioriApp/EditorPalette.swift) from the existing `editorPalette` environment value. Resolve them again on live preview, cancellation and appearance changes. Keep Automatic (Dayfox / Nightfox), Fixed, imports and native system controls. Add layout constants next to the rows and blocks that use them, sharing only repeated roles.

| Role | Starting value and use |
| --- | --- |
| Canvas, chrome, selection | Base00 for transcript and editor, Base01 for sidebar and controls. Start selected rows at 18% Base0D over chrome. Below 3:1 against chrome, add a high-contrast leading bar inside the selected row. Keep unselected rows transparent. |
| Text, secondary text | Start with Base05 and Base04 on each surface. If a secondary label needs the primary color for legibility, use weight and alignment to retain hierarchy. |
| Accent, focus, unread | Base0D for actions, the focus stroke and unread dot. Resolve each against its own background. Keep routine tree activity subdued. |
| Running, attention, failure | Treat each filled status as a (fill, foreground) pair. Start with Base0D and Base00 for Running. Use Base09 for attention and Base08 for failure symbols with primary text on the local surface. Resolve any tinted background before choosing the foreground. |
| Spacing and shape | Use 4 pt within a label, 6 between row items, 8 inside controls, 10 for horizontal row insets and 12 inside activity blocks. Retain 7 pt vertical row insets. Use 6 pt corners on command/output blocks, 7 on selected rows, 8 on search, 11 on the composer. Reserve capsules for compact counts or status labels. |
| Type | Keep [`.shioriFont`](../macos/Sources/ShioriApp/ShioriApp.swift) and its 11–20 pt preference. At the 13 pt default use 10 for IDs and metadata, 11 for captions, 12 for row titles, 13 for body and input, 15/17 for headings. Scale badge text too. Use the same point-size helper for AppKit, monospace for code and IDs, and tabular digits for changing values. |

### Contrast rules

The [bundled catalog](../macos/Sources/ShioriApp/Base16/catalog.json) reproduces the audit's **117 of 374** failing Base00-on-Base0D pairs and **22 of 374** failing Base05-on-Base00 pairs at 4.5:1. The first pair affects filled running badges even after removing the sidebar timer. Fix the UI pair locally and leave the stored swatches, syntax and diff colors intact.

1. Resolve the actual background, including selection and translucent layers. For predictable badge contrast prefer an opaque fill. Use linearized sRGB relative luminance and the audit's ratio `(lighter + 0.05) / (darker + 0.05)`. Compare before rounding.
2. Keep the proposed text color at **4.5:1** or better. Otherwise choose black or white, whichever gives more contrast against that fill. Apply the same test to body text and small labels on canvas, chrome and selection. In preview, flag a weak original body pair and show the adjusted UI. Keep the theme selectable.
3. Require **3:1** for essential symbols and focus outlines against their adjacent surface. Fall back to readable text color if needed. Keep the shape, localized label and accessibility value independent of hue.

For opaque running badges, this calculation leaves **0 of 374** below 4.5:1. Dayfox and Nightfox stay at 7.28 and 5.61 respectively. `mellow-purple` moves from 1.43 to 13.24. These are palette calculations. Check rendered surfaces separately, including material backgrounds, `material-lighter`, selected rows and a low-contrast imported theme.

## Settings, quotas and iPhone

**Save feedback.** In [Settings](../macos/Sources/ShioriApp/SettingsView.swift), place feedback beside the Save button for the section it controls. Disable Save when unchanged. Mark edited sections **Unsaved**, show **Saving…** while writing, then **Saved** on success until the next edit. A failure replaces progress with a local error and a retry path. Keep separate saves for quota visibility and credentials. Never echo a credential. Close does not save other sections. Keep theme preview cancellation and [auto-approval consent](../macos/Sources/ShioriApp/JudgeSettingsView.swift) separate from routine saves.

**Quota urgency.** Use the same thresholds in the overview, popover and composer. Retire the overview's 35% and 15% color changes. Use the existing minimum across valid windows for the selected model and apply the same scale per window in the overview.

| Remaining | Presentation and behavior |
| --- | --- |
| Above 10% | Neutral amount and bar. |
| Above 0% through 10% | Attention symbol and Low label. Keep sending available. Show a positive fraction below 1% as `<1%`. |
| Exactly 0% | Exhausted label and failure color. For the affected model, show why sending and queue processing are paused, even with the display hidden. Keep drafts and queued items. |
| Unknown, refreshing, stale or unavailable | Label the condition. Keep the last reading and fetch time during refresh or failure. Expose error details and retry by keyboard. Preserve existing validity checks and never infer zero from missing data. |

**Platform boundary.** Match [iPhone Inbox](../ios/Sources/Views/InboxView.swift) on the two hands, failure symbol and static running fallback. Reuse `ShioriShared` status, localized labels and decision scope. Compare the [approval card](../ios/Sources/Views/PermissionApprovalCard.swift) with the Mac flow for the same request. Keep iPhone's status sections, offline behavior, Dynamic Type, native controls and 44 pt minimum approval targets. Share meaning and test cases across clients. Keep Mac tree geometry, Base16 rendering and focus rings local to macOS.

## Implementation order and acceptance checks

Use the same synthetic project for before/after screenshots. Start with a pinned parent, two children, another project and an archive. Capture rest, three simultaneous runs, then one running, one waiting and one stopped without approval. Keep row order, window size, font and selection fixed for each comparison. Include an unread child and a long title. Use [hosted window tests](../macos/Tests/ShioriTests/MessageVisibilityPhase2Tests.swift) or an empty `SHIORI_STATE_DIR` with synthetic inputs. Exclude personal prompts, paths and credentials.

| PR | Depends on | Scope | Evidence for review |
| --- | --- | --- | --- |
| 1. Quiet running rows | None | Limit the change to `sidebarThreadRow` and its running indicators. Keep the subtle spinner and remove the second line. Remove running-only decoration. Reuse the existing activity tail. | Compare rest → three runs → rest at 290 pt. Overlay the captures to check title baselines and row count. Move selection while commands change and find the current command and timer in detail. |
| 2a. Unify status display | 1 | Apply precedence, fixed slots and row height, hidden counts, headers and termination explanations. | Cover all seven statuses, both recovery cases and explicit completion. Collapse 2 running, 1 waiting, 1 stopped without approval and 1 overlapping unread. Expand and search without double counting. Check two requests in one session, read transitions, automatic approvals without controls and no duplicate polling notifications. Compare title origins and heights at 250/420 pt, English/Japanese, 13/20 pt, deep nesting, selected/unselected and grayscale on default and low-contrast themes. |
| 2b. Unify approval actions | 2a | Align inline and popup emphasis, eligibility, sending, duplicate suppression, expiry and automatic decisions. | Exercise dismiss, deny and one-time allow. Block read-only, unanswerable and archived submissions. Verify delayed detail cannot revive resolved controls. |
| 3. Show keyboard focus | 1 | Connect the list, filter, switcher and composer rings to actual focus. | Capture each target with the same session selected. Test arrows, Escape, window deactivation, Japanese IME, skill completion and history without a mouse. |
| 4. Resolve theme pairs | 2a, 3 | Apply color roles and scaled type to the affected rows, header, badges and rings. | Require zero resolved pairs below their thresholds across the catalog and a low-contrast import. Compare both defaults and the two low-contrast examples in preview, after Cancel and after Save. Check localized views in both appearances. |
| 5. Protect composer space | 2b, 3 | Fold secondary settings, queue and attachments. Bound overflow while retaining the request and action row. | Compare 1200 × 850 and 820 × 560 pt. Combine three queued items, an attachment, warning and long request. Verify the last answer, permission mode and submit verb remain visible. Expand, resize and check draft and queue contents. |
| 6. Clarify tool activity | 4 | Keep detailed progress in the tail and align command, output and failure summaries within the current turn. | Record a polling update with two tools, one failure and long output. Check expanded state, copying, selection, scroll position, review instructions and Reduce Motion. |
| 7. Align quota feedback | 4, 5 | Use one urgency scale and expose refresh and failure details. | Exercise 35, 15, 10.01, 10, 0.01 and 0%, stale zero, hidden display and failed refresh. Check overview and composer against the same model and verify queue retention. |
| 8. Show what was saved | Independent, scheduled last | Standardize local feedback for independent settings sections. | Edit two sections, save only one, close and reopen. Simulate a failed save, cancel a palette preview and check that consent still appears when required. |

Run `swift test --disable-sandbox --package-path macos` and `mise exec -- macos/build_app.sh` for each Mac implementation PR. Extend [existing tests](../macos/Tests/ShioriTests/ShioriTests.swift) where behavior changes. The current blue and orange pixel tests instantiate separate badge types. Verify the localized components used by the sidebar before relying on those tests. If shared presentation changes, also run `ShioriIOSTests` and compare the same two permission states in the simulator.

## Out of scope and open decisions

- No repository-wide token conversion, framework replacement, new theme format, change to the core protocol, history, approval policy, queue semantics or shortcuts.
- No iPhone layout redesign, web redesign, permanent activity pane or additional density setting.
- Use the first two screenshot comparisons to settle exact symbol widths and when to drop optional metadata. Revisit the 700 pt threshold only if the compact-window checks fail. Defer further style extraction until another screen needs the same behavior.
