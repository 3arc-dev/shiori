# iPhone installer design

Use a strict Bash script in scripts/install_ios.sh. Ask Xcode for available
iPhone destinations via xcdevice JSON and parse them with system Python 3.
Skip malformed records, ignored devices, simulators and unavailable or
non-iOS devices. Report tool, discovery and JSON errors separately from
pairing issues. Select a sole candidate or
require an exact hardware UDID from the argument or SHIORI_IOS_DEVICE.
Print choices on ambiguity and never substitute another phone.

Validate DEVELOPMENT_TEAM and the optional SHIORI_IOS_BUNDLE_ID before
generation. Use a temporary XcodeGen spec including ios/project.yml to apply
the team, automatic signing and optional bundle ID only to the ShioriIOS app.
This preserves signing settings in the generated project and leaves Swift
package resource bundle identifiers unchanged.
Build Debug for the selected UDID with provisioning updates and device
registration enabled. Use a dedicated DerivedData directory. Install the
result with devicectl and launch its bundle ID on the same UDID. Stop at
the first failure, preserving Xcode diagnostics. Account setup, pairing,
trust and Developer Mode remain manual. Test with fake tools and an unsigned
build without installing anything on a phone.

## Review decisions

Restrict discovery to iOS 17+ hardware. The argument takes precedence over
the environment. Fail before building without a team. Allow a different
bundle ID for teams unable to register the default and read the built
Info.plist for launch. Replace an existing running instance on launch.
The installed Xcode help lists UDID for both devicectl commands. A real
signed run is still needed to verify the full path.
