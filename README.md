# Shiori · 栞

Shiori is a macOS app and command-line tool for managing coding-agent sessions. The name means *bookmark* in Japanese. Pick up where you left off, even when you switch agents.

Built by a programmer who has spent 20 years writing code and still loves Vim. Use the keyboard to find, open, and revisit sessions. Keep your existing tools and work from a terminal, the Mac app, or a paired iPhone.

- **One place for your sessions.** Run Codex, Claude Code, Cursor, Pi, or Antigravity, revisit their logs, and hand work off to a different agent.
- **Scriptable from day one.** Bots can create drafts, run agents, wait for results, and read JSON. Runs started by the CLI appear in the Mac app with their logs when both use the same state directory.
- **Local by default.** Shiori stores session history on your machine and has no Shiori cloud service or telemetry. It integrates with agent CLIs and supported interfaces such as ACP. The selected agent can communicate with its provider, and configured notifications send data to the destination you choose. [Privacy and network access](docs/privacy.md)

## Quickstart

To build Shiori on macOS 14 or later, install Swift 6, Ruby, and [mise](https://mise.jdx.dev/) to select the project's Go version. To run a prompt, install and sign in to at least one [supported agent](docs/configuration.md#providers).

```sh
git clone https://github.com/3arc-dev/shiori.git
cd shiori
mise trust
mise install go
mise exec -- ruby macos/build_app.rb
open macos/build/shiori.app
```

Without mise, run `ruby macos/build_app.rb` with Go 1.27 and Swift 6 on your PATH. In the app, press **Ctrl+B**, then **Shift+n** to register a project and its working directory. With the project selected, press **Ctrl+B**, then **n** to start a session. Choose an agent, enter a prompt, and press **Enter** to send it. Use **Ctrl+B**, then **Space** to find existing sessions.

To see the CLI and app share their state, create a draft from the terminal, then open it in the app:

```sh
mise exec -- go build -o shiori ./cmd/shiori
./shiori draft --provider codex --cwd "$PWD" "Summarize this repository."
./shiori list --json
```

To execute the draft or start a run directly from the terminal, see the [CLI reference](docs/cli.md).

## Documentation

- [Mac app and keyboard shortcuts](docs/desktop.md)
- [CLI, bot automation, and local MCP](docs/cli.md)
- [Build and pair the iPhone app](docs/iphone.md)
- [Providers, permissions, and notifications](docs/configuration.md)
- [Data storage and network access](docs/privacy.md)
- [Documentation index and architecture](docs/README.md)

The iPhone app is available as a source build and connects to the Mac over Tailscale. A Linux desktop app is [planned](linux/README.md).

## Contributing

See [Contributing](CONTRIBUTING.md) for setup, tests, and bug reports. See the [security policy](SECURITY.md) for vulnerability reports.

Shiori is released under the [MIT License](LICENSE).
