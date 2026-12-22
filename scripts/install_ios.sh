#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."

fail() {
  echo "$*" >&2
  exit 1
}

if (( $# > 1 )) || [[ ${1-x} == "" || ${1-} == -* ]]; then
  fail "Usage: scripts/install_ios.sh [iPhone-UDID]"
fi
[[ -n ${DEVELOPMENT_TEAM:-} ]] || fail "Set DEVELOPMENT_TEAM to your Xcode Team ID. See docs/iphone.md."
command -v xcodegen >/dev/null || fail "Install XcodeGen first."

device=$(xcrun xcdevice list --timeout 5 | python3 -c '
import json, sys

requested = sys.argv[1]
phones = {}
for d in json.load(sys.stdin):
    if (not d["simulator"] and d["available"]
            and d.get("modelCode", "").startswith("iPhone")
            and int(d["operatingSystemVersion"].split(".")[0]) >= 17):
        phones[d["identifier"]] = d["name"]

if requested in phones:
    print(requested)
elif not requested and len(phones) == 1:
    print(next(iter(phones)))
else:
    for udid, name in phones.items():
        print(f"{udid}  {name}", file=sys.stderr)
    if not phones:
        sys.exit("No available iPhone running iOS 17 or later.")
    if requested:
        sys.exit("Requested iPhone unavailable. Check the UDID above.")
    sys.exit("Multiple iPhones available. Run scripts/install_ios.sh UDID.")
' "${1-${SHIORI_IOS_DEVICE:-}}") || fail "Check Xcode device pairing, unlock the iPhone and trust this Mac."

echo "Building Shiori for $device"
xcodegen generate --spec ios/project.yml
derived="$PWD/ios/build/Installer"
app="$derived/Build/Products/Debug-iphoneos/ShioriIOS.app"
settings=("DEVELOPMENT_TEAM=$DEVELOPMENT_TEAM" CODE_SIGN_STYLE=Automatic)
if [[ -n ${SHIORI_IOS_BUNDLE_ID:-} ]]; then
  settings+=("PRODUCT_BUNDLE_IDENTIFIER=$SHIORI_IOS_BUNDLE_ID")
fi
xcodebuild -project ios/ShioriIOS.xcodeproj -scheme ShioriIOS -configuration Debug \
  -destination "platform=iOS,id=$device" -derivedDataPath "$derived" \
  -allowProvisioningUpdates -allowProvisioningDeviceRegistration "${settings[@]}" build ||
  fail "Build failed. For signing errors check the Xcode account, DEVELOPMENT_TEAM and bundle ID."

bundle=$(plutil -extract CFBundleIdentifier raw "$app/Info.plist")
xcrun devicectl device install app --device "$device" "$app" ||
  fail "Install failed. Check pairing, device trust, Developer Mode and the provisioning profile."
xcrun devicectl device process launch --device "$device" --terminate-existing "$bundle" ||
  fail "Installed but launch failed. Unlock the iPhone and check Developer Mode and developer trust."
