#!/usr/bin/env bash
# Whether a run of the mutation sweep goes on (docs/scheduled-work.md).
#
#   EVENT=<github.event_name> RUN_EVENT=<the ended Stress run's event> RUN_BRANCH=<its head branch>
#   RUN_CREATED=<its created_at> RUN_TITLE=<its display title> scripts/sweep-gate.sh <stress-runs.json>
#
# Prints one line, "go: <why>" or "stop: <why>", and exits 0 either way; any
# other failure (an unreadable list, an unknown event) exits non-zero, and the
# plan job fails by it.
#
# The sweep has no schedule of its own. A Sunday's nightly Stress run ending
# starts it (workflow_run, any conclusion), so it begins when the host's
# runners come free and ends hours before the next nightly; GitHub started the
# sweep's own Sunday cron on a Monday beside that day's nightly in three weeks
# of four (2026-11-16). So:
#   - by hand (workflow_dispatch) it goes on;
#   - after a Stress run it goes on only when that run was the night's, created
#     on a Sunday (UTC): the same day the nightly calls weekly. The night's run is
#     the 03:17 dispatch titled "Stress, the nightly", or a scheduled run, whenever
#     GitHub starts it.
#   - and only after main's night (conductor, 2026-12-15): main and the release
#     branch, store-fixes, each have a night, and both end on a Sunday. A run
#     that workflow_run starts runs the default branch's head, so the Sunday sweep
#     is main's; the release branch's sweep is the dispatch by hand at the end of
#     its count (--ref store-fixes).
# Since 2026-12-12 the sweep and the stress legs run on the AWS pool, each leg on
# its own instance, so a Stress run in progress (main's, or store-fixes') no longer
# stops it, and there is no 06:00 rule.
# <stress-runs.json> is the newest runs of stress.yml as the API lists them
# (GET /repos/{repo}/actions/workflows/stress.yml/runs).
set -euo pipefail
runs="${1:?usage: sweep-gate.sh <stress-runs.json>}"

case "${EVENT:-}" in
  workflow_dispatch) why="run by hand" ;;
  workflow_run)
    if [ "${RUN_EVENT:-}" = workflow_dispatch ] && [ "${RUN_TITLE:-}" = "Stress, the nightly" ]; then
      :
    elif [ "${RUN_EVENT:-}" != schedule ]; then
      echo "stop: the Stress run that ended was not the night's (${RUN_EVENT:-no event}, \"${RUN_TITLE:-}\")"
      exit 0
    fi
    if [ "${RUN_BRANCH:-}" != main ]; then
      echo "stop: the night that ended was ${RUN_BRANCH:-no branch}'s; the Sunday sweep follows main's night only"
      exit 0
    fi
    day="$(python3 -c 'import sys,datetime; print(datetime.datetime.strptime(sys.argv[1], "%Y-%m-%dT%H:%M:%SZ").isoweekday())' "${RUN_CREATED:?RUN_CREATED is not set}")"
    if [ "$day" != 7 ]; then
      echo "stop: the nightly that ended was created on ${RUN_CREATED}, not a Sunday (UTC)"
      exit 0
    fi
    why="Sunday's nightly (created ${RUN_CREATED}) has ended"
    ;;
  *) echo "sweep-gate: unknown event '${EVENT:-}'" >&2; exit 1 ;;
esac

echo "go: $why"
