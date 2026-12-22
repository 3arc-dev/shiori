# macOS session list navigation

## Before sidebar keyboard navigation

The prompt handles Tab itself. Forward traversal visits available provider, model
and effort controls, then messages and back to the prompt. Shift+Tab reverses
that order. The sidebar has a separate focus binding set by row clicks, and
its arrows immediately open sessions. Esc already reaches messages from the
prompt. The current prefix table has no m binding.

## Proposed behavior

Keep that short editing cycle and completion priority. Use the configurable
session prefix (default Ctrl+B) followed by s for the session list or m for
messages. Reuse the shortcut menu, window and marked-text guards. Reveal a
hidden sidebar on s, except during a forced detail-only file preview.
Keep message scrolling (j/k, Ctrl+D/U, gg/G), Esc and i intact.

On list focus, outline the list and the current visible row (otherwise the
first visible row). Keep the open session's fill separate. Plain arrows and
j/k move the outline within visible rows, stop at either end and scroll the
target into view. Track IDs across refreshes and never open a hidden row.
Return opens the outlined session using the existing click path and keeps
list focus. Clicks still open immediately. Use i to return to an available
prompt. Empty lists have no activation target. Only the focused list handles
these keys. Modified keys and text editing remain outside this handler.

Test prefix dispatch and disabled input, movement boundaries, changing rows
and activation. Check focus appearance with synthetic data. Live Japanese
IME verification requires a separate interactive check.
