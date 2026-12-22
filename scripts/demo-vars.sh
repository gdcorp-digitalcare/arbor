#!/usr/bin/env bash
# Demo 4: prompt engineer in the loop. Change FRONT_PROMPT in settings while a
# session is running; the running session keeps its pinned prompt, a new
# session picks up the change. No build, no deploy, no restart.
source "$(dirname "${BASH_SOURCE[0]}")/demo-common.sh"
trap 'cleanup a' EXIT
prepare_backends
PA=${DEMO_PORT_A:-8080}
start_node a "$PA"
SVC=$(svc_token)

read -r SID1 FRONT1 _ TOK1 < <(create_session "$PA")
watch_session "$SID1"
say "session 1 created; its pinned FRONT_PROMPT: $(psql -qtAd arbor -c "select params->'vars'->>'FRONT_PROMPT' from session where id='$SID1'")"

log "prompt engineer edits settings: FRONT_PROMPT now demands pirate speak"
python3 - "$ROOT/examples/care.settings.yaml" "$DEMO_DIR/settings.pirate.yaml" <<'PY'
import sys
src=open(sys.argv[1]).read().replace('You are the front-line care agent. Be brief and professional.','You are the front-line care agent. Always answer like a pirate, in one sentence.')
open(sys.argv[2],'w').write(src)
PY
"$ARBOR" settings replace "$DEMO_DIR/settings.pirate.yaml" --server "http://127.0.0.1:$PA" --token "$SVC" | head -3

read -r SID2 FRONT2 _ TOK2 < <(create_session "$PA")
say "session 2 created AFTER the change; its pinned FRONT_PROMPT: $(psql -qtAd arbor -c "select params->'vars'->>'FRONT_PROMPT' from session where id='$SID2'")"
say "same question to both sessions; session 1 keeps its prompt, session 2 uses the new one (watch shows session 1)"
send "$PA" "$SID1" "$FRONT1" "$TOK1" "Say hello in one sentence." >/dev/null
send "$PA" "$SID2" "$FRONT2" "$TOK2" "Say hello in one sentence." >/dev/null
note "waiting for both replies (one Ollama serializes the model calls)..."
for _ in $(seq 1 180); do
  n=$(psql -qtAd arbor -c "select count(*) from outbox_event where kind='reply' and agent_id in ('$FRONT1','$FRONT2') and pos > (select coalesce(max(seq),0) from message where kind='user_msg') - 2")
  [ "$(psql -qtAd arbor -c "select count(*) from turn_step where agent_id in ('$FRONT1','$FRONT2') and final and epoch >= 2")" -ge 2 ] && break
  sleep 1
done
stop_watch
log "session 1 (old prompt): greeting, then the answer"
psql -qtAd arbor -c "select epoch||': '||(payload->>'text') from outbox_event where agent_id='$FRONT1' and kind='reply' order by pos"
log "session 2 (pirate prompt): greeting, then the answer"
psql -qtAd arbor -c "select epoch||': '||(payload->>'text') from outbox_event where agent_id='$FRONT2' and kind='reply' order by pos"
