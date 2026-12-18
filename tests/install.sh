#!/bin/sh
# Exercise stdin installation without contacting GitHub or using the real home.
set -eu

source_dir=$(CDPATH='' cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/nixmug-test.XXXXXXXX")
trap 'rm -rf "$work"' 0
trap 'exit 1' HUP INT TERM
go_bin=$(go env GOROOT)/bin
GOCACHE=$(go env GOCACHE)
GOMODCACHE=$(go env GOMODCACHE)
export GOCACHE GOMODCACHE GOTOOLCHAIN=local
export HOME="$work/home" TMPDIR="$work/temp dir"
export PATH="$work/tools:$HOME/.local/bin:$go_bin:/usr/bin:/bin:/usr/sbin:/sbin"
export NIXMUG_TEST_SOURCE="$source_dir"
mkdir "$HOME" "$TMPDIR" "$work/tools" "$work/unrelated"

# Stand in for git clone only. Build and run the real CLI from the copied tree.
cat > "$work/tools/git" <<'GIT'
#!/bin/sh
set -eu
test "$1" = clone
test "${FAIL_CLONE:-0}" = 0
while [ "$#" -gt 2 ]; do shift; done
test "$1" = https://github.com/Twil3akine/nixmug.git
mkdir "$2"
cd "$NIXMUG_TEST_SOURCE"
cp -R apps internal main.go go.mod go.sum install.sh "$2/"
GIT
chmod 700 "$work/tools/git"
cd "$work/unrelated"
printf 'module unrelated\n' > go.mod
printf 'this must never be built\n' > main.go

if FAIL_CLONE=1 /bin/sh < "$source_dir/install.sh" 2>/dev/null; then
  echo 'failed clone was reported as successful' >&2
  exit 1
fi
test ! -e "$HOME/.local"
test -z "$(ls -A "$TMPDIR")"

# Test the documented commands, including a partial response that must not run.
if [ "$(uname -s)-$(uname -m)" = Darwin-arm64 ]; then
  export NIXMUG_TEST_RELEASE="$work/release"
  GOFLAGS=-buildvcs=false sh "$source_dir/scripts/package-release.sh" "$NIXMUG_TEST_RELEASE"
  grep -Fq 'Copyright 2009 The Go Authors.' "$NIXMUG_TEST_RELEASE/NOTICES.txt"
fi
cat > "$work/tools/curl" <<'FETCH'
#!/bin/sh
if [ "${0##*/}" = gh ] && [ "$1" = release ]; then
  set -eu
  test "$#" -eq 5
  test "$2" = download
  test "$4" = --repo
  test "$5" = Twil3akine/nixmug
  grep -Fxq "release_tag='$3'" "$NIXMUG_TEST_RELEASE/install.sh"
  cp "$NIXMUG_TEST_RELEASE/"* .
  exit 0
fi
for arg in "$@"; do
  case "$arg" in
    */download/*/nixmug-darwin-arm64)
      case "${ASSET_MODE:-ok}" in
        corrupt) echo 'corrupt binary' ;;
        failed) exit 22 ;;
        partial) echo 'partial binary'; exit 18 ;;
        ok) cat "$NIXMUG_TEST_RELEASE/nixmug-darwin-arm64" ;;
      esac
      exit $? ;;
  esac
done
case "$FETCH_MODE" in
  failed) exit 22 ;;
  empty) exit 0 ;;
  partial) echo 'touch "$HOME/partial"'; exit 18 ;;
  success)
    if [ "${0##*/}" = curl ] && [ -n "${NIXMUG_TEST_RELEASE:-}" ]; then
      cat "$NIXMUG_TEST_RELEASE/install.sh"
    else
      cat "$NIXMUG_TEST_SOURCE/install.sh"
    fi ;;
  *) exit 1 ;;
esac
FETCH
chmod 700 "$work/tools/curl"
ln -s curl "$work/tools/gh"
example_for() {
  case "$1" in
    curl) grep -F 'script=$(curl ' "$source_dir/CONTRIBUTING.md" ;;
    gh) grep -F 'script=$(gh ' "$source_dir/docs/cli.md" ;;
  esac
}
for tool in curl gh; do
  example=$(example_for "$tool")
  for mode in failed empty partial; do
    if FETCH_MODE=$mode /bin/sh -c "$example"; then
      echo "unexpected success after $mode download via $tool" >&2
      exit 1
    fi
    test ! -e "$HOME/partial"
    test ! -e "$HOME/.local"
  done
done

