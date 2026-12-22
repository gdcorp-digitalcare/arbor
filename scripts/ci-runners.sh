#!/bin/bash
# Where CI's jobs run: the switch.
#
#   scripts/ci-runners.sh status            what the variables say, and what is waiting
#   scripts/ci-runners.sh any               the go shards run on either pool, the hyperv host first
#   scripts/ci-runners.sh aws               the heavy jobs (go, integration) use the Loa CI runners on AWS
#   scripts/ci-runners.sh hyperv            the heavy jobs use the hyperv runners (the kill switch for AWS)
#   scripts/ci-runners.sh light any         the light jobs (sdk, client, web, build, documents) on either pool
#   scripts/ci-runners.sh light aws         the light jobs use AWS only
#   scripts/ci-runners.sh light hyperv      the light jobs use hyperv only
#   scripts/ci-runners.sh hyperv --requeue  and move the runs still waiting for a runner
#
# The switches are the repository variables CI_HEAVY_RUNNERS and
# CI_LIGHT_RUNNERS, read by ci.yml when a run starts: "any" is either pool
# (the job asks for the label both carry, loa-any; integration still asks for
# AWS by name), "aws" is AWS only, anything else or unset is hyperv only.
# Setting one takes admin rights on the repository. Two more ways back from
# "any", neither needing this script: take the label loa-any off the host's
# runners (every job then goes to AWS), or set either variable to "aws".
# A run already queued keeps the runners it asked for; --requeue cancels and
# reruns every CI run whose go or integration job has not started, so it asks
# again. A job already running is left alone.
set -euo pipefail

repo="${CI_RUNNERS_REPO:-loaapp/arbor}"
var=CI_HEAVY_RUNNERS

current() {
  gh variable get "$var" --repo "$repo" 2>/dev/null || echo "(unset: hyperv)"
}

# the CI runs that are not finished and whose go or integration job is still queued
waiting() {
  gh run list --repo "$repo" --workflow ci.yml --limit 100 \
    --json databaseId,status --jq '.[] | select(.status != "completed") | .databaseId' |
    while read -r run; do
      if gh api "repos/$repo/actions/runs/$run/jobs" \
        --jq '[.jobs[] | select((.name == "go" or .name == "integration") and .status == "queued")] | length' |
        grep -qv '^0$'; then
        echo "$run"
      fi
    done
}

case "${1:-status}" in
status)
  echo "$var = $(current)"
  echo "CI_LIGHT_RUNNERS = $(gh variable get CI_LIGHT_RUNNERS --repo "$repo" 2>/dev/null || echo "(unset: hyperv)")"
  runs="$(waiting)"
  echo "runs with a heavy job still waiting for a runner: $(echo "$runs" | grep -c . || true)"
  ;;
any | aws | hyperv)
  gh variable set "$var" --repo "$repo" --body "$1"
  case "$1" in
  any) echo "$var = any: new runs send the go shards to either pool (the host first) and integration to aws" ;;
  *) echo "$var = $1: new runs send go and integration to $1" ;;
  esac
  if [ "${2:-}" = "--requeue" ]; then
    for run in $(waiting); do
      echo "requeue $run"
      gh run cancel "$run" --repo "$repo" >/dev/null || true
      gh run watch "$run" --repo "$repo" >/dev/null 2>&1 || true
      gh run rerun "$run" --repo "$repo"
    done
  fi
  ;;
light)
  case "${2:-}" in
  any | aws | hyperv)
    gh variable set CI_LIGHT_RUNNERS --repo "$repo" --body "$2"
    echo "CI_LIGHT_RUNNERS = $2: new runs send sdk, client, web, build and documents to $2"
    ;;
  *)
    echo "usage: $0 light any|aws|hyperv" >&2
    exit 2
    ;;
  esac
  ;;
*)
  sed -n '2,23p' "$0" | sed 's/^# \{0,1\}//'
  exit 2
  ;;
esac
