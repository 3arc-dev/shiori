# iPhone setup

The iPhone app connects to the Shiori daemon on a Mac or Linux computer on the same Tailnet. On the receiving computer, [connect the desktop app to the daemon](configuration.md#desktop-connection). See also the [Linux user service instructions](../linux/README.md#core-and-local-data).

To build and sign the iPhone app, you need a Mac with Xcode, XcodeGen and an Apple development signing identity, plus an iPhone running iOS 17 or later. You can use a different computer to run the daemon.

Build the iPhone app, desktop app and daemon from the same revision. The ConnectRPC migration requires upgrading all clients and pairing again.

## Build and install

1. Join the receiving computer and iPhone to the same Tailnet.
2. On the build Mac, generate the Xcode project in the repository root.

   ```sh
   xcodegen generate --spec ios/project.yml
   open ios/ShioriIOS.xcodeproj
   ```

3. Select the `ShioriIOS` target, set your development team under Signing & Capabilities, then build and run on the connected iPhone.

One build works across Tailnets. The pairing code supplies the receiver’s Tailscale IP address and CA public-key pin. Keep existing pairings when updating from a compatible version with the same Keychain access. If the address or CA changes, pair again and revoke the old entry. No rebuild is needed. Direct LAN connections remain unsupported. See [iOS distribution and ATS](ios-distribution.md) for the security model and App Review notes.

## Pair and try a session

1. On the receiving computer, choose **Settings → Computers → Receive → Issue Pairing Code** on Mac or **Settings → iPhone → Pair iPhone** on Linux. Confirm enabling remote access if needed.
2. In Shiori on the iPhone, open **Settings**, select the QR scanner, then scan and confirm the connection. To pair without using the camera, run `shiori remote pair | cat` on the receiving computer and enter the resulting URI in the iPhone app.
3. While the phone waits, confirm the pending device name and approve the required scope in the same panel. Alternatively, review `shiori remote pending` on the receiving computer and run `shiori remote approve ID read-only`, `execute` or `full` with that request ID. If you did not initiate the request, run `shiori remote deny ID`. Older clients must update and pair again.
4. Open a session on the phone. To create drafts, send messages or preview files, use at least Execute and enable the project with `shiori remote allow-project PROJECT_ID on`. Answering approvals requires Full.

The QR code and URI contain a short-lived pairing code. Share them only with the device you intend to pair. To view or revoke paired devices, return to the same panel or run the following commands on the receiving computer.

```sh
shiori remote devices
shiori remote revoke "$DEVICE_ID"
```

Remote runs use registered projects and the permission policies configured on the receiving computer. The [execution allowlist](cli.md#remote-targets) and permission inheritance are independent. To send with the provider's inherited permissions, enable both for the project. Keep the daemon and remote access on a trusted Tailnet.

## Read earlier replies

Scroll up in a session to pause automatic scrolling while new text arrives. Tap **Jump to Latest** to return to the end of the conversation and follow new output again.

## Resume an interrupted draft

If Shiori cannot confirm that the receiving computer created a session, refresh the Inbox first. Check for the session before using **Restore Input**. This restores the prompt, images, and project without resending them. **Discard Local Copy** clears the copy on the phone. The copy is held in memory until the app quits or you unpair the device.

Unsent queue text stays with its session while you review an approval. After the run ends, choose **Append Unsent Queue Text** to add it to the current draft.

## Model decision status and activity

The iPhone app is read-only for model-assisted approvals; configure them on the receiving computer.

- **Status**: Settings shows a *Model Decisions* section with Enabled and Available only, in English or Japanese. There is no editing and no key entry. Available reflects the rollout state on the receiving computer; it is fixed to Unavailable in this release because no provider has passed verification yet.
- **Decided requests**: a turn's Model Decisions section lists judge audits with a fixed label, the sanitized model, latency, outcome and time. Decided requests never render as answer cards, and the app cannot answer them.

The sanitized event fields and outcome states are defined in the [auto-approval design](auto-approval.md#audit-clients-and-multi-machine).

## Optional notifications

Configure an ntfy endpoint under **Settings → Computers → iPhone Notifications** on Mac or **Settings → iPhone** on Linux. Changes take effect at the next daemon start. Approval, completion, and error events can open the corresponding session in the iPhone app. You can opt into including the project name in the notification.

For the transport, access controls, and RPC contract, see the [current multi-machine design](multi-machine.md#transport-connectrpc).
