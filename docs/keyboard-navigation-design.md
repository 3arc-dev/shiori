# Keyboard Navigation Design

> **Design note.** The macOS shortcut list that ships is [Mac app](desktop.md). Sections that tell you to build `./cmd/shiori-gtk` describe a Linux app that is not in this repository.

The native desktop UI for the Go version lets users recall sent messages from the composer and use the keyboard to find, create, and switch sessions. Implement the behavior on macOS first, then match it in Linux GTK. Each client detects wrapping from the visual lines its composer actually renders. [Desktop guide](desktop.md)

## Actions

| Input | Action |
| --- | --- |
| `↑` or `↓` in the composer | Move the caret to the adjacent visual line. If there is no line in that direction, step back or forward through sent messages in the current session. |
| `prefix` → `Space` | Open session search. |
| `prefix` → `n` | Create an empty session in the current project and focus the composer. |
| `prefix` → `Shift+n` (uppercase `N`) | Open the project form. Select **Add** to register the project. |
| `prefix` → `b` or `f` | Go backward or forward through visited sessions. |
| **Shortcuts** in the upper right | List actions and their keys. Clicking an enabled action runs the same handler as the shortcut. Unavailable actions appear disabled. |

## Prefix and Settings

Add a **Keyboard** category to the existing macOS settings. On Linux GTK, open keyboard settings from **Shortcuts** in the upper right. Show the prefix as `Ctrl + [B ▾]` and let the user choose a letter from A to Z to pair with Ctrl. The default is `B`. Save the choice in the client's local settings and apply it after clicking **Save** to shortcut handling and labels. The second key uses the assignments in the table above. [macOS settings](../macos/Sources/ShioriApp/SettingsView.swift#L4)

1. Consume the configured Ctrl-plus-letter combination and wait for a second key while the main window is active and accepting ordinary input. Search, settings, creation dialogs, and text fields with active IME composition keep their own key handling.
2. Consume the next non-modifier keystroke once, leave the waiting state, and run the corresponding action. Consume unassigned and unavailable actions too. For example, pressing `Enter` while waiting leaves the message unsent.
3. Leave the waiting state on `Esc`, after about 1.5 seconds, or when the window loses focus, a modal opens, or settings change. Ignore repeats of a consumed key until release to prevent re-entering the waiting state, running an action twice, or typing into the destination.

## Sent Messages and Drafts

