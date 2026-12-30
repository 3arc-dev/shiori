# Universal Links for Shiori sessions

Research and rollout proposal, December 2026. No association, hosting change or app change has been deployed or tested.

**Recommendation.** Share `https://links.example.com/session/<ID>` from the Mac once both Apple clients can receive it. Use the existing business site directly if it can serve the two routes below. Otherwise put a small static site on a dedicated subdomain. Keep the daemon private. The public site needs no session access.

## What exists in Shiori

- [iOS](../ios/project.yml) uses `dev.3arc.shiori.ios`. The [Mac packaging script](../macos/build_app.sh) uses `dev.3arc.shiori` and ad hoc signing (`codesign --sign -`). These are repository values. Availability under the future Apple team is unverified.
- [iPhone](../ios/Sources/ShioriIOSApp.swift) and [Mac](../macos/Sources/ShioriApp/ShioriApp.swift) already use SwiftUI's [onOpenURL](https://developer.apple.com/documentation/swiftui/view/onopenurl(perform:)), which receives both link types. The [shared parser](../macos/Sources/ShioriShared/Models.swift) accepts only the `shiori` scheme with a `session` or `thread` host. [Mac copy](../macos/Sources/ShioriApp/ContentView.swift) emits `shiori://session/<ID>`. [Linux](../linux/README.md) also handles the scheme.

## Confirmed Apple requirements and behavior

### Identity and signing

