# Shiori design audit, 2026-12-20

Design note · macOS first, with selected iPhone comparisons · [audited revision](https://github.com/3arc-dev/shiori/tree/8b764692c1da028919201a71d4a7076470225446) (`origin/main` after fetch)

**Start with the sidebar and the active session together.** Keep the compact project tree, readable conversation and always available composer. Make it easier to tell where the next keystroke goes, which session needs a decision and which one is simply busy. Extract the few shared styles needed for those changes as part of the work. A full token migration would leave the competing signals intact.

## Evidence and scope

[Existing Mac screenshot](images/macos-subsessions.jpg) · [desktop interaction guide](desktop.md) · [Mac views](../macos/Sources/ShioriApp/) · [iPhone views](../ios/Sources/Views/)

![A selected subsession in the project tree beside a prompt, diagram, code block and composer](images/macos-subsessions.jpg)

The image from `75d8ea1` shows the resting layout and relative emphasis. Its “Search threads…” predates “Search sessions…”. No checked-in SwiftUI previews or dedicated screenshot runner surfaced in the app and scripts directories. All other states below are source observations. No live user sessions were opened. Truncation, perceived motion and focus visibility are design risks to test, not measured user behavior. Line numbers refer to the audited revision. **CV** means [ContentView.swift](../macos/Sources/ShioriApp/ContentView.swift).

## Screen inventory and hierarchy

| Surface | Current presentation | Assessment |
| --- | --- | --- |
| Project and session list · CV 535–635, 709–745, 1121–1244 | Inline filter, collapsible projects, pinned rows and indented children. One-line 12 pt titles at default size, 10 pt metadata, monospaced IDs. Pins, lineage, provider and counts share the line. | The screenshot scans well at rest. Fixed-size ID and approval text compete with the title when space runs out. An active row grows a second line, moving subsequent targets. |
| Session switcher · [SessionSearchView.swift](../macos/Sources/ShioriApp/SessionSearchView.swift#L41) | Title over project, archive and lock symbols, right-aligned ID. Arrows move a tinted highlight and Return opens it. An incomplete ID query gets a specific hint. | The clearest example of prioritizing identity. Borrow its alignment while retaining single-line resting rows in the tree. |
| Conversation · CV 1494–1531, 1668–1700, 1884–1980, 3742–3830, 4370–4469 | Title, ID, status and actions above the transcript. Right-aligned prompt, left-aligned answer, separate code header and copy controls. The tail can show activity and an outgoing prompt with a clock. | Alignment and whitespace separate speakers without boxing every answer. The small Response label and secondary copy actions recede appropriately. The active header and tail both announce work. |
| Composer · CV 2313–2340, 2460–2528, 2564–2605, 2700–2750, 2942–3000 | Model controls and remaining quota above a rounded editor. Attachments, skill completion, permissions, draft retention and Send/Queue share the area. Compact follow-ups can collapse model settings. | Keeping the verb visible is valuable. Pending decisions, warnings and queued messages can all precede the text field. At short heights the editor has layout priority over a conversation with a 120 pt minimum. |
| Approval · CV 3125–3153, 4260–4315, 5033–5180 | Inline orange panel above the editor, wrapping choices and a sending indicator. Other sessions slide in at top right with project, session, provider, scrollable message and limited quick actions. More than two cards scroll. | [AppStore.swift 317–326](../macos/Sources/ShioriApp/AppStore.swift#L317) suppresses requests already shown inline. Keep that. A prominent orange quick approval attracts more attention than the same choice among bordered inline buttons. |
| Settings · [SettingsView.swift 6–160](../macos/Sources/ShioriApp/SettingsView.swift#L6) | Eight categories in a 200 pt rail, labeled form, top Close and section-level saves. Theme selection previews the window and can revert (CV 295–307). | The rail is predictable. The scope and success of a save require reading the individual section. |
| Quotas · CV 5423–5671 | Borderless percentage or dash opens a provider popover. The overview adds refresh, timestamps, per-window remaining bars, reset information and provider errors. | Good progressive disclosure. The compact dash carries little information. A bar turns orange at 35% and red at 15%, while the editor warns at 10% and blocks sending at zero ([AppStore.swift 1728–1750](../macos/Sources/ShioriApp/AppStore.swift#L1728), CV 2731). Red can precede any action requirement. |

### Keyboard use

The configurable Ctrl+B prefix, Space for the switcher, u for unread and b/f for navigation fit a keyboard-first workflow. The sidebar accepts unmodified arrows only while focused and disables its native focus effect (CV 609–628). Its row fill reflects selection and activity, independent of focus. In an empty editor those same arrows recall prompts. The editor border stays quaternary (CV 2734–2740), with the AppKit caret as a local clue. A persistent selection alone cannot tell a Vim user which action the next arrow will perform. Preserve text entry, IME behavior and shortcuts. A visible focus cue is a better first step than adding a modal keymap.

## State language

| State | Color, shape, motion and placement | At a glance |
| --- | --- | --- |
| Running | Accent spinner before the title, semibold title, 10% fill and outline, second-line capsule with a one-second timer. Selected fill is 18%. Header spinner and expandable activity at the tail. | Very easy to find, expensive to ignore. The 0.9 s repeating spinner and changing time recur across regions. Review waiting uses an orange eye in the tail. |
| Awaiting approval | Orange raised hand with text at the right and hand counts on ancestors. Inline choices or animated popup. | Strong signal even without hue. Permission denied or restricted (`needsPermission`) uses the same hand with different text, despite requiring a different next step. |
| Unread | Static 7 pt accent dot before the title plus semibold weight. Collapsed groups can show a dot for hidden descendants. | The dot survives alongside running. Weight alone also means selected or running. A collapsed archive can signal unread even though Ctrl+B, u skips archived sessions. |
| Completed / idle | Ordinary parent returns to a quiet relative timestamp. Children and the active header can show a green-tinted Idle capsule. Stopped has a separate gray label. | Idle indicates availability, not proof of success. A finished child can look more important than its parent. Keep unread independent of outcome. |
| Error | Red exclamation circle at the left, tinted status and an optional red error-kind capsule in the header. Manual crash recovery takes the leading slot with an orange restart arrow. | Shape is useful. Two adjacent labels can repeat failure without clarifying recovery. |
| Archived | Separate collapsible section with count, archive box in switcher, access bar with expiration replacing input, normal header status suppressed. | A clear structural distinction. Keep archive separate from execution and read status. |

Sources include CV 940–978, 1121–1291, 1500–1509, 1864–1880, 1962–1974, 3163–3204, 3516–3666 and 4866–4890. The [iPhone inbox](../ios/Sources/Views/InboxView.swift#L134) groups by state and distinguishes a raised hand from a slashed hand. Offline or with Reduce Motion it substitutes a static symbol for running. The Mac spinner has no equivalent check in its implementation. [Mobile approvals](../ios/Sources/Views/PermissionApprovalCard.swift#L209) share the hand and decision vocabulary. Keep mobile touch targets and system text styles independent of desktop spacing.

## Style inventory

Counts are source matches, including repeated declarations and alternate code paths. They measure editing surface, not visible elements or unique design decisions. Scanned the 10 top-level Swift files in `macos/Sources/ShioriApp` and 14 in `ios/Sources/Views`, excluding full-line // comments, shared/core packages, tests and assets. Mac figures are **matches / files**. CV is a subset. Rows overlap.

| Pattern | Mac | CV | iPhone matches | Distribution |
| --- | ---: | ---: | ---: | --- |
| Color or surface modifiers | 380 / 8 | 316 | 106 | 253 foregroundStyle, 88 background. Includes materials and view backgrounds. |
| Named color references in the sample below | 119 / 7 | 100 | 29 | 42 orange, 41 red, 11 white, 10 blue. Includes fallbacks. |
| Numeric palette lookups on `palette` | 28 / 3 | 18 | 0 | Includes optional subscripts. Excludes `self` and closure shorthand. |
| `.padding(` | 208 / 6 | 181 | 37 | 193 simple numeric calls spanning 22 values, led by 8, 6 and 12. |
| Numeric `spacing:` | 192 / 7 | 170 | 54 | 15 values. 6 and 8 occur 36 times each, 10 occurs 32 times. |
| Numeric `cornerRadius:` | 72 / 5 | 63 | 12 | 11 values. 6 occurs 22 times, 7 occurs 12 times, 8 occurs 9 times. Mobile uses 8 and 10. |
| `Capsule(` | 18 / 1 | 18 | 2 | Mostly status and metadata. |
| `.shioriFont(` | 232 / 6 | 221 | 0 | Existing scaled typography. |
| `.font(` | 56 / 6 | 39 | 89 | Includes the scaling helper itself. Only one literal `.system(size:` in Mac scope, the 40 pt boot error symbol. |
| `systemName:` or `systemImage:` | 144 / 7 | 126 | 38 | 120 direct literals, 64 distinct names on Mac. Other sites include conditional expressions and variables. |

To reproduce, count non-overlapping regex matches per file after removing lines matching `^\s*//`. For example, run from the repository root with each expression substituted for the last argument to `rg` below.

```sh
rg --no-filename --no-heading -v '^\s*//' macos/Sources/ShioriApp/*.swift |
  rg -o '\.(foregroundStyle|foregroundColor|background|tint|fill|stroke|strokeBorder|accentColor)\(' | wc -l
```

- Named colors use `\.(red|green|blue|orange|yellow|purple|pink|gray|white|black)\b`. Palette references use `\bpalette\??\[\d+\]`.
- Numeric arguments use `\bspacing:\s*\d+(\.\d+)?` and the same form for `cornerRadius`. Simple padding uses `\.padding\(([^,\n()]+,\s*)?(\d+(\.\d+)?)\)`.
- Symbol literals use `\bsystem(Name|Image):\s*"([\w.]+)"`. Deduplicate the final capture. These counts exclude indirect names such as the settings category switch.
- AppKit adds nine `.systemFont(ofSize:` or `.monospacedSystemFont(ofSize:` calls, including derived sizes in [MarkdownLinkText.swift](../macos/Sources/ShioriApp/MarkdownLinkText.swift#L109) and [PromptEditor.swift](../macos/Sources/ShioriApp/PromptEditor.swift#L250).

### What Base16 already solves

[PR #39](https://github.com/3arc-dev/shiori/pull/39) (merge `dad533c`) added the offline catalog, import, preview and window integration. [EditorPalette.swift](../macos/Sources/ShioriApp/EditorPalette.swift#L5) parses 16 swatches and maps syntax. CV 275–282 applies appearance, foreground and accent. Base00 is the canvas, 01 the chrome, 05 text, 0D accent, 0B idle/additions and 08 errors/deletions. System orange approvals, red sidebar errors, blue elapsed time and AppKit control backgrounds still coexist with those roles. Changing a syntax swatch globally to fix a badge would also change code.

**Catalog check.** For each of the [374 bundled entries](../macos/Sources/ShioriApp/Base16/catalog.json), split `value` on spaces. Linearize each sRGB component in 0–1 using `c/12.92` up to 0.04045 and `((c+0.055)/1.055)^2.4` otherwise. Compute luminance with weights 0.2126, 0.7152, 0.0722 and divide the lighter luminance plus 0.05 by the darker plus 0.05. Use 4.5 and 3 as screening thresholds for small text and graphical cues.

| Opaque source pair | Below 4.5 | Below 3 | Dayfox / Nightfox | Lowest |
| --- | ---: | ---: | --- | --- |
| 05 vs 00, text and canvas | 22 | 5 | 11.15 / 10.06 | material-lighter 1.79 |
| 00 vs 0D, running badge foreground and fill (CV 3638–3645) | 117 | 39 | 7.28 / 5.61 | mellow-purple 1.43 |

These are raw pairs. SwiftUI appearance, translucent fills, actual compositing and user imports require separate checks. The defaults perform well here. Imported and bundled themes should retain their syntax identity.

### Where to consolidate

- Add named UI color roles beside `EditorPalette` and pass them through the existing environment. Start with canvas, chrome, text, accent, on-accent, attention and failure. Resolve foreground and fill together. Keep native materials where they convey platform behavior.
- Keep [ShioriApp.swift 179–219](../macos/Sources/ShioriApp/ShioriApp.swift#L179) as the type scale (10/11/12/13/15/17 pt at 13 pt preference). Review custom badge `.font` sites first. Native controls need not all scale like transcript text.
- Put row insets, badge padding, corner shape and status symbols next to the shared row or badge in CV. Use the existing 4/6/8/10/12 pt rhythm where roles repeat. Do not round every dimension to a grid or wrap every SF Symbol. Compare localized badges at CV 3516–3666 with parallel definitions at 4891–5031 before consolidating. Source duplication does not establish that both render.

## Interaction consistency

| Pattern | Keep | Friction |
| --- | --- | --- |
| Buttons and dialogs | Prominent Send and New Draft, plain row actions, bordered draft retention. Project and rename sheets keep errors near the fields (CV 5733–5879, 5891–5995). [Auto-approval confirmation](../macos/Sources/ShioriApp/JudgeSettingsView.swift#L299) separates consent from editing. | Quick approval alone receives a prominent orange treatment. Closing a popup, rejecting a request and closing Settings have different consequences. Preserve explicit verbs and scope. |
| Saving | Display, keyboard and notification saves disable when unchanged. Mobile notification settings and [auto-approval](../macos/Sources/ShioriApp/JudgeSettingsView.swift#L272) also show Saved. | Multiple saves in Quotas (SettingsView 356–379), independent theme preview and a top-level Close make it hard to infer what persisted. |
| Empty and loading | Detail uses ContentUnavailableView with New Draft or Retry and labeled progress. Search uses a short contextual hint. Boot failure offers restart (CV 236–264, 1460–1527). | Quota history uses a caption and the compact amount can be a dash. A missing reading, refresh and exhausted balance need distinct meanings. |
| Errors | Preserve cached quota rows on refresh failure, inline errors for local forms and a full replacement only when content cannot open. | Quota error detail relies on hover help (CV 5511–5521, 5569–5575). A keyboard user needs an equivalent path. |

## Reference direction

Use Linear and Raycast as design hypotheses, without assuming their exact component behavior. From Linear, try aligned metadata, low emphasis for routine state and one unambiguous selection. Avoid flattening the project and subsession tree or turning answers into a table. From Raycast, borrow a stable highlighted result, contextual key hints and progressive disclosure. Avoid a transient command palette as the only way to monitor long work or inspect an approval. The existing session switcher and expandable activity panel already provide starting points.

## Recommendations by expected impact

Rank reflects frequency, cost of misreading and breadth of affected sessions. Effort is relative. Small means a local presentation change, medium spans related views and states, large crosses independent forms or persistence paths. No usage telemetry was assumed.

| Rank | Change and evidence | Effort | Acceptance check |
| --- | --- | --- | --- |
| 1 | **Quiet running rows and stabilize the title.** CV 1121–1236, 1685, 3163–3204. Keep one stable leading activity symbol, an independent unread dot and a trailing action slot. Reserve the filled row for selection. Move the live timer and command to expanded activity or the active tail. Defer provider and lineage before truncating the title. | Medium | Start three sessions while navigating. Neighboring titles stay on their baselines, the selected row remains distinct and the current command is still reachable. |
| 2 | **Distinguish a pending decision from a blocked run.** CV 3580–3625, 4260–4315, 5071–5180 and iPhone InboxView 134–153. Reuse the slashed hand for blocked sessions, with guidance. Keep quick approval scoped and give equivalent choices comparable emphasis. | Medium | With hue removed, identify which session accepts a decision. Dismissing is distinct from rejecting. Broader grants still require opening the session. |
| 3 | **Show keyboard focus independently of selection.** CV 609–628, 1226–1236, 2734–2740. Use a thin focus outline on the receiving list or editor, preserving the selected fill and the search highlight. | Small | Move between sidebar, switcher and empty editor. Predict the effect of the next arrow without typing. |
| 4 | **Make small status text legible across themes.** CV 3516–3666 and catalog check above. Resolve on-accent against the actual fill and use scaled badge typography. Flag low-contrast canvas pairs in preview. | Medium | Check both defaults, mellow-purple and material-lighter at default and enlarged text. Confirm text and icons remain legible without changing syntax colors. |
| 5 | **Protect reading space around the composer.** CV 2313–2528, 2700–2750, 2942–3000. Extend compact disclosure to secondary options when height is constrained. Summarize queued items with a count and access to details. Keep the pending decision, permission mode and Send/Queue visible. | Medium | At short height with an attachment, queue and warning, read the last answer and identify the next action without dismissing a request. |
| 6 | Align quota urgency and recovery. CV 5450–5478, 5557–5671 and AppStore 1749. Reserve the strongest warning for blocked sending, label unknown or stale readings and expose error details from the keyboard. | Small | Distinguish unknown, stale, low and zero without hover or hue. |
| 7 | Standardize section save feedback. SettingsView 122–156, 300–301, 356–379, 501–519 and JudgeSettingsView 272–299. Use consistent placement, dirty indication, saving and saved feedback. Preserve separate consent and theme cancellation. | Large | Edit two sections, save one and close. The user can tell which changes persist before closing. |

For the first design pass, compare the same synthetic project at rest, with three runs and with one blocked and one waiting session. Review the narrow sidebar, enlarged Japanese labels, Reduce Motion and a keyboard-only pass. Capture those states before expanding the style work to Settings. This keeps the first decision focused on scanning and acting while preserving the conversation.
