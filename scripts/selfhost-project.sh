#!/usr/bin/env bash
# Keeps self-host checkouts from sharing one Docker Compose project (#7967).
#
# docker-compose.selfhost.yml pins `name: multica`, so every checkout that runs
# it lands in the same project: one postgres container, one pgdata volume. A
# second checkout with its own POSTGRES_PASSWORD then recreates the first
# checkout's database container and the first backend stops authenticating.
#
# Compose already lets COMPOSE_PROJECT_NAME (shell or .env) outrank `name:`,
# so existing installs keep `multica` and nothing about their volumes changes.
# This script only decides when a checkout needs its own name and refuses to
# touch a project another checkout owns.
#
#   selfhost-project.sh name            Print the project name Compose will use here.
#   selfhost-project.sh assign make|installer
#                                       Run right after writing a brand new .env.
#                                       Keeps `multica` when nothing else uses it;
#                                       otherwise appends a name derived from this
#                                       checkout's path to .env and explains why.
#                                       For `make`, exits 1 when the `multica`
#                                       stack is running, so ports can be changed
#                                       before anything starts.
#   selfhost-project.sh check           Exit 1 if the project's containers were
#                                       created from a different directory.
#
# Ownership comes from the com.docker.compose.project.working_dir label Compose
# puts on every container. Volumes carry no such label, so `check` cannot tell
# whose leftover volume it is and lets it through; `assign` treats one as
# taken, because a fresh .env has a fresh password the old data would reject.
set -euo pipefail

DEFAULT_PROJECT=multica
DOCKER=${DOCKER:-docker}
ENV_FILE_PATH=${SELFHOST_ENV_FILE:-.env}

# Same precedence as Compose: environment, then the env file, then `name:`.
resolve_name() {
  local name=${COMPOSE_PROJECT_NAME:-}
  if [ -z "$name" ] && [ -f "$ENV_FILE_PATH" ]; then
    name=$(sed -n 's/^[[:space:]]*COMPOSE_PROJECT_NAME[[:space:]]*=[[:space:]]*//p' "$ENV_FILE_PATH" | tail -n 1)
    # Like Compose: drop CR, an inline " # comment", trailing blanks, quotes.
    name=$(printf '%s' "$name" | tr -d '\r' | sed -E 's/[[:space:]]+#.*$//; s/[[:space:]]+$//')
    name=${name#[\"\']}
    name=${name%[\"\']}
  fi
  printf '%s\n' "${name:-$DEFAULT_PROJECT}"
}

checkout_dir() {
  pwd -P
}

canonical_dir() {
  if [ -d "$1" ]; then (cd "$1" && pwd -P); else printf '%s\n' "$1"; fi
}

# Directories that own containers in project $1, one per line. Extra docker ps
# filters (e.g. status=running) may follow.
owner_dirs() {
  local project=$1
  shift
  "$DOCKER" ps -a --filter "label=com.docker.compose.project=$project" "$@" \
    --format '{{.Label "com.docker.compose.project.working_dir"}}' 2>/dev/null |
    tr -d '\r' | sed '/^$/d' | sort -u
}

project_volumes() {
  "$DOCKER" volume ls -q --filter "label=com.docker.compose.project=$1" 2>/dev/null | tr -d '\r' | sed '/^$/d'
}

foreign_owner() {
  local project=$1 here dir
  here=$(checkout_dir)
  while IFS= read -r dir; do
    [ -n "$dir" ] || continue
    if [ "$(canonical_dir "$dir")" != "$here" ]; then
      printf '%s\n' "$dir"
      return 0
    fi
  done < <(owner_dirs "$project")
  return 1
}

derived_name() {
  local here slug sum
  here=$(checkout_dir)
  slug=$(basename "$here" | tr '[:upper:]' '[:lower:]' | tr -c 'a-z0-9\n' '-' | sed 's/--*/-/g; s/^-//; s/-$//' | cut -c1-30)
  sum=$(printf '%s' "$here" | cksum | awk '{ printf "%08x", $1 }')
  printf '%s-%s-%s\n' "$DEFAULT_PROJECT" "${slug:-checkout}" "$sum"
}

assign() {
  local source=$1 owner volumes name
  # An explicit COMPOSE_PROJECT_NAME in the environment already wins.
  [ -z "${COMPOSE_PROJECT_NAME:-}" ] || return 0
  owner=$(foreign_owner "$DEFAULT_PROJECT") || owner=""
  volumes=$(project_volumes "$DEFAULT_PROJECT" | tr '\n' ' ') || volumes=""
  [ -n "$owner" ] || [ -n "$volumes" ] || return 0

  name=$(derived_name)
  printf '\n# Set by %s: the "multica" Compose project was already in use.\nCOMPOSE_PROJECT_NAME=%s\n' "$source" "$name" >>"$ENV_FILE_PATH"

  if [ -n "$owner" ]; then
    echo "==> Another checkout's self-host stack already uses the 'multica' Compose project:"
    echo "      $owner"
  else
    echo "==> Docker already has volumes from an earlier 'multica' Compose stack:"
    echo "      $volumes"
    echo "    They may hold data from an install whose .env is gone, and are left untouched."
    echo "    To use that data instead, stop this stack, put back the .env that created"
    echo "    those volumes, and start again."
  fi
  echo "    This checkout gets its own project, '$name' (saved in .env),"
  echo "    which starts with an empty database and uploads volume."

  if [ "$source" = make ] && [ -n "$(owner_dirs "$DEFAULT_PROJECT" --filter status=running)" ]; then
    echo ""
    echo "The 'multica' stack is running, and both stacks publish PORT (default 8080)"
    echo "and FRONTEND_PORT (default 3000). Set free values for both in .env, then run"
    echo "the same make command again."
    return 1
  fi
}

# Neutral for start and stop: the caller refuses either way.
suggest_fix() {
  local project=$1 owner=$2 gone=""
  [ -d "$owner" ] || gone=" (no longer exists)"
  cat >&2 <<EOF
Docker Compose project '$project' belongs to the self-host stack created from:
  $owner$gone
Not touching it from $(checkout_dir).

If this checkout was moved or renamed from there, take the stack over; its
database and uploads stay in place:
  docker compose -p $project -f docker-compose.selfhost.yml down
That removes the old containers but keeps the volumes. Then run the command again.

Otherwise manage that stack from its own directory, or give this checkout its
own project by adding this line to .env:
  COMPOSE_PROJECT_NAME=$(derived_name)
A new project starts with an empty database and uploads volume. While the other
stack runs, also set free PORT and FRONTEND_PORT values in .env.
EOF
}

cmd=${1:-}
case "$cmd" in
name)
  resolve_name
  ;;
assign)
  case "${2:-}" in
  make | installer) assign "$2" ;;
  *)
    echo "usage: $0 assign make|installer" >&2
    exit 2
    ;;
  esac
  ;;
check)
  project=$(resolve_name)
  if owner=$(foreign_owner "$project"); then
    suggest_fix "$project" "$owner"
    exit 1
  fi
  ;;
*)
  echo "usage: $0 name|assign|check" >&2
  exit 2
  ;;
esac
