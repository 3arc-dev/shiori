# macOS session list navigation

Choose **Projects** for the project tree or **Recent** for sessions across
projects, newest update first. Shiori remembers the view. In Recent, pins
do not change the order, and subsessions stay under their parent. Choose
**Show More** to reveal about another screen of older sessions. The selected
session stays visible even when older. Badges on **Show More** count hidden
sessions with unread replies, running work or pending approvals. Filtering
shows all matching families. Archived sessions stay in their own section.

Tab cycles through the session list, messages, prompt and available provider,
model and effort controls. Shift+Tab reverses the order. Tab accepts a
highlighted completion first. Moving focus from the list with Tab leaves
the current session open. Tab skips the list during a compact file preview
and when a saved keymap lacks either list traversal binding. To use the new
keys with an older custom keymap, copy the new bindings from the defaults
and remove the old Shift+Tab binding for `session_messages.settings`.

From the prompt, press Esc to focus messages and Esc again to reach the list.
Press l or → on a session to read its messages, then i to type a prompt.

The outline tracks the keyboard cursor. The filled row marks the open session.

- Move with j/k or ↓/↑. Use gg/G for the first/last visible row
  and Ctrl+D/U to move about half a page.
- Enter opens a session while keeping list focus, toggles a project, or
  activates Show More or Show Fewer.
- Use l or → to expand a project or a parent session. On an expanded parent
  or a session without children, either key opens the session and focuses messages.
- Use h or ← to collapse an expanded parent session. On other active session
  rows in Projects outside search, either key moves to the project header. Press it there to
  collapse the project.
  Archived rows have no project header. Search keeps child sessions visible.
  To enable both arrows in a custom keymap, use `sessions.left h left` and
  `sessions.right l right`.
- Press Shift+L or click `<>` beside search to expand all projects. Once all
  projects are open, press it again to show subsessions under visible parents.
  Shift+H or `><` collapses visible subsessions first, then projects.
  In Recent, these controls only expand or collapse subsessions.
  These controls are disabled during search.
  For an existing custom keymap, add `sessions.collapseAll shift+h` and
  `sessions.expandAll shift+l` or choose other keys.
- Press / to open the session search panel. Type a query and press Enter to
  search. Press Enter again to open the highlighted session.
- Press Command+F to filter the sidebar. Type a query and press Enter to apply it.
- Press i to focus the current editable prompt.
