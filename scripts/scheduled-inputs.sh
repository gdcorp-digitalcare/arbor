#!/usr/bin/env bash
# What the scheduled workflows (stress.yml, mutation.yml) decide before they run, so it can be run
# and tested on a laptop: which legs run tonight, and whether a leg's inputs have changed since
# its last green run. docs/scheduled-work.md says why. Run from the repo root.
#
#   scheduled-inputs.sh [--rev REV] survey-id
#       16 hex digits naming the plan survey's inputs at REV (default HEAD): the git tree hashes of
#       store/postgres and store/plantest, the blob hashes of scripts/plan-survey.sh, go.mod and
#       go.sum (the Go and embedded-Postgres versions)
#   scheduled-inputs.sh [--rev REV] mutation-ids
#       one line per target of mutation/targets.tsv: target<TAB>identity, the identity naming the
#       file's blob, the tree of its package directory (its tests live there), the tree of
#       mutation/, go.sum's blob and the test command's text
#   scheduled-inputs.sh [--rev REV] mutation-select MARKER
#       the targets whose identity differs from the one MARKER (a mutation-ids file) records for
#       them, or that it lists not at all, one per line; every target when MARKER is absent or empty
#   scheduled-inputs.sh [--rev REV] mutation-merge PREV DIR SHARDS [FILE...]
#       the marker to save after a sweep: PREV's rows, kept for every target still in the list,
#       replaced by the current identity for each FILE (default: every target) that DIR shows swept
#       green. DIR holds the shards' done-*.tsv and results-*.jsonl, anywhere below it. A target
#       is swept green when each of the SHARDS shards' done file lists it as done (not
#       baseline_failed, not tool_broke) and the shards' results hold a record of it
#   scheduled-inputs.sh plan-stress OUTFILE
#       decides stress.yml's night and writes the workflow's outputs to OUTFILE (key=value lines:
#       weekly, stop, stores, matrix, survey); prints a line per leg to stdout. Reads the
#       environment: EVENT (github.event_name), WEEKLY (the dispatch input weekly), PLAN_ONLY
#       (the dispatch input plan_only), NIGHTLY (the dispatch input nightly: true plans a
#       dispatch as the schedule would, and never stops it for the hour), SURVEY_ID and SURVEY_HIT (the identity and whether the
#       cache holds its green marker: true or anything else), PLAN_DATE (a day, YYYY-MM-DD, for a
#       local run; default today, UTC), PLAN_HOUR (the UTC hour the run started, 00 to 23, for a
#       local run; default now)
#
# A scheduled run that starts at 06:00 UTC or later stops at the plan (conductor, 2026-11-29):
# GitHub starts the 03:17 cron hours late, into the working day, and a night's heavy legs then
# starve every runner on the hyperv VM (its light runner too). The night's run is dispatched at
# 03:17 instead (loa-backup-trigger, a Cloudflare Worker of loaapp/loa-edge-services, with
# nightly=true); a dispatch always runs.
#
# A week here is the scheduled run that starts on a Sunday in UTC (GitHub starts the nightly's
# schedule hours late, but on the same UTC day). No pipe reads less than it is given: a head or a
# grep -q at the end of a pipe would end it with SIGPIPE under pipefail.
set -euo pipefail

rev=HEAD
args=()
while [ $# -gt 0 ]; do
	case "$1" in
	--rev) rev="${2:?--rev needs a revision}"; shift 2 ;;
	*) args+=("$1"); shift ;;
	esac
done
set -- ${args[@]+"${args[@]}"}

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/.." && pwd)"
targets="$repo/mutation/targets.tsv"

# the hash of stdin, 16 hex digits
digest() {
	if command -v sha256sum > /dev/null 2>&1; then sha256sum; else shasum -a 256; fi | cut -c1-16
}

# the object hash of a path at the revision: a blob's or a tree's
obj() { git -C "$repo" rev-parse "$rev:$1"; }

survey_id() {
	local p
	for p in store/postgres store/plantest scripts/plan-survey.sh go.mod go.sum; do
		printf '%s %s\n' "$p" "$(obj "$p")"
	done | digest
}

