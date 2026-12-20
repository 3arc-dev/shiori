# iPhone setup

The iPhone app connects to a Mac running Shiori on the same Tailscale network. You need an iPhone with iOS 17 or later, Xcode, XcodeGen, and an Apple development signing identity. Start with the [Mac quickstart](../README.md#quickstart).

Build the iPhone app, Mac app, and daemon from the same revision. The ConnectRPC migration requires upgrading all clients and pairing again.

## Build and install

1. Join the Mac and iPhone to the same Tailnet. Identify the Mac's Tailscale IP with `tailscale ip -4`.
2. In the repository root, generate the Xcode project. Replace the placeholder with the Mac's Tailscale address, without its port.

   ```sh
   SHIORI_IOS_ATS_HOST='<MAC_TAILSCALE_IP>' xcodegen generate --spec ios/project.yml
   open ios/ShioriIOS.xcodeproj
   ```

3. Select the `ShioriIOS` target, set your development team under Signing & Capabilities, then build and run on the connected iPhone.

Use the same host for the Xcode build setting and the HTTPS pairing address. The phone validates the Mac's TLS certificate against a pin received during pairing.

## Pair and try a session

1. In Shiori on the Mac, open **Settings → Computers → Receive**. Choose **Issue Pairing Code** and confirm enabling remote access if needed. On Linux, use **Settings → iPhone**.
2. In Shiori on the iPhone, open **Settings**, select the QR scanner, then scan and confirm the connection. To pair without using the camera, run `shiori remote pair | cat` on the Mac and enter the resulting URI in the iPhone app.
3. While the phone waits, confirm the pending device name and approve the required scope in the same panel. Alternatively, review `shiori remote pending` on the receiving computer and run `shiori remote approve ID read-only`, `execute` or `full` with that request ID. If you did not initiate the request, run `shiori remote deny ID`. Older clients must update and pair again.
4. Open a session on the phone. To create drafts, send messages or preview files, use at least Execute and enable the project with `shiori remote allow-project PROJECT_ID on`. Answering approvals requires Full.

The QR code and URI contain a short-lived pairing code. Share them only with the device you intend to pair. To view or revoke paired devices, use Mac settings or:

```sh
shiori remote devices
shiori remote revoke "$DEVICE_ID"
```

Remote runs use registered projects and the permission policies configured on the Mac. The [execution allowlist](cli.md#remote-targets) and permission inheritance are independent. To send with the provider's inherited permissions, enable both for the project. Keep the daemon and remote access on a trusted Tailnet.

## Resume an interrupted draft

If Shiori cannot confirm that the Mac created a session, refresh the Inbox first. Check for the session before using **Restore Input**. This restores the prompt, images, and project without resending them. **Discard Local Copy** clears the copy on the phone. The copy is held in memory until the app quits or you unpair the device.

Unsent queue text stays with its session while you review an approval. After the run ends, choose **Append Unsent Queue Text** to add it to the current draft.

## Model decision status and activity

The iPhone app is read-only for model-assisted approvals; configuration stays on the Mac.

- **Status**: Settings shows a *Model Decisions* section with Enabled and Available only, in English or Japanese. There is no editing and no key entry. Available reflects the rollout state on the Mac; it is fixed to Unavailable in this release because no provider has passed verification yet.
- **Decided requests**: a turn's Model Decisions section lists judge audits with a fixed label, the sanitized model, latency, outcome and time. Decided requests never render as answer cards, and the app cannot answer them.

The sanitized event fields and outcome states are defined in the [auto-approval design](auto-approval.md#audit-clients-and-multi-machine).

## Optional notifications

Configure an ntfy endpoint under **Settings → Computers → iPhone Notifications** on Mac. Changes take effect at the next daemon start. Approval, completion, and error events can open the corresponding session in the iPhone app. You can opt into including the project name in the notification.

For the transport, access controls, and RPC contract, see the [remote access design](ios-remote-design.md).
