#!/bin/sh

set -eu
set -f

# Filled by scripts/package-release.sh for the release installer only.
release_tag=''
release_sha256=''
case ${0##*/} in
  sh|-sh|bash|-bash|dash|zsh|-zsh|ksh) from_shell=1 ;;
  *) from_shell=0 ;;
esac

fail() {
  printf 'NixMug installer: %s\n' "$*" >&2
  exit 1
}

exists() {
  [ -e "$1" ] || [ -L "$1" ]
}

require_directory() {
  dir=$1
  if [ -L "$dir" ]; then
    fail "expected a real directory, found a symlink: $dir"
  fi
  if exists "$dir"; then
    [ -d "$dir" ] || fail "expected a directory: $dir"
  else
    (umask 077 && mkdir "$dir") || fail "could not create directory: $dir"
  fi
}

is_our_link() {
  link=$1
  target=$2
  [ -L "$link" ] || return 1
  [ "$(readlink "$link")" = "$target" ]
}

path_has_external_command() {
  name=$1
  target=$2
  rest=${PATH-}
  while :; do
    case $rest in
      *:*) dir=${rest%%:*}; rest=${rest#*:}; more=1 ;;
      *) dir=$rest; more=0 ;;
    esac
    [ -n "$dir" ] || dir=.
    candidate=$dir/$name
    if exists "$candidate"; then
      if ! is_our_link "$candidate" "$target"; then
        return 0
      fi
    fi
    [ "$more" -eq 1 ] || break
  done
  return 1
}

path_contains_local_bin() {
  rest=${PATH-}
  while :; do
    case $rest in
      *:*) dir=${rest%%:*}; rest=${rest#*:}; more=1 ;;
      *) dir=$rest; more=0 ;;
    esac
    while [ "$dir" != / ] && [ "${dir%/}" != "$dir" ]; do
      dir=${dir%/}
    done
    [ "$dir" = "$BIN_DIR" ] && return 0
    [ "$more" -eq 1 ] || break
  done
  return 1
}

