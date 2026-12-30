# Shiori documentation

Start with the [macOS](../README.md#build-the-macos-app) or [Linux](../linux/README.md) instructions to build the app and create your first draft.

## Use Shiori

- [Mac app and keyboard shortcuts](desktop.md)
- [Linux desktop app and keyboard shortcuts](../linux/README.md)
- [CLI and automation reference](cli.md)
- [Watch local session events](cli.md#watch-local-session-events)
- [Build and pair an iPhone](iphone.md)

## Configure Shiori

- [Providers, permissions, quotas, and notifications](configuration.md)
- [Mirror desktop settings alongside history](settings-sync.md)
- [Provider interfaces and protocols](providers.md)
- [Privacy, data storage, and network access](privacy.md)
- [Security reporting](../SECURITY.md)

## Develop Shiori

- [Contributing and testing](../CONTRIBUTING.md)
- [Legacy TypeScript specification](../SPEC.md) for the older browser app under `src/` and `bin/`

## Design notes

- [Release and self-update proposal](release-and-update.md)
- [Daemon-first CLI runs](cli-daemon-run.md)

These files record plans and migration notes. They are not the user guide. Where they disagree with the README, the CLI reference, or the code, follow the code. In particular, [Go migration design](go-rewrite-design.md) still describes an older Antigravity launch rule that the tree does not implement.

- [Native core and storage design](go-rewrite-design.md)
- [Go core and native UI protocol](go-ui-contract.md)
- [iPhone remote access design](ios-remote-design.md)
- [iPhone installer design](ios-install-design.md)
- [Multi-machine sessions design](multi-machine.md)
- [Approval insight design](approval-insight.md)
- [Model-assisted approval design](auto-approval.md)
- [Danger scores for automatic approval](approval-danger.md)
- [Approval coverage and suggestion safety](approval-policy-design.md)
- [Session review for routine shell output](approval-shell-p1.md)
- [Routing shell requests to session review](approval-shell-routing.md)
- [Subsession design](subsession-design.md) and [verification](subsession-implementation-review.md)
- [Session list and conversation design refresh](design-refresh-design.md)
- [Keyboard navigation](keyboard-navigation-design.md), [macOS session list navigation](sidebar-keyboard.md), [message visibility](message-visibility-design.md), and [file previews](file-preview-design.md)
- [App benchmarks](app-benchmarks.md)
