# Distributing one iPhone build for Tailscale and LAN

## Decision

Use iOS 17+ ATS exception keys for the gateway's literal address ranges,
`100.64.0.0/10`, `fd7a:115c:a1e0::/48` and the three RFC 1918 ranges below, with
`NSExceptionAllowsInsecureHTTPLoads`. Keep the destination in the pairing
offer. Never enable arbitrary loads or a shared ts.net exception.

Apple's [local networking guidance](https://developer.apple.com/documentation/bundleresources/information-property-list/nsapptransportsecurity/nsallowslocalnetworking)
mentions IP addresses but directs iOS 17+ apps to explicit IP or CIDR entries.
It does not establish that the local switch alone permits custom trust on
CGNAT. Compare it with CIDR using the same private CA on Simulator.
[Apple describes the exception](https://developer.apple.com/documentation/bundleresources/information-property-list/nsexceptionallowsinsecurehttploads)
as allowing relaxed HTTPS trust evaluation and HTTP.

## App Review rationale and boundaries

Users operate their own TLS 1.3 gateways on dynamic VPN or private LAN addresses with
private CAs. The exception permits manual trust. It affects all URL loading
in those ranges, including unrelated CGNAT hosts, so audit new networking
code for plaintext. The app requires HTTPS, checks the exact host and port,
rejects redirects and evaluates the certificate for that host with only the
QR-pinned CA (SHA-256 SPKI) as anchor. Scan only a trusted receiver's code.
Receiver approval and device scopes remain mandatory. Provide this rationale
and a working review setup at submission. Approval is not guaranteed.

No storage or protocol change. Keep existing credentials with the same
signing team and Keychain access group, endpoint and CA. For a changed address or
CA, issue a new offer, pair again and revoke the obsolete device.

If your custom build used an ATS exception for a MagicDNS hostname with a
private CA, the distributed build's IP exceptions do not cover that hostname.
If you paired by name, issue a new offer with the receiver's literal IP
address, pair again and revoke the obsolete device grant. `remote.dnsName`
adds a certificate subject alternative name (SAN) only. The bind address
determines the pairing origin.

## LAN opt-in

Keep automatic setup Tailscale-only. For LAN require both `remote.allowLAN`
and an explicit `remote.bind` on an active local interface in
`10.0.0.0/8`, `172.16.0.0/12` or `192.168.0.0/16`. This prevents an old
invalid bind from silently starting a listener after an upgrade. Do not
extend IPv6 beyond Tailscale or support link-local addresses. Reject
wildcards and unassigned IPs. Webhook and desktop client policies are unchanged.
The iPhone LAN option does not guarantee LAN support in desktop clients.

One listener, one IP SAN and one QR/URI origin. No probing, secondary
candidate or automatic fallback. Switching addresses replaces the listener
on restart. Existing clients cannot reach the old endpoint until restored.
The device registry and scopes survive, so review and revoke old grants.
A reused LAN IP cannot authenticate without the pinned CA.

Treat LAN peers as untrusted. Private addresses may also be routed over
VPNs. Restrict ingress with a firewall and avoid port forwarding. The
exception also covers unrelated private hosts. For App Review, explain
that the user explicitly chooses their own private HTTPS receiver and
the app never scans the subnet. Direct outbound TCP requires
[local network access](https://developer.apple.com/documentation/technotes/tn3179-understanding-local-network-privacy).
Provide a purpose string. No Bonjour browsing or multicast is involved.

## Verification plan

Inspect the generated app plist, exercise pairing and authenticated RPC
against disposable state, check a wrong pin and run the platform suites.
Record OS, address family and any gaps separately from documented behavior.

## Observed results

A temporary hosted XCTest on an iPhone 18 Pro simulator (iOS 27.0)
read a fresh pairing URI at runtime from a disposable Mac daemon on the
host's Tailscale IPv4 address. Both runs used the same endpoint and CA.

| ATS configuration | Result |
| --- | --- |
| Tailscale CIDRs only | Pairing, read-only approval, authenticated `threads.list` and unregister succeeded. A separate health request with a wrong pin was cancelled. |
| Only `NSAllowsLocalNetworking = YES` | Pairing failed during TLS with `ATS failed system trust`. |

With the expanded five-CIDR configuration, the same simulator test passed
against both an assigned RFC 1918 LAN address and a Tailscale IPv4
address on the simulator host. Each used a fresh runtime offer, read-only
approval, authenticated `threads.list`, a rejected wrong pin and unregister.
The LAN run set `allowLAN` to true. The Tailscale run set it to false.

The app bundle test checks the exact exception set. The live comparison
tested the transport directly, without camera or UI interaction. It does
not cover a physical VPN hop, device privacy prompts, IPv6, iOS 17 or
App Review. Repeat on a real phone before release.
