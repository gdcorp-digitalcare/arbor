#!/usr/bin/env bash
# provider.sh: `make live`, the provider's live checks against the real
# Anthropic API through the gateway (docs/soak.md "Live provider checks"):
# reasoning none on every current model, a length cut's re-ask and the
# prompt cache. A few cents a run, under the
# owner's pre-approval of Anthropic test runs; local only (CI has no key).
#
#   scripts/live/provider.sh [-o <file>]
#
# The gateway comes from ARBOR_LIVE_ANTHROPIC_BASE_URL and
# ARBOR_LIVE_ANTHROPIC_HEADER when set, else from the repository's .env
# (CLOUDFLARE_ACCOUNT_ID, CLOUDFLARE_GW_ID, CLOUDFLARE_GW_API_TOKEN; from a
# worktree, the main checkout's), read into
# this process only: nothing is printed, put on a command line or written. The
# model is ARBOR_LIVE_ANTHROPIC_MODEL (default claude-sonnet-5-5); the models
# asked about reasoning none, ARBOR_LIVE_ANTHROPIC_MODELS. The whole output
# goes to the -o file (default a temporary one, named at the end); the last
# lines are each test's verdict and the run's cost from the price sheet.
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
out=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    *) echo "usage: scripts/live/provider.sh [-o <file>]" >&2; exit 2 ;;
  esac
done
[ -n "$out" ] || out="$(mktemp -t arbor-live.XXXXXX)"

if [ -z "${ARBOR_LIVE_ANTHROPIC_BASE_URL:-}" ]; then
  # the checkout's .env, or the main checkout's from a worktree (.env is ignored)
  env_file="$root/.env"
  if [ ! -f "$env_file" ]; then
    common="$(git -C "$root" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || true)"
    [ -n "$common" ] && env_file="$(dirname "$common")/.env"
  fi
  [ -f "$env_file" ] || { echo "provider.sh: no ARBOR_LIVE_ANTHROPIC_BASE_URL and no .env in the checkout" >&2; exit 2; }
  set -a; . "$env_file"; set +a
  : "${CLOUDFLARE_ACCOUNT_ID:?.env has no CLOUDFLARE_ACCOUNT_ID}" "${CLOUDFLARE_GW_ID:?.env has no CLOUDFLARE_GW_ID}" "${CLOUDFLARE_GW_API_TOKEN:?.env has no CLOUDFLARE_GW_API_TOKEN}"
  export ARBOR_LIVE_ANTHROPIC_BASE_URL="https://gateway.ai.cloudflare.com/v1/${CLOUDFLARE_ACCOUNT_ID}/${CLOUDFLARE_GW_ID}/anthropic"
  export ARBOR_LIVE_ANTHROPIC_HEADER="cf-aig-authorization=Bearer ${CLOUDFLARE_GW_API_TOKEN}"
  unset CLOUDFLARE_API_TOKEN CLOUDFLARE_GW_API_TOKEN CLOUDFLARE_ACCOUNT_ID CLOUDFLARE_GW_ID ARBOR_MODEL_API_KEY ANTHROPIC_API_KEY
fi
export ARBOR_LIVE_ANTHROPIC_MODEL="${ARBOR_LIVE_ANTHROPIC_MODEL:-claude-sonnet-5-5}"
export ARBOR_LIVE_ANTHROPIC_MODELS="${ARBOR_LIVE_ANTHROPIC_MODELS:-claude-sonnet-5-5,claude-haiku-5-5,claude-sonnet-5,claude-opus-5,claude-opus-5-5,claude-fable-5-1,claude-opus-4-8,claude-sonnet-4-6,claude-haiku-4-5}"

tests='^(TestLiveReasoningNoneIsAnsweredOnEveryModel|TestLiveALengthCutsReAskIsAnswered|TestLiveThePromptCacheIsWrittenThenRead)$'
cd "$root"
status=0
go test -tags live -run "$tests" -count=1 -v ./model/anthropic/ > "$out" 2>&1 || status=$?
grep -E '^--- (PASS|FAIL)' "$out" || true
awk '/^LIVE cost / && / micros$/ { s += $(NF-1) } END { printf "live: %d micros ($%.4f) by the price sheet\n", s, s/1e6 }' "$out"
echo "live: whole output in $out"
exit "$status"
