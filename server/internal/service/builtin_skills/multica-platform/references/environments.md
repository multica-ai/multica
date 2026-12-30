# Local environments

An environment is a dev server or app that runs for an issue and is listed in
the issue sidebar's **Environments** section. It comes from one of two places:

- **Declared**: the repository describes it in `.multica/environments.toml`,
  and `multica env start <name>` starts it under the daemon. The daemon keeps
  its log, keeps it running after your run ends, stops it at its TTL, and lets
  members stop, restart and read its logs from the sidebar.
- **Detected**: any process listening on a TCP port whose working directory is
  inside an issue run's directory, seen on two scans about 30 seconds apart.
  Members can only stop it; there is no log and no restart.

Both work on macOS and Linux only. A `localhost` URL opens only on the machine
running it. The person who runs the daemon can set `MULTICA_ENV_PUBLIC_HOST` to
a hostname or IP address that members reach over a LAN or VPN; `localhost` URLs
are then reported with that host. Such a link opens only if the server listens
on the network (`npx vite --host`, for example), and then for anyone who can
reach the machine, with no Multica sign-in. Do not expose a server that way
unless the task asks for it. From inside the run, keep using `localhost:<port>`.

## CLI

```bash
multica env start <name>          # waits until ready, prints the URL
multica env start <name> --wait=false
multica env list --output json
multica env stop <name>
```

These need the run's `MULTICA_DAEMON_PORT` and `MULTICA_TOKEN`, so they work
only inside a run. Run `start` from inside the checkout: it looks for
`.multica/environments.toml` in the current directory and its parents, up to
the run's directory. Environments belong to the issue, so a later run can
list and stop what an earlier run started.

`start` reuses a running environment only when the issue, the machine, the
name and the checkout all match. From a different checkout, the same name
starts a second instance on its own ports, not the service an earlier run
started; run `multica env list --output json` first and use the running one's
URL when that is what you need. With several instances under one name,
`multica env stop <name>` stops one of them, whichever it finds first.

Each environment's processes stop with it, even when another environment
talks to them. Put servers that must keep running together, such as a web app
and its API, in one environment (see the recipes).

`start` fails, and prints the last lines of the log, when the start command
exits before it is ready. When it is still not ready after 10 minutes, `start`
returns with the environment still starting; read the log path it printed.

## Writing `.multica/environments.toml`

Put the file at the repository root, and commit it on the branch runs check
out. The sidebar's start menu only finds it at the root of a repository checked
out into the run's `workdir`, or one directory below that root, and skips a
file that does not parse; `multica env start` reports the parse error.

```toml
[environments.web]                  # name: a-z 0-9 - _, at most 40, starts with a letter or digit
label = "Web app"                   # optional; shown in the sidebar
start = "npm ci && npx vite --port $MULTICA_PORT --strictPort"   # required
# url = "http://localhost:$MULTICA_PORT"   # the default; url = "" for no URL
# ready = "http://localhost:$MULTICA_PORT/health"   # defaults to url
# stop = "docker compose down"      # optional; runs before the processes are signalled
ttl = "24h"                         # 1m to 168h, default 24h
```

| Field | Contract |
|---|---|
| `start` | Run with `/bin/sh -c` from the directory that holds `.multica/`, as the leader of a new process group. The environment lives as long as any process in that group does, and stopping it signals that group. A command that hands its work to something outside the group, such as `docker compose up -d`, a system service, or `setsid`, ends the environment as `exited` at once, and stopping it would not reach that work. |
| `url` | Where a member opens it. `$MULTICA_PORT` and `$MULTICA_HOST` (or `${...}`) are substituted; no other variable or arithmetic is. Write `localhost` for the host: the daemon replaces it when a public host is set, and older daemons do not know `$MULTICA_HOST`. Any other host is kept. Set `url = ""` for a worker or a desktop app. |
| `ready` | Polled once a second until it answers with any status below 500 (a 404 counts). Defaults to `url` on `localhost`, whatever the public host. With no `ready` and no `url`, the environment is running as soon as `start` launches. |
| `stop` | Run with the same directory and variables, with a one-minute limit. Afterwards the process group gets `SIGTERM`, then `SIGKILL` 10 seconds later. Needed whenever `start` creates something the process group does not own, such as containers. |
| `ttl` | A Go duration: `30m`, `8h`, `168h`. `7d` is rejected. |

The start and stop commands receive:

- `MULTICA_PORT`: the first of ten free ports reserved for this environment,
  `MULTICA_PORT` through `MULTICA_PORT+9`. Never hard-code a port: parallel
  runs on one machine must not collide. Derive extra ports in the shell, for
  example `API_PORT=$((MULTICA_PORT + 1))`.
- `MULTICA_ENVIRONMENT`: the environment's name.
- `MULTICA_HOST`: the host in the environment's URL, `localhost` unless the
  daemon has a public host. Use it for a dev server's allowed-hosts setting.
- The caller's `PATH`, and the daemon's other variables. No other
  `MULTICA_*` variable is passed, credentials included, so the environment
  cannot act as the run.

A run's checkout starts without installed dependencies. Install them in `start`
(`npm ci && ...`); the 10-minute readiness window includes that time.

Output goes to a log file on the machine, and members can read its last 500
lines from the sidebar. Do not print secrets in it.

### Recipes

