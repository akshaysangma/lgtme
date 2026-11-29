#!/usr/bin/env bash
# Reverses scripts/yank.sh: removes the "⚠ Yanked: ..." line and the
# <!-- lgtme:yanked --> marker from a release's notes, so `lgtme update`
# offers the release again.
#
#   scripts/unyank.sh <tag>
#
# Uses gh; set GH_REPO=owner/repo to target a repository other than the
# current checkout's.
#
# Must stay compatible with bash 3.2 and BSD tools (macOS).
set -euo pipefail

marker='<!-- lgtme:yanked -->'
notice='**⚠ Yanked:**'

if [[ $# -ne 1 || -z "$1" ]]; then
	echo "usage: $0 <tag>" >&2
	exit 2
fi
tag="$1"

body="$(gh release view "$tag" --json body --jq .body)"
case "$body" in
*"$marker"*) ;;
*)
	echo "$tag is not yanked; nothing to do."
	exit 0
	;;
esac

tmp="$(mktemp "${TMPDIR:-/tmp}/lgtme-unyank.XXXXXX")"
trap 'rm -f "$tmp"' EXIT
# Drop the marker and notice lines, then the blank lines yank.sh left above
# the original notes.
printf '%s\n' "$body" | awk -v marker="$marker" -v notice="$notice" '
	index($0, marker) > 0 { next }
	index($0, notice) == 1 { next }
	!started && $0 ~ /^[ \t\r]*$/ { next }
	{ started = 1; print }
' >"$tmp"

gh release edit "$tag" --notes-file "$tmp" >/dev/null
echo "Un-yanked $tag; lgtme update offers it again."
