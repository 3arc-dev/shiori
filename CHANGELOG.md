# Changelog

## Unreleased

**Before upgrading**, back up history and [check the rollout steps](docs/history-retention.md#operation). Archived history compression and physical deletion of eligible archives (normally after 30 days) now run by default. The first launch can purge expired archives. Downgrades after conversion or purge are unsupported.

## v0.1.0-alpha.1 — 2026-12-18

This first alpha is intended for developers who want to build Shiori from source and try it with their own coding agents. The [CLI quickstart](README.md#quickstart) works without an agent account.

[Install the CLI](README.md#install-the-alpha-cli) or [build the Mac app](README.md#build-the-macos-app).

### What to try

- Start a session with Codex, Claude Code, Grok Build, Pi, or Antigravity. Find past sessions from the keyboard and inspect tool activity in the Mac app.
- Hand a task to another provider in the same working directory. Quick Handoff passes recent turns without waiting for a summary. The original thread remains available.
- Create drafts, run agents, and inspect results as JSON from the Go CLI on macOS or Linux.
- Pair an iPhone with a Mac on the same Tailnet to follow sessions and respond to approval requests.
- Preview Mermaid diagrams locally on Mac and iPhone. Select a diagram to zoom and scroll.

### Limits and upgrade notes

- Source distribution only. Build the Mac app locally or use the CLI. There is no notarized Mac download or Linux desktop app.
- Commands and on-disk formats can change. Back up your [state directory](docs/privacy.md#local-state) before upgrading.
- Running prompts requires a configured agent. [Provider capabilities](docs/providers.md) vary, including interactive approvals and subsession support.
- Grok Build uses the unified `grok` 2.x CLI. Shiori keeps the `cursor` provider ID for existing history. If an old Cursor session cannot resume, use a handoff or start a new thread.

### Earlier development builds

- Unified reverse-DNS identifiers on `dev.3arc.shiori` (bundle IDs, the LaunchAgent label, the URL name, and the iOS keychain service). An existing macOS install keeps its previous bundle ID and is a separate app. `shiori daemon install` and `uninstall` remove a leftover LaunchAgent from the previous label. Pair the iPhone app again because the keychain service name changed.
- Documented alpha status, how to build the macOS app, and which platforms exist.
- Stated that issues and pull requests are written in English.
- Labeled migration and design notes that no longer match the tree.
