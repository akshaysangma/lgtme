#!/usr/bin/env bash
# Marks a release as yanked so `lgtme update` (and its --check and background
# notice) never offers it again:
#
#   scripts/yank.sh <tag> "<reason>"
#
# Prepends a visible "⚠ Yanked: <reason>" line and the <!-- lgtme:yanked -->
# marker to the release notes. The release, its tag and its assets stay, so
# existing download links keep working. Undo with scripts/unyank.sh <tag>.
# Uses gh; set GH_REPO=owner/repo to target a repository other than the
# current checkout's.
#
# Must stay compatible with bash 3.2 (macOS /bin/bash).
set -euo pipefail

marker='<!-- lgtme:yanked -->'

if [[ $# -ne 2 || -z "$1" || -z "$2" ]]; then
	echo "usage: $0 <tag> \"<reason>\"" >&2
	exit 2
fi
tag="$1"
# The reason goes on a single line.
reason="$(printf '%s' "$2" | tr '\r\n' '  ')"

body="$(gh release view "$tag" --json body --jq .body)"
case "$body" in
*"$marker"*)
	echo "$tag is already yanked; nothing to do."
	exit 0
	;;
esac

tmp="$(mktemp "${TMPDIR:-/tmp}/lgtme-yank.XXXXXX")"
trap 'rm -f "$tmp"' EXIT
{
	printf '**⚠ Yanked:** %s\n' "$reason"
	printf '%s\n' "$marker"
	if [[ -n "$body" ]]; then
		printf '\n%s\n' "$body"
	fi
} >"$tmp"

gh release edit "$tag" --notes-file "$tmp" >/dev/null
echo "Yanked $tag: $reason"
echo "lgtme update no longer offers it. Ship a fixed release so users on $tag can move on."
