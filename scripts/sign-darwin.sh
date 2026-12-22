#!/usr/bin/env bash
# Signs and notarizes the darwin binaries of a release, on a macOS runner.
#
#   scripts/sign-darwin.sh <dist-dir> <out-dir>
#
# <dist-dir> holds what `make release` made (arbor-<version>-<os>-<arch>.tar.gz,
# each tarball holding one file, arbor). For every darwin tarball it unpacks the
# tarball, signs each Mach-O executable inside with the Developer ID Application
# identity (hardened runtime, a secure timestamp, the identifier run.loa.arbor),
# has Apple's notary accept it, and packs a tarball of the same name and layout
# into <out-dir>, with signed-manifest.txt beside it: the SHA-256 of each signed
# tarball, in the format of sha256sum. The publish job checks the tarballs it
# releases against that file, so an unsigned darwin binary is not released by a
# wiring mistake.
#
# Any failure ends the script with a non-zero status and writes no manifest.
# The release workflow and the dry run both call this script, so they cannot
# drift apart.
#
# A bare Mach-O executable is notarized but cannot be stapled: the ticket stays
# at Apple, and Gatekeeper finds it online. That is enough for a binary a person
# downloads with gh or curl and runs.
#
# The environment (organization secrets, the ones Workspace's release uses):
#   APPLE_CERT_APP          the Developer ID Application certificate with its
#                           private key, a .p12, base64 on one line
#   APPLE_CERT_PASSWORD     its password
#   APPLE_APP_IDENTITY      the identity's name, "Developer ID Application: <name> (<team>)"
#   APPLE_ID, APPLE_NOTARY_PASSWORD, APPLE_TEAM_ID   the notary's account, its
#                           app-specific password, and the team
# No value is printed; the script never turns tracing on.

set -euo pipefail

IDENTIFIER="run.loa.arbor"

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <dist-dir> <out-dir>" >&2
  exit 2
fi
dist="$1"
out="$2"

if [ "$(uname -s)" != "Darwin" ]; then
  echo "::error::sign-darwin.sh runs on macOS (codesign, security, notarytool)" >&2
  exit 1
fi

missing=0
for name in APPLE_CERT_APP APPLE_CERT_PASSWORD APPLE_APP_IDENTITY APPLE_ID APPLE_NOTARY_PASSWORD APPLE_TEAM_ID; do
  if [ -z "${!name:-}" ]; then
    echo "::error title=Signing is not configured::${name} is empty or not set" >&2
    missing=1
  fi
done
if [ "$missing" -ne 0 ]; then
  exit 1
fi

mkdir -p "$out"
out="$(cd "$out" && pwd)"
dist="$(cd "$dist" && pwd)"

work="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/sign-darwin.XXXXXX")"
kc="$work/arbor-sign.keychain-db"
keychain_made=0
saved_list="$work/keychains.list"
list_saved=0

