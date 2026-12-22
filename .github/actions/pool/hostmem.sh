#!/usr/bin/env bash
# What the guest knows of its memory being resized by its host (Hyper-V
# dynamic memory hot-adds memory and balloons it away). Every probe is
# guarded: a file that is not there or not readable says "?", and nothing
# here fails the job. POOL_ROOT is where /proc and /sys are read from (the
# tests' fixtures; / on a runner).
#
#   hostmem.sh snapshot        one line of key=value
set -o pipefail
root="${POOL_ROOT:-}"

num() { case "$1" in '' | *[!0-9]*) echo '?' ;; *) echo "$1" ;; esac; }

snapshot() {
  local total balloon inflate deflate blocks size
  total=$(awk '/^MemTotal:/{print int($2/1024)}' "$root/proc/meminfo" 2>/dev/null || true)
  if [ -d "$root/sys/module/hv_balloon" ]; then balloon=yes; else balloon=no; fi
  inflate=$(awk '/^balloon_inflate /{print $2}' "$root/proc/vmstat" 2>/dev/null || true)
  deflate=$(awk '/^balloon_deflate /{print $2}' "$root/proc/vmstat" 2>/dev/null || true)
  blocks=$(ls "$root/sys/devices/system/memory" 2>/dev/null | awk '/^memory[0-9]/{n++} END{print n+0}' || true)
  size=$(cat "$root/sys/devices/system/memory/block_size_bytes" 2>/dev/null || true)
  echo "total_mb=$(num "$total") hv_balloon=$balloon balloon_inflate=$(num "$inflate") balloon_deflate=$(num "$deflate") memory_blocks=$(num "$blocks") block_size_hex=${size:-?}"
}

field() { tr ' ' '\n' <<< "$2" | awk -F= -v k="$1" '$1==k{print $2}'; }

# resized START END: prints why the host's memory was resized between two
# snapshots, nothing when it was not.
resized() {
  local a b ta tb ia ib da db why=""
  a="$1"; b="$2"
  ta=$(field total_mb "$a"); tb=$(field total_mb "$b")
  ia=$(field balloon_inflate "$a"); ib=$(field balloon_inflate "$b")
  da=$(field balloon_deflate "$a"); db=$(field balloon_deflate "$b")
  case "$ta$tb" in *'?'*) ;; *)
    if [ $(( tb - ta )) -gt 256 ] || [ $(( ta - tb )) -gt 256 ]; then why="MemTotal went from ${ta} MB to ${tb} MB"; fi ;;
  esac
  case "$ia$ib$da$db" in *'?'*) ;; *)
    if [ "$ib" != "$ia" ] || [ "$db" != "$da" ]; then
      why="${why:+$why; }balloon counters moved (inflate $ia to $ib, deflate $da to $db)"
    fi ;;
  esac
  [ -z "$why" ] || echo "$why"
}

case "${1:-}" in
  snapshot) snapshot ;;
  resized) resized "$2" "$3" ;;
  *) echo "usage: hostmem.sh snapshot | resized START END" >&2; exit 2 ;;
esac
