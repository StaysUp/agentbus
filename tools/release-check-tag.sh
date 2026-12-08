#!/bin/sh
# Checks a release tag before anything is built (.github/workflows/release.yml),
# run at the tag in a checkout that has origin/main.
#
#   tools/release-check-tag.sh v0.6.11
#
# The tag must be a plain release version, vX.Y.Z: a prerelease would become
# the Latest release, which install.sh and the Homebrew formula take. The
# tagged commit must be on main, and release-notes/<tag>.md, the release's
# body, must be there and not empty. CHANGELOG.md must have the version, and
# changes/ no change file left: tools/changelog-join.sh moved them there.
set -eu

fail() {
	echo "release-check-tag: $*" >&2
	exit 1
}

[ $# -eq 1 ] || fail "usage: tools/release-check-tag.sh TAG"
tag=$1
v=${tag#v}
case $tag in
v*) ;;
*) fail "$tag is not a release tag such as v0.6.11" ;;
esac
case $v in
"" | *[!0-9.]* | .* | *. | *..*) fail "$tag is not a release tag such as v0.6.11" ;;
esac
[ "$(printf '%s' "$v" | tr -cd . | wc -c | tr -d ' ')" = 2 ] || fail "$tag is not a release tag such as v0.6.11"

git merge-base --is-ancestor HEAD origin/main || fail "$tag is not on main"
[ -s "release-notes/$tag.md" ] || fail "release-notes/$tag.md is missing or empty at this tag"
grep -q "^## $v " CHANGELOG.md || fail "CHANGELOG.md has no $v at this tag: run tools/changelog-join.sh $v"
for f in changes/*.md; do
	if [ -e "$f" ] && [ "$f" != changes/README.md ]; then
		fail "$f was not joined: run tools/changelog-join.sh $v"
	fi
done
echo "release-check-tag: $tag is a release tag on main, with its notes and changelog"
