#!/usr/bin/env bash
# a2a-task.sh: send one task to the coding agent of seed 25 over A2A and follow it.
#
#   A2A_TOKEN=<token> scripts/a2a-task.sh <repo-alias> "<instruction>" [branch] [max_rounds]
#
# It posts SendMessage (a text part and a data part { repo, branch?, instruction, max_rounds? }) to
# the context root of an ingress of kind a2a, then polls GetTask every few seconds and prints the
# task's state, the status message and the artifact names, until a terminal state.
#
# Environment (names only; the script holds no secret and prints no token):
#   A2A_TOKEN    the bearer token of a caller the role map admits to the role customer (required)
#   A2A_SERVER   the node's address (default http://localhost:8787)
#   A2A_APP      the app (default seed-a2a-coder)
#   A2A_INGRESS  the ingress of kind a2a bound to the app (default coder)
#   A2A_ROOT     the context root (default coder)
#   A2A_POLL     seconds between polls (default 3)
#
# The push waits for the caller: when the reviewer approves, the task is INPUT_REQUIRED with the push as
# its question, and the caller's next message decides it. This script asks on the terminal ("approve" or
# "reject", a note may follow); A2A_DECISION answers without asking (for example A2A_DECISION=approve),
# and with neither it waits for another client (or an operator: `arbor session call answer`) to answer.
#   A2A_DECISION  the answer to the push, "approve" or "reject [note]" (optional)
set -euo pipefail

if [ "$#" -lt 2 ]; then
  sed -n '2,6p' "$0" >&2
  exit 2
fi
: "${A2A_TOKEN:?set A2A_TOKEN to a bearer token for the customer role}"
repo=$1
instruction=$2
branch=${3:-}
rounds=${4:-}
server=${A2A_SERVER:-http://localhost:8787}
app=${A2A_APP:-seed-a2a-coder}
ingress=${A2A_INGRESS:-coder}
root=${A2A_ROOT:-coder}
poll=${A2A_POLL:-3}
decision=${A2A_DECISION:-}
url="$server/v1/apps/$app/ingress/$ingress/roots/$root/a2a"

rpc() { # method params-json: the JSON-RPC result, or the error and a non-zero exit
  local body out
  body=$(jq -n --arg m "$1" --argjson p "$2" '{jsonrpc: "2.0", id: 1, method: $m, params: $p}')
  out=$(curl -sS -X POST "$url" -H "Authorization: Bearer $A2A_TOKEN" -H 'A2A-Version: 1.0' \
    -H 'Content-Type: application/json' --data "$body")
  if jq -e '.error' >/dev/null <<<"$out"; then
    jq -r '.error | "\(.code): \(.message)"' <<<"$out" >&2
    return 1
  fi
  jq -c '.result' <<<"$out"
}

data=$(jq -n --arg repo "$repo" --arg instruction "$instruction" --arg branch "$branch" --arg rounds "$rounds" \
  '{repo: $repo, instruction: $instruction}
   + (if $branch != "" then {branch: $branch} else {} end)
   + (if $rounds != "" then {max_rounds: ($rounds | tonumber)} else {} end)')
msg=$(jq -n --arg text "$instruction" --argjson data "$data" --arg id "a2a-task-$(date +%s)-$$" \
  '{message: {messageId: $id, role: "ROLE_USER", parts: [{text: $text}, {data: $data, mediaType: "application/json"}]}}')

result=$(rpc SendMessage "$msg")
task=$(jq -r '.task.id' <<<"$result")
echo "task $task (context $(jq -r '.task.contextId' <<<"$result"))"

last=""
answered=""
while :; do
  result=$(rpc GetTask "$(jq -n --arg id "$task" '{id: $id}')")
  state=$(jq -r '.status.state' <<<"$result")
  line=$(jq -r '"\(.status.state)  " + ((.status.message.parts // []) | map(.text // empty) | join(" ")) + "  artifacts: " + ((.artifacts // []) | map(.name // .artifactId) | join(","))' <<<"$result")
  if [ "$line" != "$last" ]; then
    echo "$line"
    last=$line
  fi
  # a question asked again after an answer (a model that retried a refused push) is a new question: the answer
  # is forgotten once the task leaves input-required
  [ "$state" = TASK_STATE_INPUT_REQUIRED ] || answered=""
  if [ "$state" = TASK_STATE_INPUT_REQUIRED ] && [ "$line" != "$answered" ]; then
    answer=$decision
    if [ -z "$answer" ] && [ -t 0 ]; then
      read -r -p "approve or reject? " answer || answer=""
    fi
    if [ -n "$answer" ]; then
      reply=$(jq -n --arg text "$answer" --arg id "a2a-answer-$(date +%s)-$$" --arg task "$task" \
        '{message: {messageId: $id, taskId: $task, role: "ROLE_USER", parts: [{text: $text}]}}')
      rpc SendMessage "$reply" >/dev/null
      answered=$line
    fi
  fi
  case "$state" in
    TASK_STATE_COMPLETED | TASK_STATE_FAILED | TASK_STATE_REJECTED | TASK_STATE_CANCELED) break ;;
  esac
  sleep "$poll"
done

jq -r '.artifacts[]? | "--- \(.name // .artifactId)\n" + ((.parts // []) | map(.text // (.data | tostring)) | join("\n"))' <<<"$result"
[ "$state" = TASK_STATE_COMPLETED ]
