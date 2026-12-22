#!/usr/bin/env bash
# Demo 5: the whisperer. The observer agent wiretaps the front agent's
# conversation. When the customer turns angry it writes a note to the
# session blackboard (a Redis hash shared by every agent in the session);
# the front agent's next activation renders the notes into its context and
# changes tone. Two LLM agents cooperating with zero coupling: neither
# knows the other exists.
source "$(dirname "${BASH_SOURCE[0]}")/demo-common.sh"
trap 'cleanup a' EXIT
reset_backends
PA=${DEMO_PORT_A:-8080}
start_node a "$PA" --model-idle-timeout 3m

read -r SID FRONT OBS TOK < <(create_session "$PA")
watch_session "$SID"
say "one node; front (exposed to the customer) and observer (wiretaps front: inbound user_msg, outbound reply)"
say "the observer writes to the session blackboard; the front agent reads it as context on its next turn"

# wait_finals <agent> <n> [seconds]: block until the agent has committed at
# least n final steps (one per completed turn), polling the journal.
wait_finals() {
  local agent=$1 n=$2 secs=${3:-240}
  for _ in $(seq 1 "$secs"); do
    if [ "$(psql -qtAd arbor -c "select count(*) from turn_step where agent_id='$agent' and final")" -ge "$n" ]; then return 0; fi
    sleep 1
  done
  echo "timed out waiting for $agent to finish turn $n; see $DEMO_DIR/a.log" >&2; return 1
}

blackboard() { redis-cli hgetall "arbor:{$SID}:blackboard"; }

# (the key its instructions name; any other key is not the observer's).
# wait_note [seconds] [previous]: block until the observer's 'tone' note
# exists and differs from `previous` (so a note written before the angry
# message does not count).
wait_note() {
  local prev="${2:-}"
  for _ in $(seq 1 "${1:-240}"); do
    local cur; cur="$(redis-cli hget "arbor:{$SID}:blackboard" tone)"
    [ -n "$cur" ] && [ "$cur" != "$prev" ] && return 0
    sleep 1
  done
  echo "timed out waiting for a NEW 'tone' note from the observer; see $DEMO_DIR/a.log" >&2; return 1
}

say "waiting for the boot greeting..."
wait_finals "$FRONT" 1

say "customer, calm: 'Hi, I need to update my billing address.'"
send "$PA" "$SID" "$FRONT" "$TOK" "Hi, I need to update my billing address." >/dev/null
wait_finals "$FRONT" 2
BEFORE="$(redis-cli hget "arbor:{$SID}:blackboard" tone)"
say "blackboard after a calm message (expected empty): [$(blackboard | tr '\n' ' ')]"

say "customer, angry: 'This is the third time I'm asking. Nobody has helped me. Fix it now.'"
send "$PA" "$SID" "$FRONT" "$TOK" "This is the third time I'm asking. Nobody has helped me. Fix it now." >/dev/null
say "front answers as usual; the observer sees the tap and should call note_write(key=tone, ...)"
wait_finals "$FRONT" 3
wait_note 240 "$BEFORE"
say "the observer wrote to the blackboard; the front agent has not seen it yet"

say "customer, follow-up: 'Well?'"
send "$PA" "$SID" "$FRONT" "$TOK" "Well?" >/dev/null
say "this activation of front renders the note after its transcript (look for 'context: 1 blackboard notes')"
wait_finals "$FRONT" 4
say "done: the front agent changed tone without ever being told about the observer"
stop_watch

log "blackboard (redis hash arbor:{$SID}:blackboard)"
blackboard
log "observer's journal: the note_write tool call"
psql -qtAd arbor -v obs="$OBS" <<'SQL'
select 'epoch '||epoch||' step '||step||': '||e::text
  from turn_step, jsonb_array_elements(entries) e
 where agent_id = :'obs'
   and (e->'tool_calls' @> '[{"name":"note_write"}]' or e->>'name' = 'note_write')
 order by epoch, step;
SQL
log "front agent rendered the note (node log)"
grep -h 'blackboard notes' "$DEMO_DIR/a.log" | grep "$FRONT" | cut -c1-160 || note "(no 'blackboard notes' line for the front agent)"
log "front agent's replies, per turn (the last one follows the note)"
psql -qtAd arbor -c "select 'epoch '||epoch||': '||(payload->>'text') from outbox_event where agent_id='$FRONT' and kind='reply' order by pos"
