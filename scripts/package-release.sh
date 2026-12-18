#!/bin/sh
# Produce local assets for a single, immutable GitHub release. Never upload.
set -eu
[ "$#" -eq 1 ] || { echo 'Usage: sh scripts/package-release.sh NEW_DIRECTORY' >&2; exit 2; }
[ "$(uname -s)-$(uname -m)" = Darwin-arm64 ] || { echo 'Build on Apple Silicon macOS.' >&2; exit 1; }
root=$(CDPATH='' cd "$(dirname "$0")/.." && pwd -P)
version=$(sed -n 's/^const sourceVersion = "\(v[0-9]*\.[0-9]*\.[0-9]*\)"$/\1/p' "$root/internal/cli/build.go")
printf '%s\n' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'
# Some Nix builds omit the license from GOROOT. Use the upstream copy
# checked into this repository when the toolchain does not ship it.
goroot=$(cd "$root" && GOWORK=off go env GOROOT)
go_license="$goroot/LICENSE"
if [ ! -e "$go_license" ]; then
  go_license="$root/scripts/GO_LICENSE.txt"
fi
if [ ! -f "$go_license" ] || [ ! -r "$go_license" ] || [ ! -s "$go_license" ]; then
  echo "Missing Go license at $go_license. Restore it before packaging." >&2
  exit 1
fi
mkdir -m 700 "$1"
out=$(CDPATH='' cd "$1" && pwd -P)
cd "$root"
asset=nixmug-darwin-arm64
# Use the same deployment target for cached cgo objects and the final link.
export MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS="-O2 -g -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
export CGO_LDFLAGS="-O2 -g -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
# Require an exact tag for distribution. The offline installer test explicitly disables VCS metadata.
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 GOWORK=off go build -trimpath -o "$out/$asset" .
codesign --verify "$out/$asset"
actual=$("$out/$asset" version)
if [ "$actual" != "NixMug $version" ] || [ "${GOFLAGS:-}" != "-buildvcs=false" ]; then
  revision=$(git rev-parse --short=8 HEAD | cut -c 1-8)
  [ "$actual" = "NixMug $version ($revision)" ] && [ "$(git rev-parse "$version^{commit}")" = "$(git rev-parse HEAD)" ] ||
    { echo "Expected a clean checkout tagged $version." >&2; exit 1; }
fi
cd "$out"
digest=$(shasum -a 256 < "$asset")
sed -e "s/^release_tag=''$/release_tag='$version'/" \
    -e "s/^release_sha256=''$/release_sha256='${digest%% *}'/" \
    "$root/install.sh" > install.sh
grep -Fxq "release_tag='$version'" install.sh
grep -Fxq "release_sha256='${digest%% *}'" install.sh
{
  cat "$root/LICENSE"
  printf '\n'
  cat "$root/THIRD_PARTY_NOTICES.md"
  printf '\n## Go runtime and standard library\n\n'
  cat "$go_license"
} > NOTICES.txt
shasum -a 256 "$asset" install.sh NOTICES.txt > SHA256SUMS
shasum -a 256 -c SHA256SUMS
