#!/bin/bash
# Rerun a CI run's failed jobs, once, when every one of them lost its runner or
# its turn on the hyperv host's heavy lane, so that none of them ran a test.
#
#   scripts/rerun-lost-runner.sh <run id> [attempt]      decide and rerun
#   DRY_RUN=1 scripts/rerun-lost-runner.sh <run id> 1    decide and say, rerun nothing
#   CLASSIFY=1 scripts/rerun-lost-runner.sh <run id> <attempt>
#                                                         say what each failed job is and end with
#                                                         "classified: lost=N lane=N other=N"; any
#                                                         attempt, rerun nothing (ci.yml's verdict)
#
# The Loa CI runners on AWS are spot instances, and AWS takes some back with a
# job on them (about 2% on a bad night, docs/flakes.md). Such a job fails with
# no step failed and no log: it is not a test result, and until this script it
# cost a rerun by hand. .github/workflows/rerun-lost-runner.yml calls it when a
# CI run completes.
#
# A job lost its runner when all three hold:
#   - it ran on a runner of ours: a Loa CI instance on AWS (loa-ci-…) or the
#     hyperv host (hyperv-…), which loses a job when it sleeps, restarts or
#     crashes; the rerun goes to whichever runner is free;
#   - none of its steps failed (a test, a build, vet or gofmt that fails is a
#     failed step, so a real failure never passes this);
#   - GitHub annotated it "The self-hosted runner lost communication with the
#     server".
# A job had no turn on the heavy lane (.github/actions/heavy-lane: one heavy
# suite at a time on the hyperv host, a job waits its wait-minutes and then
# fails with nothing of its suite run) when all four hold:
#   - it ran on the hyperv host (hyperv-…);
#   - its one failed step is its first heavy-lane step (the lane's start);
#   - every step after it up to the lane's end was skipped: no test ran;
#   - that step's failure annotation is titled "heavy lane: no turn in …".
# The step's place is GitHub's record and not the job's output, so a test that
# prints the lane's line (or a job that fails in any step but the lane's start)
# is a failure of its own: the annotation alone never counts.
# The run is rerun only on its first attempt, only when every failed job lost
# its runner or its turn, and only its failed jobs. A summarising check (here
# `go`) fails whenever a job it needs did; it is not counted, and the rerun
# covers it.
# SUMMARY_JOBS names such jobs, one name a line, for a repository whose
# summarising job is called something else (the script is used as it is by
# other loaapp repositories; this copy in loaapp/arbor is the source). One failed
# job that is anything else, and nothing is rerun: a failure is never rerun
# into green. A job that kills its own runner (out of memory) has the same
# three marks as a lost runner; it fails again on the second attempt, which is
# never rerun. A lane timeout on the second attempt is not rerun either: ci.yml's
# verdict then opens its issue naming the lane, not the merges.
# A run on a branch other than the default one is not rerun when a newer run
# of its workflow, event and branch exists: a pull request's runs share one
# concurrency group that cancels in progress, so the old run's rerun would
# cancel the new one (pull request 525's run 44879494117, 2026-11-21), and the
# new run tests the newer head anyway. A run on the default branch is grouped
# by its commit and always rerun: it is the backstop.
set -euo pipefail

repo="${GITHUB_REPOSITORY:-loaapp/arbor}"
run="${1:?usage: $0 <run id> [attempt]}"
attempt="${2:-$(gh api "repos/$repo/actions/runs/$run" --jq .run_attempt)}"

if [ -z "${CLASSIFY:-}" ] && [ "$attempt" != 1 ]; then
  echo "run $run is on attempt $attempt: never rerun twice"
  exit 0
fi

lane_step="Run ./.github/actions/heavy-lane"
# lane_timeout reads a job's steps (number, name, conclusion; tab-separated, in
# order) and succeeds when the one failed step is the lane's start and every
# step from there to the lane's end was skipped
lane_timeout() {
  awk -F'\t' -v lane="$lane_step" '
    BEGIN { state = 0; ok = 1; failed = 0 }
    $3 == "failure" { failed++ }
    state == 0 && $2 == lane { if ($3 == "failure") state = 1; else { ok = 0; state = 3 }; next }
    state == 1 && $2 == lane { state = 2; next }
    state == 1 && $3 != "skipped" { ok = 0 }
    END { exit !(ok && state == 2 && failed == 1) }'
}

