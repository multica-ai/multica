#!/usr/bin/env bash
# Tests scripts/selfhost-wait.sh, the readiness wait behind `make selfhost` and
# `make selfhost-build`.
#
# When /health never answers, the script must tell a backend that is still
# starting (exit 0, grace message) from one whose container has stopped (exit 1
# with the log command), so automation on top of `make selfhost` does not carry
# on with a dead backend.
#
# Docker, curl and sleep are stubbed on PATH. The docker stub follows real
# `docker compose ps`: without `--all` it lists only running containers, so an
# exited backend is invisible to a query that leaves the flag out.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

stub_dir="$tmp_dir/bin"
mkdir -p "$stub_dir"

cat >"$stub_dir/docker" <<'STUB'
#!/usr/bin/env bash
set -uo pipefail
args=("$@")
sub=""
subidx=0
for ((i = 0; i < ${#args[@]}; i++)); do
  case "${args[i]}" in
  port | ps | logs)
    sub=${args[i]}
    subidx=$i
    break
    ;;
  esac
done
case "$sub" in
port)
  case "${args[subidx + 1]}" in
  backend) echo "127.0.0.1:${STUB_BACKEND_PORT}" ;;
  frontend) echo "127.0.0.1:3000" ;;
  esac
  ;;
ps)
  if [ "${STUB_PS_FAILS:-}" = 1 ]; then
    echo "unknown flag: --format" >&2
    exit 1
  fi
  all=false
  for arg in "${args[@]:subidx+1}"; do
    case "$arg" in -a | --all) all=true ;; esac
  done
  state=${STUB_BACKEND_STATE:-}
  case "$state" in
  '') ;;
  running | restarting | paused) echo "$state" ;;
  *) if [ "$all" = true ]; then echo "$state"; fi ;;
  esac
  ;;
esac
exit 0
STUB

cat >"$stub_dir/curl" <<'STUB'
#!/usr/bin/env bash
for arg in "$@"; do
  case "$arg" in
  http*) printf '%s\n' "$arg" >>"$STUB_CURL_LOG" ;;
  esac
done
if [ "${STUB_HEALTHY:-}" = 1 ]; then exit 0; fi
exit 7
STUB

cat >"$stub_dir/sleep" <<'STUB'
#!/usr/bin/env bash
exit 0
STUB

chmod +x "$stub_dir/docker" "$stub_dir/curl" "$stub_dir/sleep"

curl_log="$tmp_dir/curl.log"
out="$tmp_dir/out"
err="$tmp_dir/err"
status=0

# run_wait <mode> [VAR=value ...]
run_wait() {
  local mode=$1
  shift
  : >"$curl_log"
  status=0
  env -u COMPOSE PATH="$stub_dir:$PATH" STUB_CURL_LOG="$curl_log" STUB_BACKEND_PORT=9100 "$@" \
    bash scripts/selfhost-wait.sh "$mode" >"$out" 2>"$err" || status=$?
}

fail() {
  echo "[$1] $2"
  echo "--- exit status: $status"
  echo "--- stdout:"
  cat "$out"
  echo "--- stderr:"
  cat "$err"
  exit 1
}

expect_status() {
  if [ "$status" != "$2" ]; then fail "$1" "expected exit $2, got $status"; fi
}

expect_output() {
  if ! grep -Fq -- "$2" "$out" "$err"; then fail "$1" "missing output: $2"; fi
}

expect_no_output() {
  if grep -Fq -- "$2" "$out" "$err"; then fail "$1" "unexpected output: $2"; fi
}

# Healthy backend: success summary on the port Compose published.
run_wait official STUB_HEALTHY=1 STUB_BACKEND_STATE=running
expect_status healthy 0
expect_output healthy "✓ Multica is running!"
expect_output healthy "Backend:  http://localhost:9100"

# Running but not yet healthy: keep the grace path for a slow start, and keep
# probing the published port.
run_wait official STUB_BACKEND_STATE=running
expect_status 'slow start' 0
expect_output 'slow start' "Services are still starting"
if [ "$(sed -n 1p "$curl_log")" != "http://localhost:9100/health" ]; then
  fail 'slow start' "probed $(sed -n 1p "$curl_log") instead of the published port 9100"
fi

# Stopped backend: fail with the backend log command. `exited` only shows up
# with `ps --all`, and `restarting` is what a crashing backend looks like under
# the compose file's `restart: unless-stopped`.
for state in exited dead restarting; do
  run_wait official STUB_BACKEND_STATE="$state"
  expect_status "$state" 1
  expect_output "$state" "state: $state"
  expect_output "$state" "docker compose -f docker-compose.selfhost.yml logs backend"
  expect_no_output "$state" "Services are still starting"
done

# The build mode names both compose files in the log command.
run_wait build STUB_BACKEND_STATE=exited
expect_status 'build exited' 1
expect_output 'build exited' "docker compose -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml logs backend"

# When the state is unknown — Compose cannot answer or lists no backend — the
# script cannot confirm a failure, so it keeps the grace path.
run_wait official STUB_PS_FAILS=1 STUB_BACKEND_STATE=exited
expect_status 'state query fails' 0
expect_output 'state query fails' "Services are still starting"

run_wait official
expect_status 'no backend container' 0
expect_output 'no backend container' "Services are still starting"

echo "selfhost-wait tests passed"
