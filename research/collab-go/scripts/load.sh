#!/usr/bin/env bash
# Sync latency of ordinary docs, with and without an agent rewriting a 64K
# raw-HTML doc, for apps/collab (Node) and the Go PoC.
# Usage: scripts/load.sh [seconds] [targets] [heavy modes]
source "$(dirname "$0")/lib.sh"
SECONDS_RUN=${1:-30}
TARGETS=${2:-"node go"}
MODES=${3:-"none write"}
build
start_api
mkdir -p "$OUT"
for target in $TARGETS; do
  for heavy in $MODES; do
    curl -sf -X POST "http://127.0.0.1:$API_PORT/_debug/reset" >/dev/null
    start_collab "$target"
    pid=${PIDS[$(( ${#PIDS[@]} - 1 ))]}
    line=$(cd "$COLLAB" && node --import tsx bench/load.ts "http://127.0.0.1:$COLLAB_PORT" "$SECONDS_RUN" "$heavy" 2>/dev/null | tail -1)
    # Resident memory and CPU time of the service, codec workers included.
    procs=$(echo "$pid $(pgrep -P "$pid" | tr '\n' ' ')")
    rss=$(ps -o rss= -p $(echo $procs | tr ' ' ',') | awk '{s+=$1} END {print int(s/1024)}')
    cpu=$(ps -o time= -p $(echo $procs | tr ' ' ',') | awk -F'[:.]' '{s+=$1*60+$2} END {print s}')
    rss_main=$(ps -o rss= -p "$pid" | awk '{print int($1/1024)}')
    echo "{\"server\":\"$target\",\"rss_mb\":$rss,\"rss_main_mb\":$rss_main,\"cpu_s\":$cpu,\"result\":$line}" | tee -a "$OUT/load-results.jsonl"
    stop_collab
  done
done
