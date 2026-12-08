#!/bin/sh
# Gathers what a release publishes into one folder, in the release workflow's
# build job (.github/workflows/release.yml). goreleaser has built dist with
# --skip=publish; the publish job, which holds the tokens, then uploads this
# folder as it is and runs nothing from it.
#
#   tools/release-files.sh DIST TOOLS_SOURCE NOTES OUT
#
# DIST is goreleaser's dist, TOOLS_SOURCE is build/tools-source
# (tools/pack-tools.sh), NOTES the release body. OUT, which must not exist yet,
# gets:
#
#   OUT/release/     every file dist/checksums.txt names, and checksums.txt
#   OUT/agentbus.rb  the Homebrew formula
#   OUT/notes.md     the release body
#
# checksums.txt is the list: it names the archives and the GPL source assets
# (.goreleaser.yaml's checksum.extra_files), and nothing else is copied. Each
# copy is checked against its sum.
set -eu

fail() {
	echo "release-files: $*" >&2
	exit 1
}

[ $# -eq 4 ] || fail "usage: tools/release-files.sh DIST TOOLS_SOURCE NOTES OUT"
dist=$1
src=$2
notes=$3
out=$4

[ -s "$notes" ] || fail "$notes is missing or empty"
[ -s "$dist/checksums.txt" ] || fail "$dist/checksums.txt is missing or empty"
[ -s "$dist/homebrew/Formula/agentbus.rb" ] || fail "$dist/homebrew/Formula/agentbus.rb is missing or empty"
[ ! -e "$out" ] || fail "$out already exists"
mkdir -p "$out/release"

while read -r sum name rest; do
	[ -n "$sum" ] && [ -n "$name" ] && [ -z "$rest" ] || fail "checksums.txt has a line that is not SUM NAME"
	# A sum that is not 64 hex digits would be skipped by sha256sum -c, not refused.
	case $sum in
	*[!0-9a-f]*) fail "checksums.txt has a sum for $name that is not a sha256" ;;
	esac
	[ ${#sum} -eq 64 ] || fail "checksums.txt has a sum for $name that is not a sha256"
	case $name in
	*/* | .* | -*) fail "checksums.txt names $name, which is not a plain file name" ;;
	*_tools-build.tar.gz) from=$src/agentbus-tools-build.tar.gz ;;
	*)
		if [ -f "$dist/$name" ]; then
			from=$dist/$name
		else
			from=$src/upstream/$name
		fi
		;;
	esac
	[ -f "$from" ] || fail "no file for $name in $dist or $src"
	[ ! -e "$out/release/$name" ] || fail "checksums.txt names $name twice"
	cp "$from" "$out/release/$name"
done <"$dist/checksums.txt"
cp "$dist/checksums.txt" "$out/release/checksums.txt"

if command -v sha256sum >/dev/null 2>&1; then
	(cd "$out/release" && sha256sum -c --quiet --strict checksums.txt) || fail "a file does not match its sum in checksums.txt"
else
	(cd "$out/release" && shasum -a 256 -c --quiet --strict checksums.txt) || fail "a file does not match its sum in checksums.txt"
fi

cp "$dist/homebrew/Formula/agentbus.rb" "$out/agentbus.rb"
cp "$notes" "$out/notes.md"
echo "release-files: $(($(wc -l <"$out/release/checksums.txt"))) files, checksums.txt, the formula and the notes in $out"
