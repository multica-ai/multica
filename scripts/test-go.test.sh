#!/usr/bin/env bash
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
TEST_DIR=$(mktemp -d "${TMPDIR:-/tmp}/multica-test-go.XXXXXX")
BIN_DIR="$TEST_DIR/bin"
CALLS_FILE="$TEST_DIR/go-calls.log"
GORACE_FILE="$TEST_DIR/go-gorace.log"
OUTPUT_FILE="$TEST_DIR/output.log"

cleanup() {
  rm -rf "$TEST_DIR"
}
trap cleanup EXIT

mkdir -p "$BIN_DIR"
export MULTICA_TEST_GO_CALLS="$CALLS_FILE"
export MULTICA_TEST_GO_GORACE="$GORACE_FILE"
: >"$CALLS_FILE"
: >"$GORACE_FILE"

cat >"$BIN_DIR/go" <<'FAKE'
#!/usr/bin/env bash
set -eu

case "${1:-}" in
  list)
    if [ "$#" -ne 2 ] || [ "$2" != "./..." ]; then
      echo "unexpected go list arguments: $*" >&2
      exit 2
    fi
    printf '%s\n' \
      github.com/multica-ai/multica/server \
      github.com/multica-ai/multica/server/cmd/migrate \
      github.com/multica-ai/multica/server/internal/daemon \
      github.com/multica-ai/multica/server/internal/handler \
      github.com/multica-ai/multica/server/pkg/agent \
      github.com/multica-ai/multica/server/pkg/agent/internal/testutil
    ;;
  test)
    printf '%s\n' "$*" >>"$MULTICA_TEST_GO_CALLS"
    printf '%s\n' "${GORACE-<unset>}" >>"$MULTICA_TEST_GO_GORACE"
    for argument in "$@"; do
      if [ "$argument" = "${MULTICA_TEST_GO_FAIL_PACKAGE:-}" ]; then
        exit 23
      fi
    done
    ;;
  *)
    echo "unexpected go command: $*" >&2
    exit 2
    ;;
esac
FAKE
chmod 755 "$BIN_DIR/go"

regular_call='test -race github.com/multica-ai/multica/server github.com/multica-ai/multica/server/internal/daemon github.com/multica-ai/multica/server/internal/handler'
regular_only_call='test -race github.com/multica-ai/multica/server github.com/multica-ai/multica/server/internal/daemon'
handler_call='test -race ./internal/handler'
migration_call='test -race -parallel 2 ./cmd/migrate'
agent_call='test -race -p 2 -parallel 2 ./pkg/agent/...'

# $1: case label; $2: expected go calls, one per line. Clears both logs after.
expect_calls() {
  actual_calls=$(cat "$CALLS_FILE")
  if [ "$actual_calls" != "$2" ]; then
    echo "$1: unexpected go test calls:" >&2
    printf '%s\n' "$actual_calls" >&2
    exit 1
  fi
  : >"$CALLS_FILE"
  : >"$GORACE_FILE"
}

# $1: case label; $2: the GORACE every go test call must see. Clears the log.
expect_gorace() {
  while IFS= read -r actual; do
    if [ "$actual" != "$2" ]; then
      echo "$1: go test saw GORACE='$actual', want '$2'" >&2
      exit 1
    fi
  done <"$GORACE_FILE"
  if [ ! -s "$GORACE_FILE" ]; then
    echo "$1: go test was never called" >&2
    exit 1
  fi
  : >"$GORACE_FILE"
}

# $1: case label; the rest are arguments for test-go.sh. Asserts the usage
# exit status, the usage line, and that go was never invoked.
expect_usage_failure() {
  label=$1
  shift
  set +e
  PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" "$@" >"$OUTPUT_FILE" 2>&1
  status=$?
  set -e

  if [ "$status" -ne 2 ]; then
    echo "$label returned status $status, want 2" >&2
    cat "$OUTPUT_FILE" >&2
    exit 1
  fi
  if [ -s "$CALLS_FILE" ]; then
    echo "$label invoked go:" >&2
    cat "$CALLS_FILE" >&2
    exit 1
  fi
  if ! grep -q '^usage: .*test-go.sh \[--race\] \[--only regular|handler|migrate|agent\] \[--packages-file <path>\]$' "$OUTPUT_FILE"; then
    echo "$label did not print usage" >&2
    cat "$OUTPUT_FILE" >&2
    exit 1
  fi
}

PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race
expect_calls "--race" "$regular_call
$migration_call
$agent_call"

# CI runs each group on its own runner: regular leaves out internal/handler.
PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race --only regular
expect_calls "--only regular" "$regular_only_call"

PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --only regular
expect_calls "--only regular without race" "${regular_only_call/ -race/}"

PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race --only handler
expect_calls "--only handler" "$handler_call"

PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race --only migrate
expect_calls "--only migrate" "$migration_call"

# Race runs drop the race runtime's exit sleep, keeping any caller options.
(unset GORACE; PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race --only agent)
expect_gorace "--race GORACE" "atexit_sleep_ms=0"
expect_calls "--race GORACE" "$agent_call"

GORACE=halt_on_error=1 PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race --only agent
expect_gorace "--race GORACE with caller options" "halt_on_error=1 atexit_sleep_ms=0"
expect_calls "--race GORACE with caller options" "$agent_call"

(unset GORACE; PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --only agent)
expect_gorace "GORACE without race" "<unset>"
expect_calls "GORACE without race" "test -p 2 -parallel 2 ./pkg/agent/..."

# Option order must not matter: CI spells it one way, humans another.
PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --only agent --race
expect_calls "--only agent" "$agent_call"

set +e
MULTICA_TEST_GO_FAIL_PACKAGE=./cmd/migrate PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race
status=$?
set -e
if [ "$status" -ne 23 ]; then
  echo "migration failure returned status $status, want 23" >&2
  exit 1
fi
expect_calls "migration failure stops the suite" "$regular_call
$migration_call"

expect_usage_failure "unknown option" --unknown
expect_usage_failure "unknown --only scope" --only everything
expect_usage_failure "missing --only scope" --only
expect_usage_failure "missing --packages-file path" --packages-file

# --packages-file containing ALL runs the full group unchanged.
printf 'ALL\n' >"$TEST_DIR/all.txt"
PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race --only regular --packages-file "$TEST_DIR/all.txt"
expect_calls "--packages-file ALL" "$regular_only_call"

# --packages-file with a subset narrows regular/agent, skips unaffected migrate,
# and keeps the repo-wide SQL fence guard on handler.
printf '%s\n' \
  github.com/multica-ai/multica/server/internal/daemon \
  github.com/multica-ai/multica/server/pkg/agent \
  >"$TEST_DIR/subset.txt"

PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race --only regular --packages-file "$TEST_DIR/subset.txt"
expect_calls "--packages-file subset regular" "test -race github.com/multica-ai/multica/server/internal/daemon"

PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race --only agent --packages-file "$TEST_DIR/subset.txt"
expect_calls "--packages-file subset agent" "test -race -p 2 -parallel 2 github.com/multica-ai/multica/server/pkg/agent"

PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race --only handler --packages-file "$TEST_DIR/subset.txt"
expect_calls "--packages-file subset unaffected handler" "test -race -run ^TestWorkspaceScopedTablesHaveNoRawInserts$ ./internal/handler"

PATH="$BIN_DIR:$PATH" bash "$SCRIPT_DIR/test-go.sh" --race --only migrate --packages-file "$TEST_DIR/subset.txt"
expect_calls "--packages-file subset unaffected migrate" ""

echo "test-go.test.sh: PASS"
