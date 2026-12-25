# macOS session list navigation

Tab cycles through the session list, messages, prompt and available provider,
model and effort controls. Shift+Tab reverses the order. Tab accepts a
highlighted completion first. Moving focus from the list with Tab leaves
the current session open.

Use the configurable session prefix (default Ctrl+B) followed by s for the
session list or m for messages. From the prompt, Esc focuses messages and
h then returns to the list.

The outline tracks the keyboard cursor. The filled row marks the open session.

- Move with j/k or the arrow keys. Use gg/G for the first/last visible row
  and Ctrl+D/U to move about half a page.
- Enter opens a session while keeping list focus, toggles a project, or
  activates Show More or Show Fewer.
- Use l to expand a project or open a session and focus messages. Use h to
  move to the project header, then h again to collapse it.
- Press / to search sessions or i to focus the current editable prompt.
