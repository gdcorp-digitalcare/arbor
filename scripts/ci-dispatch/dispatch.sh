#!/bin/bash
# Start main's whole suite: one workflow dispatch of ci.yml on main.
#
#   scripts/ci-dispatch/dispatch.sh                 the token from systemd's credential
#   TOKEN_FILE=<file> scripts/ci-dispatch/dispatch.sh
#
# The hyperv host's timer (loa-ci-dispatch.timer, beside this file) runs it at
# 06:23 and 18:23 UTC, so main's full run starts on time: GitHub starts this
# org's crons seven to nine hours late (docs/scheduled-work.md). ci.yml's own
# cron stays as the fallback, and skips when a dispatched run started in the
# eleven hours before it.
#
# The token is a fine-grained one, for loaapp/arbor alone, with Actions: read
# and write and nothing else; the owner makes it and keeps it on the host
# (install.sh). It is read from a file, never from an argument or the
# environment, and never printed. curl only: the host has no gh.
set -euo pipefail

repo="${REPO:-loaapp/arbor}"
ref="${REF:-main}"
file="${TOKEN_FILE:-${CREDENTIALS_DIRECTORY:-/nonexistent}/token}"
[ -r "$file" ] || { echo "ci-dispatch: no token at $file" >&2; exit 1; }

# GitHub's answer goes to a file of its own and is printed from there: under
# systemd stderr is a socket to the journal, which `curl -o /dev/stderr` cannot
# open (curl exits 23 after the POST was sent, and the code below is never
# read). The service's /tmp is private (PrivateTmp).
body="$(mktemp)"
trap 'rm -f "$body"' EXIT

# the token goes to curl on its standard input, as a header file, never argv;
# no retry: a POST retried after a lost answer would start two runs, and a
# missed one is the fallback cron's
code="$(printf 'Authorization: Bearer %s\n' "$(tr -d '[:space:]' < "$file")" |
  curl -sS -o "$body" -w '%{http_code}' --max-time 30 \
    -X POST -H @- \
    -H 'Accept: application/vnd.github+json' -H 'X-GitHub-Api-Version: 2022-11-28' \
    -d "{\"ref\":\"$ref\"}" \
    "https://api.github.com/repos/$repo/actions/workflows/ci.yml/dispatches")"

if [ -s "$body" ]; then cat "$body" >&2; echo >&2; fi # GitHub's body, if any
if [ "$code" = 204 ]; then
  echo "ci-dispatch: $(date -u +%FT%TZ) dispatched ci.yml on $repo $ref"
else
  echo "ci-dispatch: $(date -u +%FT%TZ) GitHub answered $code; nothing was dispatched" >&2
  exit 1
fi