# target<TAB>command rows of the list
each_target() {
	local file cmd
	while IFS=$'\t' read -r file cmd; do
		case "$file" in '' | '#'*) continue ;; esac
		printf '%s\t%s\n' "$file" "$cmd"
	done < "$targets"
}

mutation_id() { # file command
	local file="$1" cmd="$2"
	{
		printf 'file %s\n' "$(obj "$file")"
		printf 'package %s\n' "$(obj "$(dirname "$file")")"
		printf 'mutation %s\n' "$(obj mutation)"
		printf 'go.sum %s\n' "$(obj go.sum)"
		printf 'command %s\n' "$cmd"
	} | digest
}

mutation_ids() {
	local file cmd
	each_target | while IFS=$'\t' read -r file cmd; do
		printf '%s\t%s\n' "$file" "$(mutation_id "$file" "$cmd")"
	done
}

# the recorded identity of a target in a marker, empty when it has none
recorded() { # marker file
	[ -s "$1" ] || return 0
	awk -F'\t' -v f="$2" '$1 == f { print $2; exit }' "$1"
}

mutation_select() {
	local marker="${1:-}" file id
	mutation_ids | while IFS=$'\t' read -r file id; do
		if [ "$(recorded "$marker" "$file")" != "$id" ]; then printf '%s\n' "$file"; fi
	done
}

# is the target swept green in DIR by SHARDS shards
swept_green() { # dir shards file
	local dir="$1" shards="$2" file="$3" n=0 f
	while IFS= read -r f; do
		n=$((n + 1))
		if ! awk -F'\t' -v t="$file" '$1 == t && $2 == "done" { ok = 1 } END { exit !ok }' "$f"; then return 1; fi
	done < <(find "$dir" -name 'done-*.tsv' | sort)
	[ "$n" -eq "$shards" ] || return 1
	# a record of the file in the results: a sweep that ran no mutant of it proves nothing
	local r
	while IFS= read -r r; do
		if grep -F "\"file\": \"$file\"" "$r" > /dev/null || grep -F "\"file\":\"$file\"" "$r" > /dev/null; then return 0; fi
	done < <(find "$dir" -name 'results-*.jsonl' | sort)
	return 1
}

mutation_merge() {
	local prev="$1" dir="$2" shards="$3"
	shift 3
	local want=("$@") file id f swept
	if [ "${#want[@]}" -eq 0 ]; then
		while IFS=$'\t' read -r file _; do want+=("$file"); done < <(each_target)
	fi
	mutation_ids | while IFS=$'\t' read -r file id; do
		swept=0
		for f in "${want[@]}"; do
			if [ "$f" = "$file" ] && swept_green "$dir" "$shards" "$file"; then swept=1; fi
		done
		if [ "$swept" = 1 ]; then
			printf '%s\t%s\n' "$file" "$id"
		else
			f="$(recorded "$prev" "$file")"
			if [ -n "$f" ]; then printf '%s\t%s\n' "$file" "$f"; fi
		fi
	done
}

# the weekday of a day, 1 (Monday) to 7 (Sunday), in UTC
weekday() {
	if [ -z "${PLAN_DATE:-}" ]; then date -u +%u
	elif date -u -d "$PLAN_DATE" +%u 2> /dev/null; then :
	else date -u -j -f %Y-%m-%d "$PLAN_DATE" +%u
	fi
}

