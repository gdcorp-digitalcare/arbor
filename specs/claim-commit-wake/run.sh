#!/bin/sh
# Runs TLC on one configuration of the claim, commit and wake spec.
#
#   TLA2TOOLS=/path/to/tla2tools.jar JAVA=/path/to/java ./run.sh [MC.cfg] [extra TLC flags...]
#
# Downloads nothing. JAVA defaults to `java` on the PATH. WORKERS defaults to 4,
# LIMIT (seconds of wall clock before TLC is killed) to 1800. The states directory
# goes under $TMPDIR. Exit status is TLC's (12: an invariant failed; 13: a
# property failed; 142: killed by the wall-clock guard).
set -eu
here=$(cd "$(dirname "$0")" && pwd)
: "${TLA2TOOLS:?set TLA2TOOLS to the path of tla2tools.jar}"
JAVA=${JAVA:-java}
WORKERS=${WORKERS:-4}
LIMIT=${LIMIT:-1800}
cfg=${1:-MC.cfg}
[ $# -gt 0 ] && shift
meta=$(mktemp -d "${TMPDIR:-/tmp}/ccw-states.XXXXXX")
cd "$here"
"$JAVA" -cp "$TLA2TOOLS" tla2sany.SANY MC.tla >/dev/null
# perl's alarm is the wall-clock guard (macOS has no timeout(1))
status=0
perl -e 'alarm shift; exec @ARGV' "$LIMIT" \
  "$JAVA" -XX:+UseParallelGC -cp "$TLA2TOOLS" tlc2.TLC \
  -workers "$WORKERS" -metadir "$meta" -noGenerateSpecTE -config "$cfg" "$@" MC.tla || status=$?
rm -rf "$meta"
exit "$status"
