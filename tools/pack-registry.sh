#!/bin/sh
# Packs the registry's packages into this binary's build: fills packages/dist,
# which packages/set.go embeds, with the agents/, integrations/, policies/
# and programs/ folders of the registry repository (StaysUp/agentbus-registry). Each file
# is checked first with agentbus packages check, the check the API and the
# registry's own CI run, so a file this build refuses stops the release here.
#
# A ref is a release or its dry run, so two more things must hold for it:
#   - the registry has every package tools/release-packages.txt names;
#   - each package copied into packages/testdata/registry for the tests (all
#     but the made-up test_* ones) is the registry's file, byte for byte.
# Neither is asked of --from: a registry of your own holds what you choose.
#
#   tools/pack-registry.sh v0.7.0       the registry at that tag or branch (a release: goreleaser runs this)
#   tools/pack-registry.sh --from DIR   copy DIR, a registry checkout of your own
#
# The ref build fetches REGISTRY_REPO (default the public repository; a local
# checkout's path works too) into a temporary folder. It needs git and Go.
# Git ignores everything in packages/dist but .keep, so a packed tree is
# still clean. This is the one way a registry package gets into the binary.
# The framework keeps a copy of one kind only: the four policy presets
# (packages/presets/policies), so every build has them. A policy packed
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

fail() {
	echo "pack-registry: $*" >&2
	exit 1
}

# folder_of KIND prints the registry folder of a kind's packages.
folder_of() {
	case "$1" in
	agent) echo agents ;;
	integration) echo integrations ;;
	policy) echo policies ;;
	program) echo programs ;;
	*) return 1 ;;
	esac
}

# check_required REF fails when the registry in $src lacks a package the list
# names, and names every one it lacks.
check_required() {
	list=tools/release-packages.txt
	missing=""
	named=0
	while read -r kind name rest || [ -n "$kind" ]; do
		case "$kind" in "" | "#"*) continue ;; esac
		folder=$(folder_of "$kind") && [ -n "$name" ] && [ -z "$rest" ] ||
			fail "$list: '$kind $name${rest:+ $rest}' is not a kind and a name, such as integration github"
		named=$((named + 1))
		[ -f "$src/$folder/$name.yaml" ] || missing="$missing${missing:+, }$kind $name"
	done <"$root/$list"
	[ "$named" -gt 0 ] || fail "$list names no package"
	[ -z "$missing" ] || fail "the registry at $1 lacks packages a release must hold: $missing ($list)"
}

# check_copies REF fails when a package copied for the tests is not the
# registry's: the tests would have passed on a package that does not ship.
check_copies() {
	copies=packages/testdata/registry
	for f in $folders; do
		for copy in "$root/$copies/$f"/*.yaml; do
			name=${copy##*/}
			case "$name" in test_* | "*.yaml") continue ;; esac
			cmp -s "$copy" "$src/$f/$name" ||
				fail "$copies/$f/$name is not the file in the registry at $1: change the package in the registry, then copy it here"
		done
	done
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
	# A release (v and a number) is the tag, by its full name; any other ref
	# is a branch. Named shortly, a branch v1.2.3 would win over the tag.
	case "$1" in
	v[0-9]*) ref="refs/tags/$1" ;;
	*) ref="refs/heads/$1" ;;
	esac
	if [ -d "$repo" ]; then repo=$(cd "$repo" && pwd); fi
	git init --quiet "$tmp/registry"
	git -C "$tmp/registry" fetch --quiet --depth 1 "$repo" "$ref"
	git -C "$tmp/registry" -c advice.detachedHead=false checkout --quiet --detach FETCH_HEAD
	src="$tmp/registry"
	check_required "$1"
	check_copies "$1"
	;;
esac

found=0
for f in $folders; do
	[ -d "$src/$f" ] || continue
	found=1
	# The one check, on every file of a kind's folder but the dot files. Strict:
	# a line this release would show and never apply stops the pack.
	(cd "$root" && find "$src/$f" -mindepth 1 -maxdepth 1 ! -name '.*' -exec go run ./cmd/agentbus packages check --strict {} +)
done
if [ "$found" = 0 ]; then
	fail "$src has none of $folders; is it the registry?"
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