# The stress legs of one night, one JSON object each: leg (the job's name and its files' names),
# store, tags, packages, run, ops, seeds and first (the leg's seeds: seeds of them from first,
# ARBOR_STRESS_SEEDS and ARBOR_STRESS_FIRST in the job), timeout (the job's minutes) and gotimeout
# (go test's, a few minutes under the job's so the timeout's goroutine dump prints before the job is
# killed).
#
# A store's seed count is the night's budget (ARBOR_STRESS_SEEDS, 2,000 by default) divided by its
# scale: memory 500 (4), sqlite 200 (10), postgres 500 (4), runtime 100 (20). The night's first seed
# is the plan's UTC day × 100,000, decided here once, so every leg of a run starts from the same seed
# and the nights together cover new ground.
#
# sqlite runs in two halves on two instances (devops, 2026-12-13): the store's seeds split at the
# middle, the first half from first, the second from first + half, so the two ranges together are
# exactly the seeds the one leg ran, none twice. As one leg it outgrew every limit on the pool: 248
# minutes on a c8g and past go test's 280 on a c7g (run 49129618351, docs/flakes.md), against the
# job's 300 and the instance's 330-minute life. Each half runs every TestStress test over its seeds;
# a red names its half's range (the plan's lines, the job's name and the leg's log).
#
# Timeouts (conductor, 2026-12-13): at least twice the slowest time seen for the leg, rounded up, and
# never under what a c7g would need (c7g ran sqlite about 1.15 to 1.2 times a c8g's time). Seen on the
# pool (2026-12-13): runtime 5, memory 83, postgres 112, sqlite 248 to past 281 minutes as one leg.
# Revisit from two weeks of per-leg times; tighten only from data.
#
# ops is ARBOR_STRESS_OPS, the operations per seed of the sequential mode (and the calls per worker
# of the concurrent one); empty keeps each package's own default. What the stores ran with before
# sqlite's was set (store/<store>/stress_test.go, sequential / concurrent): memory 250 / 150,
# postgres 150 / 120, sqlite 80 / 100. SQLite's 80 never reached a defect that needs about 104
# operations; 150 reproduced it. Not set for runtime: ARBOR_STRESS_OPS is also the wake-path walk's
# depth there (default 6), so any value would change that test.
# postgres's leg is one go test over two packages: the TestStress tests in store/postgres/races
# and the TestBlobStress tests in store/postgres (the K-88 lock order's stress: commits, archives
# and renewals naming the same bodies; ARBOR_BLOB_STRESS_ROUNDS, 5 by default, not the seeds). The
# -run pattern selects nothing else in either package: store/postgres has no TestStress test since
# the split (PR 862) and races has no TestBlobStress. Each package prints its own ok line and time.
STRESS_SEEDS_DEFAULT=2000

# the night's first seed: the plan's UTC day (PLAN_DATE or today) × 100,000
stress_first() {
	local day
	if [ -z "${PLAN_DATE:-}" ]; then day=$(( $(date -u +%s) / 86400 ))
	elif day=$(date -u -d "$PLAN_DATE" +%s 2> /dev/null); then day=$(( day / 86400 ))
	else day=$(( $(date -u -j -f %Y-%m-%d "$PLAN_DATE" +%s) / 86400 ))
	fi
	echo $(( day * 100000 ))
}

# stress_legs STORE FIRST: the store's legs as JSON objects, comma-separated
stress_legs() {
	local store="$1" first="$2" budget="${ARBOR_STRESS_SEEDS:-$STRESS_SEEDS_DEFAULT}" scale tags pkgs run ops parts timeout gotimeout
	case "$store" in
	memory) scale=4 tags="" pkgs=./store/memory/ run=TestStress ops="" parts=1 timeout=180 gotimeout=170 ;;
	sqlite) scale=10 tags=integration pkgs=./store/sqlite/ run=TestStress ops=150 parts=2 timeout=300 gotimeout=285 ;;
	postgres) scale=4 tags=integration pkgs="./store/postgres/races/ ./store/postgres/" run='TestStress|TestBlobStress' ops="" parts=1 timeout=240 gotimeout=228 ;;
	runtime) scale=20 tags=integration pkgs=./runtime/ run=TestStressTwoNodes ops="" parts=1 timeout=20 gotimeout=14 ;;
	*) echo "no such store: $store" >&2; return 1 ;;
	esac
	case "$budget" in '' | *[!0-9]*) echo "ARBOR_STRESS_SEEDS must be a number: $budget" >&2; return 1 ;; esac
	local total=$(( budget / scale )) part from to leg out=""
	if [ "$total" -lt "$parts" ]; then parts=1; fi
	for (( part = 1; part <= parts; part++ )); do
		from=$(( total * (part - 1) / parts )); to=$(( total * part / parts ))
		leg="$store"; if [ "$parts" -gt 1 ]; then leg="$store-$part-of-$parts"; fi
		out="$out${out:+,}$(printf '{"leg":"%s","store":"%s","tags":"%s","packages":"%s","run":"%s","ops":"%s","seeds":%d,"first":%d,"timeout":%d,"gotimeout":%d}' \
			"$leg" "$store" "$tags" "$pkgs" "$run" "$ops" $(( to - from )) $(( first + from )) "$timeout" "$gotimeout")"
	done
	printf '%s' "$out"
}

