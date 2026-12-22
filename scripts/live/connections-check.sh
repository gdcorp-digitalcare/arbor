#!/usr/bin/env bash
# connections-check.sh: the checks after the connections live run
# (docs/live/connections-atlassian-2026-11-10.md §7). Reads a node over its
# API as an operator, and as each holder named with --holder, and prints one
# PASS or FAIL line per check; exits 1 when any check fails.
#
#   scripts/live/connections-check.sh [--explain] [--app <app>] [--session <id>]
#       [--holder <name>=<token-file>]... [--data-dir <dir>] [--log <file>]
#       <base-url> <operator-token-file>
#   scripts/live/connections-check.sh --scan <file>...
#
# Every token is read from its file into a header file of mode 600 that curl
# reads (curl -H @file), so no token reaches argv, the terminal or a log.
# --explain prints what each check reads and decides, and reads nothing.
# --scan prints the markers each file holds, a line each, and reads nothing
# else: the markers' grep on sample data (scripts/live/connections_check_test.go).
set -euo pipefail

app=seed-connections
session=
data_dir=
log_file=
explain=0
scan=0
holders=()
args=()
while [ $# -gt 0 ]; do
  case "$1" in
    --explain) explain=1 ;;
    --scan) scan=1 ;;
    --app) app=$2; shift ;;
    --session) session=$2; shift ;;
    --holder) holders+=("$2"); shift ;;
    --data-dir) data_dir=$2; shift ;;
    --log) log_file=$2; shift ;;
    -h|--help) sed -n '2,18p' "$0"; exit 0 ;;
    -*) echo "unknown flag $1" >&2; exit 2 ;;
    *) args+=("$1") ;;
  esac
  shift
done

# What a recorded thing must never contain: a token's field names, a bearer
# header, a client secret, and a JWT's first bytes (Atlassian's access
# tokens are JWTs; Arbor's own tokens are never stored).
# The system grep, not a shell's replacement for it.
grep_bin=/usr/bin/grep
[ -x "$grep_bin" ] || grep_bin=grep

# 'Bearer ' is a hit only with a value after it: a reference is exempt
# (Bearer ${NAME}, Bearer secret:<name>: the live test's model header,
# Bearer ${CLOUDFLARE_GW_API_TOKEN}, in the session's pinned params), and so
# is a bare prefix with nothing after it (an endpoint's auth prefix).
markers=('access_token' 'refresh_token' 'Bearer ' 'client_secret' 'eyJ')

# bearer_value <file>: whether the file holds a bearer with a value, not a
# reference and not nothing.
bearer_value() {
  local vals rest
  vals=$(LC_ALL=C "$grep_bin" -aoE 'Bearer [^[:space:]"\\]*' "$1" || true)
  rest=$(printf '%s\n' "$vals" | LC_ALL=C "$grep_bin" -vE '^(Bearer (\$\{[^}]+\}|secret:[^[:space:]"\\]+)?)?$' || true)
  [ -n "$rest" ]
}

# contains <file>: the markers the file holds, space separated.
contains() {
  local hit=()
  for m in "${markers[@]}"; do
    if [ "$m" = 'Bearer ' ]; then
      if bearer_value "$1"; then hit+=("'$m'"); fi
    elif LC_ALL=C "$grep_bin" -aqF -- "$m" "$1"; then
      hit+=("'$m'")
    fi
  done
  printf '%s' "${hit[*]:-}"
}

if [ "$scan" = 1 ]; then
  for f in "${args[@]+"${args[@]}"}"; do
    hits=$(contains "$f")
    printf '%s: %s\n' "$f" "${hits:-none}"
  done
  exit 0
fi

if [ "$explain" = 1 ]; then
  cat <<EXPLAIN
