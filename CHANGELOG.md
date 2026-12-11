# Changelog

Shiori is alpha and has no tagged releases. Until a version is tagged, the commit history is the changelog.

## Unreleased

- Unified reverse-DNS identifiers on `dev.3arc.shiori` (bundle IDs, the LaunchAgent label, the URL name, and the iOS keychain service). An existing macOS install keeps its previous bundle ID and is a separate app. `shiori daemon install` and `uninstall` remove a leftover LaunchAgent from the previous label. Pair the iPhone app again because the keychain service name changed.
- Documented alpha status, how to build the macOS app, and which platforms exist.
- Stated that issues and pull requests are written in English.
- Labeled migration and design notes that no longer match the tree.
