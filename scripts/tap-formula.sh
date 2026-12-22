#!/usr/bin/env bash
# Prints the Homebrew formula of a release (Formula/arbor.rb in loaapp/homebrew-tap),
# its platforms and SHA-256s read from the release's checksums.txt:
#
#   scripts/tap-formula.sh v0.2.0 dist/checksums.txt > Formula/arbor.rb
#
# release.yml's tap job writes it into the tap after each release. The assets are
# in a private repository, so the formula downloads through the tap's own
# strategy (lib/private_release.rb), with HOMEBREW_GITHUB_API_TOKEN.
set -euo pipefail

tag="${1:?usage: tap-formula.sh <tag> <checksums.txt>}"
sums="${2:?usage: tap-formula.sh <tag> <checksums.txt>}"
version="${tag#v}"

sha() {
  local file="arbor-${tag}-$1.tar.gz" s
  s="$(awk -v f="$file" '$2 == f || $2 == "*" f { print $1 }' "$sums")"
  [[ "$s" =~ ^[0-9a-f]{64}$ ]] || { echo "tap-formula.sh: no SHA-256 for ${file} in ${sums}" >&2; exit 1; }
  echo "$s"
}

darwin_arm64="$(sha darwin-arm64)"
linux_amd64="$(sha linux-amd64)"
linux_arm64="$(sha linux-arm64)"
base="https://github.com/loaapp/arbor/releases/download/${tag}"

cat <<EOF
# Written by loaapp/arbor's release (scripts/tap-formula.sh): not edited by hand.
require_relative "../lib/private_release"

class Arbor < Formula
  desc "Durable, event-sourced runtime for trees of actors"
  homepage "https://github.com/loaapp/arbor"
  version "${version}"
  license :cannot_represent

  # the node type-checks an app with tsc, which it looks for on PATH and in
  # Homebrew's bin; without it every build skips the check (typecheck/skipped)
  depends_on "typescript"

  on_macos do
    on_arm do
      url "${base}/arbor-${tag}-darwin-arm64.tar.gz", using: GitHubPrivateReleaseDownloadStrategy
      sha256 "${darwin_arm64}"
    end
  end

  on_linux do
    on_intel do
      url "${base}/arbor-${tag}-linux-amd64.tar.gz", using: GitHubPrivateReleaseDownloadStrategy
      sha256 "${linux_amd64}"
    end
    on_arm do
      url "${base}/arbor-${tag}-linux-arm64.tar.gz", using: GitHubPrivateReleaseDownloadStrategy
      sha256 "${linux_arm64}"
    end
  end

  def install
    bin.install "arbor"
  end

  test do
    assert_match "${tag}", shell_output("#{bin}/arbor --version")
    # a new app builds with the type check made, and a type error fails it
    system bin/"arbor", "init", "--name", "tapcheck", "--dir", testpath/"app"
    cd testpath/"app" do
      refute_match "typecheck/skipped", shell_output("#{bin}/arbor build --json")
      (testpath/"app/app.ts").append_lines 'const x: number = "no";'
      assert_match "TS2322", shell_output("#{bin}/arbor build --json 2>&1", 2)
    end
  end
end
EOF
