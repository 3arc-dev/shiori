# Distributing one iPhone build across Tailnets

## Decision

Use iOS 17+ ATS exception keys for the gateway's two literal address ranges,
`100.64.0.0/10` and `fd7a:115c:a1e0::/48`, with
`NSExceptionAllowsInsecureHTTPLoads`. Keep the destination in the pairing
offer. Never enable arbitrary loads or a shared ts.net exception.

Apple's [local networking guidance](https://developer.apple.com/documentation/bundleresources/information-property-list/nsapptransportsecurity/nsallowslocalnetworking)
mentions IP addresses but directs iOS 17+ apps to explicit IP or CIDR entries.
It does not establish that the local switch alone permits custom trust on
CGNAT. Compare it with CIDR using the same private CA on Simulator.
[Apple describes the exception](https://developer.apple.com/documentation/bundleresources/information-property-list/nsexceptionallowsinsecurehttploads)
as allowing relaxed HTTPS trust evaluation and HTTP.

## App Review rationale and boundaries

Users operate their own TLS 1.3 gateways on dynamic VPN addresses with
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
Use IP offers. DNS would require matching SANs and public trust or its own
exception. Bonjour alone supplies neither trust nor VPN discovery.

## LAN

Keep the receiver bound to a specific local Tailscale address. LAN would
require explicit opt-in to a specific interface/address, matching SANs,
client origin and ATS changes, local network permission on device and
Bonjour service declarations if browsing. Retain pinning, short-lived
pairing, manual approval, least privilege and project restrictions.
Never bind a wildcard. Keep the existing local network purpose string.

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
| Both CIDRs above | Pairing, read-only approval, authenticated `threads.list` and unregister succeeded. A separate health request with a wrong pin was cancelled. |
| Only `NSAllowsLocalNetworking = YES` | Pairing failed during TLS with `ATS failed system trust`. |

The app bundle test checks the exact exception set. The live comparison
tested the transport directly, without camera or UI interaction. It does
not cover a physical VPN hop, device privacy prompts, IPv6, iOS 17 or
App Review. Repeat on a real phone before release.
