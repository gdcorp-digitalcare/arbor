#!/usr/bin/env bash
# What a workflow keeps for people without the Actions artifact storage
# (stress.yml, mutation.yml): the organization's allowance can run out for the
# month, and then every upload-artifact is refused. These keep a run's files
# readable another way.
#
#   ci-kept.sh keep <category>/<name> <path>...
#       copy the paths to $CI_KEPT_ROOT/<category>/<name>/ (default root
#       $HOME/ci-kept, outside the job's workspace, so it survives the job's
#       cleanup) and print that directory; first deletes the category's entries
#       older than $CI_KEPT_DAYS days (default 30), so it cannot grow without bound
#   ci-kept.sh pack <dir> <glob>...
#       the files of <dir> matching the globs as a gzip tar in base64 on one line
#       (nothing when none match): a job output another job unpacks
#   ci-kept.sh unpack <dir>
#       the reverse, from stdin into <dir>
#   ci-kept.sh log <file> [lines]
#       markdown for a step summary: a test log's failure lines with what follows
#       them, then its last lines (default 100), each part cut at 200 KB
set -euo pipefail

cut_at=200000

# the first $1 bytes of stdin, reading the rest so the producer is never cut off by
# SIGPIPE (under pipefail that would end the script mid-summary)
cut_bytes() { head -c "$1"; cat > /dev/null; }

case "${1:-}" in
keep)
	rel="$2"
	shift 2
	case "$rel" in */*) ;; *) echo "keep: name it <category>/<name>" >&2; exit 2 ;; esac
	case "$rel" in *..*|/*) echo "keep: $rel is not a relative name" >&2; exit 2 ;; esac
	root="${CI_KEPT_ROOT:-$HOME/ci-kept}"
	cat="$root/${rel%%/*}"
	mkdir -p "$cat"
	find "$cat" -mindepth 1 -maxdepth 1 -mtime +"${CI_KEPT_DAYS:-30}" -exec rm -rf {} +
	dest="$root/$rel"
	mkdir -p "$dest"
	for p in "$@"; do
		if [ -e "$p" ]; then cp -R "$p" "$dest/"; fi
	done
	echo "$dest"
	;;
pack)
	dir="$2"
	shift 2
	cd "$dir" 2>/dev/null || exit 0
	files=()
	for g in "$@"; do
		for f in $g; do
			if [ -f "$f" ]; then files+=("$f"); fi
		done
	done
	if [ "${#files[@]}" -eq 0 ]; then exit 0; fi
	tar -cf - "${files[@]}" | gzip -9 | base64 | tr -d '\n'
	;;
unpack)
	mkdir -p "$2"
	base64 -d | tar -C "$2" -xzf -
	;;
log)
	file="$2"
	lines="${3:-100}"
	if [ ! -f "$file" ]; then echo "_no log at ${file}_"; exit 0; fi
	echo "**${file##*/}** ($(wc -c < "$file" | tr -d ' ') bytes): the failures"
	echo
	echo '~~~~'
	{ grep -n -A 20 -E '^(--- FAIL|FAIL|panic:|fatal error:|WARNING: DATA RACE)' "$file" || echo "(no failure lines)"; } | cut_bytes "$cut_at"
	echo
	echo '~~~~'
	echo
	echo "and its last $lines lines"
	echo
	echo '~~~~'
	tail -n "$lines" "$file" | cut_bytes "$cut_at"
	echo
	echo '~~~~'
	;;
*)
	echo "usage: ci-kept.sh keep|pack|unpack|log ..." >&2
	exit 2
	;;
esac