```toml
# Next.js
[environments.web]
label = "Web app"
start = "npm ci && npx next dev --port $MULTICA_PORT"

# An API that reads PORT and serves a health check
[environments.api]
label = "API"
start = "npm ci && PORT=$MULTICA_PORT npm start"
ready = "http://localhost:$MULTICA_PORT/healthz"

# Web app plus its API, on two ports of one block
[environments.app]
label = "Web + API"
start = """
API_PORT=$((MULTICA_PORT + 1))
(cd api && npm ci && PORT=$API_PORT npm start) &
cd web && npm ci && VITE_API_URL=http://localhost:$API_PORT npx vite --port $MULTICA_PORT --strictPort
"""

# docker compose: stays in the foreground, and the project name keeps runs apart.
# compose.yaml maps the port with "${MULTICA_PORT:-3000}:3000".
[environments.stack]
label = "Full stack"
start = "docker compose -p env-$MULTICA_PORT up --build"
stop = "docker compose -p env-$MULTICA_PORT down"
```

## Boundaries

- Adding or changing `.multica/environments.toml` is a repository change.
  Make it when the task asks for it, and ship it like any other change.
- After writing one, verify it: `multica env start <name>` from the checkout,
  open the URL or `ready` endpoint, read the log, then `multica env stop <name>`
  unless the user wants it kept running.
- Do not start environments to test something you can test inside your own
  run. Each one holds ports and keeps running until its TTL.

## Report back when work ends

A run ends when its turn ends, so a build, test suite or deploy that takes
longer than the turn needs someone to come back for it. Do not set a timer
and check again: hand the end itself to a wakeup.

```bash
# The daemon runs the command past this run and wakes the issue when it ends.
multica issue wakeup create <issue> --until-exit --timeout 45m \
  --instruction-file ./instruction.md -- make test
# The same for a chat turn.
multica chat wakeup create --title "Nightly build" --instruction "Report the result" \
  --until-exit --timeout 2h -- ./scripts/build.sh
# A hook outside the run (CI step, deploy script) reports with a token.
multica issue wakeup create <issue> --until-callback \
  --callback-token-file ./callback.token --callback-label "staging deploy" \
  --instruction-file ./instruction.md
```

- `--until-exit -- CMD ARGS` runs the command in the current directory on the
  run's machine, under the daemon, with your `PATH`. Its output goes to a log
  the daemon keeps for a week. When it ends, the woken run gets the exit code
  (0 is success on every OS), or the POSIX signal that killed it, or
  `timed_out` when `--timeout` (default 1h) stopped it, plus the last 4 KB of
  the log and its path. Windows NTSTATUS codes such as `0xC000013A` are shown
  as they are. A daemon restart while the command runs reports `lost`.
- `--until-callback` writes a single-use token to `--callback-token-file`
  (mode 0600; it is never printed). Pass the file or its contents to the
  hook, which calls `multica wakeup callback --token-file <file>
  [--exit-code N] [--summary ...] [--log-file ...]`, or posts JSON to
  `/api/wakeups/callback` with the token as a Bearer credential. A second
  call is refused, as is any call after the wakeup ended or passed its
  deadline.
- Both fire once. Without `--expires-in`, the wakeup waits for the timeout
  plus 10 minutes (`--until-exit`) or 24 hours (`--until-callback`), and wakes
  you at that deadline if no report came. A callback wakeup cannot be edited
  or turned on again; create a new one.
- Verify what the outcome says before reporting it: an exit code is a fact
  about the command, not proof the work is right.

## Report back from another agent

When you hand work to another agent on another issue and need its result,
wait for its report instead of a timer, a status change or its run ending:
a status says nothing about the outcome, and a run can end mid-task.

```bash
# On your issue: prints the report ID; wakes you when the delegate reports.
multica issue wakeup create <your-issue> --until-report <delegated-issue> \
  --instruction-file ./instruction.md
# From a chat turn.
multica chat wakeup create --title "Data fix" --instruction "Read the report" \
  --until-report <delegated-issue>
# The delegate, from a run on the delegated issue.
multica report-back <report-id> --status done --summary-file ./report.md
```

- The delegate's runs on that issue carry a `[Report-back pending]` block with
  the report ID and command. Only an agent working on the issue (its recorded
  assignee or the current agent assignee) may report; anyone else is refused.
  Report before handing the issue to a person or closing it.
- `--status done|blocked|needs-decision` is the final report: it wakes the
  waiter at once and a second one is refused. `--status progress` adds a note
  and wakes nobody; the waiter reads notes with `multica report-back get <id>`.
- No deadline: leave out `--expires-in` (a chat wait defaults to a year). The
  wait also ends with one wake if the issue closes without a report, once no
  run on it is still active, or if it is deleted.
- A watchdog covers a delegate that stops. Every `--watchdog` interval
  (default 1h, `off` to turn it off) the platform checks the issue. If within
  `--activity-window` (default twice the interval) a run was active, queued
  or ended there, the delegate had its own wakeup there, a comment arrived,
  or a sub-issue had a run, it extends quietly and starts no run. Otherwise it
  wakes you once with `outcome=no_report_stalled` and the facts (status,
  assignee, runs, last comment). The wait stays open: nudge the delegate, then
  `multica report-back watchdog <id> [--every D] [--activity-window D]` arms
  it again. After 14 days of quiet extensions it wakes you once.
- Pick the interval by the job: the default for quick asks, 6h to 1d for long
  builds. A report wakeup cannot be updated or re-enabled; create a new one.
