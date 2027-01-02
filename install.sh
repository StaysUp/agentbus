#!/bin/sh
# Installs the agentbus binary from the latest GitHub release.
#
#   curl -fsSL https://raw.githubusercontent.com/staysup/agentbus/main/install.sh | sh
#
# Settings, all optional:
#   AGENTBUS_VERSION      a version such as 0.1.0; the latest release when unset
#   AGENTBUS_INSTALL_DIR  where to put the binary; ~/.local/bin when unset
#   AGENTBUS_RELEASE_URL  the folder holding the tarball and checksums.txt, such
#                         as file:///tmp/dist for a local build; needs
#                         AGENTBUS_VERSION. The GitHub release when unset.
#
# No turn needs an AppArmor profile. For an AgentBus up to 0.7.8 with agents in
# the box, on a system that restricts unprivileged user namespaces (Ubuntu 24.04
# and later), this adds one. The binary must be one only root can change:
#
#   curl -fsSL https://raw.githubusercontent.com/staysup/agentbus/main/install.sh | sudo sh -s apparmor /usr/local/bin/agentbus
#
# Installing such a version (AGENTBUS_VERSION) says so, and adds it as root with
# AGENTBUS_APPARMOR=yes.
#
# To take it away: sudo apparmor_parser -R /etc/apparmor.d/agentbus && sudo rm /etc/apparmor.d/agentbus
#
# A release up to 0.7.8 brings its own tools for the box in its tarball (srt
# and the Node.js it runs on, and on Linux bwrap, socat and ripgrep), and they
# go beside the binary as <install dir>/../libexec/agentbus-tools/<bundle>,
# where it looks for them. A later release has none, and an install of one
# leaves that folder as it is: an agentbus up to 0.7.8 that still runs keeps
# its tools.
#
set -eu

repo="staysup/agentbus"
dir="${AGENTBUS_INSTALL_DIR:-$HOME/.local/bin}"

say() { printf '%s\n' "$*"; }
fail() { printf 'agentbus install: %s\n' "$*" >&2; exit 1; }

# path_hint prints the line to add for this user's shell, to have $1 on PATH,
# first. It only prints: install.sh never edits a profile file. $2 is --move when
# $1 may be on PATH already, which fish needs to put it first.
path_hint() {
  case "$(basename "${SHELL:-}")" in
    zsh)
      say "  echo 'export PATH=\"$1:\$PATH\"' >> ~/.zshrc"
      say "  Then open a new terminal, or run: source ~/.zshrc"
      ;;
    bash)
      # Keep the tilde literal in the printed line. An expanded absolute path
      # is correct but harder to recognise and copy on another machine.
      profile='~/.bashrc'
      if [ "$(uname -s)" = Darwin ]; then profile='~/.bash_profile'; fi
      say "  echo 'export PATH=\"$1:\$PATH\"' >> $profile"
      say "  Then open a new terminal, or run: source $profile"
      ;;
    fish)
      say "  fish_add_path ${2:+$2 }$1"
      ;;
    *)
      say "  Add $1 to your shell's PATH."
      ;;
  esac
}

# in_quotes prints $1 as it goes between single quotes in a shell line.
in_quotes() {
  printf '%s' "$1" | sed "s/'/'\\\\''/g"
}

# next_steps says what to run now, with the binary just installed
# ($quoted_bin). On Linux with no display there is no browser to open here:
# up runs agents on this machine too, server runs control alone (#1001).
next_steps() {
  if [ "$os" = linux ] && [ -z "${DISPLAY:-}" ] && [ -z "${WAYLAND_DISPLAY:-}" ]; then
    say "Next: '$quoted_bin' up       to run control and agents on this machine"
    say "  or: '$quoted_bin' server   to run control alone, for agents on other machines"
    say "Either prints a one-time sign-in link. Behind an HTTPS proxy, add -url with its address."
  else
    say "Next: '$quoted_bin' up -open"
    say "It opens the cockpit in your browser, signed in."
  fi
}

