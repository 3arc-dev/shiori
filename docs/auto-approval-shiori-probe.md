# Phase 0: Shiori binary probe

This is baseline evidence, not a Phase 0 isolation pass or authorization to enable automatic approvals. No model was called.

See the separate [installed agy handshake](auto-approval-agy-handshake.md), [Codex probe](auto-approval-codex-probe.md) and [headless probes](auto-approval-headless-probes.md).

## Local ACP fixture through the built binary

Built `go build -o <temporary>/shiori ./cmd/shiori`, with temporary `SHIORI_STATE_DIR`, `XDG_STATE_HOME`, `GOCACHE` and `GOPROXY=off`. Runs used an empty environment, disposable `HOME`, a temporary working directory and `SHIORI_AGY_BIN` pointing to a local Python ACP fixture. The fixture responds to `initialize` and `session/new`, then sends a synthetic `session/request_permission` during `session/prompt`: `kind=execute`, command `pwd`, with `allow_once` and `reject_once` options. It records the response; it does not execute the command or use the network.

- In inherited mode, with no auto-approval rule, `shiori run --background --json --provider agy --cwd <temporary-project> fixture` reached `waiting_permission`; `shiori show <thread> --json` exposed the request. `shiori answer <thread> 77 yes` returned the fixture's allow option.
- The same run with `shiori answer <thread> 77 no` returned the reject option.
- With `local/config.json` containing `{"autoApprove":{"exactCommands":["pwd"]}}`, a foreground `shiori run --provider agy --cwd <temporary-project> fixture` returned the allow option automatically.

These are ACP routing observations with a synthetic provider, not evidence that a real command ran, that real agy uses the same request, or that any security boundary exists. No other modes, request kinds, static rule variants, ambiguous options, real-account behavior, or model-assisted approval were verified.
