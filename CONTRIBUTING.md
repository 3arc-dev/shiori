# Contributing to Shiori

Use an issue for reproducible bugs or to discuss changes that affect workflows or compatibility. Include platform and Shiori version, the provider and CLI version when relevant, the steps to reproduce, and the expected and observed behavior. Use synthetic inputs and remove secrets, prompts, and project paths from screenshots and logs. Send vulnerability reports through the [security policy](SECURITY.md).

Keep pull requests focused. Describe the change, why it helps, and how you verified it. Update the relevant guide when behavior or commands change. Use English for documentation, comments, and application-supplied messages.

## Build and test

The Go core and CLI live under `cmd/shiori` and `internal/`. The Mac SwiftUI app lives under `macos/`, with the Swift models and transport interfaces shared with the `ios/` app.

```sh
mise exec -- go test ./...
swift test --disable-sandbox --package-path macos
mise exec -- ruby macos/build_app.rb
```

The tests use fake provider executables and in-process fixtures. For changes to the older TypeScript implementation, install the Node dependencies with `mise exec -- npm ci` and run `mise exec -- npm test` and `mise exec -- npm run typecheck`.

Set `SHIORI_STATE_DIR` to an empty directory when testing manually with throwaway state. Build and test from a separate clone before opening a change that affects setup. The [documentation index](docs/README.md) links to architecture and platform guides.