# other_first says that another agentbus than the one just installed in $1 comes
# first on PATH, and what to do. The old one is left as it is: the person may
# still run it. False when a bare agentbus is the one just installed, by a link
# too, or none.
other_first() {
  other=$(command -v agentbus 2>/dev/null) || return 1
  case "$other" in
    /*) ;;
    *) return 1 ;; # no program: an alias, or a name relative to this folder
  esac
  [ ! "$other" -ef "$1/agentbus" ] || return 1
  say ""
  say "Warning: another agentbus comes first on your PATH: $other"
  say "When you type agentbus, that one runs, not the one just installed."
  say "To use the new one, put its folder first on your PATH:"
  path_hint "$1" --move
  say "Or remove the other one, once nothing runs it any more:"
  case "$(readlink "$other" 2>/dev/null)" in
    *Cellar/*) say "  brew uninstall agentbus" ;;
    *)
      sudo=
      [ -w "$(dirname "$other")" ] || sudo="sudo "
      say "  ${sudo}rm '$(in_quotes "$other")'"
      ;;
  esac
  say "Check it in a new terminal with: agentbus version"
}

# needs_apparmor: this system lets a program make an unprivileged user
# namespace only under an AppArmor profile that allows it.
needs_apparmor() {
  [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null)" = 1 ]
}

# plain_path: $1 holds only the characters a profile's path may hold.
# AppArmor reads that path as a pattern, and these are never part of one.
# cmd/agentbus's TestProfilePathPlain checks it.
# Spelled out, not as ranges: A-Z under a UTF-8 locale may take in ü.
plain_path() {
  case "$1" in
    "" | *[!abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._+-]*) return 1 ;;
  esac
}

# open_to_others prints the first of $1 and the folders above it that a
# user other than root may change: not owned by root, or writable by its
# group or others. Nothing when only root can change them. Whoever can
# change a profile's path can give its user namespaces to any program.
open_to_others() {
  p=$(readlink -f "$1" 2>/dev/null) || { printf '%s\n' "$1"; return; }
  while :; do
    s=$(stat -L -c '%u %a' "$p" 2>/dev/null) || { printf '%s\n' "$p"; return; }
    [ "${s%% *}" = 0 ] || { printf '%s\n' "$p"; return; }
    case "${s#* }" in
      *[2367]? | *[2367]) printf '%s\n' "$p"; return ;;
    esac
    [ "$p" = / ] && return
    p=$(dirname "$p")
  done
}

# old_release: $version is a release up to 0.7.8, whose agents may run in the
# box.
old_release() {
  case "$version" in
    0.[0-6].* | 0.7.[0-8] | 0.7.[0-8]-*) return 0 ;;
  esac
  return 1
}

# old_box is for a release up to 0.7.8 (old_release): on a system that needs
# it, it installs the AppArmor profile for the binary at $1 (root,
# AGENTBUS_APPARMOR=yes), or says the command.
old_box() {
  old_release || return 0
  needs_apparmor || return 0
  if [ "$(id -u)" = 0 ] && [ "${AGENTBUS_APPARMOR:-}" = yes ]; then
    # In a shell of its own: a refusal says why and the install goes on.
    (install_apparmor "$1") || true
    return 0
  fi
  say "agentbus $version cannot build the box here without an AppArmor profile, so agents that have it do not run."
  say "The profile needs a binary only root can change, such as one in /usr/local/bin. To install both, once:"
  say "  curl -fsSL https://raw.githubusercontent.com/$repo/main/install.sh | sudo AGENTBUS_VERSION=$version AGENTBUS_APPARMOR=yes sh"
}

# install_tools puts AgentBus's tools bundle (pinned) from the unpacked
# release in $tmp beside the binary's folder $1, as
# $1/../libexec/agentbus-tools/<bundle>, where agentbus looks for it. Each
# bundle has a folder of its own, by its number, and no other bundle's folder
# is touched: an agentbus still running keeps its own tools under its turns.
# A bundle already there and the same is left as it is; one that differs is
# copied in under another name and then renamed, so a stopped install leaves
# the old bundle whole. It sets tools_installed, says what failed and
# returns, never fails.
tools_installed=
install_tools() {
  if [ ! -d "$tmp/libexec/agentbus-tools" ]; then
    say "agentbus $version carries no tools bundle; its box needs bwrap, socat and ripgrep on PATH on Linux."
    return 0
  fi
  # Absolute and links resolved, as agentbus finds its own folder.
  bindir=$(cd "$1" && pwd -P) || { say "Cannot read $1; the wall's tools are not installed."; return 0; }
  libexec="$(dirname "$bindir")/libexec"
  if ! mkdir -p "$libexec" 2>/dev/null || [ ! -w "$libexec" ]; then
    say "Cannot write to $libexec; the wall's tools are not installed."
    return 0
  fi
  tools="$libexec/agentbus-tools"
  if ! mkdir -p "$tools" 2>/dev/null || [ ! -w "$tools" ]; then
    say "Cannot write to $tools; the wall's tools are not installed."
    return 0
  fi
  for b in "$tmp/libexec/agentbus-tools"/*; do
    [ -d "$b" ] || continue
    n=$(basename "$b")
    dest="$tools/$n"
    if [ -d "$dest" ] && diff -r "$b" "$dest" >/dev/null 2>&1; then
      tools_installed=yes
      continue
    fi
    rm -rf "$tools/.$n.new" "$tools/.$n.old"
    if ! cp -R "$b" "$tools/.$n.new"; then
      rm -rf "$tools/.$n.new"
      say "Could not copy AgentBus's tools into $tools; they are not installed."
      return 0
    fi
    if [ -e "$dest" ]; then
      mv "$dest" "$tools/.$n.old"
    fi
    mv "$tools/.$n.new" "$dest"
    rm -rf "$tools/.$n.old"
    tools_installed=yes
  done
  [ -n "${tools_installed:-}" ] && say "Installed AgentBus's tools in $tools"
  return 0
}

# apparmor_profile prints the profile for the binary at $1: the rules of the
# profile releases up to 0.7.8 carried as packaging/apparmor/agentbus, with
# its path.
apparmor_profile() {
  cat <<PROFILE
# AppArmor profile for agentbus, written by its install.sh: lets it make
# user namespaces, for the box, the wall round a turn, without root. Its path
# must be one only root can change.

abi <abi/4.0>,
include <tunables/global>

profile agentbus "$1" flags=(unconfined) {
  userns,

  include if exists <local/agentbus>
}
PROFILE
}

# install_apparmor installs and loads the profile for the binary at $1, as
# root.
install_apparmor() {
  [ "$(id -u)" = 0 ] || fail "the AppArmor profile needs root: run it with sudo"
  bin=$(readlink -f "$1" 2>/dev/null) || fail "no agentbus binary at $1"
  { [ -f "$bin" ] && [ -x "$bin" ]; } || fail "no agentbus binary at $1"
  plain_path "$bin" || fail "a profile cannot name $bin: its path may hold only letters, digits and / . _ + -. Install agentbus with its profile into /usr/local/bin instead:
  curl -fsSL https://raw.githubusercontent.com/$repo/main/install.sh | sudo AGENTBUS_INSTALL_DIR=/usr/local/bin sh"
  open=$(open_to_others "$bin")
  [ -z "$open" ] || fail "a profile is given only to a binary that only root can change, and $open can be changed by another user. Install agentbus with its profile into /usr/local/bin instead:
  curl -fsSL https://raw.githubusercontent.com/$repo/main/install.sh | sudo AGENTBUS_INSTALL_DIR=/usr/local/bin sh"
  command -v apparmor_parser >/dev/null 2>&1 || fail "apparmor_parser is needed"
  [ -d /etc/apparmor.d ] || fail "/etc/apparmor.d does not exist"
  prof=$(mktemp)
  apparmor_profile "$bin" > "$prof"
  if ! apparmor_parser -Q -K "$prof" >/dev/null 2>&1; then
    rm -f "$prof"
    fail "this AppArmor cannot read the profile: it needs AppArmor 4 (Ubuntu 24.04 and later)"
  fi
  mv -f "$prof" /etc/apparmor.d/agentbus
  chmod 644 /etc/apparmor.d/agentbus
  apparmor_parser -r /etc/apparmor.d/agentbus || fail "the profile could not be loaded"
  say "Installed the AppArmor profile /etc/apparmor.d/agentbus for $bin"
}

if [ "${1:-}" = apparmor ]; then
  [ "$(uname -s)" = Linux ] || fail "AppArmor is Linux only"
  [ -n "${2:-}" ] || fail "usage: sh install.sh apparmor /path/to/agentbus"
  install_apparmor "$2"
  exit 0
fi

command -v curl >/dev/null 2>&1 || fail "curl is needed"
command -v tar >/dev/null 2>&1 || fail "tar is needed"

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) fail "unsupported system $(uname -s); macOS and Linux only" ;;
esac

# Where AppArmor restricts user namespaces, releases up to 0.7.8 went in
# /usr/local/bin for root. It stays so, so an update replaces that binary.
if [ -z "${AGENTBUS_INSTALL_DIR:-}" ] && [ "$os" = linux ] && [ "$(id -u)" = 0 ] && needs_apparmor; then
  dir=/usr/local/bin
fi

case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) fail "unsupported machine $(uname -m); amd64 and arm64 only" ;;
esac

[ -z "${AGENTBUS_RELEASE_URL:-}" ] || [ -n "${AGENTBUS_VERSION:-}" ] || fail "AGENTBUS_RELEASE_URL needs AGENTBUS_VERSION"
if [ -n "${AGENTBUS_VERSION:-}" ]; then
  version="${AGENTBUS_VERSION#v}"
else
  # /releases/latest redirects to /releases/tag/v<version>.
  url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest") ||
    fail "could not reach https://github.com/$repo/releases/latest"
  tag="${url##*/}"
  case "$tag" in
    v[0-9]*) version="${tag#v}" ;;
    *) fail "no release found at https://github.com/$repo/releases" ;;
  esac
