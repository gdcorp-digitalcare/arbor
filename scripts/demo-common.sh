#!/usr/bin/env bash
# Shared helpers for the demo scripts. Requires: Postgres (arbor db), Redis,
# Ollama with the configured model, and ./bin/arbor built.
set -euo pipefail
export PATH="/opt/homebrew/opt/postgresql@17/bin:$PATH"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ARBOR="$ROOT/bin/arbor"
DEMO_DIR="${DEMO_DIR:-/tmp/arbor-demo}"
MODEL="${OPENAI_MODEL:-qwen3.8:27b}"
MODEL_BASE_URL="${OPENAI_BASE_URL:-http://localhost:11434/v1}"
MODEL_API="${OPENAI_API_STYLE:-responses}"   # responses (Ollama) | chat (llama.cpp, Bonsai, mlx_lm)
mkdir -p "$DEMO_DIR"

log()  { printf '\n\033[1;36m== %s\033[0m\n' "$*"; }
note() { printf '\033[0;33m   %s\033[0m\n' "$*"; }

# prepare_backends: make sure the schema is current. Demos create their own
# sessions, so nothing is dropped. Set DEMO_RESET=1 to drop and recreate the
# database and flush Redis first (fails if anything else is connected).
prepare_backends() {
  if [ "${DEMO_RESET:-0}" = 1 ]; then
    log "DEMO_RESET=1: resetting Postgres (arbor) and Redis"
    (cd "$ROOT" && make -s db-reset >/dev/null) && redis-cli flushall >/dev/null
  fi
  log "applying schema (idempotent)"
  "$ARBOR" admin migrate
  # Keep the laptop awake for the run: a clamshell sleep mid-demo looks like
  # a 15-minute turn in the feed.
  if command -v caffeinate >/dev/null; then caffeinate -i -w $$ & fi
  pg_isready -q || { echo "Postgres is not accepting connections" >&2; exit 1; }
  redis-cli ping >/dev/null || { echo "Redis is not running" >&2; exit 1; }
}
reset_backends() { prepare_backends; }

port_free() { ! lsof -nP -iTCP:"$1" -sTCP:LISTEN >/dev/null 2>&1; }

start_node() { # name port [extra flags...]
  local name=$1 port=$2; shift 2
  port_free "$port" || { echo "port $port is in use (another node or demo running?). Set DEMO_PORT_A/DEMO_PORT_B to change." >&2; exit 1; }
  log "starting node $name on :$port"
  ( "$ARBOR" node --listen "127.0.0.1:$port" --node-id "$name" --model "$MODEL" --model-base-url "$MODEL_BASE_URL" --model-api "$MODEL_API" \
      --app "$ROOT/examples/care-ts" --sdk "$ROOT/sdk" --settings "$ROOT/examples/care.settings.yaml" \
      --lease-ttl "${LEASE_TTL:-5s}" "$@" > "$DEMO_DIR/$name.log" 2>&1 & echo $! > "$DEMO_DIR/$name.pid" )
  for _ in $(seq 1 40); do curl -sf "http://127.0.0.1:$port/healthz" >/dev/null && return 0; sleep 0.25; done
  echo "node $name did not start; see $DEMO_DIR/$name.log" >&2; exit 1
}

stop_node() { # name
  local pid; pid=$(cat "$DEMO_DIR/$1.pid" 2>/dev/null || true)
  [ -n "$pid" ] && kill "$pid" 2>/dev/null || true
}

kill_node_hard() { # name
  local pid; pid=$(cat "$DEMO_DIR/$1.pid" 2>/dev/null || true)
  [ -n "$pid" ] && kill -9 "$pid" 2>/dev/null || true
  note "node $1 killed with SIGKILL"
}

create_session() { # port -> prints "session front observer token"
  local port=$1
  "$ARBOR" client session --app care --server "http://127.0.0.1:$port" --label correlation_id=demo --json > "$DEMO_DIR/session.json"
  python3 - "$DEMO_DIR/session.json" <<'PY'
import json,sys; d=json.load(open(sys.argv[1])); print(d['session_id'], d['roots']['front'], d['roots'].get('observer',''), d['token'])
PY
}

tail_bg() { # port session agent token -> writes $DEMO_DIR/tail.out
  "$ARBOR" client tail --session "$2" --agent "$3" --server "http://127.0.0.1:$1" --token "$4" > "$DEMO_DIR/tail.out" 2>&1 &
  echo $! > "$DEMO_DIR/tail.pid"
}

send() { # port session agent token text
  "$ARBOR" client send --session "$2" --agent "$3" --text "$5" --server "http://127.0.0.1:$1" --token "$4" | tr -d '\n '; echo
}

svc_token() { "$ARBOR" admin token --subject demo --audience service; }

# watch_session <session>: live feed in the foreground of this terminal
# (background process writing to the tty); stop_watch ends it.
watch_session() { "$ARBOR" admin session watch --session "$1" --interval 200ms & echo $! > "$DEMO_DIR/watch.pid"; sleep 0.5; }
stop_watch()    { [ -f "$DEMO_DIR/watch.pid" ] && { sleep 1; kill "$(cat "$DEMO_DIR/watch.pid")" 2>/dev/null; rm -f "$DEMO_DIR/watch.pid"; } || true; }

# say <text>: narration line in the same feed as the watch output.
say() { printf '\033[1;33m%s  DEMO      %s\033[0m\n' "$(date +%H:%M:%S.000)" "$*"; }

cleanup() { stop_watch; for n in "$@"; do stop_node "$n"; done; [ -f "$DEMO_DIR/tail.pid" ] && kill "$(cat "$DEMO_DIR/tail.pid")" 2>/dev/null || true; }
