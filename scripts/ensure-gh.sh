#!/usr/bin/env bash
# Puts GitHub's CLI on a job's PATH on a self-hosted runner that has none (the
# hyperv host carries no gh). A pinned release, checked against its published
# checksum, kept under ~/.cache/loa-gh/<version>/ for the runner's next job.
# Usage, in a step: scripts/ensure-gh.sh (appends its directory to $GITHUB_PATH)
set -euo pipefail

if command -v gh >/dev/null 2>&1; then
  echo "gh is on this runner: $(command -v gh)"
  exit 0
fi

version=2.62.0
case "$(uname -m)" in
  x86_64) arch=amd64 sum=41c8b0698ad3003cb5c44bde672a1ffd5f818595abd80162fbf8cc999418446a ;;
  aarch64 | arm64) arch=arm64 sum=a165413209aab98bfb1db9629b97bc9c59778d38bb7378a33a0363cf822e7965 ;;
  *) echo "::error::no gh release pinned for $(uname -m)"; exit 1 ;;
esac

dir="$HOME/.cache/loa-gh/$version"
if [ ! -x "$dir/gh" ]; then
  name="gh_${version}_linux_${arch}"
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  curl -sSfL --max-time 120 --retry 3 --retry-all-errors --retry-delay 5 -o "$tmp/gh.tar.gz" "https://github.com/cli/cli/releases/download/v${version}/${name}.tar.gz"
  echo "$sum  $tmp/gh.tar.gz" | sha256sum -c - >/dev/null || { echo "::error::gh $version's checksum does not match"; exit 1; }
  tar -xzf "$tmp/gh.tar.gz" -C "$tmp"
  mkdir -p "$dir"
  # copied then renamed, so a runner beside this one never runs a half-written binary
  cp "$tmp/$name/bin/gh" "$dir/gh.$$" && mv -f "$dir/gh.$$" "$dir/gh"
fi
"$dir/gh" --version | head -1
echo "$dir" >> "${GITHUB_PATH:?GITHUB_PATH is not set}"
