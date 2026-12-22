#!/usr/bin/env bash
# One shard of the sweep: every target (or the named ones) with the mutants whose
# hash falls in this shard. Run from the repo root.
#
#   mutation/run.sh OUTDIR SHARD SHARDS [FILE...]
#
# Needs go-mutesting on PATH (built from mutation/mutesting, the version in mutation/TOOL) and python3. Writes
# OUTDIR/results-SHARD.jsonl (one line per mutant run, appended as each finishes),
# OUTDIR/baseline.tsv (file, command, seconds of the unmutated run) and
# OUTDIR/done-SHARD.tsv (a header with the shard count and the files, then one line per
# file this shard finished: mutation/report.py names what a dead shard left unfinished).
# Exits non-zero only when the setup breaks: a baseline that fails, or a file the tool
# produced no mutants for.
#
# Each mutant's tests run under a memory bound (mutation/exec.py says how), the first of
# these this machine proves it has: a kernel cgroup limit in a scope of the user's own
# systemd manager (ucgroup: no root; needs lingering, the user bus and the memory
# controller delegated), a kernel cgroup limit in a root scope through passwordless sudo
# (cgroup), else a polling watchdog (watch). MUT_BOUND set in the environment wins and is
# not probed. MUT_REQUIRE_BOUND (a space-separated list, e.g. "ucgroup cgroup") makes any
# other bound a failure before the first mutant runs. MUT_MEM_MB (default 4096) and
# MUT_CPUS (default 2) set the limits.
set -uo pipefail

out=${1:?outdir}; shard=${2:?shard}; shards=${3:?shards}; shift 3
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$out"
out=$(cd "$out" && pwd)
results="$out/results-$shard.jsonl"
done_file="$out/done-$shard.tsv"
: > "$results"
broken=0

# every named file must be a target: a name the list does not hold would be skipped, and
# a sweep that mutated nothing would pass
unknown=""
for f in "$@"; do
  /usr/bin/awk -F'\t' -v f="$f" '$1 == f { found = 1 } END { exit !found }' "$here/targets.tsv" || unknown="$unknown $f"
done
if [ -n "$unknown" ]; then
  echo "not in mutation/targets.tsv:$unknown; no mutant run" >&2
  exit 2
fi

export MUT_MEM_MB=${MUT_MEM_MB:-4096} MUT_CPUS=${MUT_CPUS:-2}
export GOMAXPROCS=${GOMAXPROCS:-$MUT_CPUS}
case "${GOFLAGS:-}" in *-p=*) ;; *) export GOFLAGS="${GOFLAGS:+$GOFLAGS }-p=$MUT_CPUS" ;; esac

# the user's systemd manager, when it runs without a login session (lingering): a runner's
# service usually has neither variable, so point them at the user's runtime directory when
# they are unset and it exists. Set for every bound, so a mutant's environment does not
# depend on which bound this machine got.
uid=$(id -u)
if [ "$(uname -s)" = Linux ]; then
  if [ -z "${XDG_RUNTIME_DIR:-}" ] && [ -d "/run/user/$uid" ]; then export XDG_RUNTIME_DIR="/run/user/$uid"; fi
  if [ -z "${DBUS_SESSION_BUS_ADDRESS:-}" ] && [ -S "${XDG_RUNTIME_DIR:-/run/user/$uid}/bus" ]; then
    export DBUS_SESSION_BUS_ADDRESS="unix:path=${XDG_RUNTIME_DIR:-/run/user/$uid}/bus"
  fi
fi

# the bound, each proved by reading the limit back from inside a scope (256M is 268435456):
# the user's scope, then root's through sudo, then the watchdog. bound_note says why a
# better bound was refused (or what the one got lacks), in the log and the done file.
bound_note=""
if [ -z "${MUT_BOUND:-}" ]; then
  MUT_BOUND=watch
  user_why="" root_why=""
  if [ "$(uname -s)" != Linux ]; then
    user_why="not Linux" root_why="not Linux"
  elif ! command -v systemd-run > /dev/null 2>&1; then
    user_why="no systemd-run" root_why="no systemd-run"
  else
    # the user scope: memory.max and pids.max of the scope's own cgroup (the cgroup v2 line,
    # 0::), "absent" where the controller is not delegated to the user's slice
    rt=${XDG_RUNTIME_DIR:-/run/user/$uid}
    if [ ! -d "$rt/systemd" ]; then
      user_why="no user manager ($rt/systemd missing: lingering not enabled for $(id -un)?)"
    elif [ ! -S "$rt/bus" ]; then
      user_why="no bus ($rt/bus missing)"
    else
      probe_err=$(mktemp)
      got=$(systemd-run --user --scope --quiet --collect -p MemoryMax=256M -p MemorySwapMax=0 -p TasksMax=512 -p OOMPolicy=kill -- \
        sh -c 'd=/sys/fs/cgroup$(sed -n "s/^0:://p" /proc/self/cgroup); echo "$(cat "$d/memory.max" 2> /dev/null || echo absent) $(cat "$d/pids.max" 2> /dev/null || echo absent)"' \
        2> "$probe_err" || true)
      err=$(head -1 "$probe_err" | tr '\t' ' '); rm -f "$probe_err"
      mem=${got%% *} pids=${got#* }
      if [ -z "$got" ]; then
        user_why="systemd-run --user refused: ${err:-no output}"
      elif [ "$mem" != 268435456 ]; then
        user_why="limit not applied: got memory.max ${mem}"
      else
        MUT_BOUND=ucgroup
        if [ "$pids" = 512 ]; then bound_note="proved: memory.max and pids.max read back from a user scope"
        else bound_note="proved: memory.max read back from a user scope; memory bounded but tasks NOT (pids controller not delegated: got pids.max ${pids})"; fi
      fi
    fi
    if [ "$MUT_BOUND" = watch ]; then
      if ! sudo -n true > /dev/null 2>&1; then
        root_why="no passwordless sudo"
      else
        got=$(sudo -n systemd-run --scope --quiet --collect -p MemoryMax=256M -p MemorySwapMax=0 -p TasksMax=512 -p OOMPolicy=kill -- \
          sh -c 'cat /sys/fs/cgroup$(cut -d: -f3 /proc/self/cgroup)/memory.max' 2> /dev/null || true)
        if [ "$got" = 268435456 ]; then MUT_BOUND=cgroup; else root_why="limit not applied: got ${got:-nothing}"; fi
      fi
    fi
  fi
  case "$MUT_BOUND" in
    cgroup) bound_note="user scope refused: $user_why; proved: memory.max read back from a root scope" ;;
    watch) bound_note="user scope refused: $user_why; root scope refused: $root_why" ;;
  esac