# Whatever happens: the user's search list as it was, this run's keychain
# deleted, the certificate and the scratch directory gone.
cleanup() {
  status=$?
  set +e
  if [ "$list_saved" -eq 1 ]; then
    restore=()
    while IFS= read -r line; do
      [ -n "$line" ] && restore+=("$line")
    done < "$saved_list"
    if [ "${#restore[@]}" -gt 0 ]; then
      security list-keychains -d user -s "${restore[@]}" >/dev/null 2>&1
    fi
  fi
  if [ "$keychain_made" -eq 1 ]; then
    security delete-keychain "$kc" >/dev/null 2>&1
  fi
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT

# A keychain of this run's own, put on the user's search list: codesign does
# not find an identity with --keychain alone.
setup_keychain() {
  local pw
  pw="$(openssl rand -hex 24)"
  echo "::add-mask::$pw"
  security list-keychains -d user | tr -d '"' | sed 's/^[[:space:]]*//' > "$saved_list"
  list_saved=1
  printf '%s' "$APPLE_CERT_APP" | base64 --decode > "$work/developer-id.p12"
  security create-keychain -p "$pw" "$kc"
  keychain_made=1
  security set-keychain-settings -lut 3600 "$kc"
  security unlock-keychain -p "$pw" "$kc"
  security import "$work/developer-id.p12" -k "$kc" -P "$APPLE_CERT_PASSWORD" -f pkcs12 -T /usr/bin/codesign
  security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$pw" "$kc" >/dev/null
  rm -f "$work/developer-id.p12"
  current=()
  while IFS= read -r line; do
    [ -n "$line" ] && current+=("$line")
  done < "$saved_list"
  # (the runner's bash is 3.2, where an empty array under set -u is an error)
  security list-keychains -d user -s "$kc" ${current[@]+"${current[@]}"}
}

# The answer is read, not the exit status: a rejected submission is an error
# of the job either way, and the log says why.
notarize() {
  local file="$1" label="$2" zip result status id
  zip="$work/${label}.zip"
  result="$work/${label}.json"
  ditto -c -k --keepParent "$file" "$zip"
  xcrun notarytool submit "$zip" \
    --apple-id "$APPLE_ID" --password "$APPLE_NOTARY_PASSWORD" --team-id "$APPLE_TEAM_ID" \
    --wait --output-format json > "$result" || true
  cat "$result"
  status="$(plutil -extract status raw -o - "$result" 2>/dev/null || true)"
  id="$(plutil -extract id raw -o - "$result" 2>/dev/null || true)"
  echo "notarytool submission ${id:-none} for ${label}: ${status:-no answer}"
  if [ "$status" != "Accepted" ]; then
    if [ -n "$id" ]; then
      xcrun notarytool log "$id" \
        --apple-id "$APPLE_ID" --password "$APPLE_NOTARY_PASSWORD" --team-id "$APPLE_TEAM_ID" || true
    fi
    echo "::error title=Not notarized::${label}: the notary answered '${status:-nothing}'" >&2
    exit 1
  fi
  rm -f "$zip"
}

shopt -s nullglob
tarballs=("$dist"/arbor-*-darwin-*.tar.gz)
if [ "${#tarballs[@]}" -eq 0 ]; then
  echo "::error::no darwin tarball in $dist" >&2
  exit 1
fi

setup_keychain

: > "$out/signed-manifest.txt.partial"
for tarball in "${tarballs[@]}"; do
  name="$(basename "$tarball")"
  echo "== $name"
  dir="$work/${name%.tar.gz}"
  mkdir -p "$dir"

  # What is inside, as the Makefile packed it: plain names, no directories,
  # nothing absolute or climbing out.
  tar -tzf "$tarball" > "$work/members.txt"
  tar -tzvf "$tarball" | awk '{print $1, $NF}' > "$work/members.before"
  while IFS= read -r member; do
    case "$member" in
      /* | ../* | */../* | *..) echo "::error::$name holds an unsafe path: $member" >&2; exit 1 ;;
    esac
  done < "$work/members.txt"
  tar -xzpf "$tarball" -C "$dir"

  signed=0
  while IFS= read -r member; do
    file="$dir/$member"
    [ -f "$file" ] || continue
    case "$(file -b "$file")" in
      *Mach-O*) ;;
      *) continue ;;
    esac
    codesign --force --sign "$APPLE_APP_IDENTITY" --keychain "$kc" \
      --identifier "$IDENTIFIER" \
      --options runtime --timestamp "$file"
    codesign --verify --strict --verbose=2 "$file"
    codesign -dv --verbose=4 "$file" 2>&1 | grep -E '^(Identifier|Format|CodeDirectory|Authority|TeamIdentifier|Timestamp|Runtime|Signature)' || true
    # Gatekeeper's assessment of a bare executable usually says it is not an
    # app, which is not a failure; the notary's answer below is what decides.
    spctl -a -vvv -t install "$file" 2>&1 || true
    notarize "$file" "${name%.tar.gz}-${member//\//_}"
    signed=$((signed + 1))
  done < "$work/members.txt"
  if [ "$signed" -eq 0 ]; then
    echo "::error::$name holds no Mach-O executable to sign" >&2
    exit 1
  fi

  # The same name, the same files in the same order, no leading ./ (the
  # Makefile's tar names its member plainly). COPYFILE_DISABLE keeps macOS's
  # tar from adding ._ files for extended attributes.
  members=()
  while IFS= read -r member; do
    members+=("$member")
  done < "$work/members.txt"
  COPYFILE_DISABLE=1 tar -C "$dir" -czf "$out/$name" "${members[@]}"
  tar -tzvf "$out/$name" | awk '{print $1, $NF}' > "$work/members.after"
  if ! cmp -s "$work/members.before" "$work/members.after"; then
    echo "::error::the repacked $name differs from the original in its files or modes" >&2
    diff "$work/members.before" "$work/members.after" >&2 || true
    exit 1
  fi
  (cd "$out" && shasum -a 256 "$name") >> "$out/signed-manifest.txt.partial"
done

# The manifest exists only when every tarball is signed and notarized.
mv "$out/signed-manifest.txt.partial" "$out/signed-manifest.txt"
cat "$out/signed-manifest.txt"