summary_jobs="${SUMMARY_JOBS:-go}"
lost=0
lane=0
other=0
while IFS=$'\t' read -r id name runner failed_steps; do
  [ -n "$id" ] || continue
  # A summary job is not counted. arbor's `go` also checks something of its
  # own (goshard verify: the root package's shards ran its list exactly), so
  # a verify that failed in the same run as a lost runner is rerun once with
  # it; the shards' own check (planned against ran) catches the same thing
  # first, and attempt 1 stays on the run.
  if printf '%s\n' "$summary_jobs" | grep -qxF -- "$name"; then
    continue # a summary of other jobs: red because one of them is
  fi
  why=""
  case "$runner" in
  loa-ci-* | loa-light-* | hyperv-*) ;;
  *) why="ran on ${runner:-no runner}" ;;
  esac
  kind=lost
  if [ -z "$why" ] && [ "$failed_steps" != 0 ]; then
    case "$runner" in
    hyperv-*)
      if gh api "repos/$repo/actions/jobs/$id" --jq '.steps[]? | [.number, .name, .conclusion] | @tsv' | lane_timeout; then
        kind=lane
      else
        why="$failed_steps failed step(s)"
      fi
      ;;
    *) why="$failed_steps failed step(s)" ;;
    esac
  fi
  if [ -z "$why" ] && [ "$kind" = lost ] && ! gh api "repos/$repo/check-runs/$id/annotations" --jq '.[].message' |
    grep -q 'The self-hosted runner lost communication with the server'; then
    why="no lost-communication annotation"
  fi
  if [ -z "$why" ] && [ "$kind" = lane ] && ! gh api "repos/$repo/check-runs/$id/annotations" \
    --jq '.[] | select(.annotation_level == "failure") | .title' | grep '^heavy lane: no turn in ' > /dev/null; then
    why="its lane step failed without the lane's no-turn annotation"
  fi
  if [ -z "$why" ] && [ "$kind" = lane ]; then
    lane=$((lane + 1))
    echo "no turn on the heavy lane: $name ($runner)"
  elif [ -z "$why" ]; then
    lost=$((lost + 1))
    echo "lost its runner: $name ($runner)"
  else
    other=$((other + 1))
    echo "a failure of its own: $name ($why)"
  fi
done < <(gh api "repos/$repo/actions/runs/$run/attempts/$attempt/jobs" --paginate \
  --jq '.jobs[] | select(.conclusion == "failure") | [.id, .name, (.runner_name // ""), ([.steps[]? | select(.conclusion == "failure")] | length)] | @tsv')

if [ -n "${CLASSIFY:-}" ]; then
  echo "classified: lost=$lost lane=$lane other=$other"
  exit 0
fi
none="$lost job(s) lost a runner, $lane had no turn on the heavy lane"
if [ $((lost + lane)) = 0 ] || [ "$other" != 0 ]; then
  echo "run $run: $none, $other failed otherwise: not rerun"
  exit 0
fi
read -r wf branch event created < <(gh api "repos/$repo/actions/runs/$run" \
  --jq '[.workflow_id, .head_branch, .event, .created_at] | @tsv')
default="$(gh api "repos/$repo" --jq .default_branch)"
if [ "$branch" != "$default" ]; then
  newer="$(gh api "repos/$repo/actions/workflows/$wf/runs?branch=$branch&event=$event&per_page=20" \
    --jq "[.workflow_runs[] | select(.created_at > \"$created\")] | first | .id // empty")"
  if [ -n "$newer" ]; then
    echo "run $run: $none, but run $newer is newer on $branch: not rerun (its rerun would cancel that run)"
    exit 0
  fi
fi
if [ -n "${DRY_RUN:-}" ]; then
  echo "run $run: $none and nothing else failed: would rerun the failed jobs"
  exit 0
fi
echo "run $run: $none and nothing else failed: rerunning the failed jobs"
gh run rerun "$run" --repo "$repo" --failed
