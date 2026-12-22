#!/usr/bin/env bash
# Puts a release's files together for the publish job, on Linux.
#
#   scripts/release-assemble.sh <unsigned-dir> <signed-dir> <dist-dir>
#
# <unsigned-dir> is what make release made (every tarball and checksums.txt),
# <signed-dir> what scripts/sign-darwin.sh made (the darwin tarballs and
# signed-manifest.txt). <dist-dir> gets every tarball, the darwin ones from
# the signed directory only, and a checksums.txt in the Makefile's format.
# It fails, and so nothing is published, when a darwin tarball was not
# signed, is byte for byte the unsigned one, or is not the one the manifest
# names, or when a Linux tarball's checksum moved. The release workflow and
# the dry run both call it.
set -euo pipefail
if [ "$#" -ne 3 ]; then
  echo "usage: $0 <unsigned-dir> <signed-dir> <dist-dir>" >&2
  exit 2
fi
unsigned="$(cd "$1" && pwd)"
signed="$(cd "$2" && pwd)"
mkdir "$3"
dist="$(cd "$3" && pwd)"
cp "$unsigned"/*.tar.gz "$dist"/
n=0
for f in "$signed"/*-darwin-*.tar.gz; do
  name="$(basename "$f")"
  [ -f "$unsigned/$name" ] || { echo "::error::signed $name has no unsigned counterpart"; exit 1; }
  if cmp -s "$f" "$unsigned/$name"; then
    echo "::error::$name is byte for byte the unsigned one"
    exit 1
  fi
  cp "$f" "$dist/$name"
  n=$((n + 1))
done
[ "$n" -gt 0 ] || { echo "::error::the sign job wrote no darwin tarball"; exit 1; }
for f in "$unsigned"/*-darwin-*.tar.gz; do
  [ -f "$signed/$(basename "$f")" ] || { echo "::error::$(basename "$f") was not signed"; exit 1; }
done
# the manifest names each signed tarball, and dist/ matches it
# (each line compared itself: a checksum tool given a malformed list may check nothing and still pass)
for f in "$signed"/*-darwin-*.tar.gz; do
  name="$(basename "$f")"
  line="$(cd "$dist" && sha256sum -- "$name" | awk '{print $1 "  " $2}')"
  grep -qxF -- "$line" "$signed/signed-manifest.txt" || { echo "::error::$name is not the tarball the sign job's manifest names"; exit 1; }
done
[ "$(wc -l < "$signed/signed-manifest.txt")" -eq "$n" ] || { echo "::error::the manifest does not name the $n darwin tarballs"; exit 1; }
(cd "$dist" && sha256sum -- *.tar.gz > checksums.txt)
# the linux checksums did not change
diff <(grep -v -- '-darwin-' "$unsigned/checksums.txt") <(grep -v -- '-darwin-' "$dist/checksums.txt")
cat "$dist/checksums.txt"
