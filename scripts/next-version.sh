#!/usr/bin/env bash
# Prints the next release version (with a leading "v") from Conventional
# Commits since the last stable tag.
#
#   scripts/next-version.sh [stable|rc]
#
# stable: vX.Y.Z
# rc:     vX.Y.Z-rc.N, N = 1 + highest existing vX.Y.Z-rc.* tag
#
# Bump rules (commits since the highest vX.Y.Z tag; -rc tags are ignored):
#   "type!:" or a "BREAKING CHANGE:" footer -> major (minor while major is 0)
#   "feat:"                                  -> minor
#   anything else                            -> patch
# With no stable tag the base is 0.0.0 and all commits count.
#
# Must stay compatible with bash 3.2 (macOS /bin/bash).
set -euo pipefail

mode="${1:-stable}"
case "$mode" in
stable | rc) ;;
*)
	echo "usage: $0 [stable|rc]" >&2
	exit 2
	;;
esac

stable_re='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'

# Highest stable tag by numeric comparison.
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

breaking=0
feature=0
subjects="$(git log --format=%s "$range")"
bodies="$(git log --format=%b "$range")"

type_re='^[A-Za-z]+(\([^)]*\))?'
if grep -Eq "${type_re}!:" <<<"$subjects"; then
	breaking=1
fi
if grep -Eq '^BREAKING[ -]CHANGE:' <<<"$bodies"; then
	breaking=1
fi
if grep -Eq '^feat(\([^)]*\))?!?:' <<<"$subjects"; then
	feature=1
fi

if ((breaking)); then
	if ((major == 0)); then
		minor=$((minor + 1))
		patch=0
	else
		major=$((major + 1))
		minor=0
		patch=0
	fi
elif ((feature)); then
	minor=$((minor + 1))
	patch=0
else
	patch=$((patch + 1))
fi

next="v${major}.${minor}.${patch}"

if [[ "$mode" == "stable" ]]; then
	echo "$next"
	exit 0
fi

rc=0
rc_prefix="${next}-rc."
for t in $(git tag --list "${rc_prefix}*"); do
	n="${t#"$rc_prefix"}"
	if [[ "$n" =~ ^[1-9][0-9]*$ ]] && ((n > rc)); then
		rc=$n
	fi
done
echo "${next}-rc.$((rc + 1))"
