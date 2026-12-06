# Shared helpers for the MUL-10675 scripts. Source from a script in this dir.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
POC="$ROOT/research/collab-go"
COLLAB="$ROOT/apps/collab"
OUT="$COLLAB/bench/out"
SECRET=bench-secret
API_PORT=${API_PORT:-18096}
COLLAB_PORT=${COLLAB_PORT:-18095}
PIDS=()
cleanup() { for p in "${PIDS[@]:-}"; do [ -n "$p" ] && kill "$p" 2>/dev/null || true; done; wait 2>/dev/null || true; }
trap cleanup EXIT

build() {
  (cd "$POC" && go build -o bin/collab ./cmd/collab && go build -o bin/mockapi ./cmd/mockapi)
  mkdir -p "$OUT"
  [ -f "$OUT/fixtures.json" ] || (cd "$COLLAB" && node --import tsx bench/make-fixtures.ts "$OUT/fixtures.json" 20)
}

exec_bg() { "$@" >"$OUT/mockapi.log" 2>&1 & PIDS+=($!); }

wait_http() { for _ in $(seq 1 200); do curl -sf "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; echo "timeout waiting for $1" >&2; return 1; }

start_api() {
  if curl -s "http://127.0.0.1:$API_PORT/_debug/stats" >/dev/null 2>&1; then echo "port $API_PORT is already in use" >&2; return 1; fi
  exec_bg "$POC/bin/mockapi" -port "$API_PORT" -fixtures "$OUT/fixtures.json" -secret "$SECRET" -latency "${API_LATENCY:-5ms}"
  wait_http "http://127.0.0.1:$API_PORT/_debug/stats"
}

# start_collab go|node [extra env...]
start_collab() {
  local target=$1; shift
  if curl -s "http://127.0.0.1:$COLLAB_PORT/health" >/dev/null 2>&1; then echo "port $COLLAB_PORT is already in use" >&2; return 1; fi
  local common=(COLLAB_SECRET=$SECRET MULTICA_API_URL=http://127.0.0.1:$API_PORT COLLAB_PORT=$COLLAB_PORT
    COLLAB_STORE_DEBOUNCE_MS=${STORE_DEBOUNCE_MS:-1000} COLLAB_STORE_MAX_DEBOUNCE_MS=${STORE_MAX_DEBOUNCE_MS:-5000})
  if [ "$target" = go ]; then
    (cd "$POC" && exec env "${common[@]}" COLLAB_CODEC_DIR="$COLLAB" COLLAB_CODEC_WORKERS=${CODEC_WORKERS:-4} "$@" ./bin/collab >"$OUT/collab-go.log" 2>&1) &
  else
    (cd "$COLLAB" && exec env "${common[@]}" "$@" node --import tsx src/index.ts >"$OUT/collab-node.log" 2>&1) &
  fi
  PIDS+=($!)
  wait_http "http://127.0.0.1:$COLLAB_PORT/health"
}

stop_collab() {
  # The collab process is the last one started.
  local last=$(( ${#PIDS[@]} - 1 ))
  pkill -TERM -P "${PIDS[$last]}" 2>/dev/null || true
  kill "${PIDS[$last]}" 2>/dev/null || true
  wait "${PIDS[$last]}" 2>/dev/null || true
  unset "PIDS[$last]"
  sleep 0.3
}
