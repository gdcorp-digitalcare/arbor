#!/usr/bin/env bash
# Demo 5: fan-out and join. The front agent is asked three independent
# questions; it spawns one researcher child per question (subagents module:
# spawn commits with the step that called it), registers a join over the
# three child ids, and stops. Each child boots with its task, answers, and
# reports. The wake policy holds the reports until all three are in, so the
# parent wakes ONCE, consumes three child_reports in a single turn, and
# answers the customer with a combined summary.
source "$(dirname "${BASH_SOURCE[0]}")/demo-common.sh"
trap 'cleanup a' EXIT
prepare_backends
PA=${DEMO_PORT_A:-8080}
start_node a "$PA" --model-idle-timeout 3m
SVC=$(svc_token)

sql() { psql -qtAd arbor -c "$1"; }

# wait_sql label attempts sql min: poll until the scalar result >= min.
wait_sql() {
  local label=$1 attempts=$2 query=$3 min=$4 n=0
  for _ in $(seq 1 "$attempts"); do
    n=$(sql "$query")
    [ "${n:-0}" -ge "$min" ] && return 0
    sleep 1
  done
  echo "timed out waiting for $label (last value: ${n:-0})" >&2
  return 1
}

read -r SID FRONT OBS TOK < <(create_session "$PA")
watch_session "$SID"
say "one node (a on :$PA); front may spawn 'researcher' children (subagents module)"
say "waiting for the boot greeting..."
wait_sql "boot greeting" 180 "select count(*) from turn_step where agent_id='$FRONT' and final" 1

say "customer asks three independent questions at once"
send "$PA" "$SID" "$FRONT" "$TOK" "Three quick questions: what time is it in UTC right now; what is the capital of Australia; and how many days are in a leap year? Research them in parallel." >/dev/null
say "front should call spawn once per question; each child commits with the step that spawned it"
wait_sql "three children" 300 "select count(*) from agent where parent_id='$FRONT'" 3
say "three researcher children exist; front should now call join over their ids and stop"
wait_sql "join" 300 "select count(*) from agent where id='$FRONT' and state ? 'join'" 1
say "join registered: state.join = $(sql "select (state->'join')::text from agent where id='$FRONT'")"
say "the wake policy now holds child reports until all three are in (or the deadline wake fires)"

seen=0
for _ in $(seq 1 300); do
  n=$(sql "select count(*) from message where to_agent='$FRONT' and kind='child_report'")
  if [ "$n" -gt "$seen" ]; then
    seen=$n
    say "report $n/3 in; front: $(sql "select 'status='||status||' epoch='||epoch||' lease='||coalesce(lease_holder,'none')||' unprocessed reports='||(select count(*) from message where to_agent='$FRONT' and kind='child_report' and processed_at is null) from agent where id='$FRONT'")"
  fi
  [ "$n" -ge 3 ] && break
  sleep 1
done
say "all three reports are in: the policy lets the parent claim; one turn consumes all three"
wait_sql "reports consumed" 300 "select count(*) from message where to_agent='$FRONT' and kind='child_report' and processed_at is not null" 3
wait_sql "summary final step" 180 "select count(*) from turn_step ts where ts.agent_id='$FRONT' and ts.final and ts.epoch = (select max(processed_epoch) from message where to_agent='$FRONT' and kind='child_report')" 1
sleep 1
say "done: the parent woke once for the join and answered with a combined summary"
stop_watch

log "forest"
"$ARBOR" admin session get --session "$SID" --server "http://127.0.0.1:$PA" --token "$TOK"

log "parent journal: one spawn per child, one join, then a single turn consuming three child_reports"
psql -d arbor -v front="$FRONT" <<'SQL'
select epoch, step, final,
       coalesce(jsonb_path_query_array(entries, '$[*].tool_calls[*].name')::text, '[]') as tool_calls,
       coalesce((effects->'spawns')::text, '') as spawned,
       coalesce((effects->'join')::text, '') as joined,
       (select count(*) from message m where m.to_agent = :'front' and m.kind = 'child_report' and m.processed_epoch = ts.epoch) as reports_consumed
  from turn_step ts where agent_id = :'front' order by epoch, step;
SQL
log "child reports: which parent epoch consumed each"
psql -d arbor -c "select left(from_agent, 8) as child, processed_epoch as consumed_in_parent_epoch, left(payload->>'text', 70) as report from message where to_agent='$FRONT' and kind='child_report' order by seq"
log "join state after the summary (cleared)"
sql "select coalesce((state->'join')::text, '<none>') from agent where id='$FRONT'"
log "replies on the customer stream"
psql -d arbor -c "select epoch, left(payload->>'text', 120) as reply from outbox_event where agent_id='$FRONT' and kind='reply' order by pos"

log "trace (head)"
"$ARBOR" trace session "$SID" --server "http://127.0.0.1:$PA" --token "$SVC" | head -40