fi

archive="agentbus_${version}_${os}_${arch}.tar.gz"
base="${AGENTBUS_RELEASE_URL:-https://github.com/$repo/releases/download/v$version}"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

say "Downloading agentbus $version for $os/$arch"
curl -fsSL -o "$tmp/$archive" "$base/$archive" || fail "could not download $base/$archive"
curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt" || fail "could not download $base/checksums.txt"

want=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")
[ -n "$want" ] || fail "$archive is not listed in checksums.txt"
if command -v sha256sum >/dev/null 2>&1; then
  got=$(sha256sum "$tmp/$archive" | awk '{ print $1 }')
elif command -v shasum >/dev/null 2>&1; then
  got=$(shasum -a 256 "$tmp/$archive" | awk '{ print $1 }')
else
  fail "sha256sum or shasum is needed to check the download"
fi
[ "$got" = "$want" ] || fail "checksum mismatch for $archive; nothing installed"

tar -xzf "$tmp/$archive" -C "$tmp" || fail "could not unpack $archive"
[ -f "$tmp/agentbus" ] || fail "$archive holds no agentbus"

if ! mkdir -p "$dir" 2>/dev/null || [ ! -w "$dir" ]; then
  fail "cannot write to $dir. Run again with AGENTBUS_INSTALL_DIR set to a folder you own, or with sudo for /usr/local/bin:
  curl -fsSL https://raw.githubusercontent.com/$repo/main/install.sh | sudo AGENTBUS_INSTALL_DIR=/usr/local/bin sh"
