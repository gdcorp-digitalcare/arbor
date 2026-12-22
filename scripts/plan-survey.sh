#!/usr/bin/env bash
# The Postgres plan tests' full mode (docs/ci-verdicts.md): the young-plan
# survey's whole grid, the probe of a commit's reads of the messages it
# names at every size, 100,000 rows of message included, the tests of
# the pump's page that run only in full mode (the prev read off the row at
# 12,000 delivered rows, the page after an outage as recorded), and SQLite's
# six generated seeds of a stream's prev with the whole matrix of reads. ci.yml runs it in
# main's full run and a dispatch (never on a pull request): the grid in job integration when
# the stores changed, the ledger part in job plan-ledger; stress.yml runs all every night.
#
#   scripts/plan-survey.sh [go test's timeout, default 25m: the tests take about 9 minutes on a
#   developer's machine; on a runner the step took 1,305 s (an m8g.2xlarge) before the pump's
#   page's tests and SQLite's were added, and is not measured since] [part]
#
# part is none or grid (the default: the tests above, as they were), ledger
# (TestAnActorLedgerPageIsReadFirstOnEveryStatisticsState alone: the actor
# ledger's page on every state of the statistics at 1,000, 10,000 and 30,000
# rows, K-76; give it a timeout of 60m) or all (both).
#
# Its verdict is the tests': it exits with go test's code, then fails when a
# test's own PASS line is absent (`go test -run` of a name that matches
# nothing, or of a test that skips itself, exits 0, so a renamed test would
# leave this green over nothing), and when no 100,000-row subtest of the
# probe passed (the full size skipped, or the full mode not reached).
set -euo pipefail

survey=TestTheYoungPlansOfEveryProcedureUsedGrown
probe=TestACommitReadsTheMessagesItNamesAndNoMore
# the pump's page (store/postgres/plans/streams): each skips itself without full
# mode. The backlog table's candidate (measured, not built) has full-mode
# tests too; they are run by hand (docs/read-write.md §4.6), not here
pump=(
  TestThePrevOfAnUntypedStreamIsReadOffTheRowNotSearchedFor
  TestThePumpsPageAfterAnOutageReadsAsRecorded
)
# SQLite's generated prev case, every seed and read (store/sqlite)
sqliteprev=TestAStreamsPrevIsTheDefinitionsOnEverySeedWholeMatrix
# the actor ledger's page (store/postgres/plans/ledger)
ledgerpage=TestAnActorLedgerPageIsReadFirstOnEveryStatisticsState
part="${2:-grid}"
case "$part" in
  none|grid) part=grid ;;
  ledger|all) ;;
  *) echo "plan-survey.sh: part is none, grid, ledger or all, not ${part}" >&2; exit 2 ;;
esac
grid=(); ledger=()
pkgs=()
if [ "$part" != ledger ]; then
  grid=("$survey" "$probe" "$sqliteprev" "${pump[@]}")
  pkgs+=(./store/postgres/ ./store/postgres/plans/streams/ ./store/sqlite/)
fi
if [ "$part" = ledger ] || [ "$part" = all ]; then
  ledger=("$ledgerpage")
  pkgs+=(./store/postgres/plans/ledger/)
fi
names=""
for n in ${grid[@]+"${grid[@]}"} ${ledger[@]+"${ledger[@]}"}; do names="${names:+${names}|}${n}"; done
log="${RUNNER_TEMP:-${TMPDIR:-/tmp}}/plan-survey.log"

code=0
ARBOR_PLAN_SURVEY=full go test -p 1 -tags integration -run "^(${names})\$" -count=1 -v \
  -timeout "${1:-25m}" "${pkgs[@]}" > "$log" 2>&1 || code=$?
cat "$log"
if [ "$code" -ne 0 ]; then
  exit "$code"
fi
for name in ${grid[@]+"${grid[@]}"} ${ledger[@]+"${ledger[@]}"}; do
  if ! grep -E "^--- PASS: ${name} " "$log" >/dev/null; then
    echo "::error::${name} did not run (renamed, or skipped): no survey was made"
    exit 1
  fi
done
if [ "$part" = ledger ]; then
  exit 0
fi
# a subtest's PASS line, as go test -v prints it: indented, the name's spaces
# made underscores, a "#01" suffix on a repeated name
if ! grep -E "^ +--- PASS: ${probe}/[^ /]+/100000_messages(#[0-9]+)? \(" "$log" >/dev/null; then
  echo "::error::${probe}/*/100000_messages did not run: the probe's full size was not read"
  exit 1
fi
