# Mac app

Follow the [quickstart](../README.md#quickstart) to build and open Shiori. The app starts the bundled Go core or connects to a configured local daemon. The [CLI](cli.md) and the app display the same projects and sessions when they use the same [state directory](privacy.md#local-state).

Use the **Back** and **Forward** arrows in the toolbar to move through sessions in the order you opened them. After following a session link, click **Back** to return to the conversation you came from.

**Show N More** reveals all remaining sessions in the project at once. Collapsing and reopening the project keeps the full list until you choose **Show Fewer** during that app run. While the session list has keyboard focus, clicking a project heading, **Show N More**, or **Show Fewer** moves the outline to that control.

When you switch sessions, the sidebar opens the destination project or archive and scrolls the selected row into view. If the sidebar search hides that session, Shiori clears the search.

Click the chevron beside a parent session to expand or collapse its children. Sessions at the same level line up whether the parent is open or closed. Indentation shows how deeply each child is nested.

Long sessions open with the six most recent turns. Choose **Load earlier turns** at the top of the conversation to see the earlier history. The previous-prompt arrow also loads history when you reach the first visible prompt.

A raised hand means a session is waiting for approval. A crossed-out hand means the run ended without approval. Send another instruction to continue where you have write access. A checkmark means the last turn completed. The unread dot is independent and can stay visible during the next run.

Collapsed projects and sessions show counts for hidden sessions. Two pending requests in one session count as one hand.

If an approval outcome is unknown, choose **Review outcomes**. The [confirmation dialog](approval-recovery.png) shows the command or operation recorded for each request when available. Some requests have only a summary or no visible details. Check what actually happened before choosing **Confirm and resolve**. Resolving a request does not rerun the command or restart the session.

Without device sharing, references look like `#:0c4`. While sharing or connected to another computer, each machine has its own prefix, including the local computer. For example, `d#:0c4` and `m#:0c4` refer to different sessions. Short IDs are unique within the owner’s sessions, including archived ones. The sidebar, header, search, and copy actions use the same reference.

In **Settings → Device Sharing**, select **Share This Mac** or **Share This Computer** on Linux. Set a display name and a unique prefix of one or two ASCII letters or digits. Leaving the prefix blank saves the first ASCII letter or digit in the name. Enter a prefix manually if the name has none. Prefixes are saved in lowercase and stay fixed across renames. Changes reach connected machines on history sync. Changing or reusing a prefix can invalidate old references or redirect them to another machine. Use **Copy Session Link** for a permanent full-ID link.

Open a [synced session](cli.md#control-an-existing-session-on-its-owner) to check its owner in the header and the live panel. The panel shows recent updates that have not reached the saved conversation yet, newest first. When disconnected, you can still read saved messages.

In Settings, **Unsaved** applies to the section next to the Save button. **Saving…** indicates a write in progress. **Saved** stays visible until you edit that section. If a write fails, retry in the same section. Closing Settings discards other unsaved edits. Quota visibility and credentials have separate controls.

## Session auto-archive

In **Settings → Auto-archive**, choose how many of the newest eligible sessions to keep per working directory (1–1,000) and the minimum hours since the last update (1–8,760). The defaults are **5 sessions** and **24 hours**. Pinned, running, read-only and already archived sessions, and sessions with queued messages, are excluded from both the count and archiving.

Click **Save** to apply both thresholds at the next check. The core checks at startup and hourly while running. For example, with defaults, a sixth session last updated 23 hours ago stays visible until a check at or after 24 hours. Lower thresholds can archive existing sessions sooner. Saving does not immediately archive, restore or delete sessions. Eligible archives are [physically purged](history-retention.md) after 30 days by default, subject to `SHIORI_ARCHIVE_RETENTION_DAYS`.

The settings are local to this Mac in `local/auto-archive.json` under the state directory. A missing file uses the defaults. If the file is unreadable or invalid, the core skips auto-archiving. Correct the file (for example, `{"keep":5,"hours":24}`) and reopen Settings.

## Font and text size

In **Settings → Display**, choose an installed **Font** and a **Text Size** from 11 to 20 pt, then click **Save**. The sidebar, conversation and composer use your selection. Code stays monospaced. Choose **System** to restore the default font.

## Color themes

Open **Settings → Display → Color themes**. Shiori follows macOS by default, using Dayfox in light mode and Nightfox in dark mode. Choose the Light or Dark slot to change its theme, or choose Fixed to use one theme all day. The main window uses your colors across the sidebar, toolbar, status indicators, conversation, composer and code previews. Settings and dialogs keep native system controls while matching the active theme’s light or dark appearance.

Search by name, filter by appearance, or browse Favorites and Recent. Click a star to mark a favorite. Select a row and use the arrow keys to preview themes in the main window. Move the panel to the other side with its arrow button. Save keeps your changes and Cancel discards them.

Shiori adjusts low-contrast text, symbols and keyboard focus outlines for the current background. The preview flags weak body text contrast. Your original palette, syntax and diff colors stay intact.

The app includes 374 offline [Base16 themes from Tinted Theming](https://github.com/tinted-theming/schemes/tree/6f92e2d42f1ecff784a7a7b2e1dc9da00a97b8b6/base16). To add a custom theme, choose **Load Base16 YAML…**. The importer reads one six-digit RGB value per line from base00 through base0F, including indented palette entries. Shiori stores the filename stem and colors locally and does not need the original file after saving.

## Keyboard shortcuts

Press **Esc** to leave the prompt and **i** to resume typing. Session shortcuts work directly in the session list and conversation. Text fields keep their usual editing keys.

Open **Settings → Keyboard** to edit the complete list, then choose **Save**. For example, change these lines in place to use u or Ctrl+J for the next unread session, move down with either ↓ or j, and send with Command+Return:

```text
session_list.nextUnread u ctrl+j
session_view.nextUnread u ctrl+j
session_list.down down j
prompt_field.send cmd+return
```

Use one action per line. Lines starting with `#` are comments. Combine `cmd`, `ctrl`, `opt` and `shift` with a letter, digit, punctuation mark or a named key (`return`, `tab`, `esc`, `space`, `delete`, `up`, `down`, `left`, `right`, `home`, `end`, `pageup`, `pagedown`). Use explicit `shift` for uppercase letters. Separate alternatives with spaces except for app and dialog commands, which accept one key. A missing action or `none` disables the binding. **Restore Defaults** replaces the draft. Save to apply it.

The part before the dot identifies the context. Use `app` for global commands, `session_list` for the list, `session_view` for the conversation and `prompt_field` for text entry. Change the two session panes independently. Older `session.*` bindings are copied into both panes where local keys are available. The former prefix is removed and its default Space search moves to / unless another session command uses it. Press the key for `topTwice` twice. Completion and rewind bindings take priority while their lists are open. System text editing, input methods and macOS shortcuts can take precedence.

| Keys | Action |
| --- | --- |
| ↑ / ↓ or k / j | In the session list, move the outline with ↑ / ↓ or k / j, then press Enter to expand or collapse a project, open a session, or activate **Show N More** / **Show Fewer**. The filled row shows the open session. Press i to focus an editable prompt. |
| h / l or ← / → | In the session list, h or ← collapses an expanded parent session or project, or moves to the project header. Press l or → to expand a project or parent session, or to open messages for a session with no hidden children. From messages, press h to return to the list. |
| Shift+H / Shift+L | Shift+H (`><`) collapses visible subsessions first, then projects. Shift+L (`<>`) expands projects first, then subsessions under visible parents. Both are disabled during search. |
| / | Search sessions |
| n | Create a session |
| Shift+n | Create a project |
| b | Go back to the previous session |
| f | Go forward to the next session |
| u | Jump to the next unread session in sidebar order, wrapping to the top. Archived sessions and sessions outside the current search are skipped. |
| r | Rename the session |
| x | Ask before archiving the session |
| y | Copy the session reference, including its machine prefix when shared |
| p | Pin or unpin the session |
| ? | Show keyboard shortcuts |
| Esc | Move from the prompt to the conversation, then to the list. Esc dismisses suggestions first. |
| Shift+R | Open the rewind picker from the conversation when available. |
| Tab / Shift+Tab | Move forward / backward through the session list, conversation, prompt, provider, model and reasoning effort. Unavailable controls are skipped. Tab accepts a highlighted completion first. With prompt suggestions enabled in [Assistant Model](keyboard/assistant-model.png), Tab inserts the gray suggestion in an empty prompt without sending. Esc dismisses it. |
| j / k | Scroll down / up one line while the conversation has focus |
| Shift+K / Shift+J | Jump to your previous / next prompt while the conversation has focus, just like the ↑ / ↓ buttons in the lower-right corner. |
| Ctrl+D / Ctrl+U | Move down / up about half a screen in the session list or conversation |
| g then g / Shift+G | Jump to the start / end of the focused session list or conversation |
| i | Return from the conversation to the prompt |
| Command+F | Focus sidebar search. Press Return to apply the filter. |
| Enter | Send the prompt |
| ↑ / ↓ | Browse previous prompts from an empty composer. Typing or editing pauses history until you clear the text. |
| Shift+Enter | Insert a newline |
| Command+, | Open Settings |

In the list, r, x, y and p act on the session under the keyboard cursor. Project headers and Show More rows have no session actions. In the conversation, these keys act on the open session. For example, set `session_list.pin p` and `session_view.pin none` to allow pinning only from the list.

From the [prompt](keyboard/prompt.png), press Tab twice to reach the [model](keyboard/model.png) when all options are available. Space or Enter opens the model list. Use ↑ / ↓ to change the provider or reasoning effort when its control has focus. Shift+Tab from the prompt goes straight to the [conversation](keyboard/messages.png).

Type `/` to complete skills from the project and provider directories. Suggestions and completed skills use `/name` (`/skill:name` for pi). In Codex, typing `$` also opens suggestions.

## Work with sessions

Create a project to keep its working directory and additional directories together. Select an agent, compose a prompt, and send it. You can attach images with the attachment button or paste them. Long pasted text becomes an expandable attachment. Shiori stores attachments with drafts and sent history.

**New Draft** (Command+N, n from the list or conversation, or the project’s + button) focuses the prompt immediately. The header shows the machine, working directory, and Git branch when available. Start with the current machine, directory, and model or choose another destination in the header. Changing machines for an existing conversation opens the handoff flow. An empty draft in the same directory on the same machine can be reused. **Keep Draft** reserves a draft in the sidebar even if you clear its contents later.

Search for sessions by title, project, provider, or path. Combine words to narrow the results, or type `#:` followed by the start of a session ID. On macOS, press / in the list or conversation to open the search panel. Type a query or paste a full session UUID without `#:`. Press Return to search, then Return again to open the highlighted session. If no session ID matches, Shiori still searches titles for the UUID.

Click the session number beside the title to copy a reference such as `#:7a`. On Mac and iPhone, a reference in a prompt or reply opens the session when it matches exactly one displayed ID. In `Fix #123 in #:123`, only `#:123` opens a session. Older references containing letters, such as `#7a`, still work.

To link to a session from another app, right-click it in the Mac sidebar and choose **Copy Session Link**. The URL has the form `shiori://session/<session-id>` and can also be opened from a terminal with `open 'shiori://session/<session-id>'`. A full ID or a unique prefix is accepted; missing or ambiguous IDs are reported instead of opening another session. Existing `shiori://thread/` links continue to work.

Use the up and down arrows in the lower-right corner of the conversation to move between your prompts. They skip subsession results.

Below the prompt, choose a model, approval mode, and attachments. **Recent** lists the last ten distinct provider and model combinations you sent. Search within a provider tab or use the arrow beside a model to choose reasoning effort or Fast mode when available. Browsing leaves the draft unchanged. Supported local providers show remaining quota beside Send and reset times in the model list. Use the attachment count to inspect or remove items. Pending requests scroll above the editor, with their count and permission warning kept in view.

Expand a queued message to read its full text and attachments without removing it. **Add to Current Run** sends a follow-up to the running Codex turn. **Interrupt and Send** stops the current run before starting the queued instruction. Text in the composer stays in memory while the run is active. Shiori saves it as a draft when the run ends.

Click the running status at the end of the conversation or focus it and press Space or Return. Expand a tool to inspect its command and output, copy the output or open raw data. Failures remain visible while collapsed. After completion, open **Activity** in the corresponding turn.

Switch providers with a [handoff](cli.md#handoff), or delegate a task to a [subsession](cli.md#subsessions) under the active session.

In **Settings → Provider CLIs**, select at least one provider for new sessions and handoffs, then save. Existing sessions keep their current provider. In **Settings → AI Quotas**, save a separate selection of quota displays. Hiding a quota leaves refresh and exhaustion checks active.

Under **Provider Executables**, enter the absolute path of a trusted executable without quotes or arguments. Click **Save** in that section to run `--version` and refresh the results. Expand a provider to check its path and symlink target. Clear the field and save to restore [environment or default lookup](configuration.md#providers). Running processes keep their current executable.

The quota panel keeps the last reading and update time during refresh and after a failed request. Use **Retry** after a failure or press Command+R in the overview to refresh. Stale and missing readings do not count as zero. A positive amount under 1% appears as `<1%`. A low-quota warning appears at 10% or less for the selected model when quota data is available. At 0%, Shiori pauses sending and the queue while retaining drafts and queued messages.

The new draft banner appears only for other sessions. Opening the session clears its banner.

Settings controls local notifications for approvals, completion, errors, and new drafts. The app must be running and have macOS notification permission. [Completion webhooks](configuration.md#completion-webhooks) and [iPhone notifications](iphone.md#optional-notifications) have separate settings.