fi

# A release up to 0.7.8: its tools first, since its binary checks them.
if old_release; then
  install_tools "$dir"
fi
# The one-time upgrades of older data, which agentbus names when it needs one.
# Before agentbus, so they are there. An older release has none by these names.
for upgrade in upgrade080 upgrade083; do
  [ -f "$tmp/$upgrade" ] || continue
  cp "$tmp/$upgrade" "$dir/.$upgrade.new"
  chmod 755 "$dir/.$upgrade.new"
  mv -f "$dir/.$upgrade.new" "$dir/$upgrade"
done
# Copy then rename, so a running agentbus is never half overwritten.
cp "$tmp/agentbus" "$dir/.agentbus.new"
chmod 755 "$dir/.agentbus.new"
mv -f "$dir/.agentbus.new" "$dir/agentbus"

say "Installed $dir/agentbus"
[ "$os" != linux ] || old_box "$dir/agentbus"
if ! other_first "$dir"; then
  case ":$PATH:" in
    *":$dir:"*) ;;
    *)
      say "Note: $dir is not on your PATH. Add the line below, or run $dir/agentbus directly."
      path_hint "$dir"
      ;;
  esac
fi
say ""
# The binary just installed, by its full path, quoted for the shell: a bare
# agentbus may be another one earlier on PATH, or none at all.
next_dir=$(CDPATH= cd -P "$dir" && pwd -P)
quoted_bin=$(in_quotes "$next_dir/agentbus")
next_steps