else
  bound_note="set by MUT_BOUND, not probed"
fi
export MUT_BOUND
case "$MUT_BOUND" in
  ucgroup) echo "memory bound: ucgroup (a scope of the user's systemd manager, no root), each mutant's tests killed above ${MUT_MEM_MB} MB (no swap), 4096 tasks; GOMAXPROCS and go -p ${MUT_CPUS}${bound_note:+; $bound_note}" >&2 ;;
  cgroup) echo "memory bound: cgroup, each mutant's tests killed above ${MUT_MEM_MB} MB (no swap), 4096 tasks; GOMAXPROCS and go -p ${MUT_CPUS}${bound_note:+; $bound_note}" >&2 ;;
  watch) echo "memory bound: no kernel bound on this machine; a watchdog polls each mutant's processes every 0.25 s and kills them above ${MUT_MEM_MB} MB (best effort); GOMAXPROCS and go -p ${MUT_CPUS}${bound_note:+; $bound_note}" >&2 ;;
  *) echo "memory bound: NONE applied (MUT_BOUND=$MUT_BOUND)" >&2 ;;
esac
if [ -n "${MUT_REQUIRE_BOUND:-}" ]; then
  case " $MUT_REQUIRE_BOUND " in
    *" $MUT_BOUND "*) ;;
    *) echo "memory bound: got $MUT_BOUND, but MUT_REQUIRE_BOUND requires one of: $MUT_REQUIRE_BOUND (${bound_note}); no mutant run" >&2
       exit 3 ;;
  esac
fi
printf 'shards\t%s\nfiles\t%s\nbound\t%s\nbound_note\t%s\n' "$shards" "$*" "$MUT_BOUND" "$bound_note" > "$done_file"

while IFS=$'\t' read -r file cmd; do
  case "$file" in ''|'#'*) continue ;; esac
  if [ $# -gt 0 ]; then
    want=0
    for f in "$@"; do [ "$f" = "$file" ] && want=1; done
    [ $want = 1 ] || continue
  fi

  # the baseline: the command must pass, and its coverage of the file says which mutants can be caught
  pkg=./$(dirname "$file")
  cover="$out/cover-$shard-$(echo "$file" | tr / _).out"
  start=$(date +%s)
  if ! bash -c "${cmd/go test/go test -coverprofile=$cover -coverpkg=$pkg}" > "$out/baseline-$shard.log" 2>&1; then
    echo "baseline fails for $file: $cmd" >&2
    # The failing tests by name and what they said, from the first of them: the
    # tail alone cut both off when a test printed a long table after its
    # message (2026-11-16, docs/flakes.md). Then the tail, for the package lines.
    awk '/^(=== NAME|--- FAIL|panic:)|^ +--- FAIL/{p=1} p' "$out/baseline-$shard.log" | head -200 >&2
    echo "[the last lines of the baseline's output]" >&2
    tail -30 "$out/baseline-$shard.log" >&2
    broken=1
    printf '%s\tbaseline_failed\n' "$file" >> "$done_file"
    continue
  fi
  base=$(( $(date +%s) - start ))
  printf '%s\t%s\t%s\n' "$file" "$cmd" "$base" >> "$out/baseline.tsv"
  # a mutant that hangs counts as caught once it runs five times the unmutated run (30 to 90 s)
  limit=${MUT_TIMEOUT:-$(( base * 5 < 30 ? 30 : (base * 5 > 90 ? 90 : base * 5) ))}

  before=$(wc -l < "$results")
  MUT_CMD="$cmd" MUT_OUT="$results" MUT_SHARD="$shard" MUT_SHARDS="$shards" \
    MUT_TIMEOUT="$limit" MUT_COVER="$cover" \
    go-mutesting --exec="python3 $here/exec.py" "$file" > "$out/go-mutesting-$shard-$(echo "$file" | tr / _).log" 2>&1
  # the tool exits 0 or 1 by its score; a file it could not load has no "total is" line
  if ! /usr/bin/grep -q 'total is' "$out/go-mutesting-$shard-$(echo "$file" | tr / _).log"; then
    echo "go-mutesting broke on $file" >&2
    tail -20 "$out/go-mutesting-$shard-$(echo "$file" | tr / _).log" >&2
    broken=1
    printf '%s\ttool_broke\n' "$file" >> "$done_file"
  else
    printf '%s\tdone\n' "$file" >> "$done_file"
  fi
  echo "$file shard $shard/$shards: $(( $(wc -l < "$results") - before )) mutants run" >&2
done < "$here/targets.tsv"

exit $broken
