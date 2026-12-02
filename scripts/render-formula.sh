#!/bin/sh
# render-formula.sh - render the Homebrew formula of a release (ADR-026 section 4.2, slice S3).
#
#   sh scripts/render-formula.sh <tag-or-version> <checksums.txt> [template]   > Formula/cirak.rb
#
# The version is a release tag (v0.1.0) or the bare version; a pre-release suffix is refused (the tap carries
# releases only). checksums.txt is the GoReleaser file (`<sha256>  <name>`): each of the four archives must be
# listed exactly once with a 64-character lowercase hex digest, so a missing, duplicated or malformed line is an
# error and a half-filled formula is never printed. POSIX sh and awk, no eval, no network; the formula goes to
# stdout and nothing is written.
set -eu

die() {
	printf 'render-formula.sh: %s\n' "$*" >&2
	exit 1
}

[ "$#" -ge 2 ] && [ "$#" -le 3 ] || die 'usage: render-formula.sh <tag-or-version> <checksums.txt> [template]'
raw=$1
checksums=$2
here=$(cd -- "$(dirname -- "$0")" && pwd)
template=${3:-$here/../packaging/homebrew/cirak.rb.tmpl}

version=${raw#v}
case "$version" in
'' | *[!0-9.]* | .* | *. | *..*) die "not a release version: $raw (want vMAJOR.MINOR.PATCH)" ;;
esac
printf '%s\n' "$version" | awk -F. 'NF == 3 && $1 ~ /^[0-9]+$/ && $2 ~ /^[0-9]+$/ && $3 ~ /^[0-9]+$/ { ok = 1 } END { exit !ok }' ||
	die "not a release version: $raw (want vMAJOR.MINOR.PATCH)"

[ -f "$checksums" ] || die "checksums file not found: $checksums"
[ -f "$template" ] || die "template not found: $template"

digest() { # archive name -> its digest, or an error
	name=$1
	count=$(awk -v n="$name" '$2 == n { c++ } END { print c + 0 }' "$checksums")
	[ "$count" = 1 ] || die "$checksums lists $name $count times, want exactly once"
	d=$(awk -v n="$name" '$2 == n { print $1; exit }' "$checksums")
	case "$d" in
	*[!0-9a-f]*) die "the digest of $name is not lowercase hex" ;;
	esac
	[ "${#d}" = 64 ] || die "the digest of $name is not 64 characters"
	printf '%s' "$d"
}

da=$(digest cirak_darwin_arm64.tar.gz)
dx=$(digest cirak_darwin_amd64.tar.gz)
la=$(digest cirak_linux_arm64.tar.gz)
lx=$(digest cirak_linux_amd64.tar.gz)

out=$(sed \
	-e "s/@VERSION@/$version/g" \
	-e "s/@SHA256_DARWIN_ARM64@/$da/g" \
	-e "s/@SHA256_DARWIN_AMD64@/$dx/g" \
	-e "s/@SHA256_LINUX_ARM64@/$la/g" \
	-e "s/@SHA256_LINUX_AMD64@/$lx/g" "$template")
case "$out" in
*@[A-Z0-9_]*@*) die 'the template still holds a placeholder after rendering' ;;
esac
printf '%s\n' "$out"
