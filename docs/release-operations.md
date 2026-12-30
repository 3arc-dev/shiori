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

## Managed desktop trials

The recovery executable is a separate output covered by SHA256SUMS. Use an independently
trusted build to verify the initial recovery tool. Check the SHA-256 fingerprint of the
raw 32-byte Ed25519 public key through a second channel. Verify a detached signature in
SHA256SUMS.sig over the exact SHA256SUMS bytes with that key, then verify the tool and
archive against the signed hashes. Never start an unverified downloaded tool.

Use a clean account for trials. For migration, finish work, save drafts, back up state,
stop the old GUI and daemon, preserve the old unit and binaries, and remove any conflicting
entry points from service. Use the default state directory. Linux requires a systemd user
manager, a graphical login with a policy agent, zenity, pkcheck, gdbus and notify-send.
A system administrator must provision the packaged dev.3arc.shiori.policy under
/usr/share/polkit-1/actions/ for the desktop agent to authenticate the current user.
It authorizes no privileged operation. Missing authentication leaves the request pending.
Mac uses LocalAuthentication in the login session. The Mac path is experimental and ad hoc only.
Run the verified recovery executable with `bootstrap PUBLIC_PIN CATALOG ARCHIVE`,
where PUBLIC_PIN is the Base64 public key. Bootstrap accepts the newest eligible signed
target including previews. It refuses existing installations and entry points. It installs
into ~/.local/lib/shiori/current or ~/Applications/shiori.app with links in ~/.local/bin.
Use the managed CLI to install an optional daemon after bootstrap. Revert to the preserved
installation and service bindings if migration fails. Never restore stale session data.

- `shiori update check` contacts only the signed GitHub catalog. Before the first
  approved publication, an unavailable check is expected. Source builds stay unmanaged.
- `shiori settings set update.channel preview` enables preview offers. The default is
  stable. Set `update.checks` to `daily` to check while a core is running. GitHub learns
  connection timing and IP. The default is `manual`. Use `settings get` with the same keys.
- `shiori update --version v0.2.0-beta.2 --when-idle --open` proposes a specific version.
  Omit --when-idle to reject busy hosts, or --open to preserve an absent GUI. End the
  proposing session before confirming. No request downloads the archive before confirmation.
- `shiori update confirm ID` starts independent local authentication. Without approval
  the request stays pending. Requests expire after 24 hours. Use `shiori update status --watch`
  for progress or `shiori update cancel ID` before shutdown. Append --json for automation.
- On startup failure the helper exchanges back and attempts to reopen the previous build.
  If interrupted, use `~/.local/bin/shiori-recovery status` and `~/.local/bin/shiori-recovery recover`.
  Keep both trees if recovery fails. Never manually clear the operation file to bypass recovery.

Do not promote these trials without the acceptance matrix in the design, including
independent authorization, pending work, real GUI and daemon restarts, and power failure.
