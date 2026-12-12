#!/bin/sh
# Joins the change files in changes/ into CHANGELOG.md, at release time.
#
#   tools/changelog-join.sh 0.6.14              dated today (UTC)
#   tools/changelog-join.sh 0.6.14 2026-12-09
#
# Each change adds one file, changes/<name>.<section>.md, so two changes never
# edit the same file. Its text is one or more "- " lines, ready to paste.
# The section is one of: security, breaking, added, changed, removed, fixed.
# This writes "## VERSION (DATE)" above the newest release in CHANGELOG.md,
# a link to its release page, and one "### Section" per section that has
# files, in that order, files sorted by name. Then it removes the files it
# joined. changes/README.md says how to write one, and stays.
#
# It changes nothing when a file is wrongly named or does not start with "- ",
# or when CHANGELOG.md already has the version.
set -eu

fail() {
	echo "changelog-join: $*" >&2
	exit 1
}

[ $# -ge 1 ] && [ $# -le 2 ] || fail "usage: tools/changelog-join.sh VERSION [DATE]"
v=$1
date=${2:-$(date -u +%Y-%m-%d)}
case $v in
"" | *[!0-9.]* | .* | *. | *..*) fail "$v is not a version such as 0.6.14" ;;
esac
[ "$(printf '%s' "$v" | tr -cd . | wc -c | tr -d ' ')" = 2 ] || fail "$v is not a version such as 0.6.14"
case $date in
[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) ;;
*) fail "$date is not a date such as 2026-12-09" ;;
esac

log=CHANGELOG.md
[ -f "$log" ] || fail "no $log here: run it from the repository's root"
[ -d changes ] || fail "no changes folder here: run it from the repository's root"
if grep -q "^## $v " "$log" || grep -qx "## $v" "$log"; then
	fail "$log already has $v"
fi

sections="security breaking added changed removed fixed"
title() {
	case $1 in
	security) echo Security ;;
	breaking) echo Breaking ;;
	added) echo Added ;;
	changed) echo Changed ;;
	removed) echo Removed ;;
	fixed) echo Fixed ;;
	esac
}

# Check every file before anything is written.
n=0
for f in changes/*; do
	[ -e "$f" ] || continue
	name=${f#changes/}
	[ "$name" = README.md ] && continue
	sec=${name%.md}
	sec=${sec##*.}
	case $name in
	*.*.md) ;;
	*) fail "$f: name it changes/<name>.<section>.md, section one of: $sections" ;;
	esac
	case " $sections " in
	*" $sec "*) ;;
	*) fail "$f: '$sec' is not a section; use one of: $sections" ;;
	esac
	[ -f "$f" ] && [ -s "$f" ] || fail "$f is empty or not a file"
	first=$(head -n 1 "$f")
	case $first in
	"- "*) ;;
	*) fail "$f: start it with \"- \", one line per change" ;;
	esac
	n=$((n + 1))
done
[ "$n" -gt 0 ] || fail "changes/ holds no change files: nothing to join"

new=$(mktemp "${TMPDIR:-/tmp}/agentbus-changelog.XXXXXX")
joined="$new.joined"
trap 'rm -f "$new" "$new.log" "$joined"' EXIT
: >"$joined"
{
	printf '## %s (%s)\n\n' "$v" "$date"
	printf '[Release notes](https://github.com/StaysUp/agentbus/releases/tag/v%s)\n' "$v"
	for sec in $sections; do
		set -- changes/*."$sec".md
		[ -e "$1" ] || continue
		printf '\n### %s\n\n' "$(title "$sec")"
		for f in "$@"; do
			# Remember each file joined, so only those are removed.
			printf '%s\n' "$f" >>"$joined"
			# The text as written, without trailing blank lines, and
			# ending in a newline even when the file does not.
			awk '{ l[NR] = $0 } END { n = NR; while (n > 0 && l[n] ~ /^[ \t]*$/) n--; for (i = 1; i <= n; i++) print l[i] }' "$f"
		done
	done
} >"$new"

# Insert the new release above the first "## " heading, or at the end.
awk -v new="$new" '
	!done && /^## / { while ((getline l < new) > 0) print l; print ""; done = 1 }
	{ print }
	END { if (!done) { print ""; while ((getline l < new) > 0) print l } }
' "$log" >"$new.log"
cat "$new.log" >"$log"

# Remove only the files joined above; one added since waits for the next release.
while IFS= read -r f; do
	rm -f -- "$f"
done <"$joined"
echo "changelog-join: $n change files joined under $v in $log"
