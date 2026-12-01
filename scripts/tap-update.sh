#!/bin/sh
# tap-update.sh - update Formula/cirak.rb in the Homebrew tap and nothing else (ADR-026 section 4.2, D37).
#
#   GH_TOKEN=<tap token> sh scripts/tap-update.sh <rendered-formula>
#
# The tap contract (nevzatcirak/homebrew-tap, CONTRIBUTING.md "Publishing contract"): update ONLY the owned file
# against the latest `main`, with a single-file Contents API update that carries the current file SHA (none for a
# first creation); never force; on a conflict refetch and retry without overwriting anyone's commit; prevent a
# delayed older release from downgrading the formula; an unchanged formula is a successful no-op.
#
# Rules, in order, on every attempt:
#   - read the tap's current Formula/cirak.rb (404 means the first creation);
#   - the version of a formula is the one in its release URL (/releases/download/vX.Y.Z/), compared as semver;
#   - current version greater than the new one: refuse, nothing is written;
#   - same version and byte-identical content: no-op, nothing is written;
#   - otherwise PUT the file with the current SHA. A 409 or 422 (the file changed under us) refetches and retries,
#     at most TAP_ATTEMPTS times (default 3) with TAP_RETRY_DELAY seconds between (default 5); any other error stops.
# No git, no clone, no force: the token is only the Authorization of `gh api` calls (GH_TOKEN) and is never printed.
set -eu

die() {
	printf 'tap-update.sh: %s\n' "$*" >&2
	exit 1
}

[ "$#" -eq 1 ] || die 'usage: tap-update.sh <rendered-formula>'
formula=$1
[ -f "$formula" ] || die "formula not found: $formula"
repo=${TAP_REPO:-nevzatcirak/homebrew-tap}
path=Formula/cirak.rb
attempts=${TAP_ATTEMPTS:-3}
delay=${TAP_RETRY_DELAY:-5}
case "$attempts" in '' | *[!0-9]* | 0) die 'TAP_ATTEMPTS must be a positive integer' ;; esac
case "$delay" in '' | *[!0-9]*) die 'TAP_RETRY_DELAY must be a non-negative integer' ;; esac

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT HUP INT TERM
cur=$work/current.rb
err=$work/err.txt

version_of() { # formula file -> X.Y.Z of its first release URL
	sed -n 's|.*/releases/download/v\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)/.*|\1|p' "$1" | head -n 1
}

newver=$(version_of "$formula")
[ -n "$newver" ] || die 'the formula holds no release URL of the form /releases/download/vX.Y.Z/'
grep -q '^class Cirak < Formula$' "$formula" || die 'the file is not the Cirak formula'

compare() { # semver a, semver b -> lt, eq or gt
	awk -v a="$1" -v b="$2" 'BEGIN {
		n = split(a, x, "."); split(b, y, ".")
		for (i = 1; i <= n; i++) {
			if (x[i] + 0 < y[i] + 0) { print "lt"; exit }
			if (x[i] + 0 > y[i] + 0) { print "gt"; exit }
		}
		print "eq"
	}'
}

i=1
while [ "$i" -le "$attempts" ]; do
	sha=
	if meta=$(gh api "repos/$repo/contents/$path?ref=main" 2>"$err"); then
		sha=$(printf '%s' "$meta" | jq -r '.sha') || die 'cannot read the sha of the tap formula'
		printf '%s' "$meta" | jq -r '.content' | base64 -d >"$cur" || die 'cannot decode the tap formula'
		[ -n "$sha" ] && [ "$sha" != null ] || die 'the tap answer holds no file sha'
		curver=$(version_of "$cur")
		[ -n "$curver" ] || die 'the formula in the tap holds no release URL; refusing to overwrite it blind'
		case $(compare "$curver" "$newver") in
		gt) die "the tap holds $curver, newer than $newver: refusing to downgrade (nothing written)" ;;
		eq)
			if cmp -s "$cur" "$formula"; then
				printf 'tap-update.sh: the tap already holds this formula (%s); nothing to do\n' "$newver"
				exit 0
			fi
			printf 'tap-update.sh: same version %s, other content: updating\n' "$newver"
			;;
		esac
	else
		grep -q 'HTTP 404' "$err" || die "cannot read the tap formula: $(head -c 300 "$err")"
		printf 'tap-update.sh: the tap holds no formula yet: creating it\n'
	fi

	content=$(base64 <"$formula" | tr -d '\n')
	if [ -n "$sha" ]; then
		gh api -X PUT "repos/$repo/contents/$path" -f message="cirak v$newver" -f content="$content" -f branch=main -f sha="$sha" >/dev/null 2>"$err" && ok=1 || ok=0
	else
		gh api -X PUT "repos/$repo/contents/$path" -f message="cirak v$newver" -f content="$content" -f branch=main >/dev/null 2>"$err" && ok=1 || ok=0
	fi
	if [ "$ok" = 1 ]; then
		printf 'tap-update.sh: Formula/cirak.rb is now %s in %s\n' "$newver" "$repo"
		exit 0
	fi
	if grep -q 'HTTP 409\|HTTP 422' "$err" && [ "$i" -lt "$attempts" ]; then
		printf 'tap-update.sh: the file changed under us (attempt %s of %s): refetching\n' "$i" "$attempts" >&2
		i=$((i + 1))
		sleep "$delay"
		continue
	fi
	die "the update was refused: $(head -c 300 "$err")"
done
die "the tap changed under us $attempts times: giving up (nothing was forced)"
