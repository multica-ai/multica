#!/bin/sh
set -eu

desktop_dir="$(cd "$(dirname "$0")/.." && pwd)"
if [ ! -f "$desktop_dir/out/renderer/index.html" ]; then
  echo "Build first with pnpm --filter @multica/desktop exec electron-vite build." >&2
  exit 1
fi

electron_pkg="$desktop_dir/node_modules/electron"
if [ ! -f "$electron_pkg/path.txt" ]; then
  electron_pkg="$desktop_dir/../../node_modules/electron"
fi
if [ ! -f "$electron_pkg/path.txt" ]; then
  echo "Install the Electron runtime with pnpm exec install-electron." >&2
  exit 1
fi
electron_bin="$electron_pkg/dist/$(cat "$electron_pkg/path.txt")"
unset ELECTRON_RENDERER_URL ELECTRON_RUN_AS_NODE
export MULTICA_DESKTOP_TEST=1
exec "$electron_bin" "$desktop_dir" "$@"
