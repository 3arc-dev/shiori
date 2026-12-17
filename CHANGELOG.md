# Changelog

## Unreleased

### v0.1.0-alpha.1 (planned)

This first alpha is intended for developers who want to build Shiori from source and try it with their own coding agents. The [CLI quickstart](README.md#quickstart) works without an agent account.

#### Install the CLI after the tag is published

With Go 1.27.5 on macOS or Linux, make sure the Go bin directory is on your PATH, then run the following commands.

```sh
go install github.com/3arc-dev/shiori/cmd/shiori@v0.1.0-alpha.1
shiori --version
shiori --help
shiori doctor --json
```

#### What to try

- Start a session with Codex, Claude Code, Grok Build, Pi, or Antigravity. Find past sessions from the keyboard and inspect tool activity in the Mac app.
- Hand a task to another provider in the same working directory. Quick Handoff passes recent turns without waiting for a summary. The original thread remains available.
- Create drafts, run agents, and inspect results as JSON from the Go CLI on macOS or Linux.
- Pair an iPhone with a Mac on the same Tailnet to follow sessions and respond to approval requests.
- Preview Mermaid diagrams locally on Mac and iPhone. Select a diagram to zoom and scroll.

#### Limits and upgrade notes

- Source distribution only. Build the Mac app locally or use the CLI. There is no notarized Mac download or Linux desktop app.
- Commands and on-disk formats can change. Back up your [state directory](docs/privacy.md#local-state) before upgrading.
- Running prompts requires a configured agent. [Provider capabilities](docs/providers.md) vary, including interactive approvals and subsession support.
- Grok Build uses the unified `grok` 2.x CLI. Shiori keeps the `cursor` provider ID for existing history. If an old Cursor session cannot resume, use a handoff or start a new thread.

#### Earlier development builds

- Unified reverse-DNS identifiers on `dev.3arc.shiori` (bundle IDs, the LaunchAgent label, the URL name, and the iOS keychain service). An existing macOS install keeps its previous bundle ID and is a separate app. `shiori daemon install` and `uninstall` remove a leftover LaunchAgent from the previous label. Pair the iPhone app again because the keychain service name changed.
- Documented alpha status, how to build the macOS app, and which platforms exist.
- Stated that issues and pull requests are written in English.
- Labeled migration and design notes that no longer match the tree.
