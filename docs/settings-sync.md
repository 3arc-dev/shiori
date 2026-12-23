# Mirror desktop settings alongside history

One source computer can supply selected preferences to several desktops. The mirror reads the source during a [history pull](cli.md#pull-history-from-another-computer). It never pushes changes back. Every supplied field wins over edits on the mirror at the next pull, subject to the protections below. This avoids clock comparisons, conflict records and relaying a third computer's settings.

## Set up a mirror

1. [Pair the mirror with the source](cli.md#remote-targets). Read-only scope is sufficient. On the mirror, run `shiori remote targets --json` and locate the target name and its `deviceId`. Confirm the corresponding device on the source with `shiori remote devices`. Use the device ID, never a pairing code or bearer token.
2. Create `local/settings-sync.json` under each computer's own state directory. Substitute the same device ID for both placeholders. The source can list multiple unique device IDs. The mirror must select exactly one target.

On the source:

```json
{"shareWith":["<device ID>"]}
```

On the mirror:

```json
{"source":"lab","deviceId":"<device ID>"}
```

3. Run `shiori remote sync lab now` on the mirror. For scheduled pulls, use `shiori remote sync lab on`. The regular five-minute poll detects settings edits without new history. A manual pull still mirrors preferences when scheduling is off. Quit and reopen the Mac app to reload cached preferences.
4. To stop sharing or receiving, remove the corresponding policy file. Previously copied values stay in place. Re-pairing requires a new device ID. There is no enrollment through a peer request or manual backup.

**Optional auto-archive.** Add `"autoArchive":true` to both objects only if the mirror should adopt the source's inactivity thresholds. Lower thresholds can archive local sessions earlier and eventually expose them to the existing expiration sweep. Pins and the deletion schedule remain local.

A missing policy disables the feature. Invalid JSON, duplicate keys or IDs, unknown fields, nulls, malformed IDs and combining both roles disable the policy. Keep one active state directory per macOS user for this feature. Changing `SHIORI_STATE_DIR` does not isolate the app's UserDefaults.

## Portable fields

Use the [manual backup](cli.md#back-up-local-preferences) names below. Each row lists the complete set of allowed leaves for that purpose. Never serialize a preferences domain, configuration subtree, file, or session object.

| Purpose | Allowed fields | Validation and application |
| --- | --- | --- |
| Language and type | `macOS.uiLanguage`, `macOS.fontSize`, `macOS.fontFamily` | System, English or Japanese using the backup enum. Integer 11–20. Empty family selects the system font. For sync, allow only a fixed set of public families (initially Menlo, Monaco and Helvetica Neue), installed at both ends. No custom font names or font inventory. |
| Color | `macOS.themeMode`, `macOS.dark`, `macOS.light`, `macOS.fixed` | One group. Automatic or fixed mode and built-in theme IDs only. Skip the group when a local selection uses an imported theme. Merge into the existing theme data, preserving imports, favorites, recent items and other local fields. |
| Shortcuts | `macOS.sessionShortcutPrefix` | One uppercase ASCII letter. |
| Desktop alerts | `macOS.notifyCompletion`, `macOS.notifyDraft`, `macOS.notifyPermission` | Independent booleans. These select local alerts, including alerts for pending approvals. They never answer a request, change OS authorization or enable forwarding. |
| Display | `macOS.hiddenQuotaTools` | A unique list of known backup tool IDs. An empty list shows all tools. |
| Auto-archive | `autoArchive.keep`, `autoArchive.hours` | One inseparable pair of integers, 1–1000 and 1–8760 respectively. Require both PCs' archive opt-in. Use the existing archive schedule. Never invoke archive, sweep or deletion from sync. |

Each ungrouped leaf is independent. Preserve explicit false, empty strings where allowed and empty lists. A missing field makes no change. To propagate a reset, save the explicit default. Removing a preference outside the app does not broadcast a deletion. Unsupported local font families and theme selections stay private and block replacement of their respective groups. Linux can exchange the archive pair. It skips Mac groups without writing desktop defaults or relaying those groups.

### Decisions on excluded candidates

- **Models and providers.** `shiori.lastModelSettings.v1` contains `permissionMode` alongside provider, model, effort and fast mode. Recent and custom model IDs may identify private deployments. Even `hiddenProviders` feeds `AppStore.sessionProviders` and can change the provider chosen for a new session. Keep all of these local, including catalogs, CLI paths and disabled providers. A future display-only model preference would need a separate closed vocabulary and evidence that it cannot affect routing or execution.
- **Approvals.** Exclude all global and project rules, exclusions, default and remembered permission modes, sandbox options, judge configuration, model, prompts, credentials, consent, decisions and audit data. Never merge rule lists, even by intersection. Dropping an exclusion can broaden permission. The sole approval-related field above controls an alert.
- **Machine and private state.** Exclude daemon settings, environments, paths, projects, remote execution and inheritance flags, pairings, scopes, endpoints, mobile notifications, webhooks, credentials and references, tokens, local pins, drafts, window state, archive retention and every unlisted field. No generic map of extras. Never use a peer string as a defaults key, command, path or URL.

## Implementation and limits

- The HTTPS-only `HistorySyncService.GetPreferences` is a read with no request fields. The gateway checks the grant, uses the revocable history transfer slot and checks the authenticated caller against the source policy before sampling and again before returning the snapshot. Removing the device or withdrawing archive sharing during sampling discards that response. The source read has a five-second timeout. An overlapping transfer can return busy. No peer can select a file or defaults suite.
- Pull once after the history pass, including empty passes and history gaps, unless canceled, unpaired or out of time. Use a dedicated Connect client with a 64 KiB limit on the encoded protobuf response and a ten-second timeout within the overall pull. Reject self-pairs and noncanonical machine IDs. Recheck the target registration and local policy before applying. Release the registration lock before reacquiring the sync manager mutex.
- The snapshot uses the backup JSON shape. Strict JSON validation rejects duplicate names and malformed data. Both sides use the manual backup validators and a separate sync allowlist. A new backup key does not become portable automatically. Reject an invalid snapshot before writing anything. Never run the import command on a peer response. The append-only history schema is unchanged.
- On Mac, inspect saved defaults without replacing invalid values with implicit defaults. Protect imported or unreadable theme groups and missing or private fonts. Only changed keys go to the fixed defaults script. The writer compares the current font family and theme selections with the inspected values and skips either group if it changed. It merges theme selections into the latest local theme. UserDefaults offers no atomic compare-and-set, so an edit concurrent with the final write can still race. Mac defaults are independent of the archive lock. While the app is open, cached themes and visibility can be stale and local saves may temporarily override the mirror. The next pull reapplies the source. The app refreshes approval message language on launch. Headless sync leaves `local/approval-language` alone.
- The core and Mac settings editor coordinate archive writes with `local/locks/config.lock`. A malformed or extended destination archive file is preserved. Each store is written separately. A partial failure is retried by the next normal pull. No revision or pending record is required.
- Settings failures, including unsupported peers and denied sharing, produce fixed warnings in the core log. History status and imported counts describe history alone. Removing enrollment or revoking access prevents future pulls and cannot retract data already delivered.

## Verification

Run `mise exec -- go test ./internal/cli -run TestPreferenceMirrorHTTPS -count=1` on macOS. The test starts a real loopback TLS gateway with read-only pairing, two independent state roots and two disposable defaults suites. It checks enrollment, zero-batch updates, local-only preferences and archive opt-in. Never point this test at the normal app suite.
