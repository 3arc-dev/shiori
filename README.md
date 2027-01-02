# Shiori · 栞

Shiori brings sessions from multiple coding agents together by project on macOS and Linux. Ask Codex to implement a change, hand it off to Grok Build for code review, and jump back to the original conversation. You can also follow progress from a paired iPhone.

**[Download the Quick Handoff demo (MP4, 40 seconds)](docs/videos/quick-handoff.mp4?raw=true)** · Illustrated walkthrough with a sample project · [English subtitles](docs/videos/quick-handoff.en.srt)

The name 栞 means *bookmark*. Built by a programmer who has spent 20 years writing code and still loves Vim, Shiori lets you find and reopen sessions from the keyboard. Shiori works with **Codex, Claude Code, Grok Build, Pi, and Antigravity** through the agent tools you already use.

**Alpha** · [Install v0.1.0-alpha.1](#install-the-alpha-cli) · [Try the CLI](#quickstart) · [Try Quick Handoff](#hand-off-a-change) · [Build the Mac app](#build-the-macos-app) · [Build the Linux app](linux/README.md) · [Connect two computers](docs/cli.md#connect-two-computers) · [Pair an iPhone](docs/iphone.md) · [Changelog](CHANGELOG.md)

Commands and stored data formats may change between alpha versions. Back up your [state directory](docs/privacy.md#local-state) before upgrading.

![Shiori on macOS showing a pinned project, Codex and Grok Build subsessions, and a Mermaid diagram alongside JavaScript](docs/images/macos-subsessions.jpg)

*Sample data from an offline demo. The pinned task model session has two subsessions. Codex illustrates how a task enters the list, and Grok Build reviews edge cases.*

## Install the alpha CLI

Shiori is distributed as source. On macOS or Linux with Go 1.27.5, check [GitHub Releases](https://github.com/3arc-dev/shiori/releases) for `v0.1.0-alpha.1`. If the tag is not available yet, use the [source quickstart](#quickstart) below.

```sh
go install github.com/3arc-dev/shiori/cmd/shiori@v0.1.0-alpha.1
shiori --version
```

Expect `v0.1.0-alpha.1`. If the shell cannot find `shiori`, add the directory from `go env GOBIN` to your `PATH`. If that setting is empty, use `$(go env GOPATH)/bin`.

**Before upgrading**, back up history and [check the rollout steps](docs/history-retention.md#operation). Archived history compression and physical deletion of eligible archives (normally after 30 days) now run by default. The first launch can purge expired archives. Downgrades after conversion or purge are unsupported.

## Quickstart

If you installed the CLI above, run just the last two commands in a sample project, using `shiori` in place of `./shiori`. For the desktop app, follow the [Mac](#build-the-macos-app) or [Linux](linux/README.md) build instructions.

On macOS or Linux, use Go 1.27.5 (the version used by this project) to build the CLI. You can create and inspect a draft without signing in to an agent. This example saves a draft locally and makes no model request.

```sh
git clone https://github.com/3arc-dev/shiori.git
cd shiori
go build -o ./shiori ./cmd/shiori
./shiori --version
./shiori draft --provider codex --cwd "$PWD" "What does this project do?"
./shiori list --json
```

The draft command prints a `shiori://thread/…` link. Look for the same session ID in the list. Open the draft in the [Mac app](#build-the-macos-app) or [Linux app](linux/README.md) if it uses the same state directory, or [run a prompt from the terminal](#build-the-cli).

## Hand off a change

Sign in to Codex and the unified `grok` CLI (2.x) on your Mac. Shiori uses those CLI logins, so you don’t need to enter API keys in Shiori for this workflow.

Quick Handoff starts a new session in the same working directory. The receiving agent gets recent turns, Git status when available, and a reference to the local transcript. Check what you’re sharing before switching providers. [Handoff options](docs/cli.md#handoff)

1. In a sample task list project, send Codex “Add a function that returns only completed tasks.” Wait for Codex to finish.
2. Open **Session Actions (…)** in the session header, choose **Hand Off → Quick (use recent turns)**, then select **Grok Build** and a model.
3. Enter “Review this change without editing the code.” Choose **Start Quick Handoff**.
4. Read the review, then follow **Continued from** back to the Codex session. Both conversations remain available.

Shiori keeps history on your machine and has no Shiori cloud service or telemetry. Agents communicate with their providers, and optional notifications send data to the destinations you configure. [Privacy and network access](docs/privacy.md)

## Archive a group of sessions

On Mac, right-click a directory in the sidebar and choose **Archive All Sessions…**. For a registered project, choose **Archive All Sessions and Unregister…**. The count includes pinned sessions, subsessions and rows hidden by search or collapsed groups. **Unregister Project…** alone keeps sessions active.

On iPhone, press and hold a session in the Inbox and choose **Archive All Sessions…** for its project or directory. The project stays registered. From the [CLI](docs/cli.md#commands), use `shiori archive --project NAME` or `shiori archive --cwd DIR`.

Wait for running sessions and pending approvals to finish first. Read-only sessions and working files stay untouched. Archived sessions remain available until [retention cleanup](docs/history-retention.md).

## Fork a conversation on macOS and Linux

Choose **Fork from here** on Mac or **Fork from this reply** in a completed reply’s menu on Linux to try another direction. The sidebar opens a child draft with the conversation through that reply above a divider. Choose a provider and model, then send a new instruction. Both conversations use the same working files. Fork does not undo edits or commands.

For Codex replies with a recorded checkpoint, Shiori requests an independent Codex thread and checks its last turn before sending. Otherwise the new session receives the prompts and answers through the selected reply. For older replies without recorded settings, the draft defaults to the source session’s current settings.

If the text request exceeds 128 KiB, Shiori includes recent context and a path to the complete conversation text under `local/forks/`. This byte budget is independent of the model’s token limit. Earlier messages are available only if the agent can read the file. Check the destination before sending.

## Rewind a conversation on macOS and Linux

Choose **Rewind to here** on a previous prompt on Mac or **Rewind to this prompt** from a reply’s menu on Linux. You can also press Shift+R while the conversation has focus in an idle session. Use ↑ and ↓ to select a prompt, Return to select, or Escape to cancel. Shiori puts that prompt and its attachments back in the editor and hides everything from that prompt onward in the same session. You can change the current provider and model before sending.

Choose **Undo rewind** above the editor to restore the conversation and your previous draft. Sending commits the replacement and ends undo. The original events remain in the history log. Existing forks and working files stay unchanged.

Shiori uses a matching Codex checkpoint when available. Otherwise it starts a fresh session with the conversation before the selected prompt, subject to the same text limit as Fork. Rewinding to the first prompt starts with no previous conversation.

## Review changes on macOS

In a local session, choose **Review** (the speech bubble in the toolbar) to open the right pane. **Uncommitted** compares the working tree against HEAD. **Branch** shows changes since the merge base of **Base** and **Target**. Choose local or remote branches, or keep **Working tree** as the target to include uncommitted edits. Both working tree views include untracked files unless Git ignores them. Scroll through the files or use the file count menu to jump to a diff. Refresh after edits. To review a text file from the conversation, open its link first and choose **Review → File**.

Click a line number to comment, then Shift-click another line to select a range. Removed lines use the old line numbers. Use the bubble beside the filename for a file comment. Write general instructions directly in the prompt. The comment count opens all notes for editing. Notes stay with the session and working directory while the window is open. **Add to prompt** moves them into the existing draft for you to check and send. It does not post to a forge.

## Platforms

| Platform | Status | Notes |
| --- | --- | --- |
| macOS app | Available | SwiftUI app. This is the primary desktop UI. Build it from source; there is no notarized download. |
| CLI | Available | Go binary under `cmd/shiori`. Shares the desktop app's state directory on macOS and Linux. |
| iPhone app | Source build | SwiftUI app under `ios/`. Connects to a Mac or Linux computer running the Shiori daemon over Tailscale or an [opt-in LAN connection](docs/iphone.md#lan-setup). |
| Linux desktop app | Source build | [GTK4 app](linux/README.md) with the same local Go core and optional user daemon. |

The Mac and iPhone apps preview fenced `mermaid` diagrams locally. The [Linux app](linux/README.md#build-and-run) can also render them with WebKitGTK 6 and Python GObject bindings. On either desktop, click a diagram to enlarge it. On iPhone, tap to zoom and scroll. Expand **Mermaid source** to read or copy the code. If rendering fails, the code stays visible.

The Go core is the current implementation. `src/`, `bin/`, and `npm start` are the older TypeScript browser app, kept so its tests and migration path still run. For new installations, build the native desktop app or the Go CLI. [Legacy specification](SPEC.md)

## Requirements

To build the Mac app on macOS 14 or later:

- Swift 6 (the Mac app is a Swift package)
- Go 1.27.5, the version pinned in `mise.toml` and `go.mod` ([mise](https://mise.jdx.dev/) selects it)

On Linux, the [GTK4 desktop app](linux/README.md) also requires GTK 4.14 or later, a C compiler, Make and pkg-config. Build both binaries with `make -C linux` and open `./linux/build/bin/shiori-gtk`.

To run a prompt, install and sign in to at least one [supported agent](docs/configuration.md#providers).

The iPhone app additionally needs Xcode, XcodeGen, and an Apple development signing identity. See [iPhone setup](docs/iphone.md).

## Build the macOS app

If you already cloned Shiori in the quickstart, skip the clone and start in the existing `shiori` directory.

`macos/build_app.sh` is the supported way to produce the app. It compiles the SwiftUI executable with `swift build -c release`, builds the Go core, and places that binary at `shiori.app/Contents/Resources/bin/shiori`. The script writes `macos/build/shiori.app` and ad-hoc signs it (`codesign --sign -`). It does not set a development team and does not notarize. macOS may ask you to approve the app before it opens.

```sh
git clone https://github.com/3arc-dev/shiori.git
cd shiori
mise trust
mise install
mise exec -- macos/build_app.sh
open macos/build/shiori.app
```

Without mise, put Go 1.27.5 and Swift 6 on `PATH` and run `macos/build_app.sh`.

To replace `/Applications/shiori.app` (this rebuilds, stops a running copy, and restarts the daemon if it was loaded):

```sh
./scripts/install-mac.sh
```

For UI-only changes, run `./scripts/install-mac.sh --frontend-only`. This rebuilds and reopens the GUI with the installed core, leaving the daemon and its sessions running. If the GUI owns a standalone core, finish its runs and quit the app first. Use the full install for core or protocol changes.

With the session list or conversation focused, press **Shift+n** to register a project and its working directory. With the project selected, press **n** to start a session. Choose an agent, enter a prompt, and press **Enter** to send it. Press **Esc** to leave the prompt, then **/** to find existing sessions.

When you send or queue a message, it appears in the conversation with a clock icon. You can type the next message immediately. Send stays disabled until the request finishes. If submission fails, the app restores the original message and attachments above any new input. Review both before retrying.

## Build the CLI

The Mac app includes its own CLI. Scripts can create drafts, start runs, wait for results, and read JSON. From a source checkout, build a standalone copy with the following command, or use the binary from the quickstart.

```sh
go build -o ./shiori ./cmd/shiori
./shiori doctor --json
```

To start a separate run with Grok Build in ask mode, use the following command. This sends a prompt to the agent.

```sh
./shiori run --provider grok --permission-mode cursor_ask "Summarize this repository."
```

`draft` and `run` accept `--permission-mode MODE` using the same provider-specific names as the app. Omit it to retain the provider default or the existing session setting. Use `--provider grok` for Grok Build (formerly Cursor). Shiori runs the unified `grok` CLI (2.x) and keeps `cursor` as the provider ID for saved sessions and scripts. Grok Build modes are `inherit`, `cursor_ask`, `cursor_plan`, `cursor_sandbox`, and `cursor_force`. `shiori --help` lists the commands and options. The [CLI reference](docs/cli.md) explains behavior, defaults, and examples.

`shiori doctor` reports the executable paths and versions used for supported providers. It checks the daemon's environment when the daemon is running; otherwise it identifies the results as local to the CLI's environment. Use `shiori doctor --json` for structured output, or inspect and refresh the same information in the Mac app's settings.

In Mac settings, click **Save** in each edited section to apply changes. Closing settings discards unsaved edits. Pairing and revoking devices are separate actions.

On Mac, answer requests in the selected session. In a popup, **Allow** or **Deny** answers the current request. Choose **Open** to review all options or **Close** to leave the request pending. To change rules for future requests, use the approval history in **Settings → Auto-approval**.

Use **Settings → Auto-approval** on the Mac to edit command rules, choose a reviewer from the session model picker, and test a command without running it. Session review is off by default. Enabling it sends eligible commands and policy notes to the selected provider and can authorize execution outside the original sandbox. Read the [scope and limitations](docs/configuration.md#model-assisted-approval-settings) before granting consent.

## Documentation

- [Mac app and keyboard shortcuts](docs/desktop.md)
- [Linux app and keyboard shortcuts](linux/README.md)
- [CLI, bot automation, and local MCP](docs/cli.md)
- [Pair computers, sync history and run sessions remotely](docs/cli.md#connect-two-computers)
- [Build and pair the iPhone app](docs/iphone.md)
- [Providers, permissions, and notifications](docs/configuration.md)
- [Data storage and network access](docs/privacy.md)
- [Documentation index](docs/README.md)

User-facing guides are in English. Design notes under `docs/` record plans and can lag the code; the index marks which files those are.

## Contributing

See [Contributing](CONTRIBUTING.md) for setup, tests, and bug reports. Issues and pull requests are written in English. See the [security policy](SECURITY.md) for vulnerability reports.

Shiori is released under the [MIT License](LICENSE). Go module dependencies are listed in `go.mod` and are not vendored in this repository.
