#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export PATH="$tmp:$PATH" DEVELOPMENT_TEAM=TEST SHIORI_IOS_BUNDLE_ID=test.shiori
unset SHIORI_IOS_DEVICE
cat > "$tmp/xcrun" <<'MOCK'
#!/bin/bash
if [[ $1 == xcdevice ]]; then
  echo "$phones"
else
  echo "$*"
fi
MOCK
printf '#!/bin/bash\necho "$*"\nexit "${status:-0}"\n' > "$tmp/xcodebuild"
printf '#!/bin/bash\necho test.shiori\n' > "$tmp/plutil"
cp "$tmp/plutil" "$tmp/xcodegen"
chmod +x "$tmp"/*

one='{"simulator":false,"available":true,"modelCode":"iPhone17,1","operatingSystemVersion":"17.1 (test)","identifier":"A","name":"Phone"}'
two=${one/\"A\"/\"B\"}
export phones="[$one,${two/false/true},${two/true/false},${two/iPhone/iPad},${two/17.1 /16.1 /}]"
run() { scripts/install_ios.sh "$@" >"$tmp/log" 2>&1; }
reject() {
  if run "$@" || rg -q 'device install' "$tmp/log"; then
    cat "$tmp/log"
    exit 1
  fi
}

run
rg -q 'platform=iOS,id=A .*PRODUCT_BUNDLE_IDENTIFIER=test.shiori' "$tmp/log"
rg -q 'device install app --device A ' "$tmp/log"
rg -q 'process launch --device A --terminate-existing test.shiori' "$tmp/log"
reject B
status=1 reject
phones="[$one,$two]"
reject
SHIORI_IOS_DEVICE=A run B
rg -q 'device install app --device B ' "$tmp/log"
phones='[]' reject