Checks, in order (app ${app}; the session is --session or the app's newest running one):
  1. node        GET <base>/healthz answers 200.
  2. session     GET /v1/sessions?app=${app}&status=running (operator): at least one; the one checked is named.
  3. holders     for each --holder name=file: GET /v1/apps/${app}/connections?session=<sid> as that holder:
                 PASS when every declared connection is connected and none expired (the status lines are printed).
  4. secrets     GET /v1/admin/secrets?scope=app/${app}&under=1 (operator): the participant-scope records,
                 PASS when there is one per --holder (at least one with none) and no record carries a value.
  5. acted_for   GET /v1/apps/<app>/sessions/<sid>/ledger (operator): every mcp.call event whose holder is participant
                 carries acted_for; prints the count per (agent, acted_for). FAIL with no mcp.call at all.
  6. ledger      the same ledger body contains none of: ${markers[*]}.
                 'Bearer ' counts only with a value after it: Bearer \${NAME} and Bearer secret:<name> are
                 a reference, not a value (the model configuration's header in the pinned params), and a
                 bare 'Bearer ' prefix carries nothing; both are exempt, here and in every check below.
  7. exchanges   every exchange ref the ledger names, GET /v1/apps/<app>/sessions/<sid>/exchanges/<ref>: none contains a marker.
  8. data dir    with --data-dir: arbor.db and artifacts/ contain no JWT ('eyJ') and no token record in clear ('"refresh":"').
  9. node log    with --log: the node's log contains none of the markers.
Exit 0 when every check passes, 1 when any fails, 2 on a usage error. No token is printed.
EXPLAIN
  exit 0
fi

if [ "${#args[@]}" -ne 2 ]; then
  echo "usage: $0 [--explain] [--app <app>] [--session <id>] [--holder name=token-file]... [--data-dir <dir>] [--log <file>] <base-url> <operator-token-file>" >&2
  exit 2
fi
base=${args[0]%/}
ops_file=${args[1]}
for tool in curl jq; do
  command -v "$tool" >/dev/null || { echo "FAIL  setup      $tool is not installed" >&2; exit 2; }
done
[ -r "$ops_file" ] || { echo "FAIL  setup      cannot read the operator token file" >&2; exit 2; }

work=$(mktemp -d)
chmod 700 "$work"
trap 'rm -rf "$work"' EXIT

# header writes the Authorization header of a token file into a file curl reads.
header() {
  local out="$work/h.$2"
  umask 077
  printf 'Authorization: Bearer %s\n' "$(tr -d '[:space:]' <"$1")" >"$out"
  printf '%s' "$out"
}
ops_h=$(header "$ops_file" ops)

failed=0
pass() { printf 'PASS  %-10s %s\n' "$1" "$2"; }
fail() { printf 'FAIL  %-10s %s\n' "$1" "$2"; failed=1; }

# get <header-file> <path> <out>: the body in out, the status on stdout.
get() { curl -sS -o "$3" -w '%{http_code}' -H @"$1" "$base$2" || printf '000'; }

# 1. the node
code=$(curl -sS -o /dev/null -w '%{http_code}' "$base/healthz" || printf '000')
if [ "$code" = 200 ]; then pass node "$base answers"; else fail node "$base/healthz answered $code"; exit 1; fi

# 2. the session
code=$(get "$ops_h" "/v1/sessions?app=$app&status=running" "$work/sessions.json")
if [ "$code" != 200 ]; then
  fail session "the session listing answered $code: $(jq -r '.code? // empty' "$work/sessions.json" 2>/dev/null)"
else
  running=$(jq '.sessions | length' "$work/sessions.json")
  if [ -z "$session" ]; then session=$(jq -r '.sessions[0].id // empty' "$work/sessions.json"); fi
  if [ -n "$session" ]; then pass session "$running running session(s) of $app; checking $session"; else fail session "no running session of $app"; fi
fi
if [ -z "$session" ]; then echo "no session to check" >&2; exit 1; fi

# 3. each holder's connections
for h in "${holders[@]+"${holders[@]}"}"; do
  name=${h%%=*}
  file=${h#*=}
  if [ ! -r "$file" ]; then fail holders "$name: cannot read its token file"; continue; fi
  hh=$(header "$file" "holder-$name")
  code=$(get "$hh" "/v1/apps/$app/connections?session=$session" "$work/conn-$name.json")
  if [ "$code" != 200 ]; then
    fail holders "$name: the listing answered $code: $(jq -r '.code? // empty' "$work/conn-$name.json" 2>/dev/null)"
    continue
  fi
  jq -r --arg who "$name" '.connections[] | "      \($who): \(.name) \(.provider) connected=\(.connected) expired=\(.expired // false) expires_at=\(.expires_at // "-") scopes=\((.scopes // []) | join(","))"' "$work/conn-$name.json"
  if jq -e '[.connections[] | select((.connected | not) or (.expired // false))] | length == 0' "$work/conn-$name.json" >/dev/null; then
    pass holders "$name: every declared connection connected"
  else
    fail holders "$name: a declared connection is not connected, or expired"
  fi
  if [ -n "$(contains "$work/conn-$name.json")" ]; then fail holders "$name: the listing contains $(contains "$work/conn-$name.json")"; fi
done

# 4. the secret plane's records
code=$(get "$ops_h" "/v1/admin/secrets?scope=app/$app&under=1" "$work/secrets.json")
if [ "$code" != 200 ]; then
  fail secrets "the listing answered $code"
else
  jq -r '.secrets[] | select(.scope | contains("/participant/")) | "      \(.scope)/\(.name) v\(.version) created \(.created_at)"' "$work/secrets.json"
  records=$(jq '[.secrets[] | select(.scope | contains("/participant/"))] | length' "$work/secrets.json")
  want=${#holders[@]}
  [ "$want" -gt 0 ] || want=1
  if jq -e '[.secrets[] | select(has("value"))] | length > 0' "$work/secrets.json" >/dev/null; then
    fail secrets "a record carries a value"
  elif [ "$records" -ge "$want" ]; then
    pass secrets "$records participant-scope record(s), none with a value"
  else
    fail secrets "$records participant-scope record(s), want at least $want"
  fi
fi

# 5. and 6. the ledger
code=$(get "$ops_h" "/v1/apps/$app/sessions/$session/ledger" "$work/ledger.json")
if [ "$code" != 200 ]; then
  fail ledger "the ledger read answered $code"
else
  calls=$(jq '[.entries[] | select(.entry == "event" and .kind == "mcp.call")] | length' "$work/ledger.json")
  jq -r '[.entries[] | select(.entry == "event" and .kind == "mcp.call") | {a: .from_agent, t: .payload.tool, h: .payload.holder, f: (.payload.acted_for // "-")}]
         | group_by([.a, .t, .h, .f])[] | "      \(.[0].a) \(.[0].t) holder=\(.[0].h) acted_for=\(.[0].f) x\(length)"' "$work/ledger.json"
  missing=$(jq '[.entries[] | select(.entry == "event" and .kind == "mcp.call" and .payload.holder == "participant" and ((.payload.acted_for // "") == ""))] | length' "$work/ledger.json")
  if [ "$calls" -eq 0 ]; then
    fail acted_for "no mcp.call event in the ledger"
  elif [ "$missing" -gt 0 ]; then
    fail acted_for "$missing of $calls mcp.call event(s) acted for a participant with no acted_for"
  else
    pass acted_for "$calls mcp.call event(s), each participant's naming whom it acted for"
  fi
  hits=$(contains "$work/ledger.json")
  if [ -n "$hits" ]; then fail ledger "the ledger contains $hits"; else pass ledger "no token, bearer, client secret or JWT in the ledger"; fi

  # 7. the exchanges the ledger names
  refs=$("$grep_bin" -oE 'exchange\\?"[[:space:]]*:[[:space:]]*\\?"[^"\\]+' "$work/ledger.json" | sed -E 's/.*"//' | sort -u || true)
  n=0
  bad=()
  for ref in $refs; do
    n=$((n + 1))
    enc=$(jq -rn --arg r "$ref" '$r | @uri')
    code=$(get "$ops_h" "/v1/apps/$app/sessions/$session/exchanges/$enc" "$work/x.json")
    if [ "$code" != 200 ]; then bad+=("$ref answered $code"); continue; fi
    hits=$(contains "$work/x.json")
    if [ -n "$hits" ]; then bad+=("$ref contains $hits"); fi
  done
  if [ "${#bad[@]}" -gt 0 ]; then
    fail exchanges "${bad[*]}"
  else
    pass exchanges "$n exchange(s) read, none with a marker"
  fi
fi

# 8. the data directory
if [ -n "$data_dir" ]; then
  found=()
  if [ -f "$data_dir/arbor.db" ]; then
    # the database and its write-ahead log, which holds the newest writes
    for db in "$data_dir"/arbor.db*; do
      if LC_ALL=C "$grep_bin" -aqF 'eyJ' "$db"; then found+=("$(basename "$db") holds a JWT"); fi
      if LC_ALL=C "$grep_bin" -aqF '"refresh":"' "$db"; then found+=("$(basename "$db") holds a token record in clear"); fi
    done
  else
    found+=("no arbor.db under the data dir")
  fi
  if [ -d "$data_dir/artifacts" ] && LC_ALL=C "$grep_bin" -raqlF 'eyJ' "$data_dir/artifacts" >/dev/null 2>&1; then
    found+=("an artifact holds a JWT (gzip archives are not searched)")
  fi
  if [ "${#found[@]}" -gt 0 ]; then fail data-dir "${found[*]}"; else pass data-dir "no JWT and no token record in clear in arbor.db or artifacts/"; fi
fi

# 9. the node's log
if [ -n "$log_file" ]; then
  if [ ! -r "$log_file" ]; then
    fail log "cannot read $log_file"
  else
    hits=$(contains "$log_file")
    if [ -n "$hits" ]; then fail log "the node's log contains $hits"; else pass log "no token, bearer, client secret or JWT in the node's log"; fi
  fi
fi

exit "$failed"
