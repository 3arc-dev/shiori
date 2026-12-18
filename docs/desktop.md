# Mac app

Follow the [quickstart](../README.md#quickstart) to build and open Shiori. The app starts the bundled Go core or connects to a configured local daemon. The [CLI](cli.md) and the app display the same projects and threads when they use the same [state directory](privacy.md#local-state).

Use the **Back** and **Forward** arrows in the toolbar to move through sessions in the order you opened them. After following a session link, click **Back** to return to the conversation you came from.

When you switch sessions, the sidebar opens the destination project or archive and scrolls the selected row into view. If the sidebar search hides that session, Shiori clears the search.

## Keyboard shortcuts

The session prefix is **Ctrl+B** by default. Release it before pressing the next key. Change the prefix in Settings.

| Keys | Action |
| --- | --- |
| Ctrl+B, Space | Search sessions |
| Ctrl+B, n | Create a session |
| Ctrl+B, Shift+n | Create a project |
| Ctrl+B, b | Go back to the previous session |
| Ctrl+B, f | Go forward to the next session |
| Ctrl+B, u | Jump to the next unread session in sidebar order, wrapping to the top. Archived sessions and sessions outside the current search are skipped. |
| Command+F | Search |
| Enter | Send the prompt |
| Shift+Enter | Insert a newline |
| Command+, | Open Settings |

Type `/` or use the skill button to complete skills from the project and provider directories. Suggestions and completed skills use `/name` (`/skill:name` for pi). In Codex, typing `$` also opens suggestions.

## Work with sessions

Create a project to keep its working directory and additional directories together. Select an agent, compose a prompt, and send it. You can attach images with the attachment button or paste them. Long pasted text becomes an expandable attachment. Shiori stores attachments with drafts and sent history.

Use the activity area in the conversation to inspect progress and tool activity. Switch providers with a [handoff](cli.md#handoff), or delegate a task to a [subsession](cli.md#subsessions) under the active session.

In **Settings → Provider CLIs**, select at least one provider for new sessions and handoffs, then save. Existing sessions keep their current provider. In **Settings → AI Quotas**, save a separate selection of quota displays. Hiding a quota leaves refresh and exhaustion checks active.

The quota panel shows the last available values while refreshing. A low-quota warning appears at 10% or less for the selected model when quota data is available. At 0%, Shiori pauses sending and the queue while retaining drafts and queued messages.

The new draft banner appears only for other sessions. Opening the session clears its banner.

Settings controls local notifications for approvals, completion, errors, and new drafts. The app must be running and have macOS notification permission. [Completion webhooks](configuration.md#completion-webhooks) and [iPhone notifications](iphone.md#optional-notifications) have separate settings.
