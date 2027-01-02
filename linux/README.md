# Shiori for Linux

The GTK4 desktop app and the CLI use the same Go core, projects, permissions and session history. GTK and cgo are dependencies of the [desktop module](go.mod) only. For a headless host, build the [CLI](../README.md#build-the-cli) on its own.

## Build and run

Use Go 1.27.5, a C compiler, Make, pkg-config, GTK 4.14 or later, and GObject Introspection development files. On Ubuntu 24.04 or Debian 13, install the native dependencies with:

```sh
sudo apt-get install build-essential pkg-config libgtk-4-dev libgirepository1.0-dev librsvg2-common adwaita-icon-theme
```

From the repository root:

```sh
make -C linux
./linux/build/bin/shiori-gtk
```

The first build compiles the GTK bindings and can take several minutes. The app looks for `shiori` beside `shiori-gtk` first, then on `PATH`. Keep both binaries together with `share/shiori`. The Go core includes the quota reader. Install and sign in to the [agent CLIs](../docs/configuration.md#providers) you want to use. Check **Settings → Provider CLIs** if an agent is missing from your desktop session's environment.

To render Mermaid diagrams, optionally install Python GObject bindings and WebKitGTK 6. The app ships the same Mermaid library as the Mac app and renders locally in a separate process. If the dependencies or the WebKit sandbox are unavailable, you can still read and copy the source.

```sh
sudo apt-get install python3-gi gir1.2-webkit-6.0
```

To try opening a CLI draft without running an agent, quit the first window or use the same desktop session and state directory:

```sh
link=$(./linux/build/bin/shiori draft --provider codex --cwd "$PWD" "Explain this project.")
./linux/build/bin/shiori-gtk "$link"
```

Opening a link selects the session. Only **Send** starts the draft. With a session bus, a second launch passes the link to the existing window.

## Install for your user

```sh
make -C linux install
xdg-mime default dev._3arc.shiori.desktop x-scheme-handler/shiori
```

For UI-only changes to an existing installation, run `./scripts/install-linux.sh --frontend-only`. This rebuilds and reopens GTK without replacing the core or restarting the daemon. Daemon sessions continue running. If GTK owns a standalone core, finish its runs and quit the app first. Use the full install for core or protocol changes.

To build, install, and open the app in one step, run `./scripts/install-linux.sh` from the repository root. Finish daemon-hosted runs before updating because the installer may restart the daemon. Automatic closing requires `gdbus` and a session bus. The script asks the installed app to close so it can save drafts and confirm stopping standalone runs. If the app does not exit within 10 seconds (including time spent on dialogs), the update stops without forcing it to quit. For older versions without this action, the installer requests a normal window close on Hyprland (Lua or Hyprlang, with jq) or Sway. If the Hyprland instance signature is missing or the inherited instance is unreachable, the installer checks the user’s other Hyprland instances for the same process. If it cannot send that request, it waits up to 60 seconds for you to close Shiori manually. The script restarts the user daemon only if it is running from the installation prefix. Set `PREFIX` to an absolute path to install somewhere other than `~/.local`.

The script opens Shiori even if it was stopped. It uses `setsid` to detach from the terminal and waits up to 10 seconds for GTK to map the new window. If both `WAYLAND_DISPLAY` and `DISPLAY` are unset, it tries the systemd user session's display settings using `busctl` and `jq`. If startup fails or times out, the script reports an error and leaves the new files installed. A slow launch can still finish after the timeout.

The default prefix is `~/.local`. Installation writes **both** executables, the theme catalog, the Mermaid library and rendering helper, their licenses, the Shiori icon and a desktop entry. Choose another prefix with `PREFIX=/path/to/prefix` or stage a package using `DESTDIR=/tmp/package PREFIX=/usr`. The optional `xdg-mime` command selects Shiori for `shiori://session/<id>` and `shiori://thread/<id>` links. The desktop file uses the D-Bus spelling `dev._3arc.shiori` because a component cannot start with a digit.

## Work in a session

- Long conversations open with the six most recent turns. Use **Show earlier turns**, jump to the previous prompt, recall an older prompt or open the rewind list to fetch older history. Shiori remembers your reading position while the window stays open. A new reply stays unread until you reach the end of the conversation in the active window.
- The sidebar shows the two newest session families per project, plus families with a selection, unread reply, approval or recovery. **Show more** stays in effect until **Show fewer** or quit. Use the chevron to fold child sessions. Collapsed counts distinguish waiting for approval (`!`), ended without approval (`⊘`), running (`↻`) and unread (`●`). A checkmark means the last turn completed. Widen the sidebar for short IDs and timestamps.
- Search by title, provider, directory, project, `#:` ID prefix or a full bare UUID. An exact UUID match takes priority over mentions in titles.
- Add a project, including any additional directories, or select a working directory for a new session.

### Write and follow a turn

- Choose a provider, model and effort in **Settings → Assistant Model**. Session-based auto-approval shares that model. HTTP reviewers keep their own endpoint and model under **Auto-approval**. Enabling **Suggest the next prompt** asks separately for permission to send up to three recent prompt and reply pairs. Turning the default off keeps that permission for sessions that explicitly opt in.
- After a completed turn, a suggestion can appear in gray in an empty editor with no attachments or queued messages. **Tab** inserts it as an editable draft. **Esc** dismisses it. Neither key sends the prompt.
- The editor grows from one line and scrolls internally for longer drafts. The model row shows unsaved changes (●), saving or sending (…), and a saved draft (✓). Save errors appear below the controls as selectable text. The editor highlights Markdown as you type. **Shift+Enter** continues a bullet, numbered list or checklist at the same indentation. On an empty item it ends the list. Fenced code keeps ordinary line breaks. Copy, undo and send use the original Markdown.
- Prompts and replies display tables with aligned columns, links and formatted cells. Long cells wrap. Scroll wide tables horizontally without moving the rest of the conversation. Very large tables stay as text to bound the number of GTK widgets.
- Choose a provider, model, effort and permission mode below the prompt. Open the model picker to search across providers by name, provider ID or model ID. Recent models appear first with a star. Available quota windows and reset countdowns update every minute. Choose a row, adjust the model ID, effort or Fast mode, then click **Apply**. New sessions reuse the last provider, model and Codex fast mode. A model’s reported default effort takes priority over a previously selected effort. Session permissions still use the configured defaults. Antigravity shows reasoning levels separately and keeps Fast models distinct. Existing Claude model pins retain their exact ID.
- Type `/` for skills. Use the paperclip or drop up to four files at a time into the composer. You can attach text, paste a screenshot or choose JPEG, PNG and GIF images. Shiori scales images to at most 2048 pixels per side and sends JPEG attachments up to 160 KiB each. The full local request must fit in 1 MiB.
- Edit while the agent works. **Queue** adds a follow-up. Queued messages support editing, removal and, when the provider permits it, steering. **Stop** targets the current run. Review pending approvals and expand the activity row for tool output. If a request offers **Review exact commands**, adding selected commands to the global allowlist affects future requests. Answer the current request separately.
- While a reply streams, the activity row follows the text and shows the current tool and elapsed time. The sidebar and session header also show a spinner during a run. When GTK animations are off, a static symbol takes its place.
- Failures and edit targets stay visible when activity is collapsed. Expand a tool to select or copy its input and output. Appending output preserves the selection and scroll position. Masked tools omit those details. If a local crit review is pending, finish it in crit to continue.
- In a short window, use the attachment count to preview or remove files. Expand **Queued** to review messages. A message you already opened stays expanded when you resize the window. Approval details and long drafts scroll separately from the action buttons.

### Review local approvals

- The editor shows outstanding approvals for the current local session. A popup for another local session offers only explicit one-time choices. **Open** shows every option. Dismissal leaves the request pending. Scored requests show danger out of 100 and the threshold used for that decision. A red border and warning icon flag pending requests with danger of 90 or higher. Shiori checks for an answer from another client before reporting a conflict and never resubmits an answer.
- After an interruption, use **Review unresolved approvals** to check the workspace and provider for side effects. **Mark reviewed** records your check. Inspect the conversation and queue before resending a draft.
- In **Settings → Auto-approval**, review the last 100 approvals across sessions or just the selected session. Select one or more uncovered suggestions. **Check matches** uses the displayed records and flags previously denied requests that the new rules would match. With a saved, enabled session reviewer, **Organize with AI** sends eligible generated shell patterns to the named reviewer. Compare the result, restore the original if needed and check matches before adding anything to the draft. Saving remains a separate step.
- Saving reviewer changes requires a local daemon that supports settings revisions. If prompted, update the daemon and reopen Settings. Rule-only edits can still be saved separately.
- **Auto-approve below** sets the danger threshold from 0 to 100. At the default of 50, a model score of 49 passes and 50 requires manual review. Projects inherit the global threshold unless you override it. Static rules and mandatory local checks are independent of this setting. **Test** shows the decision and review route without executing the command.
- **Default prompt** shows the bundled reviewer instructions in the current interface language. Save and restart to apply a language change. Threshold and timeout edits can be saved independently of rules. If both change, Shiori saves them together. A conflicting destination change requires a fresh review.

### Continue a conversation

- Use **Fork from latest reply** in the sidebar or session menu to branch from the last completed answer with text. Use a reply's menu to fork an earlier answer or rewind to a prompt. A rewind stays reversible until you send a replacement. Use the session menu for handoff, rename, pin, archive, restore or delete. For a handoff, select the receiving model and between 1 and 50 recent turns. Leave the memo option unchecked for a quick handoff. Check the instruction before selecting **Hand off and send**. Forked sessions and subsessions appear under their parent when both are in the same section.
- Open a synced session to [send instructions to its owner](../docs/cli.md#control-an-existing-session-on-its-owner). Live replies appear in the conversation. Click the machine name to inspect its connection and access. Synced history stays available offline.
- With Execute or Full access, use the same prompt shortcuts to send, queue and stop. Click the model or press Tab from the prompt to choose the owner’s model, effort and Fast mode where available. Full access also lets you confirm approvals and rewind a prompt. After a rewind, edit and send the replacement or choose **Undo rewind**. The owner retains the prompt’s attachments.
- For a [handoff to a different computer](../docs/cli.md#continue-on-another-computer), select the destination in the session header or choose **Hand off to another machine** from the session menu. Review the text and target, create a draft, then decide whether to send. **Saved handoffs** lets you check an interrupted request.
- **Pin session** keeps a session and its children at the top of their project or working directory, in pin order. The compact list shows pinned sessions in addition to the two most recent unpinned sessions. The star on the project header pins the project itself.
- Follow `#:id` references and project file links in replies. File previews use the core's registered-directory checks. Markdown files open formatted. Select **Show source** for the original text. Links with a line number open directly in source view.
- Use **Copy source** on a code block to copy just the code. Long or wide blocks scroll independently.
- When a turn finishes, up to four fenced `mermaid` blocks of at most 32 KiB each render as they come into view. Click a diagram to zoom or copy the image, or select **Mermaid source** to see the text. Other blocks and diagrams that fail to render stay readable as code.

### Settings

- Click **Save** in each section you edit. The button becomes available when a value changes. Closing Settings discards unsaved changes. Quota visibility and the OpenCode Go key have separate save buttons. If a credential update fails, you can retry in the same form.
- In **Provider CLIs → Provider executables**, enter an absolute path to a trusted executable, without arguments or quotes. Save to run `--version` and refresh diagnostics and models. Expand **Executable path** to check the resolved symlink. Clear an override and save to return to [automatic lookup](../docs/configuration.md#providers). Existing processes keep running.
- **Auto-archive** controls the number of eligible sessions kept per working directory (1–1,000, default 5) and the minimum inactive hours (1–8,760, default 24). The next startup or hourly check uses the saved values. Pinned, running, queued, read-only and archived sessions are excluded. Lower limits may archive sessions sooner. Eligible archives are [permanently deleted](../docs/history-retention.md) after 30 days by default.
- Open **AI quotas** in the sidebar for all visible providers or use the remaining amount below the prompt for the current model. Refresh a single provider or retry failed requests in place. Shiori keeps each provider's last result and update time during refresh or failure. **Low** starts at 10%, with `<1%` for small positive values. **Exhausted** pauses sending and queue processing even when hidden. Expired or unavailable readings do not count as zero.
- Choose **System**, **Japanese** or **English** under **Settings → Display → Language**. Save, then quit and reopen Shiori to apply the language change. System uses the first Japanese or English locale in the desktop language list and defaults to English. Install a Japanese font such as `fonts-noto-cjk` if characters appear as boxes. Provider messages, commands and session names retain their original text.
- In **Settings → Display**, preview installed fonts and sizes (11–20 pt, default 13 pt). **Save** applies the font to conversation text, session titles and the editor. Timestamps and code previews scale with the size. Toolbar controls keep their size.
- In **Settings → Color themes**, choose a fixed theme or set a light and dark pair to follow your desktop. Search, filter by appearance, star favorites, browse recent choices or load Base16 YAML. The arrow keys preview colors in the main window. Shiori adjusts low-contrast text without altering the original palette. **Save** keeps the changes and matches native controls in Settings and dialogs to the saved light or dark appearance. Previewing or resetting a palette leaves native controls unchanged until Save. User CSS keeps its priority. Setting `GTK_THEME` leaves native controls under the desktop’s control. Leaving the page restores the saved colors.
- **Settings → Display → Desktop notifications** lets you choose approvals, task completion or failure, and new drafts separately. Each starts with your previous notification preference. Muting desktop notifications leaves unread markers, draft banners and iPhone delivery unchanged.
- Drafts autosave per session. Unsent input during a run stays in memory until the run ends. If the saved version changes or acknowledgement is lost, **Review** the saved draft and your edits before continuing. Check the queue and conversation before sending again. The client never retries a send automatically. If another client deletes the session, use **Recover draft** in the sidebar to copy unsaved text and images before closing.

### Keyboard

| Keys | Action |
| --- | --- |
| Ctrl+N / Ctrl+Shift+N | New session / add project |
| Ctrl+F, then ↑ or ↓ and Enter | Search and open a session |
| Escape | Move from the prompt to messages, then to the session list. Two quick presses work too. Escape dismisses a completion first. |
| J/K or ↓/↑ in the session list | Move between rows. Enter activates a session, group or Show more/fewer. I returns to the prompt. |
| H / L or ← / → | Fold or unfold a project or parent session. Left also moves to the group header. L or → opens messages on a session with no folded children. H in messages returns to the list. |
| Shift+H / Shift+L | Collapse children first, then groups, or expand in reverse order. The buttons beside search do the same. Search and archives are excluded. |
| /, G twice, Shift+G, Ctrl+U/D | Search, first row, last row or half a page in the sidebar |
| J / K, Ctrl+D / Ctrl+U | Scroll a line or half a page down / up with conversation focus |
| G twice / Shift+G | Start / end of the visible conversation |
| Shift+K / Shift+J | Previous / next prompt with conversation focus |
| I in the conversation | Return to the editor |
| Tab / Shift+Tab | Cycle between prompt, available provider/model/effort controls, sidebar and conversation. Tab accepts a completion first. |
| ↑ / ↓, Enter or Space in an option | Change the option or open its searchable picker |
| Ctrl+Shift+R / Ctrl+. / Ctrl+Shift+Delete | Rename / stop / archive the current session |
| Alt+← / Alt+→ | Back / forward through visited sessions |
| Alt+↑ / Alt+↓ | Previous / next prompt in the conversation |
| ↑ / ↓ in an empty editor | Recall sent prompts without saving a preview |
| Enter / Shift+Enter | Send or queue / insert a line break or continue a list |
| Shift+R in messages when idle | Choose a prompt to rewind |
| Ctrl+, / Ctrl+R / Ctrl+Q | Settings / refresh / quit |

With the sidebar or messages focused, press **/** to search, **N** for a new session, **Shift+N** to add a project, **B** to go back, **F** to go forward or **U** for the next unread session. Back, forward and next unread keep focus in the same pane. Search accepts a pasted full UUID. Escape cancels search and restores the previous focus.

Use **R** to rename, **X** to archive after confirmation, **Y** to copy the session reference (including the machine prefix when shown), and **P** to pin or unpin. In the sidebar these keys act on the focused session without opening it. They do nothing on group or Show more/fewer rows. In messages they act on the open session. Press **?** in either pane, including on group rows, to open the keyboard shortcuts menu for the focused pane.

Edit **Settings → Keyboard**, then **Save**. Configure the session list (`session_list`), conversation (`session_view`) and editor (`prompt_field`) independently. For example, `session_list.search /` and `session_view.search ctrl+j` give search a different key in each pane. Use `prompt_field.send ctrl+return` to change how you send a prompt.

Older maps automatically move `sidebar.*`, `messages.*` and `prompt.*` to the corresponding contexts. Each pane inherits `session.*` shortcuts except for keys already in use there. A custom sidebar search binding takes precedence in the list. The old default `sidebar.search /` yields to `session.search` when present.

**Restore defaults** changes only the draft. The first word names a context and action. A missing action or `none` disables its binding. Use one key for app and dialog actions. Separate other alternatives with spaces. Lines starting with `#` are comments.

Combine `ctrl`, `alt`, `super` or `shift` with a letter, digit, punctuation mark or a named key (`return`, `tab`, `esc`, `space`, `delete`, `backspace`, `plus`, arrows, `home`, `end`, `pageup`, `pagedown`). Use explicit `shift` for uppercase letters. Desktop shortcuts and input methods can take precedence. Native GTK text fields, dialogs and lists also keep their built-in editing and navigation keys.

## Core and local data

Quit the app before restoring [a manual preferences backup](../docs/cli.md#back-up-local-preferences). The Linux section covers display, built-in themes, notifications and provider and quota visibility. Custom key bindings and imported palettes remain local. Desktop backups use the current user’s GTK settings even with a separate `SHIORI_STATE_DIR`.

By default the app starts a private core over a socketpair. Closing the window stops runs owned by that core, with a confirmation if work is active. To use **Device Sharing** and keep runs alive with the window closed, connect the app to the systemd user service.

1. Finish active runs and quit Shiori. The private core and the daemon need the same lock.
2. If the user service is not installed, run `shiori daemon install` in a systemd user session. Check it with `shiori daemon status`.
3. In the same [state directory](../docs/privacy.md#local-state), set `daemon.enabled` to `true` in `local/config.json`. Preserve existing settings, including any other keys inside `daemon`. See the [example](../docs/configuration.md#desktop-connection).
4. Reopen Shiori. The sidebar should indicate a daemon connection.

`shiori daemon stop` temporarily stops the service. It stays enabled for the next login. To go back to the private core, finish all runs, quit the app, set `daemon.enabled` to `false`, run `shiori daemon uninstall` and reopen the app.

With the daemon enabled, Shiori connects to the same user's `ui.sock`, checks the state root and required capabilities, and asks the service manager to start a stopped daemon. Connection errors are shown in the window. Open **Settings → Device Sharing** in daemon mode to [pair computers](../docs/cli.md#connect-two-computers) or [connect an iPhone](../docs/iphone.md#pair-and-try-a-session).

- **Share This Computer** sets the name and one- or two-character [machine prefix](../docs/desktop.md). Turn on sharing and choose **Add Device** to show a QR code and copy a single-use URI. Closing the code window invalidates the unused code. **Allow** grants Full access to every current and future registered project. Check the [handoff prerequisites](../docs/cli.md#continue-on-another-computer) before enabling writes. Use **Limit access** for a scoped grant. Revoking a device cannot recall copied history.
- **Use Other Machines → Add Machine** accepts a URI and starts automatic history sync after approval. **Pull now** refreshes history. Expand **Computer details** to inspect the connection, change automatic sync or recover a saved handoff. **Remove** forgets the registration and keeps copied history.
- **iPhone Notifications** configures ntfy delivery. Restart the daemon after saving to apply the change.

In a new draft, choose the destination machine and project in the header. **New session** follows the selected remote draft or synced owner. The plus button on a local project always starts locally. Review the destination, permissions and prompt before running. Shiori saves the destination with the local draft and opens the synced conversation once the owner confirms sending. If the result is uncertain, check the owner before retrying. A removed or replaced registration requires an explicit destination choice.

The [state directory](../docs/privacy.md#local-state) follows `SHIORI_STATE_DIR`. Session pins in `local/pinned-threads.json` protect sessions from automatic archiving. Desktop preferences, including themes, project pins and keyboard bindings, live in `$XDG_CONFIG_HOME/shiori/desktop.json` (normally `~/.config/shiori/desktop.json`). Webhook secrets can use `secret-tool` and an unlocked Secret Service keyring. See [configuration](../docs/configuration.md#completion-webhooks).

## Test

On Ubuntu or Debian, add the test tools and run from the repository root:

```sh
sudo apt-get install desktop-file-utils dbus-x11 xvfb xauth xdotool xclip jq python3 fonts-dejavu-core
make -C linux test smoke
```

`test` runs vet, race-enabled tests of the Go state and presentation logic, and desktop entry validation. `smoke` builds the regular GTK executable, opens it under Xvfb and a private session bus, and drives it with a temporary home, state directory and fake provider. It covers explicit start and resume, keyboard focus, prompt recall across the initial six-turn limit, session search, links, saving on close and image paste. Native GTK objects use the regular build because the pinned bindings' weak-pointer dependency is incompatible with Go's race-build pointer checks. The virtual display does not exercise a Wayland compositor, a systemd user session or a physical iPhone.
