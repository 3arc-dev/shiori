#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export DEVELOPMENT_TEAM=ABCDE12345 SHIORI_IOS_BUNDLE_ID=test.shiori
unset SHIORI_IOS_DEVICE
cat > "$tmp/xcrun" <<'MOCK'
#!/bin/bash
case "$1" in
  --find) exit "${find_status:-0}" ;;
  xcdevice) echo "$phones"; exit "${discovery_status:-0}" ;;
  devicectl) echo "$*"; [[ $3 != "${fail_action:-}" ]] ;;
  *) exit 1 ;;
esac
MOCK
cat > "$tmp/xcodegen" <<'MOCK'
#!/bin/bash
echo "generate $*"
cat "$3"
exit "${generate_status:-0}"
MOCK
cat > "$tmp/xcodebuild" <<'MOCK'
#!/bin/bash
echo "build $*"
[[ -z ${DEVELOPMENT_TEAM+x} ]] || exit 1
exit "${build_status:-0}"
MOCK
printf '#!/bin/bash\necho built.shiori\n' > "$tmp/plutil"
chmod +x "$tmp"/*
python=$(python3 -c 'import sys; print(sys.executable)')
ln -s "$python" "$tmp/python3"
for tool in dirname cat mktemp rm; do
  ln -s "$(command -v "$tool")" "$tmp/$tool"
done
export PATH="$tmp"

one='{"platform":"com.apple.platform.iphoneos","simulator":false,"available":true,"modelCode":"iPhone17,1","operatingSystemVersion":"17.1 (test)","identifier":"A","name":"Phone"}'
two=${one/\"A\"/\"B\"}
export phones="[null,{},42,${two/false/true},${two/true/false},${two/iPhone/iPad},
${two/17.1 /16.1 },${two/iphoneos/appletvos},${two/\"B\"/\"\"},
${two/\"iPhone17,1\"/null},${two/17.1 /bad },{\"ignored\":true,${two#\{},$one]"

run() { scripts/install_ios.sh "$@" >"$tmp/log" 2>&1; }
failed() { cat "$tmp/log"; exit 1; }
expect() { [[ $(<"$tmp/log") == *"$1"* ]] || failed; }
absent() { [[ $(<"$tmp/log") != *"$1"* ]] || failed; }
reject() {
  local reason=$1
  shift
  if run "$@"; then failed; fi
  expect "$reason"
  absent "Traceback"
  absent "generate "
  absent "build -project"
  absent "device install"
}

run || failed
expect 'include: [project.yml]'
expect 'DEVELOPMENT_TEAM: "ABCDE12345"'
expect 'CODE_SIGN_STYLE: Automatic'
expect 'PRODUCT_BUNDLE_IDENTIFIER: "test.shiori"'
for setting in DEVELOPMENT_TEAM CODE_SIGN_STYLE PRODUCT_BUNDLE_IDENTIFIER; do
  absent "$setting="
done
expect 'platform=iOS,id=A'
expect 'device install app --device A '
expect 'process launch --device A --terminate-existing built.shiori'
reject "Requested iPhone unavailable" B
DEVELOPMENT_TEAM='' reject "Set DEVELOPMENT_TEAM"
DEVELOPMENT_TEAM=abcd123456 reject "Invalid DEVELOPMENT_TEAM"
SHIORI_IOS_BUNDLE_ID='bad..id' reject "Invalid SHIORI_IOS_BUNDLE_ID"
find_status=1 reject "Select full Xcode"
discovery_status=1 reject "xcdevice discovery failed"
absent "pairing"
phones='broken' reject "Invalid JSON"
absent "pairing"
phones='null' reject "Expected a JSON array"
phones='[]' reject "No available iPhone"
phones="[$one,$two]"
reject "Multiple iPhones"
SHIORI_IOS_DEVICE=B run || failed
expect 'platform=iOS,id=B'
SHIORI_IOS_DEVICE=B run A || failed
expect 'device install app --device A '
phones="[$one]"
unset SHIORI_IOS_BUNDLE_ID
run || failed
absent 'PRODUCT_BUNDLE_IDENTIFIER'
if generate_status=1 run; then failed; fi
expect 'generate '
absent 'build -project'
if build_status=1 run; then failed; fi
expect 'Build failed'
absent 'device install'
if fail_action=install run; then failed; fi
expect 'Install failed'
absent 'process launch'
if fail_action=process run; then failed; fi
expect 'Installed but launch failed'
rm "$tmp/xcodegen"
reject 'Missing required tool: xcodegen'
