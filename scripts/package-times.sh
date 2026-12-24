#!/usr/bin/env bash
# Fails a job whose test log shows a package near its timeout, so a package
# cannot creep toward the clock unseen (docs/ci-verdicts.md): store/postgres
# went from 428 s to 853-877 s of its 1,200 s and was killed on a slow runner
# (pull request 202). The integration job's `no package near its timeout` step
# runs it on the log of `go test`.
#
#   package-times.sh <log> <timeout seconds> [fail percent, default 90] [warn percent, default 70]
#
# Reads go's package lines, `ok  <tab><package><tab><seconds>s` and
# `FAIL<tab><package><tab><seconds>s`, anywhere after an optional prefix (the
# timestamp of a job log read back later). Lines with no time (cached, no test
# files) are ignored; a package seen twice is two rows. Seconds are rounded
# down for the comparison. Prints the ten slowest packages on every run,
# longest first, and appends the table to $GITHUB_STEP_SUMMARY when it is set.
# (An annotation's title holds no comma: GitHub ends it there.)
# A package at or past the warn percent is a ::warning, at or past the fail
# percent an ::error and the exit is 1. A log with no package time at all
# fails too: a guard that read nothing must not pass. The one exception is
# TEST_OUTCOME=failure (the step before failed, so the job is red already):
# then a log with no time, or none, is a notice and the exit is 0.
set -euo pipefail

if [ "$#" -lt 2 ] || [ "$#" -gt 4 ]; then
	echo "usage: package-times.sh <log> <timeout seconds> [fail percent] [warn percent]" >&2
	exit 2
fi
log="$1"
timeout_s="$2"
fail_pct="${3:-90}"
warn_pct="${4:-70}"
case "$timeout_s$fail_pct$warn_pct" in *[!0-9]* | "") echo "package-times: the timeout and the percents are whole numbers" >&2; exit 2 ;; esac
if [ "$timeout_s" -le 0 ]; then echo "package-times: the timeout must be above 0" >&2; exit 2; fi
red="${TEST_OUTCOME:-success}"

if [ ! -f "$log" ]; then
	if [ "$red" = failure ]; then
		echo "::notice::package-times: no log at $log; the test step failed first"
		exit 0
	fi
	echo "::error::package-times: no test log at $log, so no package time was read"
	exit 1
fi

summary="${GITHUB_STEP_SUMMARY:-}"
rc=0
awk -v T="$timeout_s" -v F="$fail_pct" -v W="$warn_pct" -v red="$red" -v summary="$summary" -v log_="$log" '
BEGIN { FS = "\t" }
{
	sub(/\r$/, "")
	if (NF < 3) next
	if ($1 !~ /(^|[ ])(ok|FAIL) *$/) next
	if ($3 !~ /^[0-9]+(\.[0-9]+)?s/) next
	secs = $3
	sub(/[.s].*/, "", secs)
	n++
	pkg[n] = $2
	sec[n] = secs + 0
	raw = $3
	sub(/s.*/, "", raw)
	rawt[n] = raw
}
END {
	if (n == 0) {
		if (red == "failure") {
			print "::notice::package-times: no package time was read from " log_ "; the test step failed first"
			exit 0
		}
		print "::error::package-times: no package time was read from " log_ " (a guard that read nothing must not pass)"
		exit 1
	}
	# insertion sort, longest first
	for (i = 1; i <= n; i++) idx[i] = i
	for (i = 2; i <= n; i++) {
		k = idx[i]
		for (j = i - 1; j >= 1 && sec[idx[j]] < sec[k]; j--) idx[j + 1] = idx[j]
		idx[j + 1] = k
	}
	rows = 0
	out = ""
	for (i = 1; i <= n; i++) {
		k = idx[i]
		if (rows == 10) break
		rows++
		out = out sprintf("%-60s %8s s %4d%%\n", pkg[k], rawt[k], int(sec[k] * 100 / T))
	}
	printf "package-times: the %d slowest of %d packages against their %d s timeout, longest first\n%s", rows, n, T, out
	if (summary != "") {
		print "### Package times\n\nThe " rows " slowest of " n " packages against their " T " s timeout, longest first.\n\n```\n" out "```" >> summary
	}
	bad = 0
	for (i = 1; i <= n; i++) {
		k = idx[i]
		p = int(sec[k] * 100 / T)
		if (sec[k] * 100 >= F * T) {
			printf "::error title=%s took %s s (%d%% of its %d s timeout)::The job fails at %d%% of the timeout. Make the package cheaper or split it; never raise the timeout.\n", pkg[k], rawt[k], p, T, F
			bad = 1
		} else if (sec[k] * 100 >= W * T) {
			printf "::warning title=%s took %s s (%d%% of its %d s timeout)::The job fails at %d%% of the timeout. Make the package cheaper or split it; never raise the timeout.\n", pkg[k], rawt[k], p, T, F
		}
	}
	exit bad
}' "$log" || rc=$?
exit "$rc"
