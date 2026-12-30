# Preparing desktop candidates

Use a clean, reviewed checkout with the [build dependencies](../CONTRIBUTING.md). Run
`mise exec -- scripts/package-desktop.sh v0.2.0-beta.1 2 /path/to/new-output`
on Linux x86-64 (Ubuntu 24.04 baseline) or Apple Silicon (macOS 14+).
The arguments are an example version, an increasing Apple build number and a new directory.
This only builds local files. It creates no tags, releases or remote jobs. Check the printed
revision against the approved commit. Check the bundled inventory against actual linked
code and the [distribution audit](distribution-audit.md), including transitive notices,
source availability and runtime requirements. Test each target before promotion.

Mac candidates are ad hoc signed for local testing. There is no Developer ID identity,
notarization or assurance that Gatekeeper will accept downloads. Keep these builds private.
After enrollment, follow M1 in the [design](release-and-update.md), sign nested code and
the outer bundle, notarize, staple, validate and repackage **before** hashing.
iPhone distribution stays with Xcode for now. Do not upload an IPA.

## Offline signing

Build `go build ./cmd/shiori-release` in a trusted checkout. Keep the Ed25519 PKCS#8
PEM key offline, outside the repository, readable only by its owner. Generate a new key
only as part of an approved bootstrap. Distribute the public pin and SHA-256 fingerprint
through an independent authenticated channel. The signer accepts a second key during rotation.

1. Collect final archives from each tested platform, recompute a combined SHA256SUMS
   using two spaces between the lowercase digest and basename, and inspect it.
   Run `shiori-release checksums SHA256SUMS /offline/key.pem > SHA256SUMS.sig`.
   Signatures cover the exact file bytes.
2. Obtain separate approval for tagging and publishing. Verify the published downloads.
3. Prepare a new payload as below. Replace all example values. Use a strictly increasing
   sequence and at most 30 days of validity. A final tag enters stable and preview.
   A prerelease enters preview only. List every tested source tag in `from`.
   The `desktop-v1` profile requires the baseline above, GTK 4.14 on Linux, unchanged
   protocol and state compatibility in both directions, including enabled handoff writes.
   Omit untested combinations. Set `withdrawn` to the list of revoked tags.
4. Run `shiori-release catalog payload.json /offline/key.pem > catalog-v1.json`.
   Inspect and review the envelope separately before promotion to
   `releases/catalog-v1.json` on main. No branch build is an update source.
   Refresh before expiry even when no assets change. See the design for key rotation,
   emergency withdrawal and the required upgrade and rollback trials.

```json
{
  "schema": 1, "repository": "3arc-dev/shiori", "sequence": 1,
  "issued": "2026-12-01T00:00:00Z", "expires": "2026-12-29T00:00:00Z",
  "withdrawn": [],
  "releases": [{
    "tag": "v0.2.0-beta.2", "commit": "0123456789012345678901234567890123456789",
    "target": "linux-amd64", "size": 1234,
    "sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    "from": ["v0.2.0-beta.1"], "updater": 1, "compatibility": "desktop-v1"
  }]
}
```
