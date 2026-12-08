#!/bin/sh
# Usage: release-notes.sh <tag> [ref]
# Prints markdown release notes for <tag> from git commits since the previous
# reachable tag. [ref] defaults to <tag> (or HEAD when <tag> does not exist yet).
set -eu

tag=$1
ref=${2:-$tag}
if ! git rev-parse -q --verify "${ref}^{commit}" >/dev/null 2>&1; then
	ref=HEAD
fi

prev=$(git describe --tags --abbrev=0 "${ref}^" 2>/dev/null || true)
if [ -n "$prev" ]; then
	range="${prev}..${ref}"
else
	range="$ref"
fi

git log --no-merges --format='%h%x09%s' "$range" | awk -F '\t' -v prev="$prev" -v tag="$tag" '
function clean(subj,    s) {
	s = subj
	sub(/^[a-zA-Z]+(\([^)]*\))?!?:[[:space:]]*/, "", s)
	if (length(s) > 0) {
		s = toupper(substr(s, 1, 1)) substr(s, 2)
	}
	return s
}
{
	hash = $1
	subj = $2
	line = "- " clean(subj) " (`" hash "`)"
	if (subj ~ /^[a-zA-Z]+(\([^)]*\))?!:/) {
		breaking[++nb] = line
	} else if (subj ~ /^feat(\([^)]*\))?:/) {
		added[++na] = line
	} else if (subj ~ /^fix(\([^)]*\))?:/) {
		fixed[++nf] = line
	} else {
		changed[++nc] = line
	}
}
function section(title, arr, count,    i) {
	if (count == 0) return
	if (printed) printf "\n"
	printf "### %s\n\n", title
	for (i = 1; i <= count; i++) {
		printf "%s\n", arr[i]
	}
	printed = 1
}
END {
	section("Breaking Changes", breaking, nb)
	section("Added", added, na)
	section("Fixed", fixed, nf)
	section("Changed", changed, nc)
	if (prev != "") {
		if (printed) printf "\n"
		printf "**Full Changelog**: https://github.com/zapstore/zsp/compare/%s...%s\n", prev, tag
	}
}
'