1. Before enrollment, choose a host, test static responses and draft the JSON. A public business website and domain email can support organization enrollment. Apple requires a legal entity and generally a D-U-N-S number for that route. A sole proprietor enrolls as an individual and the seller name is the legal name. A trade name alone does not qualify. See [Enrollment](https://developer.apple.com/help/account/membership/program-enrollment).
2. After enrollment, register or confirm explicit App IDs for both bundle IDs. Enable Associated Domains for each and refresh the corresponding provisioning profiles. Apple's [iOS](https://developer.apple.com/help/account/reference/supported-capabilities-ios/) and [macOS](https://developer.apple.com/help/account/reference/supported-capabilities-macos/) tables exclude free personal signing for this capability.
3. Include the signed entitlement `com.apple.developer.associated-domains` as an array containing `applinks:links.example.com` on both apps. Use the exact host without a scheme, path, port or trailing slash. On iOS, persist the configuration in XcodeGen and its entitlements file so regeneration preserves it.
4. Use each signed application identifier in AASA. Its form is `<App ID prefix>.<bundle ID>`. The prefix is often the Team ID but [can differ](https://developer.apple.com/library/archive/qa/qa1879/_index.html). Inspect the app with `codesign -d --entitlements :- /path/to/Shiori.app` and compare the application identifier (`application-identifier` or `com.apple.application-identifier`) and domain list with the profile and AASA before release.

Mac App Store and Developer ID distribution both support Associated Domains. For a direct Mac download, replace the ad hoc release signing step with Developer ID Application signing and embed the matching capability profile in `Contents/embedded.provisionprofile`. Sign nested code first. Enable hardened runtime, timestamp, notarize and staple the release for Gatekeeper. Notarization checks distributed software and cannot authorize a domain. For the Mac App Store, use store signing and review instead. See [Developer ID profiles](https://developer.apple.com/help/account/certificates/create-developer-id-certificates) and [notarization](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution).

### Website and Apple CDN

Follow [Supporting associated domains](https://developer.apple.com/documentation/xcode/supporting-associated-domains) and [TN3155](https://developer.apple.com/documentation/technotes/tn3155-debugging-universal-links).

- Serve `https://links.example.com/.well-known/apple-app-site-association` with a trusted TLS certificate, HTTP 200, no redirect and no filename extension. Use unsigned JSON with `Content-Type: application/json` and keep it at or below 128 KB uncompressed ([Apple's file guidance](https://developer.apple.com/library/archive/documentation/UserExperience/Conceptual/Handoff/AdoptingHandoff/AdoptingHandoff.html)).
- Allow public GETs from all regions, IP ranges and user agents. Exempt this path from login, bot challenges, canonical-host redirects and HTML rewrites. For explicit hosts, configure each separately. An apex entry does not cover `www` or `links`. Preserve any existing associations on a shared host.
- From iOS 14 and macOS 11, Apple normally fetches AASA through its CDN. Apple documents a request within 24 hours and device refreshes roughly weekly after installation. Publish ahead of the build. Purge stale responses at the site's own CDN, then allow for Apple's independent cache. There is no direct Apple purge. Reinstall to request a fresh device copy after propagation. Development-signed builds can use `?mode=developer` with device opt-in for rapid testing. Omit it for TestFlight and release.

Illustrative AASA for one host. Replace both placeholders with verified prefixes. The wildcard also matches malformed paths, so validate in the app.

```json
{
  "applinks": {
    "details": [
      {
        "appIDs": [
          "IOSPREFIX.dev.3arc.shiori.ios",
          "MACPREFIX.dev.3arc.shiori"
        ],
        "components": [{ "/": "/session/*" }]
      }
    ]
  }
}
```

## Proposed rollout

1. **Check hosting now.** The actual domain, DNS access, hosting rules and existing AASA are unknown. Test the exact GET below without following redirects. Check that a second route, `/session/*`, can return a static page on a direct visit. If the business CMS blocks extensionless files or forces redirects, provision DNS and TLS for a dedicated host. Pick one permanent hostname before sharing links.
2. **Publish a Japanese fallback.** Explain that opening a session requires Shiori and access to the relevant paired machine. Offer an explicit “Open in Shiori” scheme link for older clients, copy ID, setup instructions and, once available, Japanese App Store and Mac download links. Avoid automatic redirects. Show no session metadata, existence check or preview beyond generic product text. IDs can reach chat previews, server logs and browser history. Minimize path logging, use no third-party analytics and send `Referrer-Policy: no-referrer`. Never include credentials or use an ID as authorization.
3. **Ship receivers first.** Add a separate HTTPS case to the shared parser. Require the chosen host and exactly one valid full ID after `/session/`. Reuse `isValidShioriID`. Reject extra segments, encoded separators, user info, ports, queries and fragments. Reuse session resolution and existing access checks. Handle missing, ambiguous and offline sessions without performing actions. Keep both custom URL forms for old messages and Linux.
4. **Switch sharing after verification.** Change Mac copy to HTTPS. Retain the scheme option for clients without HTTPS handling. If rollout fails, switch outgoing links back while continuing to serve existing HTTPS links.

## Distribution and acceptance checks

Apple associates the installed signed app with the site. Public App Store release is unnecessary for testing. Select Japan in [App Store Connect availability](https://developer.apple.com/help/app-store-connect/manage-your-apps-availability/manage-availability-for-your-app-on-the-app-store/). This limits storefront distribution. Leave AASA globally reachable. For [App Review](https://developer.apple.com/app-store/review/guidelines/), provide a synthetic link, setup instructions and working access to sample data or an agreed demo mode so reviewers can exercise the paired flow without personal infrastructure.

```sh
curl -i https://links.example.com/.well-known/apple-app-site-association
sudo swcutil dl -d links.example.com
```

- **iPhone.** Upload a distribution build to App Store Connect, wait for processing, assign an internal tester group and install through [TestFlight](https://developer.apple.com/help/app-store-connect/test-a-beta-version/testflight-overview/). Allow for Beta App Review for the first external build. Test with the public CDN path and a paired device.
- **Mac.** Install the actual Developer ID release or a Mac TestFlight build for the store route. Check the installed signature and profile. A local ad hoc build cannot prove release behavior.
- **Both.** Paste a synthetic link into Notes. Long-press on iOS or Control-click on Mac to check the app and browser choices. Open with the app stopped and running. Verify the correct session, legacy links, invalid IDs, unrelated web paths, offline state and fallback after uninstall. Repeat in each target chat client and record linkification and in-app browser behavior.
- **Interpret failures.** Typing into Safari's address bar tests the website. Same-domain navigation and a user's prior browser choice can also keep links on the web. Chat clients may wrap URLs. If Notes fails too, check signed entitlements, AASA response and path matching, then use TN3155's device diagnostics to distinguish user preference from site approval.

## Effort estimate

Engineering time for one developer with hosting access and working local builds. These are planning estimates, excluding enrollment, DNS propagation, CDN refresh, review queues and any new review demo environment.

| Work | Hours |
| --- | ---: |
| Existing host, AASA, static fallback and response checks | 2–4 |
| App IDs, profiles and shared parser with tests | 2–4 |
| iOS target configuration, routing and TestFlight upload | 2–3 |
| Mac entitlement, packaging and copy action with existing release signing | 2–4 |
| Cross-device, chat, fallback and upgrade checks | 3–5 |
| **Total with existing release signing** | **11–20** |

Budget another 4–8 hours for first-time Developer ID signing and notarization given the current ad hoc script (**15–28 hours** total for direct Mac distribution). Add 1–2 hours if a new static subdomain is needed. A Mac App Store conversion or changes to daemon connectivity require separate scoping.
