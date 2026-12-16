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
cat > "$work/tools/curl" <<'FETCH'
#!/bin/sh
case "$FETCH_MODE" in
  failed) exit 22 ;;
  empty) exit 0 ;;
  partial) echo 'touch "$HOME/partial"'; exit 18 ;;
  success) cat "$NIXMUG_TEST_SOURCE/install.sh" ;;
  *) exit 1 ;;
esac
FETCH
chmod 700 "$work/tools/curl"
ln -s curl "$work/tools/gh"
for tool in curl gh; do
  example=$(grep -F "script=\$($tool " "$source_dir/README.md")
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
installed_version=$(mug --version)
printf '%s\n' "$installed_version" | grep -Eq '^NixMug v[0-9]+\.[0-9]+\.[0-9]+-dev$'
test "$(nixmug --version)" = "$installed_version"
test -z "$(ls -A "$TMPDIR")"
test ! -e "$HOME/.local/share/nixmug/nixmug.lock"

for tool in curl gh; do
  example=$(grep -F "script=\$($tool " "$source_dir/README.md")
  FETCH_MODE=success /bin/sh -c "$example"
  test "$(mug --version)" = "$installed_version"
  test -z "$(ls -A "$TMPDIR")"
done

# A failed rebuild must leave the previous installation usable.
printf '#!/bin/sh\nexit 1\n' > "$work/tools/go"
chmod 700 "$work/tools/go"
if /bin/sh < "$source_dir/install.sh" 2>/dev/null; then
  echo 'failed build was reported as successful' >&2
  exit 1
fi
test "$(mug --version)" = "$installed_version"
test -z "$(ls -A "$TMPDIR")"
echo 'Installer checks passed.'
