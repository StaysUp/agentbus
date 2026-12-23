#!/bin/sh
# Packs the registry's packages into this binary's build: fills packages/dist,
# which packages/set.go embeds, with the agents/, integrations/, policies/
# and programs/ folders of the registry repository (StaysUp/agentbus-registry). Each file
# is checked first with agentbus packages check, the check the API and the
# registry's own CI run, so a file this build refuses stops the release here.
#
#   tools/pack-registry.sh v0.7.0       the registry at that tag or branch (a release: goreleaser runs this)
#   tools/pack-registry.sh --from DIR   copy DIR, a registry checkout of your own
#
# The ref build clones REGISTRY_REPO (default the public repository; a local
# checkout's path works too) into a temporary folder. It needs git and Go.
# Git ignores everything in packages/dist but .keep, so a packed tree is
# still clean. This is the one way a registry package gets into the binary.
# The framework keeps a copy of one kind only: the five policy presets
# (packages/presets/policies), so every build has default. A policy packed
# here under a preset's name replaces that preset, whole; it passes the same
# check first, so a bad one stops the pack, never the start of agentbus up.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
out="$root/packages/dist"
repo=${REGISTRY_REPO:-https://github.com/StaysUp/agentbus-registry.git}
folders="agents integrations policies programs"

usage() {
	echo "usage: tools/pack-registry.sh REF | --from DIR" >&2
	exit 2
}

[ $# -ge 1 ] || usage
tmp=""
case "$1" in
--from)
	[ $# -eq 2 ] || usage
	# Absolute, as the check runs from the framework's folder.
	src=$(cd "$2" && pwd)
	;;
-*)
	usage
	;;
*)
	[ $# -eq 1 ] || usage
	tmp=$(mktemp -d "${TMPDIR:-/tmp}/agentbus-registry.XXXXXX")
	trap 'rm -rf "$tmp"' EXIT
	echo "pack-registry: the registry at $1 from $repo"
	git -c advice.detachedHead=false clone --quiet --depth 1 --branch "$1" "$repo" "$tmp/registry"
	src="$tmp/registry"
	;;
esac

found=0
for f in $folders; do
	[ -d "$src/$f" ] || continue
	found=1
	# The one check, on every file of a kind's folder but the dot files.
	(cd "$root" && find "$src/$f" -mindepth 1 -maxdepth 1 ! -name '.*' -exec go run ./cmd/agentbus packages check {} +)
done
if [ "$found" = 0 ]; then
	echo "pack-registry: $src has none of $folders; is it the registry?" >&2
	exit 1
fi

find "$out" -mindepth 1 ! -name .keep -exec rm -rf {} +
for f in $folders; do
	[ -d "$src/$f" ] || continue
	mkdir -p "$out/$f"
	# The glob skips the dot files; a failed copy stops the pack.
	for file in "$src/$f"/*; do
		[ -f "$file" ] || continue
		cp "$file" "$out/$f/" || exit 1
	done
done
echo "pack-registry: packed $(find "$out" -type f ! -name .keep | wc -l | tr -d ' ') packages into packages/dist"
