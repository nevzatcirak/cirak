#!/bin/sh
# The gate of the attach extension package (rc.8, follow-up to #1102) on a release:
#  - checksums.txt lists the pinned package exactly once, under the name PINNED.json records, with the sha256 PINNED.json records;
#  - no other cirak-attach package is listed;
#  - when a BUILD_DIR is given, the package rebuilt there (build.mjs, a different runner and Node install) has the pinned sha256 too.
# The same hash is compiled into the cirak binary (console.AttachExtensionSHA256, held equal to PINNED.json by a test), so a release whose package passes this
# gate is exactly what `cirak console install-extension --from-release` accepts. CIRAK_VSIX_PIN overrides the pin file (the tests use it).
#
# usage: check-vsix.sh DIST_DIR [BUILD_DIR]
set -eu

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
	echo "usage: check-vsix.sh DIST_DIR [BUILD_DIR]" >&2
	exit 2
fi
dist=$1
build=${2:-}
here=$(dirname "$0")
pinfile=${CIRAK_VSIX_PIN:-$here/../../extension/cirak-attach/PINNED.json}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | cut -d' ' -f1
	else
		echo "check-vsix: no sha256 tool" >&2
		exit 1
	fi
}

[ -f "$pinfile" ] || { echo "check-vsix: PINNED.json is missing ($pinfile)" >&2; exit 1; }
name=$(sed -n 's/.*"vsix"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$pinfile" | head -n 1)
want=$(sed -n 's/.*"sha256"[[:space:]]*:[[:space:]]*"\([0-9a-f]\{64\}\)".*/\1/p' "$pinfile" | head -n 1)
case "$name" in
cirak-attach-*.vsix) ;;
*) echo "check-vsix: PINNED.json has no usable package name (got '$name')" >&2; exit 1 ;;
esac
case "$name" in */* | *..*) echo "check-vsix: PINNED.json names a path, not a file ($name)" >&2; exit 1 ;; esac
[ -n "$want" ] || { echo "check-vsix: PINNED.json has no sha256" >&2; exit 1; }

[ -f "$dist/checksums.txt" ] || { echo "check-vsix: $dist/checksums.txt is missing" >&2; exit 1; }
if [ "$(awk '$2 ~ /^cirak-attach-/ && $2 != n { c++ } END { print c + 0 }' n="$name" "$dist/checksums.txt")" -ne 0 ]; then
	echo "check-vsix: checksums.txt lists another cirak-attach package than $name" >&2
	exit 1
fi
count=$(awk -v n="$name" '$2 == n { c++ } END { print c + 0 }' "$dist/checksums.txt")
if [ "$count" -gt 1 ]; then
	echo "check-vsix: checksums.txt lists $name more than once" >&2
	exit 1
fi
listed=$(awk -v n="$name" '$2 == n && length($1) == 64 { print $1 }' "$dist/checksums.txt")
if [ -z "$listed" ]; then
	echo "check-vsix: checksums.txt does not list $name" >&2
	exit 1
fi
if [ "$listed" != "$want" ]; then
	echo "check-vsix: $name is listed with sha256 $listed, which is not the pinned $want" >&2
	exit 1
fi
if [ -n "$build" ]; then
	if [ ! -f "$build/$name" ]; then
		echo "check-vsix: the rebuilt package $build/$name is missing" >&2
		exit 1
	fi
	got=$(sha256 "$build/$name")
	if [ "$got" != "$want" ]; then
		echo "check-vsix: the rebuilt package has sha256 $got, not the pinned $want" >&2
		exit 1
	fi
fi
echo "ok       $name sha256 $want${build:+ (rebuilt and compared)}"
