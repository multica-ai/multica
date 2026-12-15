#!/usr/bin/env bash
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
GUARD_SCRIPT="$SCRIPT_DIR/go-test-with-agent-cli-guard.sh"

usage() {
  echo "usage: $0 [--race] [--only regular|agent]" >&2
}

# The regular group runs ordinary packages, then migration tests with bounded
# parallelism. The agent group runs separately with its own limits. `--only`
# selects a group for CI; the default runs both for local and release checks.
go_test_args=(test)
only=all
race=false
while [ "$#" -gt 0 ]; do
  case "$1" in
    --race)
      go_test_args+=(-race)
      race=true
      shift
      ;;
    --only)
      case "${2:-}" in
        regular|agent) only=$2 ;;
        *)
          usage
          exit 2
          ;;
      esac
      shift 2
      ;;
    *)
      usage
      exit 2
      ;;
  esac
done

# A -race binary sleeps atexit_sleep_ms (1s by default) on every clean exit:
# each package's test binary, and every helper process a test re-executes
# from it, which inherits the race runtime. cmd/multica alone spends minutes
# there. Append rather than replace so a caller's GORACE options still apply.
if [ "$race" = true ]; then
  export GORACE="${GORACE:+$GORACE }atexit_sleep_ms=0"
fi

cd "$REPO_ROOT/server"

if [ "$only" != agent ]; then
  packages=$(go list ./...)
  regular_packages=()
  for package in $packages; do
    case "$package" in
      */cmd/migrate|*/pkg/agent|*/pkg/agent/*) ;;
      *) regular_packages+=("$package") ;;
    esac
  done
  "$GUARD_SCRIPT" -- go "${go_test_args[@]}" "${regular_packages[@]}"
  # Parallel migration fixtures each hold admin and schema pools, and index
  # cleanup hooks open additional connections. Keep them within the shared
  # Postgres budget without reducing the explicit concurrent-runner tests.
  "$GUARD_SCRIPT" -- go "${go_test_args[@]}" -parallel 2 ./cmd/migrate
fi

if [ "$only" != regular ]; then
  # Subprocess-backed agent tests have hard deadlines. Limit both package and
  # within-package parallelism so race builds do not starve their parent loops.
  "$GUARD_SCRIPT" -- go "${go_test_args[@]}" -p 2 -parallel 2 ./pkg/agent/...
fi
