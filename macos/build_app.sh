#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
configuration=release
case "$#:${1:-}" in
  0:|1:--frontend-only) ;;
  1:--debug)
    if [[ -n "${SHIORI_RELEASE_TAG:-}" ]]; then
      echo "Release packaging requires a release build." >&2
      exit 1
    fi
    configuration=debug ;;
  *) echo "Usage: $0 [--frontend-only|--debug]" >&2; exit 2 ;;
esac
products=macos/.build/$configuration
app="$PWD/macos/build/shiori.app"
contents="$app/Contents"
resources="$contents/Resources"

if [[ ${1:-} == --frontend-only ]]; then
  core=/Applications/shiori.app/Contents/Resources/bin/shiori
  if [[ ! -x "$core" || -n "${SHIORI_RELEASE_TAG:-}" ]]; then
    echo "A frontend-only build requires an installed core and a development build." >&2
    exit 1
  fi
fi

if [[ "$configuration" == debug && "${GITHUB_ACTIONS:-}" == true ]]; then
  swift build --disable-sandbox --package-path macos --build-tests -debug-info-format none
else
  swift build -c "$configuration" --package-path macos
fi
if [[ ! -f "$products/shiori" ]]; then
  echo "Built binary not found: $products/shiori" >&2
  exit 1
fi

rm -rf "$app"
mkdir -p "$contents/MacOS" "$resources/bin"
cp -R "$products/Shiori_ApprovalPrompts.bundle" "$products/Shiori_ShioriShared.bundle" "$products/Shiori_ShioriApp.bundle" "$resources/"
install -m 755 "$products/shiori" "$contents/MacOS/shiori"

if [[ ${1:-} == --frontend-only ]]; then
  cp "$core" "$resources/bin/shiori"
else
  version=dev
  if commit=$(git rev-parse --short=12 HEAD); then
    version="dev-$commit"
  fi
  go_cmd=(go)
  if command -v mise >/dev/null 2>&1; then
    go_cmd=(mise exec -- go)
  fi
  flags="-X github.com/3arc-dev/shiori/internal/cli.buildVersion=$version"
  if [[ -n "${SHIORI_RELEASE_TAG:-}" ]]; then
    flags="${SHIORI_RELEASE_FLAGS:?}"
  fi
  GOTOOLCHAIN=local CGO_ENABLED=0 "${go_cmd[@]}" build -trimpath \
    -ldflags "$flags" \
    -o "$resources/bin/shiori" ./cmd/shiori
  chmod 755 "$resources/bin/shiori"
fi

if [[ -f macos/Resources/AppIcon.icns ]]; then
  cp macos/Resources/AppIcon.icns "$resources/"
fi

cat > "$contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleExecutable</key>
  <string>shiori</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>dev.3arc.shiori</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>shiori</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>0.1.0</string>
  <key>CFBundleVersion</key>
  <string>1</string>
  <key>CFBundleURLTypes</key>
  <array>
    <dict>
      <key>CFBundleURLName</key>
      <string>dev.3arc.shiori.url</string>
      <key>CFBundleURLSchemes</key>
      <array>
        <string>shiori</string>
      </array>
    </dict>
  </array>
  <key>LSMinimumSystemVersion</key>
  <string>14.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
</dict>
</plist>
PLIST

if [[ -n "${SHIORI_RELEASE_TAG:-}" ]]; then
  marketing="${SHIORI_RELEASE_TAG#v}"
  plutil -replace CFBundleShortVersionString -string "${marketing%%-*}" "$contents/Info.plist"
  plutil -replace CFBundleVersion -string "${SHIORI_BUILD_NUMBER:?}" "$contents/Info.plist"
  plutil -insert ShioriRelease -string "$SHIORI_RELEASE_TAG" "$contents/Info.plist"
  plutil -insert ShioriCommit -string "$(git rev-parse HEAD)" "$contents/Info.plist"
  cp LICENSE "$resources/"
  GOTOOLCHAIN=local CGO_ENABLED=0 scripts/release-notices "$resources/Notices" "${go_cmd[@]}"
  swiftc -O macos/update-auth.swift -o "$resources/bin/shiori-auth"
  codesign --force --sign - "$resources/bin/shiori-auth"
  codesign --force --sign - "$resources/bin/shiori"
fi
codesign --force --deep --sign - "$app"
echo "Built macOS native app: $app"
