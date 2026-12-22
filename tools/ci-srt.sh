#!/bin/sh
# ci-srt: the wall's tools for CI's real-wall tests, pinned by the code.
#
#   tools/ci-srt.sh node        print the Node.js version the tools bundle
#                               ships (wall/tools.lock), for actions/setup-node
#   tools/ci-srt.sh install DIR install srt in DIR, as packaging/srt locks it,
#                               check it is wall.Version, and print the
#                               folder that holds its srt for PATH
#
# srt is installed with npm ci from packaging/srt, so every package is the
# one in its package-lock.json, by its sha512, and no install script runs
# (as tools/pack-tools.sh does). The version is read from wall/wall.go, never
# typed here or in the workflow: TestWallPinAgrees holds packaging/srt to
# it, and the install fails when the srt it made says another version.
# On Linux srt also needs bwrap, socat and ripgrep: install.sh's list
# (linux_wall_tools), which the workflow installs with apt-get.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd -P)
fail() { printf 'ci-srt: %s\n' "$*" >&2; exit 1; }

case "${1:-}" in
node)
	v=$(awk '$1 == "node" { print $2 }' "$root/wall/tools.lock")
	[ -n "$v" ] || fail "no node line in wall/tools.lock"
	printf '%s\n' "$v"
	;;
install)
	[ -n "${2:-}" ] || fail "usage: tools/ci-srt.sh install DIR"
	# gofmt holds the line's shape: a tab, Version = "x.y.z".
	want=$(sed -n 's/^	Version = "\([0-9][0-9.]*\)"$/\1/p' "$root/wall/wall.go")
	[ -n "$want" ] || fail "cannot read wall.Version in wall/wall.go"
	mkdir -p "$2"
	dir=$(cd "$2" && pwd -P)
	cp "$root/packaging/srt/package.json" "$root/packaging/srt/package-lock.json" "$dir/"
	(cd "$dir" && npm ci --ignore-scripts --omit=dev --no-audit --no-fund --no-update-notifier >&2) ||
		fail "npm ci of packaging/srt failed"
	bin="$dir/node_modules/.bin"
	got=$("$bin/srt" --version) || fail "the srt installed did not run"
	[ "$got" = "$want" ] || fail "srt $got was installed; wall.Version is $want"
	printf 'ci-srt: srt %s, as wall.Version names\n' "$got" >&2
	printf '%s\n' "$bin"
	;;
*)
	fail "usage: tools/ci-srt.sh node | install DIR"
	;;
esac
