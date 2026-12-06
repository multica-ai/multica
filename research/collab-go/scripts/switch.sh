#!/usr/bin/env bash
# Edits one document under Go, then Node, then Go again, with the same
# editor copy, against the same stored state: no conversion, no reset.
source "$(dirname "$0")/lib.sh"
build
start_api
STATE="$OUT/switch-state.bin"
run() { (cd "$COLLAB" && node --import tsx bench/switch.ts "$@" "http://127.0.0.1:$COLLAB_PORT" "http://127.0.0.1:$API_PORT" "$STATE" 2> >(grep -v -i warning >&2)); }
start_collab go;   run a go;   stop_collab
start_collab node; run b node; grep -o '"msg":"loaded".*"from":"[a-z+-]*"' "$OUT/collab-node.log" | head -1; stop_collab
start_collab go;   run b go;   grep -o '"msg":"loaded".*"from":"[a-z+-]*"' "$OUT/collab-go.log" | grep 000000000002 | head -1; stop_collab
