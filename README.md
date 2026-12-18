# Shiori · 栞

Shiori is a local run manager for coding-agent sessions. The name means *bookmark* in Japanese. Pick up where you left off, even when you switch agents.

Built by a programmer who has spent 20 years writing code and still loves Vim. Use the keyboard to find, open, and revisit sessions. Keep your existing tools and work from a terminal, the Mac app, or a paired iPhone.

**Status: alpha.** Commands, on-disk state, and the apps may change incompatibly before a stable release. There are no version tags yet. Pin a commit if you need a fixed snapshot.

- **One place for your sessions.** Run Codex, Claude Code, Grok Build, Pi, or Antigravity, revisit their logs, and hand work off to a different agent.
- **Scriptable from day one.** Bots can create drafts, run agents, wait for results, and read JSON. Runs started by the CLI appear in the Mac app with their logs when both use the same state directory.
- **Local by default.** Shiori stores session history on your machine and has no Shiori cloud service or telemetry. It integrates with agent CLIs and supported interfaces such as ACP. The selected agent can communicate with its provider, and configured notifications send data to the destination you choose. [Privacy and network access](docs/privacy.md)

The Mac and iPhone apps preview fenced `mermaid` diagrams locally. On Mac, click a diagram to open a movable, resizable window alongside the conversation. On iPhone, tap to zoom and scroll. Expand **Mermaid source** to read or copy the code. If rendering fails, the code stays visible.

## Platforms

| Platform | Status | Notes |
| --- | --- | --- |
| macOS app | Available | SwiftUI app. This is the primary desktop UI. Build it from source; there is no notarized download. |
| CLI | Available | Go binary under `cmd/shiori`. Shares the Mac app's state directory. Also builds on Linux. |
| iPhone app | Source build | SwiftUI app under `ios/`. Connects to a Mac running the Shiori daemon on the same Tailnet. |
| Linux desktop app | Planned | Not in this repository. There is no GTK target. See [linux/README.md](linux/README.md). |

The Go core is the current implementation. `src/`, `bin/`, and `npm start` are the older TypeScript browser app, kept so its tests and migration path still run. New use should follow the Mac app and the Go CLI below. [Legacy specification](SPEC.md)

## Requirements

To build the Mac app on macOS 14 or later:

- Swift 6 (the Mac app is a Swift package; Xcode is not required for this app)
- Ruby (the build script)
- Go 1.27.5, the version pinned in `mise.toml` and `go.mod` ([mise](https://mise.jdx.dev/) selects it)
- At least one [supported agent](docs/configuration.md#providers), installed and signed in, before you can run a prompt

The iPhone app additionally needs Xcode, XcodeGen, and an Apple development signing identity. See [iPhone setup](docs/iphone.md).

## Build the macOS app

`macos/build_app.rb` is the supported way to produce the app. It compiles the SwiftUI executable with `swift build -c release`, builds the Go core, and places that binary at `shiori.app/Contents/Resources/bin/shiori`. The script writes `macos/build/shiori.app` and ad-hoc signs it (`codesign --sign -`). It does not set a development team and does not notarize. macOS may ask you to approve the app before it opens.

```sh
git clone https://github.com/3arc-dev/shiori.git
cd shiori
mise trust
mise install
mise exec -- ruby macos/build_app.rb
open macos/build/shiori.app
```

Without mise, put Go 1.27.5, Swift 6, and Ruby on `PATH` and run `ruby macos/build_app.rb`.

To replace `/Applications/shiori.app` (this rebuilds, stops a running copy, and restarts the daemon if it was loaded):

```sh
./scripts/install-mac.sh
```

In the app, press **Ctrl+B**, then **Shift+n** to register a project and its working directory. With the project selected, press **Ctrl+B**, then **n** to start a session. Choose an agent, enter a prompt, and press **Enter** to send it. Use **Ctrl+B**, then **Space** to find existing sessions.

## Build the CLI

The CLI is a separate Go binary. The Mac build above already embeds one in the app bundle. Build another copy when you want `shiori` on `PATH`:

```sh
mise exec -- go build -o shiori ./cmd/shiori
./shiori draft --provider codex --cwd "$PWD" "Summarize this repository."
./shiori run --provider cursor --permission-mode cursor_ask "Summarize this repository."
./shiori list --json
./shiori doctor
```

`draft` and `run` accept `--permission-mode MODE` using the same provider-specific names as the app. Omit it to retain the provider default or the existing thread setting. Use `--provider grok` for Grok Build (formerly Cursor). Shiori runs the unified `grok` CLI (2.x) and keeps `cursor` as the provider ID for saved sessions and scripts. Grok Build modes are `inherit`, `cursor_ask`, `cursor_plan`, `cursor_sandbox`, and `cursor_force`. `shiori --help` lists the commands and options. The [CLI reference](docs/cli.md) explains behavior, defaults, and examples.

`shiori doctor` reports the executable paths and versions used for supported providers. It checks the daemon's environment when the daemon is running; otherwise it identifies the results as local to the CLI's environment. Use `shiori doctor --json` for structured output, or inspect and refresh the same information in the Mac app's settings.

In Mac settings, click **Save** in each edited section to apply changes. Closing settings discards unsaved edits. Pairing and revoking devices are separate actions.

Use **Settings → Auto-approval** on the Mac to edit command rules, choose a reviewer from the session model picker, and test a command without running it. Session review is off by default. Enabling it sends eligible commands and policy notes to the selected provider and can authorize execution outside the original sandbox. Read the [scope and limitations](docs/configuration.md#model-assisted-approval-settings) before granting consent.

## Documentation

- [Mac app and keyboard shortcuts](docs/desktop.md)
- [CLI, bot automation, and local MCP](docs/cli.md)
- [Build and pair the iPhone app](docs/iphone.md)
- [Providers, permissions, and notifications](docs/configuration.md)
- [Data storage and network access](docs/privacy.md)
- [Documentation index](docs/README.md)

User-facing guides are in English. Design notes under `docs/` record plans and can lag the code; the index marks which files those are.

## Contributing

See [Contributing](CONTRIBUTING.md) for setup, tests, and bug reports. Issues and pull requests are written in English. See the [security policy](SECURITY.md) for vulnerability reports.

Shiori is released under the [MIT License](LICENSE). Go module dependencies are listed in `go.mod` and are not vendored in this repository.
