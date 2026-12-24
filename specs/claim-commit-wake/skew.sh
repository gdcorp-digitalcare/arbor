#!/bin/sh
# Runs MC_skew.cfg once per pair of clock offsets (in ticks of T/24 against the
# store's clock), e.g.  ./skew.sh 0,2 -3,0
# Same environment as run.sh. Each run's TLC output goes to
# $OUT/skew_<first>_<second>.txt (OUT defaults to $TMPDIR or /tmp).
set -eu
here=$(cd "$(dirname "$0")" && pwd)
out=${OUT:-${TMPDIR:-/tmp}}
tag=${TAG:-}
for pair in "$@"; do
  a=${pair%,*}; b=${pair#*,}
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/skew.XXXXXX"); cfg=$tmp/MC_skew.cfg
  # a .cfg takes no negative number: both are given past a bias of 100
  sed "s/OffFirst = 0/OffFirst = $((a + 100))/; s/OffSecond = 0/OffSecond = $((b + 100))/; s/OffBias = 0/OffBias = 100/" \
    "$here/MC_skew.cfg" > "$cfg"
  # TTL, MAXTIME and CAPDIV (skewCap = TTL / CAPDIV) override the config's when set
  [ -n "${TTL:-}" ] && sed -i.bak "s/TTL = [0-9]*/TTL = $TTL/" "$cfg"
  [ -n "${MAXTIME:-}" ] && sed -i.bak "s/MaxTime = [0-9]*/MaxTime = $MAXTIME/" "$cfg"
  [ -n "${CAPDIV:-}" ] && sed -i.bak "s/SkewCapDiv = [0-9]*/SkewCapDiv = $CAPDIV/" "$cfg"
  # guesses 1 to 3: MEASURE (E), STEP (J), LATETICK and LATECANCEL (L), in ticks
  [ -n "${MEASURE:-}" ] && sed -i.bak "s/MeasureErr = [0-9]*/MeasureErr = $MEASURE/" "$cfg"
  [ -n "${WORST:-}" ] && sed -i.bak "s/MeasureWorst = [A-Z]*/MeasureWorst = $WORST/" "$cfg"
  [ -n "${STEP:-}" ] && sed -i.bak "s/StepMax = [0-9]*/StepMax = $STEP/" "$cfg"
  [ -n "${LATETICK:-}" ] && sed -i.bak "s/LateMax = [0-9]*/LateMax = $LATETICK/" "$cfg"
  [ -n "${LATECANCEL:-}" ] && sed -i.bak "s/CancelLate = [0-9]*/CancelLate = $LATECANCEL/" "$cfg"
  status=0
  "$here/run.sh" "$cfg" > "$out/skew${tag}_${a}_${b}.txt" 2>&1 || status=$?
  rm -rf "$tmp"
  printf '%s,%s exit %s: %s\n' "$a" "$b" "$status" \
    "$(grep -E 'is violated|No error has been found|distinct states found' "$out/skew${tag}_${a}_${b}.txt" | tr '\n' ' ')"
done
