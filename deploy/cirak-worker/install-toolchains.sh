#!/bin/sh
# Installs the pinned toolchains of the polyglot image (ADR-038 A10; task #1891) from deploy/cirak-worker/toolchains.tsv. It runs at IMAGE BUILD time, as root in a build stage, never in
# a workspace. Every download is checked against the hash the manifest pins before anything is unpacked; a mismatch, an unknown selection, a manifest row that is malformed, a URL that is not
# https or a destination that could leave the target directory stops the build.
#
#   install-toolchains.sh <manifest> <arch> <target-dir> <dest> [<dest> ...]
#
# <arch> is arm64 or amd64 (a row of arch `any` fits both). A <dest> is the `dest` column of the manifest: `go`, `temurin/21`, `node/24`, `maven/3.9.16`. The archive of a row is
# unpacked into <target-dir>/<dest> with `strip` leading path components.
#
# FETCH is the command that downloads: `$FETCH <url> <output-file>`. It defaults to curl with https only and TLS 1.2 or later; the test of this script sets it to a local shim.
set -eu

die() { echo "install-toolchains: $*" >&2; exit 1; }

[ $# -ge 4 ] || die "usage: install-toolchains.sh <manifest> <arch> <target-dir> <dest> [<dest> ...]"
manifest=$1; arch=$2; target=$3; shift 3
[ -f "$manifest" ] || die "no manifest $manifest"
case "$arch" in arm64|amd64) ;; *) die "arch must be arm64 or amd64" ;; esac
[ -d "$target" ] || die "no target directory $target"

fetch() {
  if [ -n "${FETCH:-}" ]; then "$FETCH" "$1" "$2"; else curl -fsSL --proto '=https' --tlsv1.2 --max-time 900 -o "$2" "$1"; fi
}

tab=$(printf '\t')
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for want in "$@"; do
  # exactly one row must fit the selection and the architecture, before anything is downloaded
  count=0
  while IFS="$tab" read -r name version rowarch algo hash strip dest url extra; do
    case "$name" in ''|'#'*) continue ;; esac
    [ "$dest" = "$want" ] || continue
    [ "$rowarch" = "$arch" ] || [ "$rowarch" = any ] || continue
    count=$((count + 1))
  done < "$manifest"
  [ "$count" -eq 1 ] || die "$count manifest rows for $want on $arch, want exactly one"
  found=0
  while IFS="$tab" read -r name version rowarch algo hash strip dest url extra; do
    case "$name" in ''|'#'*) continue ;; esac
    [ -z "${extra:-}" ] || die "a manifest row has more than eight columns: $name $version"
    [ "$dest" = "$want" ] || continue
    [ "$rowarch" = "$arch" ] || [ "$rowarch" = any ] || continue
    # the row is checked as strictly as the selection
    printf '%s' "$name" | grep -Eq '^[a-z][a-z0-9-]*$' || die "bad name in the manifest: $name"
    printf '%s' "$version" | grep -Eq '^[0-9][0-9A-Za-z.+_-]*$' || die "bad version in the manifest: $version"
    printf '%s' "$dest" | grep -Eq '^[a-z0-9][a-z0-9._/-]*$' || die "bad dest in the manifest: $dest"
    case "$dest" in *..*|*//*|*/) die "bad dest in the manifest: $dest" ;; esac
    case "$strip" in 0|1|2) ;; *) die "bad strip in the manifest: $strip" ;; esac
    case "$url" in https://*) ;; *) die "the url of $name $version is not https" ;; esac
    case "$algo" in
      sha256) printf '%s' "$hash" | grep -Eq '^[0-9a-f]{64}$' || die "bad sha256 for $name $version" ;;
      sha512) printf '%s' "$hash" | grep -Eq '^[0-9a-f]{128}$' || die "bad sha512 for $name $version" ;;
      *) die "bad algo for $name $version: $algo" ;;
    esac
    found=$((found + 1))
    [ "$found" -eq 1 ] || die "two manifest rows for $want on $arch"
    file="$tmp/$found.archive"
    fetch "$url" "$file" || die "the download of $name $version failed"
    echo "$hash  $file" | "${algo}sum" -c - >/dev/null 2>&1 || die "the $algo of $name $version does not match the manifest: nothing was unpacked"
    out="$target/$dest"
    [ ! -e "$out" ] || die "$out exists already"
    mkdir -p "$out"
    case "$url" in
      *.tar.gz|*.tgz) tar -xzf "$file" -C "$out" --strip-components="$strip" ;;
      *.tar.xz) tar -xJf "$file" -C "$out" --strip-components="$strip" ;;
      *) die "an archive that is not .tar.gz, .tgz or .tar.xz: $url" ;;
    esac
    rm -f "$file"
    echo "installed $name $version ($arch) in $out"
  done < "$manifest"
  [ "$found" -eq 1 ] || die "no manifest row for $want on $arch"
done
