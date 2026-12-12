# Phase 0: agy ACP handshake

The installed agy ACP server answered an actual initialization request. No agy operation or permission mode has passed Phase 0; all remain manual. Initialization alone does not demonstrate a permission channel in use or post-approval isolation.

## Identity and invocation

- CLI and reported ACP agent version: `1.5.15`; platform: macOS arm64.
- Installed `agy` wrapper SHA-256: `a477d834149ce5b8e93c981b8cc2eef7b56175d2b09c5dadb5347559b8bb83d1`. It executes the installed arm64 Antigravity executable, SHA-256 `8097b24de18aba93324ee24d0d3f060906c58ba58562f4f1bd66f380906056a2`, and disables CLI auto-update.
- Command: `agy acp --disable-telemetry`, launched directly under existing host restrictions from a disposable working directory. The environment was cleared and supplied disposable HOME, SHIORI_STATE_DIR, XDG_STATE_HOME and TMPDIR, system-only PATH, `AGY_CLI_DISABLE_AUTO_UPDATE=true`, `OTEL_SDK_DISABLED=true`, and HTTP, HTTPS and ALL proxy settings pointing to an unused loopback port. No credentials were provided. No custom sandbox or host restriction was changed.
- The client sent exactly one newline-delimited JSON-RPC `initialize` request, protocol version 1, client name `shiori`, version `0.1.0`, with filesystem read/write and terminal client capabilities disabled. It sent no session, authentication, model, quota or prompt request. After receiving the response it terminated the process; exit status was 0.

## Response and limits

The actual response returned protocol version 1 and agent name `Antigravity ACP Server`, version `1.5.15`. It advertised session loading, resume, close, list and additional directories, image and embedded-context input, and authentication methods. Advertising authentication methods is not authentication; none was invoked.

No session was created, so the effective session permission mode and sandbox are unknown. There was no `session/request_permission`, decision, command, post-approval execution or canary. Provider binary identity and startup options alone cannot establish confinement, command identity, protected files, network, secret, socket, shell, script, hook or symlink behavior. The direct handshake did not exercise Shiori's ACP mediation. Accordingly there is no passing evidence record.

The proxy settings and disabled telemetry/update flags were precautions, not network monitoring or an OS-enforced proof that every external connection was impossible. The client configured no external endpoint and requested no external service; independent proof of zero network traffic was not collected.
