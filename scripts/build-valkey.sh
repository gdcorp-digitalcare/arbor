#!/usr/bin/env bash
# Builds valkey-server from its release source, checked against a pinned
# SHA-256, for a job that needs a real server (docs/tasks.md ST-16).
#
#   scripts/build-valkey.sh <dir>
#
# Fetches the tagged source into <dir>, refuses it unless its checksum is the
# one written here, builds without TLS, and prints the binary's path as its
# last line. Nothing is installed and nothing is started: a test starts and
# ends the server itself, found through ARBOR_VALKEY_SERVER. About 22 seconds
# on an AWS runner (measured 2026-11-15). A new version is a new pair of
# lines here, with the checksum of the tarball GitHub serves for the tag.
set -euo pipefail
VERSION=7.2.15
SHA256=a7750933605a272f732ccc32846411283472cdfca95391d41accd0aa73383d2b

dir="${1:?usage: build-valkey.sh <dir>}"
mkdir -p "$dir"
cd "$dir"
curl -fsSL --retry 3 -o "valkey-$VERSION.tar.gz" "https://github.com/valkey-io/valkey/archive/refs/tags/$VERSION.tar.gz"
echo "$SHA256  valkey-$VERSION.tar.gz" | sha256sum -c - >&2
tar xzf "valkey-$VERSION.tar.gz"
if ! make -C "valkey-$VERSION" -j"$(nproc)" BUILD_TLS=no > valkey-build.log 2>&1; then
  tail -50 valkey-build.log >&2
  exit 1
fi
bin="$PWD/valkey-$VERSION/src/valkey-server"
"$bin" --version >&2
echo "$bin"
