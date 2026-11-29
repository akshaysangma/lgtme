#!/bin/sh
# LGTMe installer: downloads a release of lgtme, verifies it and installs it.
#
#   curl -fsSL https://github.com/akshaysangma/lgtme/releases/latest/download/install.sh | sh
#   curl -fsSL .../install.sh | sh -s -- --channel rc
#   curl -fsSL .../install.sh | sh -s -- --version v0.2.0 --dir ~/bin
#
# POSIX sh (dash, bash, macOS /bin/sh). Everything runs inside main, which is
# called on the last line, so a truncated download never runs partially.
set -eu

LGTME_REPO="akshaysangma/lgtme"

# Release signing key (base64 ed25519). Must match internal/update/pubkey.go;
# internal/release/install_test.go checks that it does.
LGTME_PUBKEY="TPvIPvMWJqQSPLwJChbjssNrcCdn4mE9Bhbd1SCxQFY="

# base64 of the ed25519 SubjectPublicKeyInfo DER header 302a300506032b6570032100.
# The header is 12 bytes (a multiple of 3), so prefixing its base64 to the
# base64 of a raw 32-byte key gives the base64 of the full SPKI DER.
ED25519_SPKI_PREFIX="MCowBQYDK2VwAyEA"

# RFC 8032 section 7.1, test 2 (message "r"). Verifying it tells us whether
# this openssl can check ed25519 signatures at all, so that a real
# verification failure is never mistaken for missing support.
ED25519_PROBE_PUBKEY="PUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="
ED25519_PROBE_SIG="kqAJqfDUyrhyDoILX2QlQKKye1QWUD+Ps3YiI+vbadoIWsHkPhWZbkWPNhPQ8R2MOHsurrQwKu6wDSkWErsMAA=="

YANK_MARKER="<!-- lgtme:yanked -->"
# Bracketed dots: awk -v would mangle backslash escapes.
TAG_RE='^v[0-9]+[.][0-9]+[.][0-9]+(-rc[.][0-9]+)?$'