# When the script comes from stdin, $0 is the shell. Build a fresh checkout
# in a private directory and never use the caller's working tree as source.
install_from_github() (
  command -v git >/dev/null 2>&1 || fail 'Git is required to download the NixMug source.'
  command -v go >/dev/null 2>&1 || fail 'Go 1.22 or later is required to build NixMug.'
  case ${TMPDIR:-/tmp} in
    /*) ;;
    *) fail 'TMPDIR must be an absolute path.' ;;
  esac
  work=$(mktemp -d "${TMPDIR:-/tmp}/nixmug-install.XXXXXXXX") || fail 'could not create a temporary checkout.'
  trap 'rm -rf "$work"' 0
  trap 'exit 1' HUP INT TERM
  printf 'Downloading NixMug source for this installation...\n'
  GIT_TERMINAL_PROMPT=0 git clone --quiet --depth 1 --branch main --single-branch \
    https://github.com/Twil3akine/nixmug.git "$work/source" </dev/null ||
    fail 'could not download NixMug. Check your connection and GitHub repository access.'
  GOWORK=off /bin/sh "$work/source/install.sh" </dev/null
)

# Parse all steps before making changes when the installer arrives on stdin.
{
if [ -n "$release_tag" ]; then
  [ "$(uname -s)-$(uname -m)" = Darwin-arm64 ] || fail 'this release requires macOS on Apple Silicon.'
  os_version=$(/usr/bin/sw_vers -productVersion)
  [ "${os_version%%.*}" -ge 13 ] || fail 'this release requires macOS 13 or later.'
  [ "${#release_sha256}" -eq 64 ] || fail 'missing release checksum.'
elif [ "$from_shell" -eq 1 ]; then
  install_from_github
  exit $?
fi

[ -n "${HOME-}" ] || fail 'HOME is empty; set it to an absolute home directory and retry.'
case $HOME in
  /*) ;;
  *) fail 'HOME must be an absolute path.' ;;
esac
case "/$HOME/" in
  */./*|*/../*) fail 'HOME cannot contain dot or dot-dot path components.' ;;
esac
while [ "$HOME" != / ] && [ "${HOME%/}" != "$HOME" ]; do
  HOME=${HOME%/}
done
[ "$HOME" != / ] || fail 'HOME cannot be the filesystem root.'
[ ! -L "$HOME" ] || fail 'HOME cannot be a symbolic link.'
[ -d "$HOME" ] || fail "HOME is not an existing directory: $HOME"
resolved_home=$(CDPATH='' cd -P "$HOME" 2>/dev/null && pwd -P) || fail 'HOME cannot be resolved as a physical directory.'
[ "$resolved_home" != / ] || fail 'HOME cannot resolve to the filesystem root.'

if [ "$from_shell" -eq 0 ]; then
  SCRIPT_DIR=$(CDPATH='' cd "$(dirname "$0")" 2>/dev/null && pwd -P) || fail 'could not locate the installer directory.'
  if [ -z "$release_tag" ]; then
    [ -f "$SCRIPT_DIR/go.mod" ] && [ -f "$SCRIPT_DIR/main.go" ] && [ -f "$SCRIPT_DIR/internal/cli/run.go" ] ||
      fail 'expected a NixMug source checkout. Use the installer from a release or run ./install.sh inside the repository.'
  fi
fi
BIN_DIR=$HOME/.local/bin
SHARE_DIR=$HOME/.local/share
APP_DIR=$SHARE_DIR/nixmug
CLI_DIR=$APP_DIR/cli
REAL_BIN=$CLI_DIR/nixmug
MARKER=$CLI_DIR/.nixmug-development-install
NIXMUG_LINK=$BIN_DIR/nixmug
MUG_LINK=$BIN_DIR/mug

require_directory "$HOME/.local"
require_directory "$SHARE_DIR"
require_directory "$APP_DIR"
require_directory "$CLI_DIR"
require_directory "$BIN_DIR"

owned=0
if exists "$MARKER"; then
  [ -f "$MARKER" ] && [ ! -L "$MARKER" ] || fail "unrecognized install marker: $MARKER"
  IFS= read -r marker_value < "$MARKER" || marker_value=
  [ "$marker_value" = 'nixmug-development-install-v1' ] || fail "unrecognized install marker: $MARKER"
  owned=1
fi

if exists "$REAL_BIN"; then
  [ "$owned" -eq 1 ] || fail "refusing to overwrite an unmanaged file: $REAL_BIN"
  [ -f "$REAL_BIN" ] && [ ! -L "$REAL_BIN" ] || fail "managed executable path is not a regular file: $REAL_BIN"
fi

if exists "$NIXMUG_LINK" && ! is_our_link "$NIXMUG_LINK" "$REAL_BIN"; then
  fail "refusing to overwrite an existing nixmug command: $NIXMUG_LINK"
fi
if path_has_external_command nixmug "$REAL_BIN"; then
  fail 'another nixmug command is already on PATH; it was left untouched.'
fi

if exists "$MUG_LINK" && ! is_our_link "$MUG_LINK" "$REAL_BIN"; then
  mug_destination_conflict=1
else
  mug_destination_conflict=0
fi

tmp_bin=
tmp_marker=
cleanup() {
  [ -z "$tmp_bin" ] || rm -f "$tmp_bin"
  [ -z "$tmp_marker" ] || rm -f "$tmp_marker"
}
trap cleanup 0
trap 'exit 1' HUP INT TERM

tmp_bin=$(mktemp "$CLI_DIR/.nixmug-build.XXXXXX") || fail "could not create a temporary file in $CLI_DIR"
if [ "$owned" -eq 0 ]; then
  tmp_marker=$(mktemp "$CLI_DIR/.nixmug-marker.XXXXXX") || fail "could not create a temporary file in $CLI_DIR"
  printf '%s\n' 'nixmug-development-install-v1' > "$tmp_marker"
fi

if [ -n "$release_tag" ]; then
  asset=nixmug-darwin-arm64
  if [ "$from_shell" -eq 0 ] && [ -f "$SCRIPT_DIR/$asset" ] && [ ! -L "$SCRIPT_DIR/$asset" ]; then
    cat "$SCRIPT_DIR/$asset" > "$tmp_bin" || fail 'could not read the release file.'
  else
    curl -q -fsSL --proto '=https' --proto-redir '=https' --connect-timeout 15 --max-time 300 \
      "https://github.com/Twil3akine/nixmug/releases/download/$release_tag/$asset" > "$tmp_bin" ||
      fail 'download failed. Check the release and your connection.'
  fi
  digest=$(shasum -a 256 < "$tmp_bin") || fail 'cannot compute SHA-256.'
  [ "${digest%% *}" = "$release_sha256" ] || fail 'SHA-256 mismatch. The existing installation is unchanged.'
else
  (CDPATH='' cd "$SCRIPT_DIR" && go build -trimpath -o "$tmp_bin" .) || fail 'go build failed.'
fi
chmod 755 "$tmp_bin" || fail "could not set executable permissions: $tmp_bin"

if [ "$owned" -eq 0 ]; then
  mv "$tmp_marker" "$MARKER" || fail "could not create install marker: $MARKER"
  tmp_marker=
fi
mv -f "$tmp_bin" "$REAL_BIN" || fail "could not install executable: $REAL_BIN"
tmp_bin=

if ! exists "$NIXMUG_LINK"; then
  ln -s "$REAL_BIN" "$NIXMUG_LINK" || fail "could not create command link: $NIXMUG_LINK"
fi

if path_has_external_command mug "$REAL_BIN"; then
  if is_our_link "$MUG_LINK" "$REAL_BIN"; then
    rm "$MUG_LINK" || fail "could not remove the managed mug link that would shadow an existing command: $MUG_LINK"
  fi
  mug_path_conflict=1
else
  mug_path_conflict=0
fi

if [ "$mug_destination_conflict" -eq 0 ] && [ "$mug_path_conflict" -eq 0 ] && ! exists "$MUG_LINK"; then
  ln -s "$REAL_BIN" "$MUG_LINK" || fail "could not create command link: $MUG_LINK"
fi

command_name=mug
if [ "$mug_destination_conflict" -eq 1 ] || [ "$mug_path_conflict" -eq 1 ]; then
  command_name=nixmug
  printf 'Kept the existing mug command. Use nixmug instead.\n'
fi
printf 'Installed NixMug at %s/%s\n' "$BIN_DIR" "$command_name"
if ! path_contains_local_bin; then
  printf 'To use %s in this terminal, run:\n' "$command_name"
  case "${SHELL-}" in
    */fish) printf '  fish_add_path "$HOME/.local/bin"\n' ;;
    *) printf '  export PATH="$HOME/.local/bin:$PATH"\n'
       printf 'For future zsh sessions, add that line to ~/.zprofile.\n' ;;
  esac
  printf 'Or run directly: "%s/%s" doctor\n' "$BIN_DIR" "$command_name"
else
  printf 'Next: %s doctor\n' "$command_name"
fi
printf 'Inspecting your Mac works now. CLI packages need Nix. Run %s setup to review installation.\n' "$command_name"
}