plan_stress() {
	local out="${1:?outfile}" event="${EVENT:-schedule}" weekly=false stop=false survey=false why dow plan_as
	dow="$(weekday)"
	plan_as="$event"
	if [ "$event" = workflow_dispatch ] && [ "${NIGHTLY:-false}" = true ]; then plan_as=nightly; fi
	case "$plan_as" in
	schedule | nightly)
		local what="a scheduled run"
		if [ "$plan_as" = nightly ]; then what="the night's dispatch (nightly)"; fi
		if [ "$dow" = 7 ]; then weekly=true; why="$what starting on a Sunday (UTC)"; else why="$what on a day that is not a Sunday (UTC)"; fi ;;
	workflow_dispatch)
		if [ "${WEEKLY:-true}" = false ]; then why="started by hand with weekly off"; else weekly=true; why="started by hand (weekly on, the default)"; fi ;;
	*) why="event $event" ;;
	esac
	if [ "${PLAN_ONLY:-false}" = true ]; then stop=true; fi
	# No hour rule since 2026-12-12: the legs run on the AWS pool, not beside the working day's
	# jobs on the retired hyperv host, so a schedule GitHub starts late still runs.
	local late=""

	local stores=(memory postgres runtime) matrix="" s first legs
	if [ "$weekly" = true ]; then stores=(memory sqlite postgres runtime); fi
	first="$(stress_first)"
	for s in "${stores[@]}"; do
		legs="$(stress_legs "$s" "$first")" || return 1
		matrix="$matrix${matrix:+,}$legs"
	done
	local list=""
	for s in "${stores[@]}"; do list="$list${list:+,}\"$s\""; done

	# the survey: by hand always; on the schedule only when its inputs have no green marker
	local sid="${SURVEY_ID:-unknown}" survey_line
	if [ "$plan_as" = workflow_dispatch ]; then
		survey=true
		survey_line="plan survey: runs (started by hand, which runs it whatever its inputs)"
	elif [ "${SURVEY_HIT:-}" = true ]; then
		survey_line="plan survey: its inputs are unchanged since its last green run ($sid): not run"
	else
		survey=true
		survey_line="plan survey: runs (its inputs, $sid, have no green run recorded)"
	fi

	{
		echo "weekly=$weekly"
		echo "stop=$stop"
		echo "stores=[$list]"
		echo "matrix=[$matrix]"
		echo "survey=$survey"
	} >> "$out"

	local w="not run tonight"
	if [ "$weekly" = true ]; then w="runs tonight"; fi
	echo "Tonight ($event, UTC weekday $dow): $why."
	if [ -n "$late" ]; then echo "- stopped: $late"; fi
	echo "- shuffled (integration), shuffled (unit): $w (weekly, once through)"
	for s in memory sqlite postgres runtime; do
		case " ${stores[*]} " in
		*" $s "*)
			stress_legs "$s" "$first" | tr '}' '\n' | sed -n 's/.*"leg":"\([^"]*\)".*"seeds":\([0-9]*\),"first":\([0-9]*\),"timeout":\([0-9]*\).*/\1 \2 \3 \4/p' |
				while read -r leg n from minutes; do
					echo "- stress ($leg): runs tonight, $n seeds, $from to $(( from + n - 1 )), within $minutes minutes"
				done ;;
		*) echo "- stress ($s): not run tonight (weekly)" ;;
		esac
	done
	echo "- $survey_line"
	if [ "$stop" = true ]; then echo "plan_only: the run stops after this job."; fi
}

cmd="${1:-}"
[ $# -gt 0 ] && shift
case "$cmd" in
survey-id) survey_id ;;
mutation-ids) mutation_ids ;;
mutation-select) mutation_select "${1:-}" ;;
mutation-merge) mutation_merge "${1:?prev marker}" "${2:?dir}" "${3:?shards}" "${@:4}" ;;
plan-stress) plan_stress "${1:?output file}" ;;
*)
	echo "usage: scheduled-inputs.sh [--rev REV] survey-id|mutation-ids|mutation-select MARKER|mutation-merge PREV DIR SHARDS [FILE...]|plan-stress OUTFILE" >&2
	exit 2
	;;
esac