/bin/sh < "$source_dir/install.sh"
installed_version=$(mug version)
printf '%s\n' "$installed_version" | grep -Eq '^NixMug v[0-9]+\.[0-9]+\.[0-9]+$'
test "$(nixmug version)" = "$installed_version"
test -z "$(ls -A "$TMPDIR")"
test ! -e "$HOME/.local/share/nixmug/nixmug.lock"

for tool in gh curl; do
  example=$(example_for "$tool")
  FETCH_MODE=success /bin/sh -c "$example"
  case "$(mug version)" in "$installed_version"*) ;; *) exit 1 ;; esac
  test -z "$(ls -A "$TMPDIR")"
done
installed_version=$(mug version)

# A failed rebuild must leave the previous installation usable.
printf '#!/bin/sh\nexit 1\n' > "$work/tools/go"
chmod 700 "$work/tools/go"
if /bin/sh < "$source_dir/install.sh" 2>/dev/null; then
  echo 'failed build was reported as successful' >&2
  exit 1
fi
test "$(mug version)" = "$installed_version"
test -z "$(ls -A "$TMPDIR")"
if [ -n "${NIXMUG_TEST_RELEASE:-}" ]; then
  printf '#!/bin/sh\nexit 1\n' > "$work/tools/git"
  before=$(shasum -a 256 "$HOME/.local/bin/mug")
  for mode in failed corrupt partial; do
    if ASSET_MODE=$mode FETCH_MODE=success /bin/sh -c "$example" 2>/dev/null; then
      echo "unexpected success with $mode binary" >&2
      exit 1
    fi
    test "$(shasum -a 256 "$HOME/.local/bin/mug")" = "$before"
  done
  HOME="$work/fresh"
  mkdir "$HOME"
  PATH="$work/tools:$HOME/.local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
  FETCH_MODE=success /bin/sh -c "$example"
  test "$(mug version)" = "$installed_version"
  sh "$NIXMUG_TEST_RELEASE/install.sh"
  test "$(nixmug version)" = "$installed_version"

  # Exercise the public Quick start on a fresh Mac without ~/.local/bin on PATH.
  quick_start=$(awk '
    /^## Quick start$/ { section=1; next }
    section && /^## / { exit }
    section && /^```sh$/ { block=1; next }
    block && /^```$/ { exit }
    block
  ' "$source_dir/README.md")
  test -n "$quick_start"
  HOME="$work/readme-home"
  mkdir "$HOME"
  cd "$HOME"
  printf 'setopt noclobber\n' > .zshenv
  PATH="$work/tools:/usr/bin:/bin:/usr/sbin:/sbin"
  test "$quick_start" = 'curl -fsSL https://github.com/Twil3akine/nixmug/releases/latest/download/install.sh | zsh -f'
  if sed '$d' "$NIXMUG_TEST_RELEASE/install.sh" | /bin/zsh 2>/dev/null; then
    echo 'truncated installer reported success' >&2
    exit 1
  fi
  test ! -e "$HOME/.local"
  FETCH_MODE=success SHELL=/bin/zsh ZDOTDIR="$HOME" /bin/zsh -f -c "$quick_start" > "$work/guide"
  grep -Fq 'export PATH="$HOME/.local/bin:$PATH"' "$work/guide"
  grep -Fq "\"$HOME/.local/bin/mug\" doctor" "$work/guide"
  SHELL=/usr/local/bin/fish /bin/sh "$NIXMUG_TEST_RELEASE/install.sh" > "$work/guide"
  grep -Fq 'fish_add_path "$HOME/.local/bin"' "$work/guide"
  test ! -e "$HOME/.zprofile"
  test ! -e "$HOME/.config/fish/config.fish"
  export PATH="$HOME/.local/bin:$PATH"
  test "$(mug version)" = "$installed_version"
  cmp "$NIXMUG_TEST_RELEASE/nixmug-darwin-arm64" "$HOME/.local/share/nixmug/cli/nixmug"
  # The fallback must never tell users to run an unrelated mug.
  HOME="$work/conflict"
  mkdir -p "$HOME/.local/bin"
  printf '#!/bin/sh\necho other-tool\n' > "$HOME/.local/bin/mug"
  chmod 700 "$HOME/.local/bin/mug"
  PATH="$work/tools:/usr/bin:/bin:/usr/sbin:/sbin"
  sh "$NIXMUG_TEST_RELEASE/install.sh" > "$work/guide"
  grep -Fq "\"$HOME/.local/bin/nixmug\" doctor" "$work/guide"
  test "$("$HOME/.local/bin/mug")" = other-tool
  test "$("$HOME/.local/bin/nixmug" version)" = "$installed_version"
fi
echo 'Installer checks passed.'
