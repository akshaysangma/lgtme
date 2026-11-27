#!/usr/bin/env bash
# Prints a Markdown changelog of the commits on HEAD since the last stable tag
# (vX.Y.Z; -rc tags are ignored), grouped by Conventional Commit type:
#
#   ### Features   feat
#   ### Fixes      fix
#   ### Other      everything else
#
# Each entry is "- <subject> (<short sha>)", oldest first; breaking changes
# ("type!:" or a "BREAKING CHANGE:" footer) are marked. Merge commits and
# "release: vX.Y.Z" commits are left out. Used by .github/workflows/release-pr.yml.
#
# Must stay compatible with bash 3.2 (macOS /bin/bash).
set -euo pipefail

if [[ $# -gt 0 ]]; then
	echo "usage: $0" >&2
	exit 2
fi

stable_re='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'

# Highest stable tag by numeric comparison (same rule as next-version.sh).
base=""
major=0
minor=0
patch=0
for t in $(git tag --list 'v*'); do
	if [[ "$t" =~ $stable_re ]]; then
		ma="${BASH_REMATCH[1]}"
		mi="${BASH_REMATCH[2]}"
		pa="${BASH_REMATCH[3]}"
		if [[ -z "$base" ]] ||
			((ma > major || (ma == major && (mi > minor || (mi == minor && pa > patch))))); then
			base="$t"
			major=$ma
			minor=$mi
			patch=$pa
		fi
	fi
done

if [[ -n "$base" ]]; then
	range="${base}..HEAD"
else
	range="HEAD"
fi

features=""
fixes=""
other=""
nl=$'\n'
breaking_re='^[A-Za-z]+(\([^)]*\))?!:'
feat_re='^feat(\([^)]*\))?!?:'
fix_re='^fix(\([^)]*\))?!?:'
release_re='^release: v[0-9]'

# One record per commit: sha, subject, body, separated by US/RS characters so
# multi-line bodies survive.
log="$(git log --no-merges --topo-order --reverse --format='%h%x1f%s%x1f%b%x1e' "$range")"
while IFS= read -r -d $'\x1e' record; do
	record="${record#"$nl"}"
	[[ -n "$record" ]] || continue
	sha="${record%%$'\x1f'*}"
	rest="${record#*$'\x1f'}"
	subject="${rest%%$'\x1f'*}"
	body="${rest#*$'\x1f'}"
	if [[ "$subject" =~ $release_re ]]; then
		continue
	fi
	marker=""
	if [[ "$subject" =~ $breaking_re ]] || grep -Eq '^BREAKING[ -]CHANGE:' <<<"$body"; then
		marker=" **(breaking)**"
	fi
	entry="- ${subject} (${sha})${marker}${nl}"
	if [[ "$subject" =~ $feat_re ]]; then
		features="${features}${entry}"
	elif [[ "$subject" =~ $fix_re ]]; then
		fixes="${fixes}${entry}"
	else
		other="${other}${entry}"
	fi
done <<<"$log"

if [[ -z "$features$fixes$other" ]]; then
	echo "_No changes since ${base:-the first commit}._"
	exit 0
fi

first=1
section() {
	if [[ -n "$2" ]]; then
		if ((first == 0)); then
			echo
		fi
		first=0
		echo "### $1"
		echo
		printf '%s' "$2"
	fi
}
section Features "$features"
section Fixes "$fixes"
section Other "$other"
