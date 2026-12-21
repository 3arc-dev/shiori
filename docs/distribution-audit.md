# Apple distribution audit

Static review of main at `6afe711`, 2026-12-22. No signing account, release archive, Apple upload or review result was inspected. Push notifications are out of scope.

**Recommended first release:** distribute the full Mac app directly with Developer ID and test the iPhone client through TestFlight. The Mac App Store requires a decision about where agents run. A remote-only Mac client would avoid most local execution constraints, at the cost of requiring a separate host.

| Channel | First gates | Evidence still needed |
| --- | --- | --- |
| Direct Mac | M1, L1 | Signed and notarized download on a clean Mac |
| Mac TestFlight | A1, M1 (shared checks), M2, E1, L1 | Validate the actual sandboxed app and helper with App Store Connect. Use a notarized direct beta if preserving local execution. |
| Mac App Store | Mac beta gates plus M3, P2, R1–R2 | Sandbox workflow tests and review access |
| iPhone TestFlight | A1, P1, E1, I1, I2 (Fix for multi-host distribution), L1 | Physical device tests and R1 for external beta review |
| iPhone App Store | iPhone beta gates plus P2 and R2 | Complete disclosures and review the production experience |

**Blocked** means the current artifact lacks a required property. **Fix** means a release task or design change is needed. **Verify** marks a conditional risk or a fact outside the repository. Beta review and final approval are separate decisions. See [TestFlight](https://developer.apple.com/testflight/) and the [App Review Guidelines](https://developer.apple.com/app-store/review/guidelines/) (section numbers below).

## Mac execution and packaging

### M1 — Blocked · Mac packaging and Developer ID

`macos/build_app.rb` signs the entire bundle ad hoc with `--deep --sign -`. It copies the Swift executable to Contents/MacOS and builds a CGO-disabled Go executable into Contents/Resources/bin/shiori. There is no Developer ID identity, hardened runtime, secure timestamp or notary submission in that path. Pending [#110](https://github.com/3arc-dev/shiori/pull/110) replaces `macos/build_app.rb` with `macos/build_app.sh`. Recheck the script after it lands.

**All Mac channels, including TestFlight and the Mac App Store.** Place the helper in a standard code location such as Contents/Helpers and adjust discovery in `macos/Sources/ShioriCore/ServerProcess.swift`. Resources is a double-sealing risk, not an independently proven rejection. Sign nested code first and the app last using the channel's signing identity. Verify nested signatures, Mach-O dependencies and entitlements. On each signed build, launch the helper and provider CLIs, reconnect to the daemon and verify that JIT is unnecessary and library validation remains enabled. Provider CLIs run as separate processes.

**Direct distribution only.** Use Developer ID Application, hardened runtime and secure timestamps. Submit the release container with notarytool, inspect the log, staple and validate the ticket, then test a quarantined download with Gatekeeper, pairing, CLI launch and upgrades. Manual signed replacement is sufficient. Sparkle is optional for direct distribution and prohibited for store updates (§2.4.5).

Sources: [Notarization requirements](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution), [nested code and signing order](https://developer.apple.com/library/archive/technotes/tn2206/_index.html).

### M2 — Blocked · Mac App Store sandbox

The build supplies no App Sandbox entitlements. [App Sandbox](https://developer.apple.com/documentation/security/app-sandbox) is mandatory for the Mac App Store. Plan for sandbox validation on Mac TestFlight too ([reported upload error 90296](https://developer.apple.com/forums/thread/837879)). Direct Developer ID distribution does not require App Sandbox.

- `docs/privacy.md` and `internal/socketapi/socket.go` describe shared state under ~/.local/state/shiori or a custom root and filesystem sockets. A sandboxed GUI cannot assume access to the CLI's directory. Test container storage, explicit project selection, persisted security-scoped bookmarks and any watchers on reopened paths. A private socket pair in ServerProcess.swift is distinct from reaching an external daemon socket. An App Group can share data among provisioned components, without granting arbitrary project access.
- `internal/runner/launch.go`, ServerProcess.swift and `internal/judgekeys/keychain_darwin.go` rely on child processes, shell environment discovery, user-installed tools and /usr/bin/security. A bundled child inheriting the sandbox cannot restore arbitrary access to repositories, provider credentials or shell tools. Test real provider login, editing and tool execution. Check outgoing client and incoming server entitlements separately for the chosen roles. Opening a document in Finder is not evidence that subprocess execution works.

### M3 — Fix · Mac App Store service lifecycle

`internal/cli/daemon_darwin.go` writes to ~/Library/LaunchAgents and invokes launchctl. ServerProcess.swift can start the daemon. Rework install and persistence for a self-contained bundle, with explicit consent for login or continued execution after quit (§2.4.5(ii–iv)). Evaluate [SMAppService](https://developer.apple.com/documentation/servicemanagement/smappservice) if a helper remains. Verify clean install, quit, opt-out and removal. The build embeds the core and resources. Provider CLIs and logins are external prerequisites ([README](../README.md)). No mandatory first-launch code downloader was identified. Do not add one to work around store packaging.

## Submission and privacy

### A1 — Blocked · Store and TestFlight artifacts

`ios/project.yml` specifies dev.3arc.shiori.ios and [iPhone setup](iphone.md) describes development signing. The Mac script uses dev.3arc.shiori. Both set version 0.1.0 and build 1. No hard-coded production team was found. Registration and availability are unknown.

Enroll, register the explicit IDs under the intended team, create matching App Store Connect records and generate distribution archives with the correct signing identities and profiles. [TestFlight requires provisioning](https://developer.apple.com/documentation/technotes/tn3125-inside-code-signing-provisioning-profiles) even on Mac. Increment build numbers for subsequent uploads. Validate the Mac [category](https://developer.apple.com/documentation/bundleresources/information-property-list/lsapplicationcategorytype) missing from the script and both icon sets. The iPhone source icon is 1024 pixels wide without alpha. Check [current SDK requirements](https://developer.apple.com/support/upcoming-requirements/) at upload (Xcode 26 and iOS 26 SDK minimum at audit time, independent of the iOS 17 deployment target).

### P1 — Blocked · iPhone required reasons

No tracked PrivacyInfo.xcprivacy covers the app's own UserDefaults calls in `ios/Sources/Store/AppStore.swift` and `macos/Sources/ShioriShared/UILanguage.swift`. Include an app manifest in the generated target. Check CA92.1 for app-only preferences, then inspect the archive privacy report for other categories, including file timestamps and system uptime. Verify SDK manifests in the final bundle. SwiftProtobuf ships its own manifest, which cannot declare the app's reasons. The Mac script copies only two Shiori resource bundles. Check dependency resources separately. Apple's [required reason scope](https://developer.apple.com/documentation/bundleresources/describing-use-of-required-reason-api) does not list native macOS. See [reason codes](https://developer.apple.com/documentation/bundleresources/app-privacy-configuration/nsprivacyaccessedapitypes/nsprivacyaccessedapitypereasons) and [SDK requirements](https://developer.apple.com/support/third-party-SDK-requirements/).

### P2 — Fix · Both stores

[Privacy and data flow](privacy.md) documents local history, deletion markers, remote devices and providers. No in-app policy link was found. Publish an accessible policy, link it in both apps and App Store Connect, cover recipients, retention, deletion and consent withdrawal, and complete [App Privacy details](https://developer.apple.com/app-store/app-privacy-details/) per platform. Assess who can retain prompts, attachments, tool output and identifiers beyond servicing requests. User-owned storage alone does not establish developer collection. Absence of telemetry alone cannot establish a “Data Not Collected” label.

Under §§5.1.1–5.1.2, identify personal data shared with third-party AI and obtain explicit permission before sharing. Trace first sends, remote runs, handoffs and optional reviewers. The [reviewer consent](configuration.md#model-assisted-approval-settings) covers only one flow. Verify existing consent and close gaps before submission.

### E1 — Verify · Export compliance

`ios/Sources/Transport/HTTPTransport.swift` uses URLSession and Security trust evaluation. `internal/remotetls/tls.go` implements the server with Go TLS 1.3 and certificate generation. Answer [export compliance](https://developer.apple.com/help/app-store-connect/manage-app-information/overview-of-export-compliance/) separately before beta distribution. Check any documentation required for shipped non-OS crypto. Do not assume the same exemption or set ITSAppUsesNonExemptEncryption to false without classification.

## Review and device checks

### R1 — Fix · Review access

[Pairing](iphone.md) requires a reachable host on the same Tailnet and a short-lived code. A static QR screenshot will expire. Provide an isolated working environment with renewable pairing, synthetic projects, a safe agent and instructions to run, approve and inspect a Session. Supply credentials if login is needed. Arrange an approved full demo mode if access cannot be provided (§2.1). Test from outside the developer's network before external TestFlight review.

### R2 — Verify · Execution and payments

Explain that the iPhone renders native Session data and sends RPCs. Agent commands execute on the paired computer. Demonstrate permission boundaries, attachments and file previews (§§2.5.2, 4.2). No local iOS agent interpreter was identified. If classified as a specific remote desktop mirror, §4.2.7 imposes host and LAN constraints that a remote Tailnet alone cannot guarantee. This classification is uncertain. Document why the product is a native client. Check provider sign-in, subscription links and feature unlocking under §§3.1.1 and 3.1.3(f). No Shiori checkout was found. External CLI subscriptions do not automatically establish a companion exemption or a purchase violation.

### I1 — Verify · Signed iPhone behavior

`ios/Sources/ShioriIOSApp.swift` and AppStore.swift cancel observation when inactive and restart on activation. On a signed build, lock and unlock the device, then verify that the client reconnects and catches up on missed changes. No continuous background entitlement is needed for this design (§2.5.4). Camera and local network descriptions exist in ios/project.yml. Test manual pairing after camera denial and actual routing after network denial. [TN3179](https://developer.apple.com/documentation/technotes/tn3179-understanding-local-network-privacy) distinguishes VPN from directly attached networks. No Bonjour discovery requirement was identified.

HTTPTransport.swift checks host, port, CA pin and trust. Test certificate renewal, rejection of changed roots and re-pairing. `ios/Sources/Auth/DeviceKeychain.swift` uses a device-only item without an explicit access group. Verify upgrades under the distribution team and recovery after signing-prefix changes or device replacement. No shared Keychain or App Group dependency was identified.

### I2 — Fix · ATS for multi-host distribution

At `6afe711`, XcodeGen sets a single ATS exception in `ios/project.yml` from `SHIORI_IOS_ATS_HOST` at build time. Pairing cannot change that host. Remove this single-host restriction before distributing one build for multiple hosts. Pending [#113](https://github.com/3arc-dev/shiori/pull/113) proposes exceptions for Tailscale and private LAN address ranges, with LAN access opt-in. Inspect the archived Info.plist and verify pairing and reconnect on a signed build against different supported hosts without rebuilding.

## L1 — Fix · Binary redistribution on all channels

The root MIT [license](../LICENSE) and Mermaid and Base16 licenses exist. `macos/Package.swift` copies those resource directories, but the packaging steps do not assemble comprehensive binary notices. Include applicable copyright, license and NOTICE texts for the actual Swift, Go, runtime and vendored assets in each release. Check minified Mermaid dependencies separately. Provider CLIs installed by users are outside this bundle.

The Darwin dependency scan (`CGO_ENABLED=0 go list -deps ./cmd/shiori`, grouped by module) returned 69 module directories including Shiori. Five HashiCorp modules use MPL 2.0 (errwrap, go-multierror, go-version, golang-lru/v2 and hcl). Provide recipients with access to the corresponding covered source and modifications under [MPL §3.2](https://www.mozilla.org/en-US/MPL/2.0/FAQ/). Check exact revisions in `go.mod` and `macos/Package.resolved`. Swift checkout licenses include Apache 2.0. No GPL-only dependency was identified in the top-level license screen. This is not a complete transitive license clearance or a finding that all resolved packages ship.
