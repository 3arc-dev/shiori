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
export LC_ALL=C
[[ $DEVELOPMENT_TEAM =~ ^[A-Z0-9]{10}$ ]] || fail "Invalid DEVELOPMENT_TEAM. Use 10 uppercase letters or digits."
if [[ -n ${SHIORI_IOS_BUNDLE_ID+x} ]]; then
  [[ $SHIORI_IOS_BUNDLE_ID =~ ^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$ ]] ||
    fail "Invalid SHIORI_IOS_BUNDLE_ID. Use a reverse-DNS bundle ID."
fi
for tool in xcodegen python3 xcrun xcodebuild plutil; do
  command -v "$tool" >/dev/null || fail "Missing required tool: $tool"
done
for tool in xcdevice devicectl; do
  xcrun --find "$tool" >/dev/null || fail "Select full Xcode with $tool in Xcode Settings > Locations."
done

devices=$(xcrun xcdevice list --timeout 5) || fail "xcdevice discovery failed."
device=$(python3 -c '
import json, re, sys

requested = sys.argv[1]
try:
    devices = json.load(sys.stdin)
except ValueError:
    sys.exit("Invalid JSON from xcdevice.")
if not isinstance(devices, list):
    sys.exit("Expected a JSON array from xcdevice.")

phones = {}
for d in devices:
    if not isinstance(d, dict) or d.get("platform") != "com.apple.platform.iphoneos":
        continue
    if d.get("simulator") is not False or d.get("available") is not True or d.get("ignored", False) is not False:
        continue
    model, version, udid, name = (d.get(k) for k in ("modelCode", "operatingSystemVersion", "identifier", "name"))
    if not all(isinstance(v, str) and v.strip() for v in (model, version, udid, name)):
        continue
    major = re.fullmatch(r"([0-9]{1,3})(?:[.][0-9]+)*(?: [(].+[)])?", version)
    if model.startswith("iPhone") and major and int(major[1]) >= 17:
        phones[udid] = name

if requested in phones:
    print(requested)
elif not requested and len(phones) == 1:
    print(next(iter(phones)))
else:
    for udid, name in phones.items():
        print(f"{udid}  {name}", file=sys.stderr)
    if not phones:
        sys.exit("No available iPhone running iOS 17 or later. Check pairing, unlock the iPhone and trust this Mac.")
    if requested:
        sys.exit("Requested iPhone unavailable. Check the UDID above.")
    sys.exit("Multiple iPhones available. Run scripts/install_ios.sh UDID.")
' "${1-${SHIORI_IOS_DEVICE:-}}" <<< "$devices")

echo "Building Shiori for $device"
spec=$(mktemp ios/.installer.XXXXXX)
trap 'rm -f "$spec"' EXIT
cat > "$spec" <<EOF
include: [project.yml]
targets:
  ShioriIOS:
    settings:
      base:
        DEVELOPMENT_TEAM: "$DEVELOPMENT_TEAM"
        CODE_SIGN_STYLE: Automatic
EOF
if [[ -n ${SHIORI_IOS_BUNDLE_ID:-} ]]; then
  printf '        PRODUCT_BUNDLE_IDENTIFIER: "%s"\n' "$SHIORI_IOS_BUNDLE_ID" >> "$spec"
fi
unset DEVELOPMENT_TEAM
xcodegen generate --spec "$spec"
derived="$PWD/ios/build/Installer"
app="$derived/Build/Products/Debug-iphoneos/ShioriIOS.app"
xcodebuild -project ios/ShioriIOS.xcodeproj -scheme ShioriIOS -configuration Debug \
  -destination "platform=iOS,id=$device" -derivedDataPath "$derived" \
  -allowProvisioningUpdates -allowProvisioningDeviceRegistration build ||
  fail "Build failed. For signing errors check the Xcode account, DEVELOPMENT_TEAM and bundle ID."

bundle=$(plutil -extract CFBundleIdentifier raw "$app/Info.plist")
xcrun devicectl device install app --device "$device" "$app" ||
  fail "Install failed. Check pairing, device trust, Developer Mode and the provisioning profile."
xcrun devicectl device process launch --device "$device" --terminate-existing "$bundle" ||
  fail "Installed but launch failed. Unlock the iPhone and check Developer Mode and developer trust."
