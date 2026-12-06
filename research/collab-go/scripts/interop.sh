#!/usr/bin/env bash
# Runs the interop check against the Go PoC or apps/collab.
# Usage: scripts/interop.sh [go|node]
source "$(dirname "$0")/lib.sh"
TARGET=${1:-go}
build
start_api
start_collab "$TARGET"
cd "$COLLAB" && node --import tsx bench/interop.ts "http://127.0.0.1:$COLLAB_PORT" "http://127.0.0.1:$API_PORT" 2> >(grep -v -i warning >&2)
