#!/bin/sh
# Produce local assets for a single, immutable GitHub release. Never upload.
set -eu
[ "$#" -eq 1 ] || { echo 'Usage: sh scripts/package-release.sh NEW_DIRECTORY' >&2; exit 2; }
[ "$(uname -s)-$(uname -m)" = Darwin-arm64 ] || { echo 'Build on Apple Silicon macOS.' >&2; exit 1; }
root=$(CDPATH='' cd "$(dirname "$0")/.." && pwd -P)
version=$(sed -n 's/^const sourceVersion = "\(v[0-9]*\.[0-9]*\.[0-9]*\)"$/\1/p' "$root/internal/cli/build.go")
printf '%s\n' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'
mkdir -m 700 "$1"
out=$(CDPATH='' cd "$1" && pwd -P)
cd "$root"
asset=nixmug-darwin-arm64
# Keep VCS metadata so a test build between tags still reports "untagged".
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 GOWORK=off go build -trimpath -o "$out/$asset" .
codesign --verify "$out/$asset"
case $("$out/$asset" version) in
  "NixMug $version"|"NixMug $version ("*) ;;
  *) echo 'Unexpected release version.' >&2; exit 1 ;;
esac
cd "$out"
digest=$(shasum -a 256 < "$asset")
sed -e "s/^release_tag=''$/release_tag='$version'/" \
    -e "s/^release_sha256=''$/release_sha256='${digest%% *}'/" \
    "$root/install.sh" > install.sh
grep -Fxq "release_sha256='${digest%% *}'" install.sh
shasum -a 256 "$asset" install.sh > SHA256SUMS
shasum -a 256 -c SHA256SUMS
