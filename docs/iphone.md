# iPhone setup

The iPhone app connects to the Shiori daemon on a Mac or Linux computer over Tailscale (default) or an explicitly configured private IPv4 network. On the receiving computer, [connect the desktop app to the daemon](configuration.md#desktop-connection). See also the [Linux user service instructions](../linux/README.md#core-and-local-data).

To build and sign the iPhone app, you need a Mac with Xcode, XcodeGen and an Apple development signing identity, plus an iPhone running iOS 17 or later. You can use a different computer to run the daemon.

Build the iPhone app, desktop app and daemon from the same revision. The ConnectRPC migration requires upgrading all clients and pairing again.

## Build and install

1. Join both devices to the same Tailnet or follow [LAN setup](#lan-setup) below.
2. On the build Mac, generate the Xcode project in the repository root.

   ```sh
   xcodegen generate --spec ios/project.yml
   open ios/ShioriIOS.xcodeproj
   ```

3. Select the `ShioriIOS` target, set your development team under Signing & Capabilities, then build and run on the connected iPhone.

### Repeat installs from Terminal

Select full Xcode in Xcode Settings → Locations → Command Line Tools.
Sign in under Apple Accounts, enable automatic signing and complete the
first run above. Pair by USB, unlock the phone, trust the Mac and enable
Developer Mode in Settings → Privacy & Security. If prompted, trust the
developer under General → VPN & Device Management.

Copy the Development Team ID (10 uppercase letters or digits) from the target's Build
Settings. Export it once per shell or put the export in your shell profile.
The script uses Bash, Python 3, XcodeGen and Xcode with devicectl.

```sh
export DEVELOPMENT_TEAM=YOURTEAMID
scripts/install_ios.sh
```

The script regenerates the project, replacing manual edits. The generated
`ShioriIOS` app target keeps the supplied team, automatic signing and bundle
ID when opened in Xcode. Running XcodeGen directly resets these settings.
The script
builds Debug, installs and relaunches Shiori on the sole available iPhone
running iOS 17 or later. With multiple candidates it prints names and UDIDs
and stops. Run `scripts/install_ios.sh UDID` or export `SHIORI_IOS_DEVICE`.
The argument wins. An unavailable selection stops the run.

If your team cannot register `dev.3arc.shiori.ios`, export
`SHIORI_IOS_BUNDLE_ID` with a unique reverse-DNS ID such as
`com.example.shiori` (letters, digits and hyphens in each dot-separated
component). Use the same ID
in Xcode for the first run. Changing IDs installs a separate app.
Automatic signing may register the device and App ID and create or update
certificates and profiles in your developer account.

A free Personal Team can test locally. Its provisioning profiles expire
after seven days. Run the script again to sign and reinstall. Paid Apple
Developer Program membership adds distribution options such as TestFlight.
This script still uses development signing. See [Apple account limits](https://developer.apple.com/help/account/basics/about-your-developer-account).

After [pairing in Xcode](https://developer.apple.com/documentation/xcode/managing-your-simulated-and-physical-devices-in-device-hub/),
Wi-Fi works when the Mac and phone share an IPv6-enabled network and Xcode
shows the phone as available. For missing tools, discovery errors or invalid
JSON, check the selected Xcode installation first. If no eligible phone
appears, reconnect by USB and check pairing and trust in Xcode.

### Network compatibility

One build supports both networks. The pairing code supplies the receiver’s IP address and CA public-key pin. Keep existing pairings when updating from a compatible version with the same Keychain access. If the address or CA changes, pair again and revoke the old entry. No rebuild is needed. See [iOS distribution and ATS](ios-distribution.md) for the security model and App Review notes.

If your custom build used an ATS exception for a MagicDNS hostname with a
private CA, the distributed build's IP exceptions do not cover that hostname.
If you paired by name, issue a new offer with the receiver's literal IP
address, pair again and revoke the obsolete device grant. `remote.dnsName`
adds a certificate subject alternative name (SAN) only. The bind address
determines the pairing origin.

## LAN setup

Automatic setup uses Tailscale. To use Wi-Fi or Ethernet instead, find the
receiver's active private IPv4 address in Network settings. Finish active
runs, then merge these fields into `local/config.json` under the
[receiver’s state directory](privacy.md#local-state). Replace the placeholder
with that address. Keep unrelated settings.

```json
{
  "remote": {
    "enabled": true,
    "allowLAN": true,
    "bind": "<RECEIVER_LAN_IPV4>:4318"
  }
}
```

Run `shiori daemon restart` for the installed service. Allow inbound TCP on
the chosen port only from the intended network. Never forward it from the
internet. Review `shiori remote devices` before switching networks because
existing grants still apply. Only RFC 1918 IPv4 addresses assigned to the
receiver are eligible for LAN use.

Connect the iPhone to the same network and pair below. Allow **Local Network**
access when prompted. If denied, enable Shiori in **Settings → Privacy &
Security → Local Network**, then retry. If pairing fails, check the IP,
firewall and Wi-Fi client isolation. The app only contacts the address in
the code. It does not try another interface. After a DHCP address change,
update the bind, restart and pair again.

Switching to LAN disconnects desktop peers using the Tailscale listener.
Desktop clients may not support the LAN address.

To return to Tailscale, remove `remote.allowLAN` in both cases below.

- If you had a Tailscale bind, restore it and restart the daemon.
- Otherwise, remove `remote.bind`, set `remote.enabled` to false, restart the
  daemon and run `shiori remote enable-and-pair` with Tailscale connected.

## Pair and try a session

1. On the receiving computer, open **Settings → Device Sharing**. Select **Share This Mac** or **Share This Computer** on Linux, turn on sharing and choose **Add Device**. Keep the code window open until the request arrives.
2. In Shiori on the iPhone, open **Settings**, select the QR scanner, then scan and confirm the connection. To pair without using the camera, run `shiori remote pair | cat` on the receiving computer and enter the resulting URI in the iPhone app.
3. While the phone waits, verify the pending request. On either desktop, **Allow** grants the phone Full access to all current and future registered projects, including approvals and handoffs. Review the [handoff compatibility warning](cli.md#continue-on-another-computer) first. For a restricted grant on Linux, expand **Limit access** and choose a scope. Alternatively, review `shiori remote pending` on the receiving computer and run `shiori remote approve ID read-only`, `execute` or `full` with that request ID. If you did not initiate the request, run `shiori remote deny ID`. Older clients must update and pair again.
4. Open a session on the phone. For project-limited pairings, to create drafts, send messages or preview files, use at least Execute and enable the project with `shiori remote allow-project PROJECT_ID on`. Answering approvals requires Full and the same project grant. Read-only allows browsing history. Execute adds remote runs but cannot answer requests.

If the approval card reports insufficient access, check `shiori remote devices` and `shiori remote allowed-projects`, then use `shiori remote scope DEVICE_ID full` and `shiori remote allow-project PROJECT_ID on`. The session directories must match exactly one registered project. If none or several match, answer on the receiving computer. Otherwise, refresh the card without pairing again. The phone's pairing receipt shows the original scope. Only grant Full to a trusted device. Masked requests support denial only on the updated receiver.

The QR code and URI contain a short-lived pairing code. Share them only with the device you intend to pair. To view or revoke paired devices, return to the same panel or run the following commands on the receiving computer.

```sh
shiori remote devices
shiori remote revoke "$DEVICE_ID"
```

Remote runs use registered projects and the permission policies configured on the receiving computer. For project-limited devices, enable the project in the receiver’s [execution allowlist](cli.md#remote-targets). Inherit uses that computer’s provider permissions, which may include unrestricted access. Only approve devices you recognize, even on your own network.

## Use more than one computer

Pair the iPhone separately with each computer in **Settings**. Select a host under **Paired Computers** to switch the Inbox. Unpair removes only the current computer. The scope shown in Settings is the original receipt.

The Inbox includes history synced to the selected computer. Open a synced session and tap **Open on Owner** to see its current conversation over a separate direct connection. Close the owner view to return to synced history. If the owner is offline or not paired, you can still read the synced copy. Pairings between desktops do not grant the phone access.

The owner checks the phone’s current grant and project access. Execute allows a follow-up or a queue addition during a run. Full also allows approval responses. A follow-up preserves the owner’s draft and attachments. Inherit uses the owner’s provider settings without a separate switch on the viewing computer. If the turn or settings change while typing, review the updated session before sending. After an uncertain result, check the owner before trying again.

## Start a session and follow subsessions

Choose a project in the Inbox to preselect it in **New Session**. Select a model to see its supported effort levels. The selection applies to both saving a draft and sending it.

In a prompt, press Return after a Markdown list item to continue the list at the same indentation. Shiori repeats `- `, `* ` or `+ ` and increments numbered items. Press Return on an empty item to end the list.

The Inbox indents subsessions under their parent. A family appears in **Needs Attention** if any member needs attention, then **Running** if any member is running. If a filter hides the parent, matching subsessions remain visible.

<img src="iphone-composer.png" alt="New Session with a project, reasoning effort and a Markdown list" width="260"> <img src="iphone-tree.png" alt="Inbox with nested subsessions" width="260">

## Read earlier replies

Use the up and down arrows in the lower-right corner to move between your prompts. The arrows skip automatic subsession replies. At the first loaded prompt, tap up to load earlier messages if available.

Scrolling up pauses automatic scrolling. Tap the double chevron to jump to the latest reply, or tap down after the last prompt. Following resumes at the bottom.

<img src="iphone-navigation.png" alt="Previous and next prompt arrows beside the latest reply shortcut" width="260">

## Resume an interrupted draft

If Shiori cannot confirm that the receiving computer created a session, refresh the Inbox first. Check for the session before using **Restore Input**. This restores the prompt, images, project, model, and effort without resending them. **Discard Local Copy** clears the copy on the phone. The copy is held in memory until the app quits or you unpair the device.

Unsent queue text stays with its session while you review an approval. After the run ends, choose **Append Unsent Queue Text** to add it to the current draft.

## Review an approval

Update both the receiving computer and the iPhone app to see the purpose, provider justification and actions for pending commands when available. Scroll through the request details before choosing an answer. The buttons indicate whether an answer applies once, for the turn or permanently when the provider specifies a scope. Local script analysis stays on the computer.

<img src="iphone-approval.png" alt="Pending command with purpose, provider justification and actions" width="260">

## Model decision status and activity

The iPhone app is read-only for model-assisted approvals; configure them on the receiving computer.

- **Status**: Settings shows a *Model Decisions* section with Enabled and Available only, in English or Japanese. There is no editing and no key entry. Available reflects the rollout state on the receiving computer; it is fixed to Unavailable in this release because no provider has passed verification yet.
- **Decided requests**: a turn's Model Decisions section lists judge audits with a fixed label, the sanitized model, latency, outcome and time. Decided requests never render as answer cards, and the app cannot answer them.

The sanitized event fields and outcome states are defined in the [auto-approval design](auto-approval.md#audit-clients-and-multi-machine).

## Optional notifications

Configure an ntfy endpoint under **Settings → Device Sharing → iPhone Notifications** on either desktop. From the CLI, pipe the endpoint to `shiori remote ntfy-endpoint` and use `shiori settings set mobileNotifications.enabled true`. Use `shiori settings set mobileNotifications.includeProject true` to include the project name. Changes take effect at the next daemon start. Approval, completion, and error events can open the corresponding session in the iPhone app. You can opt into including the project name in the notification.

For the transport, access controls, and RPC contract, see the [current multi-machine design](multi-machine.md#transport-connectrpc).

## Next prompt suggestions

When the owner enables [prompt suggestions](configuration.md#assistant-model), tap the gray suggestion in an empty follow-up field to edit it before sending. This requires Execute or Full and project access.

## Desktop host updates

In Settings, **Host updates** reports the selected computer's local update status.
The host must advertise host-updates-v1. A paired read-only device can read status.
To enable management, use a Full device and run
`shiori update access DEVICE_ID allow` on the host. Authenticate locally. Use
`shiori update access DEVICE_ID revoke` to remove the grant. Pairing again does not
transfer the old grant. Existing Full pairings have no update grant by default.

Check for updates, request a particular release, review the restart, then ask for
confirmation on the host. The host still authenticates changes. No phone command can
grant permission, recover files, specify a download URL or bypass local authentication.
After disconnection refresh status before requesting anything else. If the outcome
is unknown, check `shiori-recovery status` locally. Do not resubmit the installation.

From a paired desktop, use `shiori update --target NAME check`, then
`shiori update --target NAME --version TAG --when-idle --open`. Use the same prefix
with `status`, `confirm ID` and `cancel ID`. Update preferences are available with
`shiori settings --target NAME set update.checks daily` and `update.channel`.

The iPhone build number appears separately. Update the app itself through Xcode
until TestFlight and App Store distribution are enabled after enrollment.
