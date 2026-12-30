#!/bin/bash
# Build local candidates only. Never tag, sign with publisher keys, or upload.
set -euo pipefail
[[ $# == 3 && $2 =~ ^[1-9][0-9]{0,8}$ ]] || { echo "usage: $0 TAG BUILD_NUMBER NEW_OUTPUT_DIRECTORY" >&2; exit 1; }
go run ./cmd/shiori-release validate-tag "$1"
[[ -z "$(git status --porcelain)" ]] || { echo "Use a clean checkout." >&2; exit 1; }
target="$(go env GOOS)-$(go env GOARCH)"
commit=$(git rev-parse HEAD)
export SHIORI_RELEASE_TAG=$1 SHIORI_BUILD_NUMBER=$2
pkg=github.com/3arc-dev/shiori/internal/release
export SHIORI_RELEASE_FLAGS="-X $pkg.Version=$1 -X $pkg.Commit=$commit"
mkdir "$3"
out=$(cd "$3" && pwd)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
base="shiori-$1-$target"
case "$target" in
  linux-amd64)
    make -C linux install BUILD="$stage/build" DESTDIR="$stage/tree" PREFIX="" \
      GO_BUILD_FLAGS="-trimpath -ldflags '$SHIORI_RELEASE_FLAGS'"
    cp linux/dev._3arc.shiori.desktop "$stage/tree/share/applications/"
    cp LICENSE linux/dev.3arc.shiori.policy "$stage/tree/share/shiori/"
    scripts/release-notices "$stage/tree/share/shiori/Notices"
    tar --format=ustar --owner=0 --group=0 -czf "$out/$base.tar.gz" -C "$stage/tree" bin share
    ;;
  darwin-arm64)
    macos/build_app.sh
    codesign --verify --deep --strict macos/build/shiori.app
    (cd macos/build && COPYFILE_DISABLE=1 zip -qrX "$out/$base.zip" shiori.app)
    ;;
  *) echo "Unsupported desktop target" >&2; exit 1 ;;
esac
go build -trimpath -ldflags "$SHIORI_RELEASE_FLAGS" -o "$out/shiori-recovery-$1-$target" ./cmd/shiori-recovery
if [[ $target == linux-amd64 ]]; then
  (cd "$out" && sha256sum shiori-* > SHA256SUMS)
else
  (cd "$out" && shasum -a 256 shiori-* > SHA256SUMS)
fi
printf 'Candidate %s %s %s\n' "$1" "$commit" "$target"