Let native input handle `↑` and `↓` first during IME composition, with a text selection, or when a modifier is held. On macOS, an open skill completion list gets priority for arrow keys it handles. In ordinary input, use native caret movement whenever there is a visual line in the requested direction. Count explicit line breaks, wrapping, and trailing blank lines, and apply the same rule while recalling sent messages. Replace the macOS `PasteTextView` check for caret position `0` with a check based on `NSTextView` layout. In GTK, use the `GtkTextView` display lines and caret position. [macOS composer](../macos/Sources/ShioriApp/PromptEditor.swift#L192) · [GTK display line API](https://docs.gtk.org/gtk4/method.TextView.forward_display_line.html)

- Pressing `↑` on the first line recalls the most recent sent text from the session's `turns`, skipping empty messages. While in history, `↑` recalls older text and `↓` recalls newer text. Stepping past the newest entry restores the original draft and caret position. Place the caret at the beginning when recalling with `↑` and at the end with `↓`.
- Recalled text appears temporarily. Keep the working draft and its attachments while browsing history, and leave past attachments out. Adopt the recalled text as the working input when the user edits it or when the send or queue action is accepted. [macOS `promptHistory` and send action](../macos/Sources/ShioriApp/ContentView.swift#L1830)
- Keep the working draft under its original ID when switching sessions. On macOS, use `flushPendingSave` and keep the input if saving fails. For input that autosave skips during a run, keep a copy in memory by session ID. On Linux, preserve unsent drafts by saving the edited text under the outgoing ID before switching, then restoring the selected session's draft or saved input. After sending, GTK clears the composer only if its session ID and edit revision still match the submission. [macOS draft saving](../macos/Sources/ShioriApp/AppStore.swift#L1342)

## Session Search

When search opens, focus the query field and show results below it. Use the existing session list, including archived and read-only sessions and subsessions. Each row shows the project name, title, and `#shortId`. [List RPC response](../internal/cli/serve.go#L315)

| Query | Matching |
| --- | --- |
| Empty | Show recently updated sessions. |
| Plain text | Match case-insensitive substrings of the displayed project name and title. Every space-delimited term must appear in at least one of those fields. |
| Starts with `#` | Match the text after `#` against the full ID's prefix, ignoring case. A bare `#` waits for an ID. If multiple sessions match, wait for an explicit selection. |

Plain-text search initially highlights the first result. Arrow keys and hover move the highlight. Enter or click opens the highlighted or clicked result. Use the full ID to identify and open the session, and the core's existing short ID for display. The short ID is a unique prefix of at least two characters and may change as sessions are added. If a response omits `shortId`, display the first two characters as macOS `displayShortId` does. Clear the selection if the highlighted result disappears on refresh and validate the selection again before opening it. When Enter confirms an IME composition, wait for another Enter before navigating. Esc or an outside click dismisses search and restores the prior focus. [Short ID generation and resolution](../internal/state/shortid.go#L39) · [Short ID display](../macos/Sources/ShioriShared/Models.swift) · [macOS search field](../macos/Sources/ShioriCore/PopoverSearchField.swift#L29) · [Model picker navigation](../macos/Sources/ShioriApp/ContentView.swift#L4517)

## Navigation History

Keep an in-memory list of full session IDs and the current position per window. Record successful openings from startup, the sidebar, search, links, or creation. Ignore reselecting the same ID and detail polling. Back and forward change only the position after details load successfully. If the user goes from `A → B → C` back to `B` and opens `D`, the history becomes `A → B → D`. Disable navigation at either end. Skip confirmed soft-deleted entries, and keep the history and position on transient fetch failures. During rapid navigation, discard stale detail responses so they cannot overwrite the current view or history. [Shared macOS selection path](../macos/Sources/ShioriApp/AppStore.swift#L831)

## Client Changes

| Client | Changes and existing entry points |
| --- | --- |
| macOS | Handle the prefix in the main `ShioriApp` window and add settings in `SettingsView`. Put the shortcuts button in the upper-right `ContentView` toolbar. Reuse `PopoverSearchField` and model picker navigation for search. The existing `⌘F` continues to open sidebar search. Navigate via `AppStore.selectThread` and create projects through `ProjectEditorSheet` → `saveProject`. [Window and key settings](../macos/Sources/ShioriApp/ShioriApp.swift#L85) · [Upper-right toolbar](../macos/Sources/ShioriApp/ContentView.swift#L1021) · [Project form](../macos/Sources/ShioriApp/ContentView.swift#L4158) |
| Linux GTK | Add the upper-right button, search popover, keyboard settings, and project form to `buildWindow`. Navigate with `selectThread`. Use `ListProjects` and `CreateDraft` to start sessions. Connect the existing `projects.add` RPC to the Go client and include the already provided `shortId` in `ThreadSummary`. Pin the GTK dependency and verify the build during Linux development. [Go client](../internal/socketclient/client.go#L346) · [Project registration RPC](../internal/cli/serve.go#L638) · [Go dependencies](../go.mod) |

`prefix → n` always creates a fresh session ID. Because macOS `createNewDraft` can reuse an existing draft, use its fresh-creation path for this action. Use the current registered project's ID and working directory. If it is unregistered, use the current session's working directory. Disable the action if no working directory can be determined. Resolve the model, permission mode, and additional directories using the existing client and core creation paths. [macOS draft creation](../macos/Sources/ShioriApp/AppStore.swift#L884) · [Core project resolution](../internal/cli/serve.go#L476)

## Implementation Order and Acceptance Checks

| Step | Checks |
| --- | --- |
| 1. macOS composer and selection | Test explicit line breaks, wrapping, window resizing, trailing blank lines, text selection, Japanese IME, and skill completion. Verify that browsing history restores the draft, attachments, and caret. Ensure a save failure or a switch during a run preserves edits. |
| 2. Navigation history and search | Mix sidebar, link, and search navigation when going back, going forward, and branching. Exercise soft deletion, fetch failure, and rapid navigation. Test queries combining project names and titles, duplicate titles, a bare `#`, copied short IDs, full IDs, ambiguous matches, and disappearing results. Hover and IME confirmation leave the current session open, while Enter and click open the selected ID. |
| 3. Prefix, settings, shortcuts, and creation | Test the default `Ctrl+B`, timeout, `Esc`, unassigned keys, modifier-only input, key repeat, and switching windows. Changing the prefix to `G` makes `Ctrl+G → Space` open search and gives `Ctrl+B` back to ordinary input. Check the `prefix → b` binding, shortcut labels, and settings persistence after restart. Keys and clicks run the same actions. Verify that `n` creates a fresh ID even when a draft exists and that `N` opens the project form. Run `npm run test:macos` and `mise exec -- ruby macos/build_app.rb`, then check the built app. |
| 4. Linux GTK | Run `CGO_ENABLED=1 go build -tags gtk4 ./cmd/shiori-gtk` on Linux. In the app, check wrapping and trailing blank lines, IME key priority, search confirmation, settings changes, and switching during a send with per-session input restoration. |