usage() {
	cat <<EOF
Install lgtme from a GitHub release.

Usage:
  curl -fsSL https://github.com/$LGTME_REPO/releases/latest/download/install.sh | sh
  curl -fsSL https://github.com/$LGTME_REPO/releases/latest/download/install.sh | sh -s -- [options]

Options:
  --channel stable|rc  stable (default) installs the latest stable release; rc
                       installs the newest release of either kind
  --version vX.Y.Z     install this exact release (e.g. v0.2.0 or v0.2.0-rc.1)
  --dir PATH           install directory (default: \$HOME/.local/bin)
  --agent NAME         the agent CLI LGTMe uses: claude, opencode or codex
  --mode MODE          its permission mode (\`lgtme agent NAME -modes\` lists
                       them; "settings" leaves it to the CLI's own settings)
  -y, --yes            don't ask which agent and mode to use
  -h, --help           show this help

In a terminal, without --agent or --yes, the installer asks which installed
agent LGTMe uses and its permission mode. Change them later with
\`lgtme agent\` or on LGTMe's home page.

Environment:
  LGTME_INSTALL_CHANNEL, LGTME_INSTALL_VERSION, LGTME_INSTALL_DIR,
  LGTME_INSTALL_AGENT, LGTME_INSTALL_MODE and LGTME_INSTALL_YES set the same
  options (flags win).
  GH_TOKEN or GITHUB_TOKEN  GitHub token to use; otherwise \`gh auth token\`
                            is tried, then anonymous access.
  NO_COLOR                  disable colours.

Every download is checked against the release's checksums.txt (SHA-256), and
checksums.txt against its ed25519 signature when openssl supports it.
EOF
}

# ---------------------------------------------------------------- output

setup_style() {
	BOLD="" DIM="" GREEN="" YELLOW="" RESET=""
	EBOLD="" ERED="" EYELLOW="" ERESET=""
	if [ -z "${NO_COLOR:-}" ] && [ "${TERM:-}" != dumb ]; then
		if [ -t 1 ]; then
			BOLD=$(printf '\033[1m') DIM=$(printf '\033[2m')
			GREEN=$(printf '\033[32m') YELLOW=$(printf '\033[33m') RESET=$(printf '\033[0m')
		fi
		if [ -t 2 ]; then
			EBOLD=$(printf '\033[1m') ERED=$(printf '\033[31m')
			EYELLOW=$(printf '\033[33m') ERESET=$(printf '\033[0m')
		fi
	fi
	OK_MARK="ok" WARN_MARK="!"
	case "${LC_ALL:-${LC_CTYPE:-${LANG:-}}}" in
	*UTF-8* | *utf-8* | *UTF8* | *utf8*) OK_MARK="✓" WARN_MARK="⚠" ;;
	esac
}

say() { printf '%s\n' "$*"; }
step() { printf '%s%s%s %s\n' "$GREEN" "$OK_MARK" "$RESET" "$*"; }
detail() { printf '  %s%-9s%s %s\n' "$DIM" "$1" "$RESET" "$2"; }
warn() { printf '%s%s warning:%s %s\n' "$EYELLOW" "$WARN_MARK" "$ERESET" "$*" >&2; }
die() {
	printf '%serror:%s %s\n' "$ERED$EBOLD" "$ERESET" "$*" >&2
	exit 1
}
usage_error() {
	printf '%serror:%s %s\n\n' "$ERED$EBOLD" "$ERESET" "$*" >&2
	usage >&2
	exit 2
}

has() { command -v "$1" >/dev/null 2>&1; }

cleanup() {
	if [ -n "${STAGED:-}" ]; then rm -f "$STAGED"; fi
	if [ -n "${WORK:-}" ]; then rm -rf "$WORK"; fi
}

# ---------------------------------------------------------------- options

parse_args() {
	CHANNEL="${LGTME_INSTALL_CHANNEL:-stable}"
	VERSION="${LGTME_INSTALL_VERSION:-}"
	INSTALL_DIR="${LGTME_INSTALL_DIR:-}"
	AGENT="${LGTME_INSTALL_AGENT:-}"
	MODE="${LGTME_INSTALL_MODE:-}"
	YES="${LGTME_INSTALL_YES:-}"
	while [ $# -gt 0 ]; do
		case "$1" in
		-h | --help)
			usage
			exit 0
			;;
		-y | --yes) YES=1 ;;
		--channel | --version | --dir | --agent | --mode)
			[ $# -ge 2 ] || usage_error "$1 needs a value"
			case "$1" in
			--channel) CHANNEL=$2 ;;
			--version) VERSION=$2 ;;
			--dir) INSTALL_DIR=$2 ;;
			--agent) AGENT=$2 ;;
			--mode) MODE=$2 ;;
			esac
			shift
			;;
		--channel=*) CHANNEL=${1#*=} ;;
		--version=*) VERSION=${1#*=} ;;
		--dir=*) INSTALL_DIR=${1#*=} ;;
		--agent=*) AGENT=${1#*=} ;;
		--mode=*) MODE=${1#*=} ;;
		*) usage_error "unknown option: $1" ;;
		esac
		shift
	done

	if [ -n "$MODE" ] && [ -z "$AGENT" ]; then
		usage_error "--mode needs --agent"
	fi

	case "$CHANNEL" in
	stable | rc) ;;
	*) usage_error "unknown channel '$CHANNEL' (want stable or rc)" ;;
	esac

	if [ -n "$VERSION" ]; then
		case "$VERSION" in
		v*) ;;
		*) VERSION="v$VERSION" ;;
		esac
		printf '%s\n' "$VERSION" | grep -Eq "$TAG_RE" ||
			usage_error "'$VERSION' isn't a release version (want vX.Y.Z or vX.Y.Z-rc.N)"
	fi

	if [ -z "$INSTALL_DIR" ]; then
		[ -n "${HOME:-}" ] || die "HOME is not set; pass --dir"
		INSTALL_DIR="$HOME/.local/bin"
	fi
	# A literal ~ (from --dir=~/x) isn't expanded by the shell.
	# shellcheck disable=SC2088
	case "$INSTALL_DIR" in
	"~") INSTALL_DIR=$HOME ;;
	"~/"*) INSTALL_DIR="$HOME/${INSTALL_DIR#"~/"}" ;;
	esac
}

# ---------------------------------------------------------------- platform

detect_platform() {
	os_raw=$(uname -s 2>/dev/null || echo unknown)
	arch_raw=$(uname -m 2>/dev/null || echo unknown)
	case "$os_raw" in
	Linux) OS=linux ;;
	Darwin) OS=darwin ;;
	MINGW* | MSYS* | CYGWIN* | Windows*)
		die "Windows isn't supported yet. Run this installer inside WSL instead."
		;;
	*) die "unsupported operating system '$os_raw': lgtme is built for macOS and Linux only" ;;
	esac
	case "$arch_raw" in
	x86_64 | amd64) ARCH=amd64 ;;
	arm64 | aarch64) ARCH=arm64 ;;
	*) die "unsupported architecture '$arch_raw': lgtme is built for amd64 (x86_64) and arm64 (aarch64) only" ;;
	esac
	# An x86_64 shell under Rosetta on Apple silicon: use the native build.
	if [ "$OS" = darwin ] && [ "$ARCH" = amd64 ] &&
		[ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
		ARCH=arm64
	fi
	PLATFORM_NOTE=""
	if [ "$OS" = linux ]; then
		if [ -n "${WSL_DISTRO_NAME:-}" ] || grep -qi microsoft /proc/version 2>/dev/null; then
			PLATFORM_NOTE=" (WSL)"
		fi
	fi
}

# ---------------------------------------------------------------- HTTP

# LGTME_INSTALL_API and LGTME_INSTALL_DOWNLOAD_BASE point the installer at a
# test server or a mirror instead of GitHub.
setup_http() {
	API="${LGTME_INSTALL_API:-https://api.github.com}"
	API=${API%/}
	DOWNLOAD_BASE="${LGTME_INSTALL_DOWNLOAD_BASE:-https://github.com/$LGTME_REPO/releases/download}"
	DOWNLOAD_BASE=${DOWNLOAD_BASE%/}
	# Only plain HTTP when a test or mirror override asks for it.
	STRICT_HTTPS=yes
	case "$API $DOWNLOAD_BASE" in
	*http://*) STRICT_HTTPS=no ;;
	esac
	UA="lgtme-install"

	if has curl; then
		HTTP_TOOL=curl
	elif has wget && wget --version 2>/dev/null | grep -q 'GNU Wget'; then
		HTTP_TOOL=wget
	else
		die "curl (or GNU wget) is required to download lgtme"
	fi
}

# setup_auth picks a GitHub token. The token is written to files in the
# private work directory (mode 0600) and never passed on a command line.
setup_auth() {
	TOKEN="" AUTH_SOURCE="none (anonymous)"
	if [ -n "${GH_TOKEN:-}" ]; then
		TOKEN=$GH_TOKEN AUTH_SOURCE="GH_TOKEN"
	elif [ -n "${GITHUB_TOKEN:-}" ]; then
		TOKEN=$GITHUB_TOKEN AUTH_SOURCE="GITHUB_TOKEN"
	elif has gh; then
		TOKEN=$(gh auth token </dev/null 2>/dev/null || true)
		if [ -n "$TOKEN" ]; then AUTH_SOURCE="gh auth token"; fi
	fi
	if [ -n "$TOKEN" ]; then
		(
			umask 077
			printf 'Authorization: Bearer %s\n' "$TOKEN" >"$WORK/curl-auth"
			printf 'header = Authorization: Bearer %s\n' "$TOKEN" >"$WORK/wgetrc-auth"
		)
		AUTHED=yes
	else
		AUTHED=no
	fi
	: >"$WORK/wgetrc-anon"
}

url_host() {
	printf '%s\n' "$1" | sed -n 's#^[A-Za-z][A-Za-z0-9+.-]*://\([^/?#]*\).*#\1#p'
}

# http_once URL OUT AUTH(yes|no) ACCEPT: one request, no redirects followed.
# Sets HTTP_STATUS (000 on a network error) and HTTP_LOCATION.
http_once() {
	ho_url=$1 ho_out=$2 ho_auth=$3 ho_accept=$4
	HTTP_STATUS=000 HTTP_LOCATION=""
	if [ "$STRICT_HTTPS" = yes ]; then
		case "$ho_url" in
		https://*) ;;
		*) die "refusing to download over plain HTTP: $ho_url" ;;
		esac
	fi
	ho_api_header=""
	case "$ho_url" in
	"$API"/*) ho_api_header="X-GitHub-Api-Version: 2022-11-28" ;;
	esac
	if [ "$HTTP_TOOL" = curl ]; then
		ho_proto="=http,https"
		if [ "$STRICT_HTTPS" = yes ]; then ho_proto="=https"; fi
		set -- -sS --proto "$ho_proto" --connect-timeout 20 --retry 2 -A "$UA" -H "Accept: $ho_accept"
		if [ -n "$ho_api_header" ]; then set -- "$@" -H "$ho_api_header"; fi
		if [ "$ho_auth" = yes ]; then set -- "$@" -H "@$WORK/curl-auth"; fi
		if ho_res=$(curl "$@" -o "$ho_out" -w '%{http_code} %{redirect_url}' "$ho_url"); then
			HTTP_STATUS=${ho_res%% *}
			HTTP_LOCATION=${ho_res#* }
		fi
	else
		ho_rc="$WORK/wgetrc-anon"
		if [ "$ho_auth" = yes ]; then ho_rc="$WORK/wgetrc-auth"; fi
		set -- --header "Accept: $ho_accept"
		if [ -n "$ho_api_header" ]; then set -- "$@" --header "$ho_api_header"; fi
		if [ "$STRICT_HTTPS" = yes ]; then set -- "$@" --https-only; fi
		WGETRC=$ho_rc wget -nv -S --max-redirect=0 --timeout=20 --tries=3 -U "$UA" \
			-O "$ho_out" "$@" "$ho_url" 2>"$WORK/wget-headers" || true
		HTTP_STATUS=$(awk '$1 ~ /^HTTP\// { s = $2 } END { print s }' "$WORK/wget-headers")
		HTTP_STATUS=${HTTP_STATUS:-000}
		HTTP_LOCATION=$(awk 'tolower($1) == "location:" { l = $2 } END { print l }' "$WORK/wget-headers" | tr -d '\r')
		case "$HTTP_LOCATION" in
		/*) HTTP_LOCATION="${ho_url%%://*}://$(url_host "$ho_url")$HTTP_LOCATION" ;;
		esac
	fi
}

# http_get URL OUT AUTH ACCEPT follows up to 5 redirects. The token is only
# sent to the host it was first sent to: a redirect to another host (such as
# GitHub's asset CDN, whose URLs are pre-signed) goes there without it.
# Returns 0 on HTTP 200; HTTP_STATUS holds the final status.
http_get() {
	hg_url=$1 hg_out=$2 hg_auth=$3 hg_accept=$4 hg_hops=0
	while :; do
		http_once "$hg_url" "$hg_out" "$hg_auth" "$hg_accept"
		case "$HTTP_STATUS" in
		301 | 302 | 303 | 307 | 308)
			[ -n "$HTTP_LOCATION" ] || return 1
			hg_hops=$((hg_hops + 1))
			[ "$hg_hops" -le 5 ] || return 1
			if [ "$(url_host "$HTTP_LOCATION")" != "$(url_host "$hg_url")" ]; then
				hg_auth=no
			fi
			hg_url=$HTTP_LOCATION
			;;
		200) return 0 ;;
		*) return 1 ;;
		esac
	done
}

# api_get PATH OUT: GET $API/PATH as JSON, with the token if we have one.
api_get() {
	http_get "$API/$1" "$2" "$AUTHED" "application/vnd.github+json"
}

# api_fail explains a failed API call.
api_fail() {
	case "$HTTP_STATUS" in
	000) die "couldn't reach $API (network error)" ;;
	401) die "GitHub rejected the token from $AUTH_SOURCE (HTTP 401). Run \`gh auth login\` or fix GH_TOKEN." ;;
	403 | 429)
		if [ "$AUTHED" = no ]; then
			die "GitHub refused the request (HTTP $HTTP_STATUS), probably the anonymous rate limit. Run \`gh auth login\` or set GH_TOKEN, then retry."
		fi
		die "GitHub refused the request (HTTP $HTTP_STATUS); check that your token can read $LGTME_REPO."
		;;
	404) not_found "$1" ;;
	*) die "GitHub API request failed (HTTP $HTTP_STATUS)" ;;
	esac
}

# not_found tells "the repo is private" apart from "no such release".
not_found() {
	if ! api_get "repos/$LGTME_REPO" "$WORK/repo.json"; then
		if [ "$AUTHED" = no ]; then
			die "$LGTME_REPO wasn't found. The repository is private for now, so you need GitHub access:
  run \`gh auth login\` (or set GH_TOKEN) with an account that can read $LGTME_REPO, then run the installer again."
		fi
		die "$LGTME_REPO isn't visible to the token from $AUTH_SOURCE. Check that this account has access (\`gh auth status\`)."
	fi
	die "$1"
}

# ---------------------------------------------------------------- JSON

use_jq() { has jq; }

# json_flatten prints "path<TAB>value" for every scalar in a JSON document,
# e.g. "0.tag_name<TAB>v0.2.0" or "assets.3.url<TAB>https://...". Strings
# are decoded as far as matters here; newlines and tabs become spaces.
#
# Escaped backslashes and quotes are swapped for \001 and \002 first, so
# splitting a line on '"' alternates between JSON structure and string
# contents. This stays linear in every awk (a character-by-character walk of
# a long line is quadratic in awks whose substr() measures the whole string).
json_flatten() {
	LC_ALL=C awk '
	function repl(s, from, to,    out, k) {
		out = ""
		while ((k = index(s, from)) > 0) {
			out = out substr(s, 1, k - 1) to
			s = substr(s, k + length(from))
		}
		return out s
	}
	function unescape(s,    out, k, e, h) {
		out = ""
		while ((k = index(s, "\\")) > 0) {
			out = out substr(s, 1, k - 1)
			e = substr(s, k + 1, 1)
			if (e == "u") {
				h = tolower(substr(s, k + 2, 4))
				if (h == "003c") out = out "<"
				else if (h == "003e") out = out ">"
				else if (h == "0026") out = out "&"
				else if (h == "0027") out = out "\047"
				else out = out "?"
				s = substr(s, k + 6)
				continue
			}
			if (e == "n" || e == "r" || e == "t" || e == "b" || e == "f") out = out " "
			else out = out e
			s = substr(s, k + 2)
		}
		return repl(repl(out s, "\001", "\\"), "\002", "\"")
	}
	function emit(v,    p, k) {
		p = ckey[1]
		for (k = 2; k <= depth; k++) p = p "." ckey[k]
		print p "\t" v
	}
	function structure(seg,    i, j, n, c) {
		n = length(seg)
		for (i = 1; i <= n; i++) {
			c = substr(seg, i, 1)
			if (c == "{" || c == "[") {
				depth++; ctype[depth] = c; ckey[depth] = (c == "[") ? 0 : ""
				want_key = (c == "{")
			} else if (c == "}" || c == "]") {
				depth--
			} else if (c == ",") {
				if (ctype[depth] == "[") ckey[depth]++; else want_key = 1
			} else if (c == ":") {
				want_key = 0
			} else if (c != " " && c != "\t" && c != "\r") {
				j = i
				while (j <= n && index(",:{}[] \t\r", substr(seg, j, 1)) == 0) j++
				emit(substr(seg, i, j - i)); i = j - 1
			}
		}
	}
	{
		line = $0
		gsub(/\\\\/, "\001", line)
		gsub(/\\"/, "\002", line)
		n = split(line, part, "\"")
		for (p = 1; p <= n; p++) {
			if (p % 2) structure(part[p])
			else if (ctype[depth] == "{" && want_key) ckey[depth] = part[p]
			else emit(unescape(part[p]))
		}
	}' "$1"
}

# release_tag FILE: tag_name of a release object.
release_tag() {
	if use_jq; then
		jq -r '.tag_name // empty' "$1"
	else
		json_flatten "$1" | awk -F '\t' '$1 == "tag_name" { print $2; exit }'
	fi
}

# release_yanked FILE: succeeds if the release object is yanked.
release_yanked() {
	if use_jq; then
		jq -e --arg m "$YANK_MARKER" '(.body // "") | contains($m)' "$1" >/dev/null
	else
		json_flatten "$1" | awk -F '\t' -v m="$YANK_MARKER" '
			$1 == "body" && index($2, m) { found = 1 } END { exit !found }'
	fi
}

# asset_url FILE NAME: API URL of the named asset (empty if missing).
asset_url() {
	if use_jq; then
		jq -r --arg n "$2" 'first(.assets[]? | select(.name == $n) | .url) // empty' "$1"
	else
		json_flatten "$1" | awk -F '\t' -v want="$2" '
			$1 ~ /^assets\.[0-9]+\.(name|url)$/ {
				split($1, p, "."); v[p[2] "." p[3]] = $2
				if (p[3] == "name" && $2 == want && !(p[2] in hit)) { hit[p[2]] = 1; order[++n] = p[2] }
			}
			END { if (n) print v[order[1] ".url"] }'
	fi
}

# pick_release FILE MODE: from a release list (newest first), the tag of the
# first release that isn't a draft, isn't yanked and has a vX.Y.Z[-rc.N] tag.
# MODE stable also skips pre-releases and -rc tags.
pick_release() {
	if use_jq; then
		jq -r --arg m "$YANK_MARKER" --arg mode "$2" --arg re "$TAG_RE" '
			first(.[]
				| select(.draft | not)
				| select((.body // "") | contains($m) | not)
				| select((.tag_name // "") | test($re))
				| select($mode == "rc" or ((.prerelease | not) and (.tag_name | test("-rc") | not)))
				| .tag_name) // empty' "$1"
	else
		json_flatten "$1" | awk -F '\t' -v m="$YANK_MARKER" -v mode="$2" -v re="$TAG_RE" '
			$1 ~ /^[0-9]+\.(tag_name|draft|prerelease|body)$/ {
				split($1, p, "."); i = p[1] + 0; f = p[2]
				if (i > max) max = i
				seen[i] = 1
				if (f == "tag_name") tag[i] = $2
				else if (f == "draft") draft[i] = $2
				else if (f == "prerelease") pre[i] = $2
				else if (f == "body" && index($2, m)) yanked[i] = 1
			}
			END {
				for (i = 0; i <= max; i++) {
					if (!seen[i] || draft[i] == "true" || yanked[i] || tag[i] !~ re) continue
					if (mode == "stable" && (pre[i] == "true" || tag[i] ~ /-rc/)) continue
					print tag[i]; exit
				}
			}'
	fi
}

# ---------------------------------------------------------------- release

resolve_release() {
	REL_JSON="$WORK/release.json"
	if [ -n "$VERSION" ]; then
		api_get "repos/$LGTME_REPO/releases/tags/$VERSION" "$REL_JSON" ||
			api_fail "release $VERSION wasn't found in $LGTME_REPO. See https://github.com/$LGTME_REPO/releases"
		if release_yanked "$REL_JSON"; then
			warn "$VERSION has been yanked (see its release notes); installing it anyway because you asked for it"
		fi
	elif [ "$CHANNEL" = stable ]; then
		api_get "repos/$LGTME_REPO/releases/latest" "$REL_JSON" ||
			api_fail "$LGTME_REPO has no stable release yet. Try: --channel rc"
		if release_yanked "$REL_JSON"; then
			pick_from_list stable
		fi
	else
		pick_from_list rc
	fi
	TAG=$(release_tag "$REL_JSON")
	printf '%s\n' "$TAG" | grep -Eq "$TAG_RE" || die "unexpected release tag '$TAG'"
}

pick_from_list() {
	api_get "repos/$LGTME_REPO/releases?per_page=20" "$WORK/releases.json" ||
		api_fail "couldn't list the releases of $LGTME_REPO"
	pf_tag=$(pick_release "$WORK/releases.json" "$1")
	[ -n "$pf_tag" ] || die "no installable $1 release found in $LGTME_REPO (all recent ones are drafts or yanked)"
	api_get "repos/$LGTME_REPO/releases/tags/$pf_tag" "$REL_JSON" ||
		api_fail "release $pf_tag disappeared while installing; try again"
}

# fetch_asset NAME OUT: authenticated downloads go through the API asset URL
# (works for private repos); anonymous ones through the public download URL.
fetch_asset() {
	fa_url=$(asset_url "$REL_JSON" "$1")
	[ -n "$fa_url" ] || return 2
	if [ "$AUTHED" = yes ]; then
		http_get "$fa_url" "$2" yes "application/octet-stream"
	else
		http_get "$DOWNLOAD_BASE/$TAG/$1" "$2" no "application/octet-stream"
	fi
}

download() {
	ARCHIVE="lgtme_${TAG#v}_${OS}_${ARCH}.tar.gz"
	for dl_name in "$ARCHIVE" checksums.txt checksums.txt.sig; do
		dl_rc=0
		fetch_asset "$dl_name" "$WORK/$dl_name" || dl_rc=$?
		case "$dl_rc" in
		0) ;;
		2)
			if [ "$dl_name" = "$ARCHIVE" ]; then
				die "release $TAG has no build for $OS/$ARCH ($ARCHIVE)"
			fi
			die "release $TAG has no $dl_name, so it can't be verified"
			;;
		*) die "downloading $dl_name failed (HTTP $HTTP_STATUS)" ;;
		esac
	done
	step "Downloaded $ARCHIVE"
}

# ---------------------------------------------------------------- verify

sha256_of() {
	if has sha256sum; then
		sha256sum "$1" | awk '{ print tolower($1) }'
	elif has shasum; then
		shasum -a 256 "$1" | awk '{ print tolower($1) }'
	elif has openssl; then
		openssl dgst -sha256 -r "$1" | awk '{ print tolower($1) }'
	else
		die "no SHA-256 tool found (need sha256sum, shasum or openssl)"
	fi
}

verify_checksum() {
	vc_want=$(awk -v f="$ARCHIVE" 'NF == 2 && ($2 == f || $2 == "*" f) { print tolower($1); exit }' "$WORK/checksums.txt")
	[ -n "$vc_want" ] || die "checksums.txt has no entry for $ARCHIVE"
	case "$vc_want" in
	*[!0-9a-f]*) die "checksums.txt has a malformed entry for $ARCHIVE" ;;
	esac
	[ "${#vc_want}" -eq 64 ] || die "checksums.txt has a malformed entry for $ARCHIVE"
	vc_got=$(sha256_of "$WORK/$ARCHIVE")
	if [ "$vc_got" != "$vc_want" ]; then
		die "checksum mismatch for $ARCHIVE: the download is corrupt or has been tampered with. Nothing was installed.
  expected $vc_want
  got      $vc_got"
	fi
	step "Checksum verified (SHA-256)"
}

# pem_from_raw KEY_BASE64 OUT
pem_from_raw() {
	printf -- '-----BEGIN PUBLIC KEY-----\n%s%s\n-----END PUBLIC KEY-----\n' "$ED25519_SPKI_PREFIX" "$1" >"$2"
}

# openssl_verify KEY_BASE64 MESSAGE_FILE SIG_BASE64_FILE
openssl_verify() {
	pem_from_raw "$1" "$WORK/verify.pem"
	openssl base64 -d -A -in "$3" -out "$WORK/verify.sig" 2>/dev/null || return 1
	[ "$(wc -c <"$WORK/verify.sig" | tr -d ' ')" -eq 64 ] || return 1
	openssl pkeyutl -verify -pubin -inkey "$WORK/verify.pem" -rawin \
		-in "$2" -sigfile "$WORK/verify.sig" >/dev/null 2>&1
}

openssl_has_ed25519() {
	has openssl || return 1
	printf 'r' >"$WORK/probe.msg"
	printf '%s\n' "$ED25519_PROBE_SIG" >"$WORK/probe.sig"
	openssl_verify "$ED25519_PROBE_PUBKEY" "$WORK/probe.msg" "$WORK/probe.sig"
}

verify_signature() {
	vs_key=$LGTME_PUBKEY vs_name="the LGTMe release key"
	if [ -n "${LGTME_INSTALL_TEST_PUBKEY:-}" ]; then
		printf '\n%s%s WARNING: LGTME_INSTALL_TEST_PUBKEY is set.%s\n' "$EYELLOW$EBOLD" "$WARN_MARK" "$ERESET" >&2
		printf '%s  The signature is checked against that TEST key, NOT the LGTMe release key.\n  It exists only for the installer tests: unset it unless you are running them.%s\n\n' "$EYELLOW" "$ERESET" >&2
		vs_key=$LGTME_INSTALL_TEST_PUBKEY vs_name="the LGTME_INSTALL_TEST_PUBKEY test key"
	fi
	case "$vs_key" in
	*[!A-Za-z0-9+/=]*) die "the signing key isn't valid base64" ;;
	esac
	[ "${#vs_key}" -eq 44 ] || die "the signing key isn't a base64 ed25519 public key"

	if ! has openssl; then
		warn "openssl isn't installed, so the ed25519 signature of checksums.txt was NOT verified; only the SHA-256 checksum was. \`lgtme update\` always verifies signatures."
		return 0
	fi
	if ! openssl_has_ed25519; then
		warn "$(openssl version 2>/dev/null || echo openssl) can't verify ed25519 signatures, so the signature of checksums.txt was NOT verified; only the SHA-256 checksum was. Install OpenSSL 3 for full verification. \`lgtme update\` always verifies signatures."
		return 0
	fi
	if ! openssl_verify "$vs_key" "$WORK/checksums.txt" "$WORK/checksums.txt.sig"; then
		die "the signature of checksums.txt does NOT verify with $vs_name: the release may have been tampered with. Nothing was installed."
	fi
	step "Signature verified (ed25519, checksums.txt)"
}

# ---------------------------------------------------------------- install

extract() {
	ex_list=$(tar -tzf "$WORK/$ARCHIVE" 2>/dev/null) || die "$ARCHIVE isn't a valid tar.gz archive"
	if printf '%s\n' "$ex_list" | grep -Eq '^/|(^|/)\.\.(/|$)'; then
		die "$ARCHIVE contains unsafe paths; refusing to extract it"
	fi
	printf '%s\n' "$ex_list" | grep -qx 'lgtme' || die "$ARCHIVE has no lgtme binary"
	mkdir "$WORK/x"
	tar -xzf "$WORK/$ARCHIVE" -C "$WORK/x" lgtme || die "extracting lgtme from $ARCHIVE failed"
	if [ "$(ls -A "$WORK/x")" != lgtme ] || [ -L "$WORK/x/lgtme" ] || [ ! -f "$WORK/x/lgtme" ]; then
		die "$ARCHIVE: lgtme isn't a regular file; refusing to install it"
	fi
	chmod 0755 "$WORK/x/lgtme"
	ex_out=$(LGTME_NO_UPDATE_CHECK=1 "$WORK/x/lgtme" version 2>&1 </dev/null) ||
		die "the downloaded lgtme doesn't run on this machine: $ex_out"
	case " $ex_out " in
	*" $TAG "*) ;;
	*) die "the downloaded lgtme reports '$ex_out', expected $TAG; refusing to install it" ;;
	esac
}

install_binary() {
	if [ ! -d "$INSTALL_DIR" ]; then
		mkdir -p "$INSTALL_DIR" 2>/dev/null || die "couldn't create $INSTALL_DIR; choose another directory with --dir"
		step "Created $INSTALL_DIR"
	fi
	INSTALL_DIR=$(cd "$INSTALL_DIR" && pwd)
	DEST="$INSTALL_DIR/lgtme"
	[ ! -d "$DEST" ] || die "$DEST is a directory; remove it or choose another --dir"
	PREVIOUS=""
	if [ -x "$DEST" ]; then
		PREVIOUS=$(LGTME_NO_UPDATE_CHECK=1 "$DEST" version 2>/dev/null </dev/null | awk '{ print $2; exit }' || true)
	fi
	# Copy next to the target, then rename: the swap is atomic, so lgtme is
	# never half-written even if this is interrupted.
	STAGED="$INSTALL_DIR/.lgtme.install.$$"
	cp "$WORK/x/lgtme" "$STAGED" 2>/dev/null ||
		die "can't write to $INSTALL_DIR (permission denied?); choose another directory with --dir"
	chmod 0755 "$STAGED"
	mv -f "$STAGED" "$DEST" || die "couldn't move lgtme into place at $DEST"
	STAGED=""
	if [ -n "$PREVIOUS" ] && [ "$PREVIOUS" != "$TAG" ]; then
		step "Installed $DEST (replaced $PREVIOUS)"
	else
		step "Installed $DEST"
	fi
}

smoke_test() {
	st_out=$(LGTME_NO_UPDATE_CHECK=1 "$DEST" version 2>&1 </dev/null) ||
		die "$DEST was installed but doesn't run: $st_out"
	say ""
	say "${BOLD}${st_out}${RESET}"
}

# pick QUESTION FIRST CHOICES asks on the terminal for one of CHOICES (one
# per line) and prints it; FIRST, unless "", is an extra first option printed
# as "settings". Enter picks the first option.
pick() {
	pk_n=0
	printf '\n%s\n' "$1" >/dev/tty
	if [ -n "$2" ]; then
		pk_n=1
		printf '  1) %s\n' "$2" >/dev/tty
	fi
	for pk_c in $3; do
		pk_n=$((pk_n + 1))
		printf '  %s) %s\n' "$pk_n" "$pk_c" >/dev/tty
	done
	while :; do
		printf 'Choose 1-%s [1]: ' "$pk_n" >/dev/tty
		read -r pk_a </dev/tty || return 1
		[ -n "$pk_a" ] || pk_a=1
		case "$pk_a" in
		*[!0-9]* | 0*) continue ;;
		esac
		[ "$pk_a" -le "$pk_n" ] && break
	done
	if [ -n "$2" ]; then
		[ "$pk_a" -eq 1 ] && {
			echo settings
			return 0
		}
		pk_a=$((pk_a - 1))
	fi
	printf '%s\n' "$3" | sed -n "${pk_a}p"
}

# choose_agent saves the agent and permission mode LGTMe uses: --agent and
# --mode, else the answers to two questions on the terminal.
choose_agent() {
	if [ -z "$AGENT" ]; then
		[ -z "$YES" ] && [ -t 1 ] && { : </dev/tty; } 2>/dev/null || return 0
		ca_agents=$("$DEST" agent -list 2>/dev/null </dev/null) || return 0
		if [ -z "$ca_agents" ]; then
			say ""
			say "No agent CLI found: install Claude Code, OpenCode or Codex, then run ${BOLD}lgtme agent <name>${RESET}."
			return 0
		fi
		AGENT=$(pick "Which agent should LGTMe use?" "" "$ca_agents") || return 0
		ca_modes=$("$DEST" agent "$AGENT" -modes 2>/dev/null </dev/null)
		MODE=settings
		if [ -n "$ca_modes" ]; then
			MODE=$(pick "Which permission mode should it run in?" "your own $AGENT settings" "$ca_modes") || return 0
		fi
	fi
	if [ -n "$MODE" ]; then
		ca_out=$("$DEST" agent "$AGENT" --mode "$MODE" 2>&1 </dev/null)
	else
		ca_out=$("$DEST" agent "$AGENT" 2>&1 </dev/null)
	fi || {
		warn "couldn't save the agent: $ca_out"
		return 0
	}
	say ""
	detail agent "$ca_out"
}

path_hint() {
	case ":${PATH:-}:" in
	*":$INSTALL_DIR:"*)
		ph_found=$(command -v lgtme 2>/dev/null || true)
		if [ -n "$ph_found" ] && [ "$ph_found" != "$DEST" ]; then
			warn "another lgtme at $ph_found comes first on your PATH; remove it or put $INSTALL_DIR before it"
		fi
		return 0
		;;
	esac
	ph_dir=$INSTALL_DIR ph_fish=$INSTALL_DIR
	if [ -n "${HOME:-}" ]; then
		case "$INSTALL_DIR" in
		"$HOME"/*)
			ph_dir="\$HOME/${INSTALL_DIR#"$HOME"/}"
			# shellcheck disable=SC2088 # printed for the user's shell to expand
			ph_fish="~/${INSTALL_DIR#"$HOME"/}"
			;;
		esac
	fi
	say ""
	say "${YELLOW}$INSTALL_DIR is not on your PATH.${RESET} Add it with:"
	say "  zsh:   echo 'export PATH=\"$ph_dir:\$PATH\"' >> ~/.zshrc"
	say "  bash:  echo 'export PATH=\"$ph_dir:\$PATH\"' >> ~/.bashrc   # ~/.bash_profile on macOS"
	say "  fish:  fish_add_path $ph_fish"
	say "then open a new terminal (or run: export PATH=\"$INSTALL_DIR:\$PATH\")."
}

# ---------------------------------------------------------------- main

main() {
	setup_style
	parse_args "$@"
	detect_platform
	setup_http

	WORK="" STAGED=""
	trap cleanup EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	WORK=$(mktemp -d "${TMPDIR:-/tmp}/lgtme-install.XXXXXX") || die "couldn't create a temporary directory"
	setup_auth

	say "${BOLD}Installing LGTMe${RESET}"
	resolve_release
	if [ -n "$VERSION" ]; then
		REL_NOTE="(requested)"
	else
		REL_NOTE="($CHANNEL channel)"
	fi
	detail platform "$OS/$ARCH$PLATFORM_NOTE"
	detail release "$TAG $REL_NOTE"
	detail auth "$AUTH_SOURCE"
	detail target "$INSTALL_DIR/lgtme"

	download
	verify_signature
	verify_checksum
	extract
	install_binary
	smoke_test
	choose_agent
	path_hint

	say ""
	say "Next: run ${BOLD}lgtme doctor${RESET} to check your setup."
	say "Update later with ${BOLD}lgtme update${RESET} (add --channel rc for release candidates)."
}

main "$@"
