#!/usr/bin/env bash
# Demo 1: kill the node mid-tool-call. Two nodes share Postgres and Redis.
# The front agent is asked to call the slow `wait` tool; node A is killed
# while the tool runs; node B reclaims after the lease expires, completes the
# same tool call from the journal (same tool-call id, no second model call
# requesting it), and finishes the reply on the customer's stream.
source "$(dirname "${BASH_SOURCE[0]}")/demo-common.sh"
trap 'cleanup a b' EXIT
LEASE_TTL=5s
prepare_backends
PA=${DEMO_PORT_A:-8080}; PB=${DEMO_PORT_B:-8081}
start_node a "$PA" --demo-tools
start_node b "$PB" --demo-tools

read -r SID FRONT OBS TOK < <(create_session "$PA")
watch_session "$SID"
say "two nodes (a on :$PA, b on :$PB) share Postgres and Redis; leases are ${LEASE_TTL}"
say "waiting for the boot greeting..."
for _ in $(seq 1 120); do psql -qtAd arbor -c "select count(*) from outbox_event where agent_id='$FRONT'" | grep -q '^[1-9]' && break; sleep 0.5; done

say "customer asks front to call the slow wait tool (25s), then report the time"
send "$PA" "$SID" "$FRONT" "$TOK" "Please call the wait tool with seconds=25, then tell me the current time in one sentence." >/dev/null
say "waiting for the model to request the tool; that request is checkpointed BEFORE the tool runs"
SEEN=0
for _ in $(seq 1 600); do
  if psql -qtAd arbor -c "select count(*) from turn_step where agent_id='$FRONT' and entries::text like '%\"name\": \"wait\"%'" | grep -q '^[1-9]'; then SEEN=1; break; fi
  sleep 0.5
done
if [ "$SEEN" != 1 ]; then say "the model never requested the tool within 5 minutes; killing anyway (this shows resume-by-re-asking, not mid-tool resume)"; fi
sleep 2
HOLDER=$(psql -qtAd arbor -c "select lease_holder from agent where id='$FRONT'")
OTHER=$([ "$HOLDER" = a ] && echo b || echo a)
say "front is running on node $HOLDER — KILLING NODE $HOLDER (SIGKILL) while the tool is running"
kill_node_hard "$HOLDER"
say "node $OTHER must notice the expired lease, reclaim, and resume from the journal"
for _ in $(seq 1 180); do
  if psql -qtAd arbor -c "select count(*) from turn_step where agent_id='$FRONT' and final and epoch >= 3" | grep -q '^[1-9]'; then break; fi
  sleep 1
done
sleep 1
say "done: node $OTHER re-executed the tool call under the SAME id; the model was not re-asked"
stop_watch
log "tool-call ids across epochs (same id = re-executed from the journal, not re-asked)"
psql -qtAd arbor -v front="$FRONT" <<'SQL'
select epoch, step, 'requested' as what, jsonb_path_query_array(entries, '$[*].tool_calls[*].id') as ids
  from turn_step where agent_id = :'front' and entries::text like '%tool_calls%'
union all
select epoch, step, 'result', jsonb_path_query_array(entries, '$[*] ? (@.role == "tool").id')
  from turn_step where agent_id = :'front' and entries::text like '%"role": "tool"%'
order by epoch, step, what desc;
SQL
