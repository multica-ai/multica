# CLI and Agent Daemon Guide

The `multica` CLI connects your local machine to Multica. It handles authentication, workspace management, issue tracking, and runs the agent daemon that executes AI tasks locally.

## Installation

### Homebrew (macOS/Linux)

```bash
brew install multica-ai/tap/multica
```

### Build from Source

```bash
git clone https://github.com/multica-ai/multica.git
cd multica
make build
cp server/bin/multica /usr/local/bin/multica
```

### Update

```bash
brew upgrade multica-ai/tap/multica
```

For install script or manual installs, use:

```bash
multica update
```

`multica update` uses GitHub Releases by default. It reads the latest version and
downloads the CLI from `github.com`, without calling the GitHub API, so it needs no
token and is not subject to the API rate limit. Self-hosted installations can
point the CLI at a GitHub Releases-compatible metadata mirror and an artifact
mirror without changing the command. To let a daemon poll that source, also
enable self-update explicitly because self-hosted auto-update is disabled by
default:

```bash
export MULTICA_RELEASE_API_BASE_URL=https://updates.example/api
export MULTICA_RELEASE_DOWNLOAD_BASE_URL=https://updates.example/releases/download
export MULTICA_DAEMON_AUTO_UPDATE=true
multica update
```

The metadata mirror must serve `/repos/multica-ai/multica/releases/latest` and
`/repos/multica-ai/multica/releases/tags/<tag>`. The artifact mirror must serve
`/<tag>/<asset-name>` and preserve the published `checksums.txt` contents.
When only `MULTICA_RELEASE_DOWNLOAD_BASE_URL` is set, the CLI still reads the latest
version from `github.com`. If your network allows `api.github.com` but not
`github.com`, also set `MULTICA_RELEASE_API_BASE_URL=https://api.github.com`.

## Quick Start

```bash
# Connect to Multica Cloud
multica setup
```

For a [self-hosted server](#self-hosted-server), use `multica setup self-host`. Both commands save the server and web app addresses, sign you in, and start the daemon. Add `--remote` if you need to sign in from another device.

If the profile already has both addresses and the daemon is stopped, you can sign in and start it separately.

```bash
# 1. Authenticate (opens browser for login)
multica login

# 2. Start the agent daemon
multica daemon start

# 3. Done — agents in your watched workspaces can now execute tasks on your machine
```

`multica login` automatically discovers all workspaces you belong to and adds them to the daemon watch list.

## Authentication

### Browser Login

```bash
multica login
```

For a new profile, start with [Setup](#setup). Once the server and web app addresses are configured, `multica login` opens your browser for OAuth authentication, creates a 90-day personal access token, and discovers your workspaces.

To override the callback host that the browser redirects back to, pass `--callback-host <host>` (also supported by `multica setup`): `localhost` or `127.0.0.1` by default, or an RFC 1918 LAN IPv4 address when a self-hosted server sets `ALLOW_PRIVATE_CLI_CALLBACK=true`. Over SSH on a self-hosted server machine whose app URL is a private LAN IPv4 and where `ALLOW_PRIVATE_CLI_CALLBACK=true` is enabled, `multica login` automatically calls back on the server's LAN IPv4 without needing `--callback-host`, an SSH tunnel, or `--remote`.

### Remote Login (no browser on this machine)

```bash
multica login --remote
```

For SSH sessions, containers, and cloud VMs, where the browser cannot reach a localhost callback. The CLI prints a URL; open it in a browser on any device, sign in, approve, and paste the one-time code the page shows back into the terminal. The code is bound to a PKCE challenge from that CLI run, so only that CLI can redeem it; it works once and expires after 5 minutes. `multica setup` accepts `--remote` too.

### Token Login

```bash
multica login --token <mul_...>
```

Authenticate using a personal access token directly. Useful for headless environments. Pass `--token=` with an empty value to be prompted interactively (so the token never lands in shell history).

### Check Status

```bash
multica auth status
```

Shows your current server and user when the token can be verified. On self-hosted servers that report a build version (`server_version` in `/api/config`), the `Server:` line appends that version and prints a warning to stderr when the CLI is a newer release than the server (commands that require newer server features also name both versions in their update-the-server errors). If verification fails, check the reported error before signing in again.

### Logout

```bash
multica auth logout
```

Removes the stored authentication token.

## Agent Daemon

The daemon is the local agent runtime. It detects available AI CLIs on your machine, registers them with the Multica server, and executes tasks when agents are assigned work.

### Start

```bash
multica daemon start
```

By default, the daemon runs in the background and writes its log into the state
directory of the profile it was started with — **not always `~/.multica/`**:

| Profile | State directory |
| --- | --- |
| Default (no `--profile`) | `~/.multica/` |
| Named (`--profile <name>`) | `~/.multica/profiles/<name>/` |

That directory holds `daemon.log` (the log), `daemon.pid` (the background
daemon's PID), and `daemon.err.log` (raw crash output; near-empty on a healthy
daemon, since normal logging goes to `daemon.log`).

The Desktop app runs its own named profile, so on a machine that has ever run
both, `~/.multica/daemon.log` and `~/.multica/profiles/<name>/daemon.log` both
exist and both read as plausible logs — only one is being written to. Don't
guess: `multica daemon logs` prints the absolute path it resolved (see
[Logs](#logs)).

To run in the foreground (useful for debugging):

```bash
multica daemon start --foreground
```

#### Following a replaced binary

A CLI-launched daemon periodically compares its own compile-time version against
the `--version` output of the `multica` binary it would re-exec. When they differ
— `brew upgrade multica`, a re-download, a local `make build` — it waits for any
running task to finish, then restarts into the new binary. A running task is
never interrupted; if the daemon is busy the restart is deferred to the next
check, and `multica daemon status` shows why it's still on the old version.

On Linux the daemon replaces itself in place and keeps its process ID, so your
own systemd unit, wrapper script or container keeps running the new version
whatever its restart policy is.

This is separate from the GitHub self-update poller: disabling that does not stop
the daemon from following a binary you installed yourself. To turn it off:

```bash
MULTICA_DAEMON_AUTO_RELOAD=0 multica daemon start
# or
multica daemon start --no-auto-reload
# or persist it
multica config set disable_auto_reload true
```

Agent CLIs (codex, claude, ...) are handled differently: when one of them is
upgraded in place, the daemon re-probes its version and re-registers the runtime
**without restarting**, so subsequent tasks pick up the new CLI while Multica's
availability stays independent of a third party's release cadence.

Desktop-managed daemons ignore both, because the Desktop app owns its bundled
CLI's lifecycle.

### Boot autostart

Opt-in: only `multica daemon autostart enable` registers the profile's
daemon with the OS, so the machine brings it back after a reboot or re-login
— without that, every reboot takes the runtime offline and queued runs sit
unclaimed. `daemon start` never registers on its own: it prints a one-line
hint when nothing is registered, and otherwise stays out of the way.

| Platform | Mechanism | Where |
| --- | --- | --- |
| Windows | Per-user Run key | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, value `Multica` |
| macOS | launchd LaunchAgent | `~/Library/LaunchAgents/ai.multica.daemon.plist` (runs at login) |
| Linux | systemd user unit | `~/.config/systemd/user/multica-daemon.service`; without systemd, an XDG autostart entry under `~/.config/autostart/` |

Each entry runs `multica daemon start --foreground` for that profile — named
profiles get their own entry, so several daemons on one machine never collide.
Daemon settings are read from the profile's config (`multica config set ...`)
at start. On Windows, the daemon inherits the environment of the user signing
in. Add agent CLI directories to your Windows user `PATH` so the daemon can
find them at login. On macOS and Linux, registration captures `PATH` from the
shell and refreshes it when Multica rewrites the entry. Set other environment
variables in your user environment. On Linux, `enable` also tells
you (it does not run it for you) how to `loginctl enable-linger $USER` so a
headless machine starts the unit at boot rather than at first login.

```bash
multica daemon autostart enable         # the only thing that registers
multica daemon autostart status         # what is registered, and where
multica daemon autostart status --output json
multica daemon autostart disable        # remove the registration
```

Refresh: while an entry exists and carries Multica's ownership marker,
`daemon start` silently rewrites it so a moved executable (a Homebrew
upgrade, a self-update) heals. An entry at the same path that Multica did
not create — your own systemd unit, a hand-written LaunchAgent — is never
refreshed and never overwritten: `enable`/`disable` refuse it and say which
file is in the way, and the refresh is additionally skipped when the daemon
was launched by an external supervisor (systemd `INVOCATION_ID` for a unit
that is not ours).

`daemon stop` stops the daemon but keeps the registration — it says nothing
about the next boot; `autostart disable` is what turns that off. Disabling
never disturbs a running daemon: on Linux the wants link is removed while
the managed unit file stays (unlinked), so the current session keeps the
unit's restart policy across a binary update and only the next-login start
goes away; on macOS the plist is deleted without a `launchctl bootout`, so
the process launchd is supervising keeps running. Daemons started by the
Multica Desktop app are never registered or refreshed here: the app owns
that daemon's lifecycle through its own app-start daemon preference.

### Stop

```bash
multica daemon stop
```

If a local process holds the profile lock and the health endpoint is unavailable,
`multica daemon stop` exits with an error. After a shutdown request, the CLI
checks that the lock has been released before reporting that the daemon stopped.

If the daemon is unresponsive, `multica daemon stop --force` waits for a graceful
shutdown before forcing it to exit. On macOS and Linux, after a forced exit the
CLI tries to stop the agent process groups recorded for that daemon. If it cannot
confirm cleanup, it reports an error. After a crash, the daemon also checks for
leftover groups on startup before recovering tasks.

### Restart

To pick up changes to your shell environment, run `multica daemon restart` in
that shell with the same startup flags. For a named profile, pass the same
`--profile <name>` to each command. Check `multica daemon status --output json`
first and wait for active runs to finish. After restarting, check for a new
PID and a status of `running`. A failed login check leaves the existing daemon
running.

The machine owner can also [restart a supported online CLI daemon from Runtimes](https://multica.ai/docs/daemon-runtimes#restarting-cli).
That action waits for active runs and reloads the profile from disk. All
workspaces using that process briefly disconnect.

### Status

```bash
multica daemon status
multica daemon status --output json
```

Shows PID, uptime, detected agents (including why any detected agent was skipped), and watched workspaces.

If the health endpoint is unavailable while a local process holds the profile lock, `daemon status` reports that condition. JSON output adds `profile_lock_held: true` and keeps the existing `status` value for scripts.

### Logs

```bash
multica daemon logs              # Last 50 lines
multica daemon logs -f           # Follow (tail -f)
multica daemon logs -n 100       # Last 100 lines
multica daemon logs --profile staging
```

Every run first prints the absolute path it resolved, so you always know which
profile's log you are looking at:

```
$ multica daemon logs -n 100
Reading /Users/you/.multica/profiles/desktop-mbp/daemon.log (profile: desktop-mbp)
...
```

That line goes to stderr, before the tail starts — so it also shows up under
`-f`, and piping or redirecting the command still yields log content only:

```bash
multica daemon logs -n 500 | grep ERROR   # the path line is not in the pipe
```

Without `--profile`, the default profile's log is read. If it doesn't exist the
command says so and names the path it looked for, which is the fastest way to
find out that the daemon you care about is running on a different profile —
`multica daemon status --profile <name>` confirms which one is live.

### Garbage Collection

```bash
multica daemon gc --dry-run                    # Preview what would be reclaimed
multica daemon gc --artifacts-only             # Reclaim only regenerable caches
multica daemon gc --max-bytes 20GiB            # Override quota ceiling for this pass
multica daemon gc --output json
```

Reclaims disk space from daemon workspaces and repository caches on demand. When the daemon for the active profile is running (and `--workspaces-root` is not overridden to another root), the request is delegated to the live daemon so in-memory running-task and local-environment guards remain authoritative; when the daemon is stopped, GC runs directly against the workspaces root. `daemon gc` is unavailable inside a daemon-managed agent task.

### Managing Runtimes

```bash
multica runtime list
multica runtime rename <runtime-id> "Office Mac"            # Add --machine to relabel runtimes on the same machine
multica runtime concurrency <runtime-id> 2                  # Cap combined runs across all agents on this runtime (1–50)
multica runtime concurrency <runtime-id> none               # Remove the runtime-wide concurrency cap
multica runtime usage <runtime-id> --days 30
multica runtime activity <runtime-id>
multica runtime update <runtime-id> --target-version <version> --wait
```

`runtime concurrency` caps how many runs may be in progress at once across every agent bound to that runtime (unset by default; accepts `1`–`50` or `none`). Each agent's own concurrency limit and the daemon's `MULTICA_DAEMON_MAX_CONCURRENT_TASKS` cap still apply. Only the runtime owner or a workspace owner/admin can rename a runtime or change its concurrency limit; with `rename --machine`, in the current workspace non-admin owners relabel only their own runtimes on that machine while workspace owners/admins relabel every runtime on it.

### Supported Agents

The daemon auto-detects these AI CLIs on your PATH:

| CLI | Command | Description |
|-----|---------|-------------|
| [Claude Code](https://docs.anthropic.com/en/docs/claude-code) | `claude` | Anthropic's coding agent |
| [Antigravity CLI](https://antigravity.google/docs/cli-install) | `agy` | Google Antigravity CLI |
| [CodeBuddy Code](https://www.codebuddy.ai/docs/cli/quickstart) | `codebuddy` | Tencent CodeBuddy Code (reads `CODEBUDDY.md`, not `CLAUDE.md`) |
| [Huawei Cloud CodeArts](https://support.huaweicloud.com/usermanual-cli/codeartsagent_cli_0001.html) | `codearts` | Huawei Cloud coding agent (OpenCode-compatible JSON protocol) |
| [DevEco Code](https://gitcode.com/openharmony-sig/deveco-code) | `deveco` | OpenHarmony DevEco Code |
| [Codex](https://github.com/openai/codex) | `codex` | OpenAI's coding agent |
| [GitHub Copilot CLI](https://docs.github.com/en/copilot) | `copilot` | GitHub's coding agent (model routed by your GitHub entitlement) |
| OpenCode | `opencode` | Open-source coding agent |
| Muse Code | `muse` | Muse Session Protocol via `muse serve` |
| ZeroClaw | `zeroclaw` | ACP via `zeroclaw acp`; model is managed by ZeroClaw |
| [ZCode](https://zcode.z.ai/) | `zcode` / ZCode Desktop | Native NDJSON app-server, sessions, model discovery, thinking levels, MCP and yolo execution |
| OpenClaw | `openclaw` | Open-source coding agent |
| Hermes | `hermes` | Nous Research coding agent |
| [Pi](https://pi.dev/) | `pi` | Pi coding agent |
| Oh-My-Pi | `omp` | Oh-My-Pi coding agent (Pi fork) |
| [Cursor Agent](https://cursor.com/) | `cursor-agent` | Cursor's headless coding agent |
| Kimi | `kimi` | Moonshot coding agent |
| [Reasonix](https://github.com/esengine/DeepSeek-Reasonix) | `reasonix` | DeepSeek-focused ACP coding agent (run `reasonix setup` first) |
| Dim | `dim` | DimCode ACP coding agent (speaks the ACP protocol via `dim acp`) |
| [Devin CLI](https://docs.devin.ai/cli/quickstart) | `devin` | Version 3000.3.22+. Host-local ACP (`devin acp`), not cloud Devin VMs. Run `devin auth login` first. |
| Kiro CLI | `kiro-cli` | Kiro ACP coding agent |
| [Qoder CLI](https://docs.qoder.com/) | `qodercli` | Qoder ACP coding agent |
| [Qoder CN CLI](https://help.aliyun.com/en/lingma/qodercli-cn/product-overview/what-is-qoder-cli-cn) | `qoderclicn` | Qoder CN ACP coding agent |
| [Trae](https://docs.trae.cn/cli) | `traecli` | ByteDance TRAE CLI (ACP via `traecli acp serve`) |
| [Grok Build CLI](https://docs.x.ai/) | `grok` | xAI Grok Build CLI (ACP via `grok agent stdio`) |
| [Qwen Code](https://github.com/QwenLM/qwen-code) | `qwen` | Alibaba Qwen Code (`qwen -p` with stream-json) |
| [Amp](https://ampcode.com/docs/cli) | `amp` | Local `amp --execute --stream-json`; requires an access token in `AMP_API_KEY` for unattended execution. Model configuration selects an Amp mode. Managed MCP and live supplements are unsupported. |
| [Factory Droid](https://docs.factory.com/droid-exec/overview) | `droid` | Native CLI 1.8.0+, `droid exec` with stream-json; sign in or set `FACTORY_API_KEY`. Uses `--auto high`; Multica-managed MCP and live supplements are unsupported. |
| [QwenPaw](https://github.com/agentscope-ai/QwenPaw) | `qwenpaw` | QwenPaw ACP coding agent (ACP via `qwenpaw acp`; model is fixed by its own configuration) |
| [MiniMax Code](https://github.com/MiniMax-AI/minimax-code) | `mcode` | MiniMax Code ACP coding agent (ACP via `mcode acp`; supports model/thinking-effort selection and run steering on 0.7.4+) |
| [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness) | `dsh` | DeepSeek Harness (`dsh --profile multica --stdio`; requires the Multica runtime profile to be installed; reads AGENTS.md and .dsh/skills/) |

You need at least one installed. The daemon registers each detected CLI as an available runtime.

Pi and Oh-My-Pi require kernel support for process identity signalling to clean
up detached tools safely: on Linux, `pidfd_open` and `pidfd_send_signal` (kernel
5.3 or newer); on macOS, kernel-checked process identity signalling. Each run
checks these operations before launching the runtime. An unsupported or denied
probe operation, including one blocked by a sandbox, fails startup with a
compatibility error instead of allowing work to start without the required cleanup
capability. This is a capability check, not a kernel version check, and a passing
probe does not guarantee permission to signal every descendant process. Existing runs blocked by
unconfirmed cleanup still require inspection and a manual rerun; the startup check
does not clear those blocks or establish that earlier background processes exited.

### How It Works

1. In each watched workspace, the daemon registers a runtime for each supported CLI it detects on the computer. While running, it checks for newly installed tools every two minutes.
2. A WebSocket signal wakes the daemon to claim work across its runtimes in one batch. After a successful WebSocket claim with polling hints, the next safety poll normally follows in 2m30s–2m45s by default. Without that support, the fallback interval defaults to 30s. A new signal can wake the daemon earlier.
3. When a task arrives, it creates an isolated workspace directory, spawns the agent CLI, and streams results back
4. The daemon sends heartbeats (default: every 15s). If WebSocket acknowledgments stop, it sends heartbeats for the affected runtimes in HTTP batches. The server can lengthen the interval between HTTP rounds, but not shorten the configured interval.
5. On shutdown, all runtimes are deregistered

### Local Environments

The issue sidebar's **Environments** section lists the servers and desktop apps associated with an issue's runs, grouped by the machine they run on. A localhost URL opens only on that machine. The daemon reports environments in two ways:

- **Detected.** On macOS and Linux, any process listening on a TCP port whose working directory is inside a run's directory shows up. It has to be seen on two scans in a row, about 30 seconds apart, so short-lived test servers stay out. The agent CLIs themselves are ignored, and so are servers in a project's own local directory, which the user started.
- **Declared.** A repository can describe its environments in `.multica/environments.toml`. An agent starts one with `multica env start <name>`. The daemon then supervises it: the environment keeps running after the run ends and stops at its TTL. If it is still running when the daemon restarts, the new daemon process picks it back up.

```toml
[environments.web]
label = "Web app"
start = "pnpm dev --port $MULTICA_PORT"
# url defaults to http://localhost:$MULTICA_PORT; set url = "" when there is none
# ready = "http://localhost:$MULTICA_PORT/health"   # defaults to url
# stop = "docker compose down"                      # runs before the process group is signalled
ttl = "24h"                                         # 1m to 7d, default 24h
```

Each environment gets ten ports, `MULTICA_PORT` through `MULTICA_PORT+9`. Parallel runs therefore never collide. `start` runs with `/bin/sh -c` from the directory that holds `.multica/`, with the caller's `PATH`. The daemon's `MULTICA_*` credentials are not passed to it. Output goes to a log under `<workspaces root>/.environments/v1/`, and `multica env start` prints its path. The full log file stays on the machine; the daemon can send portions of it to the server for the sidebar, as described below.

```bash
multica env start web          # waits until the ready URL answers below 500, then prints the URL
multica env start web --wait=false
multica env list
multica env stop web
```

A declared environment's own servers are not listed a second time as detected ones. That includes servers its `start` command detaches into process groups of their own, as long as they stay in the session `start` runs in. When two environments from the same checkout share a server, such as one API, and the one that started it ends, the server passes to the other while it runs. When such an environment has no URL and one of its processes is a desktop app, the sidebar shows the environment as that app, and Desktop on the same machine can bring its window forward.

These commands use the running task's credential, so they work only inside a run. Environments belong to the issue, which means a later run on the same issue can list and stop what an earlier one started. Neither detected nor declared environments are supported on Windows yet.

#### Links other machines can open

Set `MULTICA_ENV_PUBLIC_HOST` in the daemon's environment to a hostname or IP address that members can reach over a LAN or VPN, and restart the daemon. Detected servers and declared URLs on `localhost` then link to that host; a declared URL on any other host, `127.0.0.1` included, stays as written. `start` and `stop` receive the host as `MULTICA_HOST`, and `url` and `ready` can use it as `$MULTICA_HOST`. Without `ready`, readiness is still checked on `localhost`.

These links bypass Multica, which checks neither sign-in nor issue access: anyone who can reach the machine can open the server. Use this only on a trusted network. It does not change what a server listens on, and the link of a server that listens only on localhost opens nowhere.

#### Sidebar controls

- **Declared environments:** use **+** to start an environment reported by the latest run on a machine, using that run's checkout. An environment's menu offers **Stop**, **Restart**, and **View logs**. Restart reads the repository's current declaration, so it needs the checkout and `.multica/environments.toml` to still exist.
- **Detected servers:** the menu offers **Stop**, with confirmation. They have no captured log or restart command.
- **Detected desktop apps:** Desktop on the same machine can bring their window forward. They cannot be stopped or restarted from the sidebar; declare the app as an environment to manage its lifecycle there.

Starting, stopping, or restarting requires a human workspace member who can access the issue and use the machine. The machine must be online and its daemon must support environment controls; an older daemon requires an update. Reading logs requires access to the issue, but not permission to control the machine. Sidebar actions work without an active agent run; the CLI commands above still require a run's credential.

#### Logs shared with the issue

**View logs** reads the last 500 lines, capped at 256 KiB per request, from a declared environment. While the environment is live, the dialog follows its output by requesting another tail about every five seconds. You can pause following, refresh, search, wrap, or copy the displayed output. Read the local file on the machine when you need the complete log.

A crashed declared environment also reports a short excerpt automatically: its last two non-empty log lines, each truncated to 240 characters. The sidebar can show that excerpt even when the machine is offline; a fresh log read needs the machine online.

The server applies secret redaction to uploaded log tails and crash excerpts before storing them. Log-read records are eligible for deletion after ten minutes and are removed by a sweeper that runs every minute. Crash excerpts are stored separately with the environment record, so that ten-minute cleanup does not remove them. Anyone with access to the issue can read the shared output; do not rely on redaction to make arbitrary application logs safe to share.

### Configuration

The daemon reads startup flags, environment variables, and [profile settings](#set-values), in that order of precedence.

| Setting | Flag | Env Variable | Default |
|---------|------|--------------|---------|
| Poll interval | `--poll-interval` | `MULTICA_DAEMON_POLL_INTERVAL` | `30s` (catch-up fallback; WebSocket wake signals deliver work sooner) |
| Healthy WebSocket claim poll upper bound | `--ws-claim-poll-interval` | `MULTICA_DAEMON_WS_CLAIM_POLL_INTERVAL` | `3m` (configured independently of `--poll-interval`; downward jitter makes the normal interval `2m30s`–`2m45s`, while old servers and uncertain claims retain the ordinary poll interval) |
| Heartbeat interval | `--heartbeat-interval` | `MULTICA_DAEMON_HEARTBEAT_INTERVAL` | `15s` |
| Daemon log level | — | `LOG_LEVEL` | `debug` (or persist per profile with `multica config set log_level <level>`; `LOG_LEVEL` takes precedence) |
| Daemon log max size (MB) | — | `MULTICA_DAEMON_LOG_MAX_SIZE_MB` | `20` (or persist per profile with `daemon_log_max_size_mb`) |
| Daemon log max backups | — | `MULTICA_DAEMON_LOG_MAX_BACKUPS` | `5` (or persist per profile with `daemon_log_max_backups`) |
| Daemon log max age (days) | — | `MULTICA_DAEMON_LOG_MAX_AGE_DAYS` | `30` (or persist per profile with `daemon_log_max_age_days`) |
| Agent timeout | `--agent-timeout` | `MULTICA_AGENT_TIMEOUT` | `0` (no cap; bounded by the watchdogs) |
| Agent idle watchdog | `--agent-idle-watchdog` | `MULTICA_AGENT_IDLE_WATCHDOG` | `2h` (`0` disables the daemon's idle and tool watchdogs). A Codex `clock.sleep` pauses the idle timer until the sleep finishes or reaches its announced end, capped at `12h` |
| Agent tool watchdog | `--agent-tool-watchdog` | `MULTICA_AGENT_TOOL_WATCHDOG` | same as the idle watchdog (`0` = never force-stop during a tool call) |
| Codex semantic inactivity timeout | `--codex-semantic-inactivity-timeout` | `MULTICA_CODEX_SEMANTIC_INACTIVITY_TIMEOUT` | Larger of the idle and tool budgets, or `10m` when the daemon watchdogs are off. During `clock.sleep`, Codex allows at least this long and waits until the announced end (capped at `12h`) plus up to `1m` |
| Codex first-turn no-progress timeout | — | `MULTICA_CODEX_FIRST_TURN_TIMEOUT` | `0` (checks a silent first turn every `60s`: ends it if Codex could not load its model catalog, never started the turn, or has stayed offline for `60s`; otherwise keeps waiting, including through numbered Codex retries such as `Reconnecting... 2/5`. The whole wait ends after `6m`). A positive value is a fixed limit |
| Codex handshake timeout | `--codex-handshake-timeout` | `MULTICA_CODEX_HANDSHAKE_TIMEOUT` | `30s`; `thread/start` and `thread/resume`: `60s` (an explicit value overrides both budgets globally) |
| [Codex user hooks](https://multica.ai/docs/daemon-runtimes#codex-hooks) | — | `MULTICA_CODEX_INHERIT_USER_HOOKS` | Off. `1` enables inheritance and `0` disables it, overriding the profile. Restart the daemon after changes. |
| Codex turn-interrupt timeout | — | `MULTICA_CODEX_TURN_INTERRUPT_TIMEOUT` | `2s` (bounded grace period for `turn/interrupt` acknowledgement and `turn/completed`; tune from the logged interrupt latency on unusually slow hosts) |
| OpenCode idle watchdog | — | `MULTICA_OPENCODE_IDLE_WATCHDOG` | `10m` (`0` falls back to the generic idle watchdog; cannot extend it) |
| Max concurrent tasks | `--max-concurrent-tasks` | `MULTICA_DAEMON_MAX_CONCURRENT_TASKS` | `20` |
| Auto-update | `--no-auto-update` | `MULTICA_DAEMON_AUTO_UPDATE` | `true` on Multica Cloud, `false` on self-hosted |
| Auto-update check interval | `--auto-update-interval` | `MULTICA_DAEMON_AUTO_UPDATE_INTERVAL` | `6h` |
| Auto-reload on binary change | `--no-auto-reload` | `MULTICA_DAEMON_AUTO_RELOAD` | `true` (restarts CLI-launched daemons when the on-disk `multica` version changes) |
| Daemon ID | `--daemon-id` | `MULTICA_DAEMON_ID` | Persistent UUID stored in `~/.multica/daemon.id` and shared across profiles |
| Device name | `--device-name` | `MULTICA_DAEMON_DEVICE_NAME` | hostname |
| Runtime name | `--runtime-name` | `MULTICA_AGENT_RUNTIME_NAME` | `Local Agent` |
| [Environment link host](#links-other-machines-can-open) | — | `MULTICA_ENV_PUBLIC_HOST` | `localhost` |
| Workspaces root | `--workspaces-root` | `MULTICA_WORKSPACES_ROOT` | `~/multica_workspaces` (dedicated directory used only by the daemon; once started, `multica` commands under this root are refused) |
| GC enabled | — | `MULTICA_GC_ENABLED` | `true` (set `false`/`0` to disable) |
| GC scan interval | — | `MULTICA_GC_INTERVAL` | `2h` |
| GC TTL (terminal issues, archived chats, doc discussions, merged branches) | — | `MULTICA_GC_TTL` | `24h` |
| GC completed-task TTL (issue tasks) | — | `MULTICA_GC_COMPLETED_TASK_TTL` | `14d` (set `0` to disable) |
| GC unchanged-checkout TTL (open issues) | — | `MULTICA_GC_UNCHANGED_CHECKOUT_TTL` | `24h` (set `0` to disable) |
| GC idle-chat-checkout TTL (active chats) | — | `MULTICA_GC_IDLE_CHAT_CHECKOUT_TTL` | `7d` (set `0` to disable) |
| GC orphan TTL (no `.gc_meta.json`) | — | `MULTICA_GC_ORPHAN_TTL` | `72h` |
| GC artifact TTL (completed tasks) | — | `MULTICA_GC_ARTIFACT_TTL` | `12h` (set `0` to disable) |
| GC artifact patterns | — | `MULTICA_GC_ARTIFACT_PATTERNS` | `node_modules,.next,.turbo,dist,build,out,.vite,.cache,.nuxt,.svelte-kit,coverage,.parcel-cache,.pnpm-store,target,.venv,venv,__pycache__,.pytest_cache,.mypy_cache,.ruff_cache,.tox,DerivedData,Pods,.gradle,.dart_tool,.build` |
| GC disk quota ceiling (`WorkspacesRoot`) | — | `MULTICA_GC_MAX_BYTES` | `50GiB` (accepts bytes or `KB`/`KiB`/`MB`/`MiB`/`GB`/`GiB`/`TB`/`TiB`; `0` disables) |
| GC shared Go build cache cap (`~/.multica/cache/go-build`) | — | `MULTICA_GC_GO_CACHE_MAX_BYTES` | `20GiB` (`0` leaves runs on your own `GOCACHE`) |
| GC low-disk cleanup watermark | — | `MULTICA_GC_DISK_LOW_WATERMARK` | `30GiB` (capped at 15% of volume, never below `MULTICA_GC_DISK_CRITICAL_WATERMARK`; `0` disables) |
| GC critical-disk claim pause watermark | — | `MULTICA_GC_DISK_CRITICAL_WATERMARK` | `5GiB` (default capped at 10% of volume; explicit values apply as set; `0` disables) |
| GC repo cache TTL (`.repos`) | — | `MULTICA_GC_REPO_TTL` | `720h` (30d; set `0` to disable) |
| GC repo maintenance | — | `MULTICA_GC_REPO_MAINTENANCE_ENABLED` | `true` (set `false`/`0` to disable heavy Git maintenance only) |
| GC repo maintenance prune age | — | `MULTICA_GC_REPO_PRUNE_AGE` | `7d` |
| Repo cache partial clone (`--filter=blob:none`) | — | `MULTICA_REPO_PARTIAL_CLONE` | `true` (auto-falls back to full clone when unsupported) |
| GC Codex session TTL (`~/.codex/multica-sessions/`) | — | `MULTICA_GC_CODEX_SESSION_TTL` | `336h` (14d; set `0` to disable) |
| GC Claude orphan transcript TTL (`~/.claude/projects/`) | — | `MULTICA_GC_CLAUDE_SESSION_TTL` | `336h` (14d; set `0` to disable) |
| GC Hermes memory TTL (per-agent `memories/`) | — | `MULTICA_GC_HERMES_MEMORY_TTL` | `2160h` (90d; set `0` to disable) |
| GC Hermes session TTL (per-conversation `state.db`) | — | `MULTICA_GC_HERMES_SESSION_TTL` | `336h` (14d; set `0` to disable) |
| GC task temp legacy TTL (pre-lock `multica-task-*`) | — | `MULTICA_GC_TASK_TEMP_LEGACY_TTL` | `0` (disabled; set a duration to opt in) |
| Extra TLS CA bundle | — | `MULTICA_CA_BUNDLE` | empty (PEM file of extra CAs trusted in addition to the system store for CLI and daemon API TLS; on Windows and macOS `SSL_CERT_FILE` is trusted too; forwarded into agent runs) |

#### Workspace garbage collection

The daemon periodically scans `MULTICA_WORKSPACES_ROOT` for cleanup. The active-directory guard uses the resolved path so a symlink or Windows junction and its target share the same guard.

- **Full task cleanup** — for issues in the `done` or `closed` category and archived chats, `MULTICA_GC_TTL` runs from the issue's or chat's last update. For doc discussions, it runs from the end of the last run.
- **Merged branches** — on open issues, the same TTL runs from task completion, not the merge. The daemon can remove the whole task directory if at least one checkout has merged into the remote default branch, the others are merged or unchanged, and `workdir/` has no other non-hidden entries. Otherwise, it can still remove individual eligible checkouts.
- **Unchanged & idle checkout reclamation** — on open issues, clean read-only `workdir/<repo>` checkouts (no uncommitted edits, untracked non-ignored files, or unpushed commits) are removed after `MULTICA_GC_UNCHANGED_CHECKOUT_TTL` (`24h` default) while keeping `logs/` and `output/`. For active chat sessions, clean pushed `workdir/<repo>` checkouts are removed after `MULTICA_GC_IDLE_CHAT_CHECKOUT_TTL` (`7d` default) while preserving chat metadata and history; a subsequent turn re-checks out on demand.
- **Completed-task retention bound** — `MULTICA_GC_COMPLETED_TASK_TTL` fully removes an inactive issue task once its `.gc_meta.json` `completed_at` age exceeds the configured duration, even while the parent issue remains open. Cleanup waits for a successful parent-issue status check, never removes an active environment, and never fully removes a `local_directory` environment. A later rerun provisions a fresh environment instead of resuming the removed checkout.
  - The default is `14d` on both Multica Cloud and self-hosted servers. Set `0` to disable only this time limit. The other cleanup rules still apply.
  - Removing an environment discards work an agent left uncommitted or unpushed on its branch, along with that task's `output/` and `logs/`. The per-conversation Codex session store (isolated per comment thread, issue assignment lane, chat, or doc) lives outside `MULTICA_WORKSPACES_ROOT` under its own TTL, so a later rerun still resumes the agent's prior session — it just starts from a fresh checkout. Size the TTL against that trade, and keep it comfortably above `MULTICA_GC_INTERVAL`: the active-root guard protects a task that is currently running, not one whose follow-up run is queued but unclaimed.
- **Orphan cleanup** — task directories with no `.gc_meta.json` (e.g. left over from a daemon crash) are removed once they exceed `MULTICA_GC_ORPHAN_TTL`.
- **Artifact-only cleanup** — when a task has been completed for at least `MULTICA_GC_ARTIFACT_TTL` but the issue is still open, regenerable build outputs beneath `workdir/` whose directory basename matches `MULTICA_GC_ARTIFACT_PATTERNS` are removed. Tracked files, nested `.git` directories, and symlinks/junctions are preserved; generic names (`dist`, `build`, `out`, `target`, `venv`, `coverage`) also require positive `.gitignore` confirmation inside a Git checkout. The daemon also reclaims the exact managed paths under `codex-home` (`.sandbox-bin`, `.tmp/plugins`, `.tmp/marketplaces`, `cache/remote_plugin_catalog`); old task metadata without `completed_at` becomes eligible for this managed-only cleanup after its `.gc_meta.json` file has been idle for `MULTICA_GC_ORPHAN_TTL`. The rest of the task (source, `.git`, `output/`, `logs/`, `.gc_meta.json`, Codex auth/config/session state) is preserved so the agent can resume it. The same basename patterns apply to unarchived chats that use a daemon-managed work directory once the chat status check succeeds and the last run has been complete for `MULTICA_GC_ARTIFACT_TTL`. After a successful cleanup, the daemon skips repeat scans for that run. A later completed run becomes eligible again after the same delay.
- **Managed-cache reclamation** — the exact managed paths above are reclaimed for *every* task kind once the task has been completed for `MULTICA_GC_ARTIFACT_TTL`, not just for issue tasks whose issue is still open. It applies even while the parent record says the directory itself must stay — an active chat session, a still-running autopilot run — and even when the parent record could not be reached this cycle, because the contents are regenerable and the next run re-provisions them on demand. A task currently running on the directory is never touched. Set `MULTICA_GC_ARTIFACT_TTL=0` to disable this along with the rest of artifact cleanup.
- **Disk quota LRU eviction** — when `MULTICA_WORKSPACES_ROOT` exceeds `MULTICA_GC_MAX_BYTES` (`50GiB` default; `0` disables), the daemon evicts inactive entries oldest-first in strict safety priority order: (1) terminal task directories, (2) regenerable artifacts across inactive tasks, (3) clean unchanged/merged worktrees, and (4) oldest-idle inactive clean pushed worktrees. Quota eviction skips running tasks, active local environments, and `local_directory` record directories.

  Before removing a whole task directory for quota or a merged branch, the daemon checks for uncommitted or unpushed work in detected Git repositories, including nested repositories and initialized submodules. If it can't verify the Git state, it skips that directory. **Normal expiration does not require a clean checkout.** Push your work and save any other files you need outside the task directory before it expires. Preview cleanup with `multica daemon gc --dry-run` or use `multica daemon gc --artifacts-only` to reclaim only regenerable files.

- **Repo cache eviction & maintenance** — the bare git clones under `.repos/` are shared object stores: each task workdir is a `git worktree` off one of them rather than its own clone, so a task's `.git` is only a pointer file. New bare caches use `--filter=blob:none` partial clones by default (`MULTICA_REPO_PARTIAL_CLONE`, falling back automatically to a full clone when unsupported), and fetches run `git fetch --prune origin` to prune deleted remote branches. Caches are evicted only when all of the following hold: the repo is no longer attached to any workspace this daemon watches, it has no worktrees left, and no task has created a worktree from it for `MULTICA_GC_REPO_TTL`. A cache created before this stamp existed is not treated as ancient — its clock starts at the first GC cycle that sees it, so upgrading does not wipe every cache. Evicting is safe by construction: the next task that needs the repo re-clones it on demand, so a wrong eviction costs a clone, not a failure.

  Short worktree cleanup and eligible cache eviction continue on every GC cycle, including while agents are active. Heavy repo maintenance (`git reflog expire` and `git gc --prune`, using `MULTICA_GC_REPO_PRUNE_AGE`, default `7d`) runs per repository whenever that repository has no active worktree or local environment; a foreground checkout or newly claimed task preempts it automatically and interrupted work remains pending for a later cycle. Operators can disable only these heavy commands with `MULTICA_GC_REPO_MAINTENANCE_ENABLED=false` without disabling worktree cleanup or cache eviction.

- **Worktree dependency materialization** — repositories can declare gitignored paths in `.multica/worktree.toml` (`cow`, `shared`, and optional `copy_budget`) or `.worktreeinclude` (line-based compatibility list) so newly created worktrees reuse heavy dependencies without re-installing from scratch. `cow` entries clone via copy-on-write (`clonefile` on macOS APFS, `FICLONE` on Linux Btrfs/XFS) with a budget-bounded copy fallback (default `2 GiB` / `50,000` entries); `shared` entries create symlinks (or Windows directory junctions) that are safely unlinked before worktree deletion. Only relative, gitignored, untracked paths are accepted.
- **Claude Code orphan transcript reclamation** — orphan Claude project transcript directories under `<CLAUDE_CONFIG_DIR|~/.claude>/projects/` whose Multica task workdir under `MULTICA_WORKSPACES_ROOT` no longer exists are removed once untouched for `MULTICA_GC_CLAUDE_SESSION_TTL` (`14d` default, `0` disables). Only paths strictly matching `MULTICA_WORKSPACES_ROOT` are eligible, so user projects outside Multica are never touched.
- **Hermes session store reclamation** — a conversation's Hermes transcript (`state.db`) lives at `<profile dir>/hermes-sessions/<agent-id>/<hermes-profile>/<conversation>/`, outside any task directory, so a follow-up turn can resume it (see [Hermes agent memory](#hermes-agent-memory)). A store untouched for `MULTICA_GC_HERMES_SESSION_TTL` is removed. The default matches the Codex session store rather than the memory store above: these hold full transcripts, and reclaiming an idle one costs a thread that starts fresh (with a continuity notice), not an agent that forgot what it learned. A store a running task holds is never reclaimed.
- **Hermes memory store reclamation** — a Hermes agent's long-term memory (`memories/`) lives at `<profile dir>/hermes-state/<agent-id>/<hermes-profile>/`, outside any task directory, so it survives across tasks and issues (see [Hermes agent memory](#hermes-agent-memory)). A store untouched for `MULTICA_GC_HERMES_MEMORY_TTL` is removed, giving a deleted agent's memory an eventual-reclamation guarantee. The default is deliberately long: these are a handful of markdown files, and reclaiming one is user-visible amnesia rather than a cache miss. A store a running task holds is never reclaimed.
- **Task temp dir reclamation** — every task gets a private temp directory (`multica-task-*`) under the system temp base (`/tmp`, or `MULTICA_AGENT_TEMP_BASE`), exported to the agent as `TMPDIR`/`TMP`/`TEMP`. On Windows, every task instead inherits the daemon user's `TMP`/`TEMP`: Git Bash's `/tmp` mount is shared by all of the user's live Git Bash processes, whichever runtime started them, so it must never point at a task directory that will be deleted. `TMPDIR` stays task-local, and for Claude Code `CLAUDE_CODE_TMPDIR` defaults to that directory unless the user overrides it. It is removed when the run ends, but that removal never happens when the daemon is killed and does not succeed while a file inside is still open — common on Windows, where an open handle makes the delete fail outright. These directories live outside `MULTICA_WORKSPACES_ROOT`, so nothing else reclaimed them and whatever the end-of-run removal missed accumulated forever. Every GC cycle now sweeps the temp base. Liveness is decided by the directory's `.task_lock` — the same OS advisory lock an env root uses, which the kernel releases when the holding process dies — not by age: a directory still in use is never removed however old it is, including one owned by a different daemon sharing the same temp base, and a directory whose owner is gone is removed on the next cycle however new it is. Directories left by a daemon predating that lock carry no lock file, so nothing can be proven about them and age is the only signal available. Reclaiming those is an operator's explicit decision: `MULTICA_GC_TASK_TEMP_LEGACY_TTL` defaults to `0`, which leaves them in place. Set it to a duration only once you know no pre-lock daemon is still running tasks on this machine — a task may legitimately run for weeks (there is no default agent timeout), a daemon on another profile can still be on the old binary, and every daemon on the machine shares one temp base, so a TTL here can delete a `TMPDIR` that is still in use. Each GC cycle logs how many such directories it left alone. Even with a TTL set, a directory holding no task content is never reclaimed on age — an old empty leftover, or a shell left by a daemon that died between creating the directory and publishing its lock — because holding no content is exactly what a directory currently being published looks like, and deleting one of those would take the `TMPDIR` of a task that is starting. Those shells are a few bytes each. Only entries carrying the `multica-task-` prefix are ever considered — the temp base itself is usually shared with other programs — and a directory this sweep cannot read is never touched.

Configured patterns are basename-only — entries containing `/` or `\` are silently dropped — and `.git` subtrees are never descended into. The managed Codex cache is matched by its exact relative path, so a repository's own `.sandbox-bin` is not removed unless an operator explicitly adds that basename to `MULTICA_GC_ARTIFACT_PATTERNS`. Setting `MULTICA_GC_ARTIFACT_PATTERNS` **replaces** the built-in default list, so include any defaults you still want to keep. To disable artifact cleanup entirely, including the managed Codex cache, set `MULTICA_GC_ARTIFACT_TTL=0`.

`multica daemon disk-usage` reports the `.repos` footprint on its own line rather than folding it into the per-task totals — every task in a workspace checks out from that shared cache, so attributing it to individual task directories would double-count it. In per-task output (`--by-task`), the `MODE` column marks runs that worked in place in a project's local directory as `in place` (`local_directory: true` in JSON when recorded in local metadata). Note that the repo cache is reclaimed on the schedule above and not by any per-issue status change, so it is normal for it to persist after every task directory is gone.

Agent-specific overrides:

| Variable | Description |
|----------|-------------|
| `MULTICA_CLAUDE_PATH` | Custom path to the `claude` binary |
| `MULTICA_CLAUDE_MODEL` | Override the Claude model used |
| `MULTICA_CLAUDE_ARGS` | Default extra arguments for Claude Code runs |
| `MULTICA_ANTIGRAVITY_PATH` | Custom path to the `agy` binary |
| `MULTICA_ANTIGRAVITY_MODEL` | Override the Antigravity model used |
| `MULTICA_CODEBUDDY_PATH` | Custom path to the `codebuddy` binary |
| `MULTICA_CODEBUDDY_MODEL` | Override the CodeBuddy model used |
| `MULTICA_CODEBUDDY_ARGS` | Default extra arguments for CodeBuddy runs |
| `MULTICA_CODEARTS_PATH` | Custom path to the `codearts` launcher or binary |
| `MULTICA_CODEARTS_MODEL` | Override the CodeArts model used |
| `MULTICA_DEVECO_PATH` | Custom path to the `deveco` binary |
| `MULTICA_DEVECO_MODEL` | Override the DevEco Code model used |
| `MULTICA_CODEX_PATH` | Custom path to the `codex` binary |
| `MULTICA_CODEX_MODEL` | Override the Codex model used |
| `MULTICA_CODEX_ARGS` | Default extra arguments for Codex runs |
| `MULTICA_COPILOT_PATH` | Custom path to the `copilot` binary |
| `MULTICA_COPILOT_MODEL` | Override the Copilot model used (note: GitHub Copilot routes models through your account entitlement, so this may not be honoured) |
| `MULTICA_OPENCODE_PATH` | Custom path to the `opencode` binary |
| `MULTICA_OPENCODE_MODEL` | Override the OpenCode model used |
| `MULTICA_OPENCLAW_PATH` | Custom path to the `openclaw` binary |
| `MULTICA_OPENCLAW_MODEL` | Select the registered OpenClaw agent ID used by default; the agent's `runtime_config.model_override` persistently overrides its underlying model for all newly claimed runs until changed or cleared |
| `MULTICA_OPENCLAW_CLI_TIMEOUT` | Deadline for each `openclaw config ...` call during task preparation (default 30s; accepts `45s` or `45`). Raise it when the local CLI is slow to start; the daemon also reads it from `backends.openclaw.cli_timeout` in the CLI config |
| `MULTICA_HERMES_PATH` | Custom path to the `hermes` binary |
| `MULTICA_HERMES_MODEL` | Override the Hermes model used |
| `MULTICA_PI_PATH` | Custom path to the `pi` binary |
| `MULTICA_PI_MODEL` | Override the Pi model used |
| `MULTICA_CURSOR_PATH` | Custom path to the `cursor-agent` binary |
| `MULTICA_CURSOR_MODEL` | Override the Cursor Agent model used |
| `MULTICA_KIMI_PATH` | Custom path to the `kimi` binary |
| `MULTICA_KIMI_MODEL` | Override the Kimi model used |
| `MULTICA_REASONIX_PATH` | Custom path to the `reasonix` binary |
| `MULTICA_REASONIX_MODEL` | Override the Reasonix model used |
| `MULTICA_DIM_PATH` | Custom path to the `dim` binary |
| `MULTICA_DIM_MODEL` | Override the Dim model used |
| `MULTICA_DEVIN_PATH` | Custom path to the `devin` binary |
| `MULTICA_DEVIN_MODEL` | Override the Devin model used |
| `MULTICA_KIRO_PATH` | Custom path to the `kiro-cli` binary |
| `MULTICA_KIRO_MODEL` | Override the Kiro model used |
| `MULTICA_QODER_PATH` | Custom path to the `qodercli` binary |
| `MULTICA_QODER_MODEL` | Override the Qoder model used |
| `MULTICA_QODERCLICN_PATH` | Custom path to the `qoderclicn` binary |
| `MULTICA_QODERCLICN_MODEL` | Override the Qoder CN model used |
| `MULTICA_TRAECLI_PATH` | Custom path to the `traecli` binary |
| `MULTICA_TRAECLI_MODEL` | Override the Trae model used (a model id from your logged-in traecli catalog, e.g. `Doubao-Seed-2.1-Pro`) |
| `MULTICA_GROK_PATH` | Custom path to the `grok` binary (defaults to `grok` on PATH; often `~/.grok/bin/grok`) |
| `MULTICA_GROK_MODEL` | Override the Grok model used (e.g. `grok-4.5`) |
| `MULTICA_QWEN_PATH` | Custom path to the `qwen` binary |
| `MULTICA_QWEN_MODEL` | Override the Qwen Code model used |
| `MULTICA_QWEN_ARGS` | Daemon-wide extra Qwen arguments (POSIX shellword parsing; managed protocol flags are filtered) |
| `MULTICA_AMP_PATH` | Custom path to the `amp` executable |
| `MULTICA_AMP_MODEL` | Amp mode (such as `high`); empty uses Amp's default |
| `MULTICA_AMP_ARGS` | Supported extra Amp options, e.g. `--features fast`; protocol, executor, prompt and mode overrides are filtered |
| `MULTICA_DROID_PATH` | Custom path to the native `droid` executable |
| `MULTICA_DROID_MODEL` | Droid model ID; defaults to Droid's own configuration |
| `MULTICA_DROID_ARGS` | Daemon-wide Droid arguments, e.g. `--reasoning-effort high`; managed protocol, prompt, session, and working-directory flags are filtered |
| `MULTICA_QWENPAW_PATH` | Custom path to the `qwenpaw` binary |
| `MULTICA_QWENPAW_ARGS` | Daemon-wide extra QwenPaw arguments (POSIX shellword parsing; managed protocol flags are filtered) |
| `MULTICA_MCODE_PATH` | Custom path to the `mcode` binary |
| `MULTICA_DSH_PATH` | Custom path to the `dsh` binary |
| `MULTICA_DSH_MODEL` | Override the DeepSeek Harness model used (a model id from the dsh catalog, e.g. `deepseek-official/deepseek-chat`) |

If a previously generated `~/.multica/hooks` wrapper is first on `PATH` and calls the same command name again, the daemon skips that hooks directory during built-in agent discovery and records the real binary path behind it. If your interactive shell still recurses when you run `claude`, `codex`, or `hermes` manually, remove the hooks entry from your shell startup file or replace the wrapper body with an absolute `exec /path/to/real-binary "$@"`.

The daemon launches Qoder and Qoder CN as `qodercli --yolo --acp` and `qoderclicn --yolo --acp`, respectively, matching their ACP “bypass permissions” mode so tool runs do not block on interactive approval in headless runs.
The daemon launches Qwen Code as `qwen -p <prompt> --output-format stream-json`. It writes the task brief to `QWEN.md`; when an agent has managed `mcp_config`, the daemon writes a 0600 per-run JSON file and passes it through `--mcp-config <path>`, then removes it after the process exits. A null config preserves Qwen Code native MCP settings.

#### `mcp_config` on ACP runtimes

ACP-family runtimes — Hermes, Kimi, Kiro, Grok, Qoder, Reasonix, Trae, QwenPaw, MiniMax Code, Dim, and any custom runtime profile whose `protocol_family` is one of them — receive MCP servers **over the ACP session protocol**, not through a config file. The daemon translates the agent's `mcp_config` into ACP's `McpServer` array and sends it with `session/new`, and again with that runtime's resume request (`session/resume` on Hermes, Kimi, Qoder and Reasonix; `session/load` on Kiro, Grok, Trae, QwenPaw, Dim and MiniMax Code) so a resumed task keeps the same tools. MiniMax Code loads the prior session with `session/load`; a CLI that advertises no session-loading capability falls back to a fresh session.

Nothing is written to the runtime's own config file, and the runtime's own file is not read or merged. `~/.hermes/…`, `~/.jcode/mcp.json` and the like stay untouched; an agent's servers travel with its tasks instead of being installed per machine.

Two consequences are worth knowing before debugging a missing MCP tool:

- **`mcp_config` must use the canonical envelope**, `{"mcpServers": {"<name>": {…}}}`. Runtime-native config files that nest servers under `servers`, `mcp`, or `mcp_servers` are stored as-is but yield no servers; the daemon logs a warning naming the key it found. Entries themselves use the Claude-style shape (`command`/`args`/`env` for stdio, `url`/`headers`/`type` for remote).
- **Remote transports depend on what the runtime declares.** ACP v1 requires an omitted capability to be treated as unsupported, so `http` and `sse` entries are dropped with a warning unless the `initialize` response declares `agentCapabilities.mcpCapabilities` with that transport set to true. The built-in Hermes runtime is a verified exception: it declares no `mcpCapabilities` yet accepts both transports, so remote entries are still forwarded to it. That exception covers the Hermes binary only — a custom runtime profile with `protocol_family: hermes` runs a different implementation and keeps the standard rule. Stdio is never gated.

If a configured server produces no tools, check the daemon log for those warnings first, then confirm the runtime itself exposes the server's tools to the model — some ACP adapters apply their own tool-profile filtering after connecting.


The daemon launches QwenPaw as `qwenpaw acp --workspace <per-task dir>`. It writes the task brief to `AGENTS.md`, and materialises the run's bound skills into `<per-task dir>/skills/` plus a `skill.json` manifest, so QwenPaw discovers them through its own workspace skill discovery. `acp` and `--workspace` are reserved: `custom_args` cannot override them. QwenPaw is the one runtime with no `MULTICA_QWENPAW_MODEL`: its `session/set_model` writes to a shared, persistent agent config rather than the session, so Multica never sends it a model and leaves that choice to QwenPaw's own configuration.

The daemon launches MiniMax Code as `mcode acp`, writes the task brief to `AGENTS.md`, and injects bound skills under `.minimax/skills/`. The model picker lists the models and `thinkingEffort` levels reported by `mcode acp` (verified on 0.7.4; an older CLI that advertises neither leaves the picker empty) and applies the selected model and thinking level to the session. Run steering uses `mcode/session/steer` on MCode 0.7.4+. MCode advertises `loadSession` from 0.1.3, so a later run loads the prior session; a CLI that does not advertise it falls back to a fresh session.

#### Hermes agent memory

On Windows, detected Hermes versions 0.22 and later use a daemon-owned foreground
gateway for each isolated task home. The daemon waits for its startup reservation
before launching ACP, which performs the readiness handshake. The gateway and its
tool descendants remain in a Windows job object and are terminated on task cleanup
or cancellation; agent jobs do not permit breakaway. Other platforms and older or
unrecognized Hermes versions retain their existing ACP startup behavior.

Hermes discovers skills only from its own home, so binding Multica skills to a Hermes agent makes the daemon build a per-task `HERMES_HOME` overlay for that agent. The agent's long-term memory (`memories/`) does **not** live inside that task-scoped overlay: it is linked to a persistent store at

```
<profile dir>/hermes-state/<agent-id>/<hermes-profile>/
```

so the same agent keeps its memory across tasks and issues. `<hermes-profile>` is the profile the agent resolves to (`default`, a named profile from `-p/--profile` or `active_profile`, or a hash for an out-of-tree custom `HERMES_HOME`) — pointing an agent at a different profile gives it a different memory line, matching Hermes' own "a profile is an isolated instance" model.

Consequences worth knowing:

- **Memory is agent-scoped but runtime-local.** One agent's memory is never visible to another, and the user's own `~/.hermes/memories` is never read or written. The store lives in this runtime's Multica profile directory, so it does **not** follow the agent to another machine — an agent that runs on two runtimes has a separate memory line on each. Everything else in the home — auth, config, plugins — is still shared from the user's real home by symlink, so the agent does not need its own login.
- **To carry existing local memory in**, copy it into the store once: `cp -R ~/.hermes/memories/. "<profile dir>/hermes-state/<agent-id>/default/"`. To wipe an agent's memory, delete that directory.
- **Conversation history is covered too, in a separate store.** Hermes keeps every ACP session in `<HERMES_HOME>/state.db`, which the overlay links to a per-conversation store at `<profile dir>/hermes-sessions/<agent-id>/<hermes-profile>/<issue-id | chat_\<chat-session-id\>>/`, so a follow-up turn resumes the actual transcript. The shard is per conversation rather than per agent on purpose: tasks of one conversation run one after another, so a shard has a single writer at a time, while two issues never share a database. A host that cannot create the link (Windows without symlink privileges) keeps the database task-local instead, untouched — the link is proven creatable before anything is moved, and a copy is never used, because a copied SQLite database would absorb the turn's writes into a file the next task discards.
- **Concurrent tasks of one agent are last-writer-wins.** Hermes rewrites its memory files whole, so two tasks writing memory at the same time can overwrite each other.
- **Every Hermes agent gets the overlay in practice**, so every one of them gets a persistent memory store. The daemon builds the overlay only when a task carries skills, but the server appends Multica's built-in skills to every agent's skill set (`LoadAgentSkillBundles`), so that list is never empty — leaving an agent's own skill list empty does not opt out of the overlay, and is not a way to keep using the host's `~/.hermes/memories`.

`MULTICA_CLAUDE_ARGS`, `MULTICA_CODEX_ARGS`, `MULTICA_CODEBUDDY_ARGS`, `MULTICA_QWEN_ARGS`, `MULTICA_AMP_ARGS`, `MULTICA_DROID_ARGS`, and `MULTICA_QWENPAW_ARGS` are parsed with POSIX shellword quoting, so values such as `--model "gpt-5.1 codex" --sandbox read-only` are split like a shell command line. Agent arguments are applied in this order: hardcoded Multica defaults, daemon-wide env defaults, then per-agent `custom_args` from the task.

### Self-Hosted Server

When connecting to a self-hosted Multica instance, the easiest approach is:

```bash
# With no saved addresses or URL overrides, connect to localhost
multica setup self-host

# Or for on-premise with custom domains:
multica setup self-host --server-url https://api.example.com --app-url https://app.example.com
```

Or configure manually:

```bash
# Set URLs individually
multica config set server_url http://localhost:8080
multica config set app_url http://localhost:3000

# For production with TLS:
# multica config set server_url https://api.example.com
# multica config set app_url https://app.example.com

multica login
multica daemon start
```

### Profiles

Profiles let you run multiple daemons on the same machine — for example, one for production and one for a staging server.

```bash
# Set up a staging profile
multica setup self-host --profile staging --server-url https://api-staging.example.com --app-url https://staging.example.com

# Check the daemon that setup started
multica daemon status --profile staging

# Check the default profile separately
multica daemon status
```

Each profile gets its own config directory (`~/.multica/profiles/<name>/`), daemon state, health port, and workspace root. Daemon state means that profile's own `daemon.log`, `daemon.err.log`, `daemon.pid`, and `daemon.port` live in that directory too — see [Start](#start) for the layout, and pass `--profile <name>` to `daemon status` / `daemon logs` to act on it. The daemon normally uses the profile-derived health port. If that port is unavailable, for example because another user on the same machine runs a daemon for a profile of the same name, it binds an available loopback port and records the actual port in `daemon.port` for lifecycle commands. Those commands act only on a daemon whose PID is in your own `daemon.port` or `daemon.pid`, never on another user's. The record is valid only while its daemon is alive; do not edit it to configure a port.

## Workspaces

### Working with multiple workspaces

Every command runs against a single workspace. The CLI resolves which one in this order (highest priority first):

1. `--workspace-id <id>` flag on the command
2. `MULTICA_WORKSPACE_ID` environment variable
3. The default workspace stored in your current profile (set by `multica workspace switch` or `multica login`)

`multica workspace switch <id|slug>` is the day-to-day way to change the default workspace. For scripting and headless setups where you don't want any stored state, prefer the `--workspace-id` flag or the env variable. `multica config set workspace_id <id>` is the low-level equivalent of `switch` (it writes the same setting but skips the access check).

If you need full isolation between organizations or accounts — separate tokens, separate daemons, separate config dirs — use `--profile <name>` instead. Each profile keeps its own default workspace.

### List Workspaces

```bash
multica workspace list
multica workspace list --full-id
multica workspace list --output json
```

The current default workspace is marked with `*`. Table output shows short UUID prefixes — pass `--full-id` when you need the canonical UUIDs. With a task token, the list contains only the workspace bound to the run.

### Switch Default Workspace

```bash
multica workspace switch <workspace-id>
multica workspace switch <slug>
```

Verifies you have access to the workspace, then sets it as the default for the current profile. Subsequent commands without `--workspace-id` and `MULTICA_WORKSPACE_ID` target this workspace. Pair `--profile` if you want to change a non-default profile's workspace.

### Get Details

```bash
multica workspace get <workspace-id>
multica workspace get <workspace-id> --output json
```

Passing no `<workspace-id>` resolves to the current default workspace, so `multica workspace get` doubles as "what workspace am I on?".

### Members & Invitations

```bash
multica workspace member list <workspace-id>
multica workspace member invite teammate@example.com --role member   # --role member (default) or admin
multica workspace member invitations <workspace-id>                  # list pending invitations
```

### Repositories & Sparse Checkout

```bash
# Manage workspace repositories (optional cone-mode sparse checkout defaults)
multica repo list
multica repo add https://github.com/org/monorepo --description "Web app" --sparse-paths apps/web,packages/ui
multica repo add https://github.com/org/monorepo --clear-sparse-paths
multica repo remove https://github.com/org/monorepo

# Check out a repository inside an agent task (with optional sparse-checkout overrides)
multica repo checkout https://github.com/org/monorepo [--ref <ref>] [--fresh] \
  [--sparse-paths apps/web,packages/ui | --no-sparse]
```

`repo add` and `repo remove` accept multiple URLs as arguments or repeated
`--url` flags. Description and sparse-checkout options apply to one URL at a time.

When another checkout holds the repository, `repo checkout` retries for up to
five minutes. If it times out with `the repository was busy with another checkout`,
wait for the other checkout to finish and retry in the same directory.

If `repo checkout` reports that the path is already in use, keep the existing
files and retry from a different directory inside the task's working directory.
A new checkout pinned with `--ref` to a full commit ID can skip fetching if
the commit is already cached. Run `git fetch origin` from the checkout before
relying on the latest remote branches.

Cone-mode sparse checkout materializes only the listed repository-relative directories plus root files. Resolution precedence is `--no-sparse` > CLI `--sparse-paths` > project `github_repo` `sparse_paths` (`multica project resource add/update --sparse-paths`, `update --clear-sparse-paths`) > workspace repo `sparse_paths` > full checkout. `--no-sparse` only applies to a fresh checkout (such as a repository's first checkout in a task, or with `--fresh`, which discards uncommitted changes); kept checkouts preserve their existing sparse state. Expand an existing checkout on demand without discarding work using `git -C <path> sparse-checkout add <dir>` or `git -C <path> sparse-checkout disable` (to expand it fully).

## Issues

### List Issues

```bash
multica issue list
multica issue list --include-closed
multica issue list --status in_progress
multica issue list --blocked
multica issue list --priority urgent --assignee "Agent Name"
multica issue list --assignee-id 5fb87ac7-23b5-4a7a-81fa-ed295a54545d
multica issue list --full-id
multica issue list --limit 20 --output json
multica issue list --status todo --sort position       # board order (the default)
multica issue list --sort created_at --direction desc  # newest first
multica issue list --output json --fields=id,title,status,priority  # narrow the JSON payload
multica issue list --output json --resolve-properties  # property names beside the ids
```

`issue list` does not return descriptions: each JSON row's `description` is `null`, and `--fields` does not accept it there. Read one issue's description with `multica issue get <id>`.

By default (when `--status` is omitted), `issue list` hides `cancelled` issues and custom statuses in the `closed` category while keeping `done` issues visible. Pass `--include-closed` to include them, or name a status explicitly with `--status` (for example `--status cancelled`).

Table output shows a routable issue `KEY` such as `MUL-123`; copy that key into follow-up commands like `issue get`, `issue comment list`, `issue status`, or `--parent`. Add `--full-id` when you need canonical UUIDs. Available filters: `--status`, `--include-closed`, `--priority`, `--assignee` / `--assignee-id`, `--project`, `--blocked` (only issues waiting for unfinished manual blockers or earlier stages), `--metadata`, `--property`, plus `--limit` and `--offset` for paging. Use `--assignee-id <uuid>` for unambiguous filtering when names overlap.

If the server cannot count the matching issues, the list request fails with `failed to count issues` instead of returning the page length as a fabricated total. Successful response fields are unchanged. This trades availability of a partial page for an explicit failure that callers can retry.

`--fields` (JSON output only) whitelists which top-level issue keys come back — pass a comma-separated list such as `--fields=id,title,status,priority`. Omit it for the full issue object, in which `description` is `null`. The server projects the page when it supports the `fields` parameter, and the CLI still filters client-side for older servers. Field names are the real API keys, not table-display labels — assignee is `assignee_type`/`assignee_id` rather than a single `assignee` field. An unknown name is rejected up front with the valid list rather than silently dropped. Has no effect on `--output table`.

Results come back in board order (`position`, ascending) by default. Pass `--sort` to change the column (`position`, `title`, `created_at`, `start_date`, `due_date`, `priority`, or `property:<name-or-id>` for a custom property — select properties order by option order, and issues without the property sort last) and `--direction asc|desc` to flip the order. `position` is always ascending (it is the manual drag order), so `--direction` is rejected when `--sort` is `position` or omitted — use it only with `title`, `created_at`, `start_date`, `due_date`, `priority`, or a `property:` sort.

One call returns one page. `--limit` is the page size, 1 to 100 (the server returns at most 100 issues per request), and `--offset` is how many issues to skip. A limit outside 1 to 100 or a negative offset is rejected rather than quietly clamped. In table mode a line on stderr says when you are looking at a page of a larger set (`Showing 1-50 of 2706 issues. Next page: --offset 50`). It prints whenever the JSON `has_more` described below would be true or `--offset` is above zero, and stays silent otherwise. The `of N` is dropped when the server's count cannot be trusted (`Showing issues 1-100. Next page: --offset 100`), for the reasons below.

With `--output json` the envelope carries `total`, `limit`, `offset` and `has_more`. `limit` and `offset` echo the request, so `limit` holds steady across a walk and `offset` is the one you passed. The number of issues in this page is `issues | length`, and that is what to advance `--offset` by: it equals `limit` on a full page and stays right on any page that comes back shorter. An empty page always reports `has_more: false`. `total` cannot end a walk on its own: when the server's count query fails it reports the size of the page it just returned, and a newer backend may drop the field. So a full page reports `has_more: true` whenever `total` is missing or no larger than the page itself. That rule means a list that fills exactly one page costs one extra request that comes back empty; the alternative is a walk that ends one page in whenever the count is unhealthy. To walk a whole list, sort by `created_at` (`--sort created_at --direction asc`): the default `position` order is re-ranked by board drags and status changes, so pages can shift under a walk. Sorting by `created_at` keeps them still, but no offset walk is a consistent snapshot while others are writing.

Use `--metadata key=value` (repeatable; combined with AND) to filter by per-issue metadata. The value is JSON-parsed: `true`/`false` become bool, numbers become numbers, anything else is a string. Wrap as `'"42"'` to force a string when the value would otherwise sniff as a number:

```bash
multica issue list --metadata pipeline_status=waiting_review
multica issue list --metadata pr_number=482 --metadata is_blocked=true
```

Use `--property "Name=Value"` (repeatable; one member per flag) to filter by custom property. Names and select option values are case-insensitive and resolve to ids; repeating the same property matches any of its members, different properties must all match. Values are option names or ids (select types), `true`/`false` (checkbox), a member name, email, or id (actor types), or the stored value itself for `text`, `url`, `number`, and `date` (`YYYY-MM-DD`). The reserved value `__none__` matches issues where the property is unset:

```bash
multica issue list --property "Impact=High" --property "Impact=Medium"
multica issue list --property "Impact=__none__" --status in_review
multica issue list --property "Score=42" --property "Ship Date=2026-08-28"
```

Comparisons go in the same flag. `number` takes `>`, `>=`, `<` and `<=`; `date` takes `>` (after) and `<` (before); `text` and `url` take `~=` (contains, case-insensitive, matched exactly as typed). Quote the flag so the shell does not read `<` and `>` as redirection:

```bash
multica issue list --property "Score>=3" --property "Impact=High"
multica issue list --property "Ship Date<2026-09-01" --status todo
multica issue list --property "Notes~=follow up"
```

A comparison on a type that cannot honour it is rejected with an error naming the type. So is `!=` (the server has no not-equal filter), and so are `>=` and `<=` on a date: the server only compares dates strictly, and the error names the strict form to use instead. Repeating a property ORs its members, so `"Score>1"` plus `"Score<10"` is not a range. A property whose name contains `=`, `<`, `>`, `!` or `~` has to be given by its UUID.

In JSON output, `properties` is a map from definition id to the stored value: an option id for `select`, a list of option ids for `multi_select`, a `member:<uuid>` reference for the actor types, and the value itself otherwise. Pass `--resolve-properties` to replace that map with the rows `issue property list` prints, one per set property, in catalog order: `property_id`, `name`, `type`, the stored `value`, a human `display`, `display_values` (the per-item names of a `multi_select` or `multi_actor` value) and `archived` when the definition is archived. Archived definitions still resolve, since their values stay on the issue. An option that is no longer in the definition, or a member who has left the workspace, keeps its raw id in `display`. The flag adds at most two requests: the catalog, shared with `--property` and `--sort property:`, and the member list, fetched only when an actor `--property` filter or an actor value on the page needs it and shared between the two. If either request fails the command fails rather than printing ids. In JSON output it combines with `--fields` only when that list keeps `properties`; a `--fields` list without it is rejected rather than resolving a key the same command would delete. The flag has no effect on `--output table`, where it and `--fields` are both ignored and neither is rejected.

```bash
multica issue list --output json --resolve-properties | jq '.issues[] | {identifier, properties: [.properties[]? | {name, display}]}'
```

### Get Issue

```bash
multica issue get <id>
multica issue get <id> --output json
multica issue get <id> --resolve-properties   # property names beside the ids, as in issue list
multica issue get <id> --fields id,title,status --compact   # server-side field projection
```

`--fields` (JSON output only, comma-separated top-level issue keys) makes the server project the response; it also skips the description-column read and detail batch reads whose fields are excluded. `--compact` drops null-valued keys and empty arrays/objects. Field names are the real API keys (`assignee_type`/`assignee_id` rather than `assignee`); an unknown name is rejected up front. Neither flag affects `--output table`.

### Create Issue

```bash
multica issue create --title "Fix login bug" --description "..." --priority high --assignee "Lambda"
multica issue create --title "Fix login bug" --assignee-id 5fb87ac7-23b5-4a7a-81fa-ed295a54545d
multica issue create --title "Ship release" --assignee "Lambda" --status todo --blocked-by MUL-101 --blocked-by MUL-102
```

Flags: `--title` (required), `--description` / `--description-stdin` / `--description-file`, `--status`, `--priority`, `--assignee` / `--assignee-id`, `--parent`, `--stage`, `--blocked-by` (repeatable; issue key or UUID to wait for before starting), `--project`, `--start-date`, `--due-date`, `--attachment` (repeatable), `--property` (repeatable), `--allow-duplicate`, `--pr-auto-complete`, `--no-start`. Pass `--assignee-id <uuid>` (mutually exclusive with `--assignee`) when scripting against the IDs returned by `multica workspace member list --output json` / `multica agent list --output json`.

`--no-start` suppresses the run for this write only. To keep an assignment on hold even after dependencies clear, use a status with **Auto-start** off in **Settings → Workflows → Status library**. Admins can change this setting for `backlog` (on by default in new workspaces) and non-terminal custom statuses. Moving the assigned issue from a parked status to `todo` starts the run once blockers clear. Terminal statuses never auto-start runs.

For issues with unfinished blockers (`--blocked-by`, or earlier `--stage` siblings under the same parent), creating, assigning, or changing status does not start an agent run until all blockers reach a `done` or `closed` status (including `cancelled`) or are removed. Once unblocked, an issue in an auto-start status starts a run for its agent or squad, or notifies a member assignee. `issue get --output json` includes `blocked_by` (each with `via: "manual"` or `"stage"`), `blocked_count`, and `blocking` (issues waiting on this one). Direct @-mentions and comment replies still start runs while blockers remain.

### Update Issue

```bash
multica issue update <id> --title "New title" --priority urgent
multica issue update <id> --position 4.5
multica issue update <id> --attachment revised.png
multica issue update <id> --blocked-by MUL-101 --remove-blocked-by MUL-99
multica issue update <id> --description-file ./desc.md --description-base-revision <rev>
multica issue edit-description <id> --old "Status: draft" --new "Status: ready"
```

`--position` sets the raw ordering value within the board column (lower sorts first). For relative moves, `issue reorder` is easier because it works out the value for you.
`--blocked-by` and `--remove-blocked-by` (both repeatable; issue key or UUID) add or remove manual blockers. Stage blockers follow `--stage` and `--parent` and cannot be removed with `--remove-blocked-by`.
`--attachment` uploads a local file and appends its Markdown reference to the end of the issue description. Repeat the flag to attach multiple files. To replace an existing image, also remove the old reference with `multica issue edit-description <id> --old <old reference> --new ""`.
`--description-base-revision` takes the `description_revision` from `multica issue get` and refuses stale description overwrites with HTTP 409 if the description changed since that revision.
To change part of a description without rewriting the whole body, use `multica issue edit-description <id>` with `--old` / `--old-file` and `--new` / `--new-file` (add `--replace-all` to replace every occurrence; otherwise `--old` must match exactly once).

### Conditional Issue Writes

Read an issue's `revision` with `issue get --output json`, then pass
`--expected-revision <n>` to `issue update`, `status`, `assign`, `reorder`,
`metadata set/delete`, `property set/unset`, or `label add/remove`:

```bash
multica issue update <id> --title "Reconciled title" --expected-revision 7 --output json
multica issue metadata set <id> --key state --value ready --expected-revision 8 --output json
```

The server compares and writes atomically. A state-changing match advances the
issue revision once. A matching no-op preserves its revision but still checks
the precondition. A stale request changes no protected state or revision. Two
state-changing conditional writers using the same starting revision cannot both
succeed.

Successful main issue writes return `revision`. Conditional metadata, property,
and label writes return `issue_revision` alongside their values, directly from
the mutation response. A conflict with `--output json` emits a JSON object with
`code: "revision_conflict"`, `expected_revision`, and `actual_revision` to stdout
and exits nonzero. Re-read and reconcile before retrying; the CLI does not retry
stale writes automatically.

Omitting the flag preserves existing request/output and no-op behavior.
All conditional write commands require an updated server with the
conditional mutation routes; older servers reject them without an unconditional
fallback. `issue update` rejects combining the precondition with `--attachment`
or `--pr-auto-complete`, whose separate mutations cannot share its atomic write.
Description text supplied through a file remains supported. Comment edits use
comment revisions, and this option does not add conditional comment appends.

### Conditional combined issue changes

`multica issue batch update <id> --clear-labels --add-label <label-id> --expected-revision 7 --output json`
protects an atomic label-set replacement or a combined field/property/label
change. A scalar revision requires exactly one issue; multiple arguments fail
before any requests. The result row returns its final `issue_revision`.
A state-changing conditional batch advances the revision once for the whole
transaction. Read that returned value before the next write. Use JSON output
for returned revisions; table output preserves its existing presentation.
All conditional write commands use protected routes that older servers reject,
without retrying an unconditional mutation.

### Download an attachment

```bash
multica attachment download <attachment-id> --output-dir ./attachments
```

`--output-dir` (`-o`) defaults to the current directory. The CLI creates the
directory if needed and prints the saved path. **A successful download replaces
a file of the same name.** The CLI rejects partial HTTP responses, downloads
over 100 MiB and mismatches with a reported `size_bytes` before writing.

Use `--attachment` on `issue create`, `issue update`, `issue comment add`, or `issue question ask`
for issue files. `multica attachment upload <path>` attaches a file to a chat reply.

### Delete Issue

```bash
multica issue delete <id>                 # prompts before deleting
multica issue delete <id> --yes           # no prompt
multica issue delete MUL-101 MUL-102 --yes --output json
```

Deletion is permanent and removes the issue's comments and attachments, cancels its in-flight runs, fails linked autopilot runs, clears duplicate marks that pointed at it, and detaches its child issues without deleting them.

Ids may be issue keys or full UUIDs. Every id is resolved with a read before the prompt, full UUIDs included, so an unknown, stale or invisible issue aborts the whole command instead of leaving a partial batch; several ids go to one batch request whose permission check covers the whole selection.

`--yes` skips the confirmation. Without it the command reads stdin; if stdin closes without an answer (a non-interactive run) the command fails without deleting, while answering `n` declines and deletes nothing.

With `--output json`, one id prints `{"id": "<uuid>", "deleted": true}` and several print `{"ids": ["<uuid>", ...], "deleted": true}`, always with canonical UUIDs whatever spelling was passed. If the server deletes only part of a batch, the command prints `{"ids": ["<uuid>", ...], "deleted": false, "deleted_count": N}` and exits non-zero.

### Reorder Issue

Move an issue within its current status column. The new ordering value is computed the same way the board's drag-and-drop computes it, so the CLI and UI agree on where the issue lands.

```bash
multica issue reorder <id> --top              # top of its status column
multica issue reorder <id> --bottom           # bottom of its status column
multica issue reorder <id> --before <other>   # directly above another issue in the same column
multica issue reorder <id> --after  <other>   # directly below another issue in the same column
```

Pick exactly one of `--top`, `--bottom`, `--before`, or `--after`. Reorder stays inside the issue's current column, so `--before` / `--after` must name an issue in that same column. To move an issue to a different column, change its status first with `issue status`, then reorder within the new column.

Reorder reads the project-scoped column before computing the new position. With older servers that omit the total or substitute the page length after a failed count, it continues to an empty page instead of trusting that count. This may cost one extra request. A failed page request, malformed issue, or repeated issue aborts the operation before a position is written. These checks do not provide a consistent snapshot across concurrent edits.

### Assign Issue

```bash
multica issue assign <id> --to "Lambda"
multica issue assign <id> --to-id 5fb87ac7-23b5-4a7a-81fa-ed295a54545d
multica issue assign <id> --unassign
```

Pass `--to-id <uuid>` to assign by canonical UUID (mutually exclusive with `--to`); useful when names overlap across members and agents.

### Change Status

```bash
multica issue status <id> in_progress
```

Built-in statuses: `backlog`, `todo`, `in_progress`, `in_review`, `done`, `blocked`,
`cancelled`. To find the keys for custom statuses, run `multica issue-status list`
or open **Settings → Workflows → Status library**.

To cancel an issue because it duplicates another, mark it so the original lists it:

```bash
multica issue status <id> cancelled --duplicate-of <original>
```

`--duplicate-of` takes an issue key or full UUID and requires status `cancelled`.
`issue update <id> --duplicate-of <original>` does the same, but cannot be combined with
description or attachment changes. Moving the issue to any other status removes the mark.

### Comments

```bash
# List comments — newest 200 comments by default (chronological), preserving
# ancestor roots so reply chains stay connected. Table output automatically
# requests summary + compact projections; pass --limit (1–2000) for a wider
# window, or use --before / --before-id (emitted on stderr as
# `Next comment cursor: --before <ts> --before-id <comment-id>`) to page
# older comments (deduplicate by id across pages).
multica issue comment list <issue-id>
multica issue comment list <issue-id> --limit 500 --output json --compact

# Scan top-level threads first (each root includes reply_count and
# last_activity_at), then open only the threads you need with --thread.
multica issue comment list <issue-id> --roots-only --summary --compact --output json

# Find question cards still awaiting an answer (question_open: true), including
# cards posted as replies. --full also covers cards in resolved threads.
multica issue comment list <issue-id> --full --summary --output json --compact

# Single thread (root + every descendant). Anchor may be the root itself
# or any reply inside the thread — the server walks up to the root.
multica issue comment list <issue-id> --thread <comment-id>

# Single thread, capped to the N most recent replies. The thread root is
# always included (even with --tail 0), so an agent landing on a long
# thread keeps the "what is this about" context without dragging hundreds
# of replies into its prompt.
multica issue comment list <issue-id> --thread <comment-id> --tail 30

# Scroll older replies inside the same thread. --before / --before-id are
# the reply cursor that the previous response emitted on stderr as
# `Next reply cursor: --before <ts> --before-id <reply-id>`.
multica issue comment list <issue-id> --thread <comment-id> --tail 30 \
    --before <ts> --before-id <reply-id>

# Most recently active threads (root + every descendant), grouped by
# thread. Returns N complete conversational arcs, oldest-active first so
# the freshest thread sits closest to "now" in an agent prompt.
multica issue comment list <issue-id> --recent 10

# Scroll older threads. Under --recent, --before / --before-id are a
# THREAD cursor (thread last_activity_at + root id), emitted on stderr as
# `Next thread cursor: --before <ts> --before-id <root-id>`.
multica issue comment list <issue-id> --recent 10 \
    --before <ts> --before-id <root-id>

# Incremental polling. Combines with --thread or --recent; filters out
# replies created on or before <ts> from the page (the thread root is
# exempt so the agent always gets context).
multica issue comment list <issue-id> --thread <comment-id> --tail 30 \
    --since <RFC3339-timestamp>

# Add a comment (at most 65,536 characters; attach longer content with --attachment)
multica issue comment add <issue-id> --content "Looks good, merging now"

# Reply to a specific comment
multica issue comment add <issue-id> --parent <comment-id> --content "Thanks!"

# Offer two independent buttons below a comment (agent runs only)
multica issue comment add <issue-id> --content-file result.md --action status=done --action resolve

# Ask for a decision from an agent run triggered by a comment
multica issue question ask <issue-id> --parent <comment-id> --file questions.json \
    --content-file proposal.md --attachment ./mockup.png

# Add the comment to an agent's running turn instead of queueing a
# follow-up run (--steer is repeatable; --steer-active picks every running
# agent you may steer). You may steer an agent exactly when your comment could
# start it; an agent never steers itself and adds at most 3 messages to one
# run. Prints per run whether it was steered.
multica issue comment add <issue-id> --content-file note.md --steer <run-id>

# Supply an explicit idempotency key so retrying after a timeout or lost
# connection returns the already-saved comment instead of posting twice.
# Inside an agent run, the CLI derives this key automatically from the run,
# issue, parent, content, steer flags, resolved reply actions, and attachment
# paths and contents.
multica issue comment add <issue-id> --content-file note.md --idempotency-key <key>

# Update a comment you authored (pass --expected-revision from a --thread --full --output json read)
multica issue comment update <comment-id> --expected-revision 2 --content-file revised.md

# Resolve or unresolve a comment thread
multica issue comment resolve <comment-id>
multica issue comment unresolve <comment-id>

# Pin or unpin a comment and check pinned_comments in the JSON response
multica issue comment pin <comment-id>
multica issue get <issue-id> --output json
multica issue comment unpin <comment-id>

# Delete a comment
multica issue comment delete <comment-id>
```

An agent run can attach up to three distinct buttons with `--action`.
Use `status=<key>`, `duplicate=<issue-id>`, `assign=<name|id|none>`,
`priority=<urgent|high|medium|low|none>`, or `resolve`. Posting the comment
only offers the actions. A member clicks a button to apply that change.
Use a question card when the agent needs an answer to continue.

`multica issue question ask --help` shows the JSON format for a question
card. In a comment-triggered run, use the triggering comment as `--parent`.
Keep the files in the working directory. Use `--content-file` for text above
the card and repeat `--attachment` for each file. To place the screenshot
in the proposal, include `![Mockup](./mockup.png)` in `proposal.md` using
the same path. The card is the agent's reply for that thread. Finish any
other threads before ending the turn. A person's answer starts the next run.

In `issue comment list` JSON, `--summary` and `--compact` each omit the
structured `question` and `question_answer` objects. On the original card,
`question_open: true` means it still needs an answer. A closed card has
`question_answered_at` and either `question_answer_comment_id` for the
answer or `question_dismissed: true` if someone closed it without answering.

Bare `@Name` in comment prose is plain text and does not notify a member or trigger an agent. `issue comment add` warns on stderr without resolving names, modifying the comment, or failing the command; use the canonical mention link (`[@Name](mention://member/<id>)`, `[@Name](mention://agent/<id>)`, or `[@Name](mention://squad/<id>)`) when you intend to mention someone. Code spans, links, email addresses, and package/path tokens are excluded from this diagnostic. If a canonical `@agent` or `@squad` mention cannot be triggered (for example, blocked by permissions or routing), the comment is still saved and the CLI prints `Mention not triggered: <type> <id> was blocked (<reason_code>).` to stderr.

**`--before` / `--before-id` semantics depend on the paging mode**, by
design — same flag, different scope:

| Mode | What the cursor walks | stderr label |
| --- | --- | --- |
| Default list (no `--thread`, `--recent`, or `--since`; optional `--limit`) | Older *comments* (`created_at`, `id`) | `Next comment cursor` |
| `--roots-only` (without `--since`) | Older *top-level comments* (`created_at`, `id`) | `Next comment cursor` |
| `--recent N` | Older *threads* (`last_activity_at`, `root_id`) | `Next thread cursor` |
| `--thread <id> --tail N` | Older *replies* inside that thread (`created_at`, `id`) | `Next reply cursor` |

Cursor flags are rejected with `--thread` without `--tail`, and with
`--since` outside `--recent` or `--thread --tail` (including default
`--since` and `--roots-only --since`) so they cannot silently no-op.
For the default list, `--roots-only`, and `--thread <id> --tail N`, the
server emits the cursor headers (`X-Multica-Next-Before` /
`X-Multica-Next-Before-Id`) only when an older page actually exists —
exact-boundary pages (e.g. `--tail 3` on a thread with exactly 3
replies) intentionally return no cursor so callers stop paginating.
Under `--recent N`, the server emits `Next thread cursor` whenever a
page is full (`N` threads), even if no older threads remain, so callers
should accept an empty trailing page (`[]`) with no cursor as the end of
the list.
Because default-list pages also include ancestor comments needed to keep
reply chains connected, deduplicate by `id` when paging across pages.
When a response cap omits older comments or a deep reply chain hits the
per-page ancestor budget, the server sets `X-Comments-Truncated: true` or
`X-Comments-Context-Incomplete: true` and the CLI prints a note on stderr.

When `--since` is combined with `--recent` or `--thread --tail`, the
server additionally suppresses the cursor once the cursor target itself
is older than `since`. Older pages walk strictly older rows, so they
cannot satisfy `> since` either — emitting a cursor there would just
hand back root-only pages until the caller reaches the start of the
thread / issue. Incremental polling stops at the first page whose
cursor target falls before the watermark.

### Metadata

Per-issue metadata is a small KV map agents use to track pipeline state (PR number, pipeline status, waiting_on, ...). Keys match `^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`, values are primitives (string / number / bool), max 50 keys per issue, blob capped at 8KB.

The bar for writing is high: pin a value only when it is materially important to the issue AND likely to be re-read by future runs on this same issue (the PR URL, the deploy URL, what we're blocked on). Most runs write zero new keys — that's the expected case. Don't pin runtime bookkeeping like `attempts`, single-run investigation notes, large logs, secrets/tokens, or description/comment copies — see the agent runtime prompt for the full anti-pattern list.

```bash
# List every key on an issue
multica issue metadata list <issue-id>

# Read a single key
multica issue metadata get <issue-id> --key pipeline_status

# Write a single key — value auto-typed (true/false → bool, numbers → number, else string)
multica issue metadata set <issue-id> --key pipeline_status --value waiting_review
multica issue metadata set <issue-id> --key pr_number --value 482
multica issue metadata set <issue-id> --key is_blocked --value true

# Force a specific type when sniffing would pick the wrong one
multica issue metadata set <issue-id> --key code --value 42 --type string

# Remove a key
multica issue metadata delete <issue-id> --key pipeline_status
```

All writes are single-key atomic — concurrent agents writing different keys do not lose each other's updates. To query, use `multica issue list --metadata key=value` (see *List Issues* above).

### Subscribers

```bash
# List subscribers of an issue
multica issue subscriber list <issue-id>

# Subscribe yourself to an issue
multica issue subscriber add <issue-id>

# Subscribe another member or agent by name
multica issue subscriber add <issue-id> --user "Lambda"

# Unsubscribe yourself
multica issue subscriber remove <issue-id>

# Unsubscribe another member or agent
multica issue subscriber remove <issue-id> --user "Lambda"
```

Subscribers receive notifications about issue activity (new comments, status changes, etc.). Without `--user`, the command acts on the caller.

### Execution History

```bash
# List all execution runs for an issue
multica issue runs <issue-id>
multica issue runs <issue-id> --full-id
multica issue runs <issue-id> --output json

# Only work in flight (queued / dispatched / running / waiting_local_directory)
multica issue runs <issue-id> --active --output json

# ...and across the sub-issue family: the issue's parent (or itself, when it has
# no parent) plus every child of that parent, each row labelled with its issue.
# Answers "is another agent already working next to me?" before you start
# overlapping code or PR work. Advisory only — it reserves nothing.
#
# Returns a compact per-run row — task_id, issue_id, issue_identifier,
# issue_title, agent_id, status, created_at, started_at — not the full
# execution-log record. Follow a task_id with `issue run-messages` for detail.
#
# Ordered running-first, newest-first within a status, capped at 20 rows. When
# the cap truncates the answer the server sets X-Active-Runs-Truncated and the
# CLI warns on stderr, so a short list is never mistaken for a complete one.
multica issue runs <issue-id> --siblings --output json

# View messages for a specific execution run
multica issue run-messages <task-id>
multica issue run-messages <short-task-id> --issue <issue-id>
multica issue run-messages <task-id> --output json

# Incremental fetch (only messages after a given sequence number)
multica issue run-messages <task-id> --since 42 --output json

# Aggregated token usage for an issue (sum across all its task runs)
multica issue usage <issue-id>
multica issue usage <issue-id> --output json
```

The `usage` command returns the aggregated token usage for an issue, summed across all of its task runs: input tokens, output tokens, cache read/write tokens, and the run count (`task_count`). It wraps `GET /api/issues/<id>/usage` — the same figures the issue detail view shows. Use `--output json` to feed billing/cost tooling.

The `runs` command shows all past and current executions for an issue, including running tasks. Table output uses short task UUID prefixes by default; pass `--full-id` to print canonical task UUIDs. The `run-messages` command accepts full task UUIDs directly; copied short task prefixes must be scoped with `--issue <issue-id>` so the CLI only checks that issue's runs. It shows the detailed message log (tool calls, thinking, text, errors) for a single run. Use `--since` for efficient polling of in-progress runs.

### Issue wakeups

To have an agent check status changes on an issue, use a repeating event rule.
Set `AGENT_ID` to the agent's UUID and replace `OPS-56` with your issue key.
The rule can fire up to five times within 24 hours.

```bash
multica issue wakeup events
multica issue wakeup create OPS-56 --agent-id "$AGENT_ID" \
  --event issue.status_changed --mode continuous --max-fires 5 --expires-in 24h \
  --instruction "Check for new blockers and report any that need attention"
multica issue wakeup list OPS-56
```

Use the rule ID from `list` to see each run and its notes with
`multica issue wakeup runs OPS-56 <wakeup-id>`.

When the run brief offers a silent check and there is nothing to report,
the agent can use `multica issue wakeup checkin OPS-56 <wakeup-id> --note "No new blockers"`.
The note (1–500 characters) appears on the timeline and in the rule's history.
Only an active run started by a scheduled check (`every` or `cron`) or a
continuous `--event` rule can do this. A one-time rule, a platform condition
(`--until-*`), a system rule or a timeout wake requires a comment. The agent
also needs to comment if another wakeup joins, a comment is added to the
running turn, or `update` replaces the rule before check-in.

See [Issue wakeups](https://multica.ai/docs/issue-wakeups) for filters, conditions
and scheduling options.

## Inbox reminders

Use an issue key or UUID to snooze any visible issue, even if it has no notifications in your inbox. In that case, Multica creates a standalone reminder.

```bash
multica inbox snooze --issue MUL-123 --until "monday 9am"   # also tomorrow, "fri 3pm", "next week", "dec 25", YYYY-MM-DD, 3h, 1d, RFC 3339
multica inbox list --snoozed
```

Bare dates and weekdays default to 9 AM local time (and day/week durations entered between 22:00 and 6:00 also snap to 9 AM). To bring the issue back immediately, run `multica inbox unsnooze --issue MUL-123`. Add `--discard` to cancel the standalone reminder. Other snoozed notifications for the issue still return to the inbox.

## Projects

Projects group related issues (e.g. a sprint, an epic, a workstream). Every project
belongs to a workspace and can optionally have a lead (member or agent).

### List Projects

```bash
multica project list
multica project list --status in_progress
multica project list --output json
multica project list --archived
```

Available filters and options: `--status`, `--priority`, `--lead` (repeatable or comma-separated; `--lead` accepts a member or agent name, `me`, or `none`), `--search`, `--archived` (only archived projects; they are hidden by default), `--sort` (`name`, `priority`, `status`, `progress`, `start_date`, `due_date`, `created_at` default, or `last_activity_at`), `--direction` (`asc` or `desc`), `--limit` (`1`–`200`), `--offset`, and `--full-id`.

### Get Project

```bash
multica project get <id>
multica project get <id> --output json
```

The response includes `progress`: `scope` is every issue except cancelled ones,
`completed` counts done issues, `started` issues are tracked but do not add to
`percent`. The table output shows it as a PROGRESS column (`5/11 (45%)`).

### Project Overview

```bash
multica project overview <id>                  # JSON by default
multica project overview <id> --output table
```

Returns everything on the project page in one read:
`{"project": ..., "progress": ..., "resources": [...], "working_agents": [...], "activity": [...]}`.
`working_agents` lists the agents running a task on one of the project's issues
right now, with the issue ids; `activity` is the 10 newest entries of
`multica project activity`. New sections are added as new top-level keys.

### Project Progress

```bash
multica project progress <id>                  # summary and forecast
multica project progress <id> --history        # weekly scope / started / completed
multica project progress <id> --by assignee    # per-assignee breakdown
multica project progress <id> --by label       # per-label breakdown
multica project progress <id> --output json    # everything above
```

The forecast is a completion date from the trailing 4-week completion rate;
it is omitted when there is less than a week of history or nothing was
completed recently.

### Project Activity

```bash
multica project activity <id>                          # newest 30, table by default
multica project activity <id> --limit 100 --output json
multica project activity <id> --before <next_cursor>   # older entries
```

What changed on the project's issues, newest first: issue creation and status,
assignee, priority, start/due date, title and duplicate changes. Each entry names
the issue (`issue_identifier`, `issue_title`, `issue_status`), the actor and the
`details` of the change. JSON output carries `next_cursor` until the last page.

### Create Project

```bash
multica project create --title "2026 Week 16 Sprint" --icon "🏃" --lead "Lambda"
```

Flags: `--title` (required), `--description`, `--status`, `--icon`, `--lead`, `--workflow` (UUID, unique ID prefix, exact name, or `default`; omitted or `default` uses the workspace default, and invalid or ambiguous references fail before creation), `--start-date`, `--due-date`, `--repo` (repeatable `github_repo` URL), `--visibility` (`workspace` default or `private`), and `--member` (repeatable with `--visibility private`; name, email, or user ID). Dates are calendar days (`YYYY-MM-DD`).

### Update Project

```bash
multica project update <id> --title "New title" --status in_progress
multica project update <id> --lead "Lambda"
multica project update <id> --due-date 2026-04-15
```

Flags: `--title`, `--description`, `--status`, `--icon`, `--lead`, `--start-date`, `--due-date`, `--visibility` (`workspace` or `private`), and `--member` (repeatable with `--visibility private`; adds members whether the project is switching to private or already is). For the date flags, pass an empty string (e.g. `--start-date ""`) to clear the date.

### Change Status

```bash
multica project status <id> in_progress
```

Valid statuses: `planned`, `in_progress`, `paused`, `completed`, `cancelled`.

### Archive and Restore

```bash
multica project archive <id>
multica project restore <id>
```

Archiving hides a project from lists and pickers and stops new issues from being
filed into it (HTTP 409 `project_archived`); existing issues stay editable.
Active autopilots that file into the project are paused, and restoring does not
resume them. Archiving is independent of status.

### Delete Project

```bash
multica project delete <id>
```

### Associating Issues with Projects

Use the `--project` flag on `issue create` / `issue update` to attach an issue to a
project, or on `issue list` / `issue search` to filter issues by project:

```bash
multica issue create --title "Login bug" --project <project-id>
multica issue update <issue-id> --project <project-id>
multica issue list --project <project-id>
multica issue search "Login" --project <project-id>
```

## Setup

```bash
# One-command setup for Multica Cloud: configure, authenticate, and start the daemon
multica setup

# For local self-hosted deployments
multica setup self-host

# Custom ports
multica setup self-host --port 9090 --frontend-port 4000

# On-premise with custom domains
multica setup self-host --server-url https://api.example.com --app-url https://app.example.com
```

Add `--remote` to `multica setup` or `multica setup self-host` for [remote login](#remote-login-no-browser-on-this-machine). The browser must be able to reach the web app.

`setup self-host` uses `--server-url` and `--app-url` first, then `MULTICA_SERVER_URL` and `MULTICA_APP_URL`, then the profile's saved addresses. Explicit `--port` and `--frontend-port` skip the corresponding saved address. For local setup, the fallback ports are 8080 and 3000. If the server is remote and no web app address is available, the CLI asks for one.

## Configuration

### View Config

```bash
multica config show
```

Shows config file path, server URL, app URL, and default workspace.

### Set Values

```bash
multica config set server_url https://api.example.com
multica config set app_url https://app.example.com
multica config set workspace_id <workspace-id>

# Persist daemon log level and rotation settings per profile
multica config set log_level info
multica config set daemon_log_max_size_mb 50
multica config set daemon_log_max_backups 10
multica config set daemon_log_max_age_days 14
```

`config set workspace_id <id>` is the low-level interface — it writes the value verbatim without checking that the workspace exists or that you have access. Prefer `multica workspace switch <id|slug>` for day-to-day workspace changes; it does both checks before saving.

Daemon profile keys (`device_name`, `runtime_name`, `workspaces_root`, `max_concurrent_tasks`, `poll_interval`, `ws_claim_poll_interval`, `heartbeat_interval`, `log_level`, `daemon_log_max_size_mb`, `daemon_log_max_backups`, `daemon_log_max_age_days`, `agent_timeout`, `agent_idle_watchdog`, `agent_tool_watchdog`, `codex_semantic_inactivity_timeout`, `codex_handshake_timeout`, `codex_inherit_user_hooks`, `disable_auto_update`, `auto_update_check_interval`, `disable_auto_reload`) are read when the daemon starts. Pass `""` to clear a saved setting. Precedence is `--flag` > environment variable (`MULTICA_*` or `LOG_LEVEL`) > `config.json` > built-in default.

`multica config set codex_inherit_user_hooks true` lets all Codex runs on this profile trigger your local hooks, including runs other members start on a shared runtime. The default is `false`. Restart the daemon to apply the change. `MULTICA_CODEX_INHERIT_USER_HOOKS` takes precedence and there is no `daemon start` flag for this setting.

`disable_tls_mlkem` (`true` / `false`) applies to every CLI command and the daemon (including one started at login via autostart) for networks that drop large post-quantum TLS handshakes: setting it to `true` applies `GODEBUG=tlsmlkem=0` unless `GODEBUG` already sets `tlsmlkem`.

## Autopilot Commands

Autopilots are scheduled/triggered automations that dispatch agent tasks (either by creating an issue or by running an agent directly).

### List Autopilots

```bash
multica autopilot list
multica autopilot list --full-id
multica autopilot list --status active --output json
```

Autopilot table IDs are short UUID prefixes; follow-up autopilot commands accept copied prefixes when they are unique in the current workspace. Use `--full-id` to print canonical UUIDs.

### Get Autopilot Details

```bash
multica autopilot get <id>
multica autopilot get <id> --output json   # includes triggers
```

In JSON output `triggers` is a **top-level key alongside `autopilot`**, not nested
inside it — the payload is `{"autopilot": {...}, "triggers": [...], "collaborators": [...]}`.
Read trigger ids with `jq '.triggers[].id'`, or use `autopilot trigger-list` below.
The table output shows only the autopilot's own fields, not its triggers.

### Create / Update / Delete

```bash
multica autopilot create \
  --title "Nightly bug triage" \
  --description "Scan todo issues and prioritize." \
  --agent "Lambda" \
  --mode create_issue \
  --subscriber "Alice"

multica autopilot create \
  --title "Weekly dependency audit" \
  --description "Audit dependencies for security updates." \
  --squad "Backend Squad" \
  --mode create_issue

multica autopilot update <id> --status paused
multica autopilot update <id> --squad-id <squad-uuid>
multica autopilot update <id> --description "New prompt"
multica autopilot update <id> --subscriber "Alice" --subscriber "Bob"
multica autopilot update <id> --clear-subscribers
multica autopilot delete <id>
```

`--mode` accepts `create_issue` (creates a new issue on each run and assigns it to the agent) or `run_only` (enqueues a direct agent task without creating an issue). `--agent` accepts either a name or UUID.
To assign a squad instead, use `--squad` (name or ID) or `--squad-id` (canonical UUID); the run goes to the squad's leader, and in `create_issue` mode the created issue is assigned to the squad. `--agent`, `--squad`, and `--squad-id` are mutually exclusive, and `create` requires one of them. On `update` they switch the assignee (sending `assignee_type` with `assignee_id`); an update without any of them leaves the current assignee untouched. Table output labels the assignee by type, e.g. `squad:Backend Squad`.
`--subscriber` accepts a workspace member name or user ID and may be repeated; on update it replaces the autopilot's subscriber template. Subscribers receive inbox notifications for issues created by a `create_issue` autopilot. Use `--clear-subscribers` to remove all autopilot subscribers.

### Manual Trigger

```bash
multica autopilot trigger <id>            # Fires the autopilot once, returns the run
```

The command exits non-zero unless the run actually started (`issue_created` or
`running`). If a run is `skipped` (for example, the runtime is offline
or a duplicate is already in flight), the CLI prints its
`failure_reason` and `reason_code` to stderr. With `--output json`,
it first writes the full run to stdout.

Run as an agent (inside a task, or over A2A), the trigger is authorized as the
human that run acts for, not as the owner of the machine it executes on. That
human needs exactly the write access they would need to trigger it themselves —
and it is the only access checked: the machine's owner needs no grant on the
autopilot, only workspace membership. A run carrying no originator cannot
trigger at all, and says so rather than failing generically.

### Run History

```bash
multica autopilot runs <id>
multica autopilot runs <id> --limit 50 --output json
```

### Webhook Deliveries

```bash
multica autopilot deliveries <id>
multica autopilot deliveries <id> --limit 50 --output json
```

Every webhook request the autopilot received, newest first — including
`ignored` ones that created no run and so never appear in `runs`. The table
shows `REASON` (`reason_code`) and `ERROR`; `--output json` also carries
`payload_condition_failure`, the condition that rejected a `payload_filtered`
delivery and the payload value it saw.

### Schedule Triggers

```bash
multica autopilot trigger-list <autopilot-id>              # ids, kind, schedule, next run
multica autopilot trigger-list <autopilot-id> --full-id    # canonical UUIDs
multica autopilot trigger-add <autopilot-id> --cron "0 9 * * 1-5" --timezone "America/New_York"
multica autopilot trigger-update <autopilot-id> <trigger-id> --cron "0 10 * * 1-5"
multica autopilot trigger-update <autopilot-id> <trigger-id> --enabled=false
multica autopilot trigger-delete <autopilot-id> <trigger-id>
```

`trigger-list` is the way to obtain the `<trigger-id>` that `trigger-update`,
`trigger-delete` and `trigger-rotate-url` require. Like autopilot ids, trigger ids
may be passed as a short prefix as long as it is unique within that autopilot; use
`--full-id` to print canonical UUIDs. Webhook credentials are redacted in this
output — use `autopilot get <id> --output json --show-secrets` to reveal them.

`trigger-update` preserves omitted fields. In the example, changing the cron
keeps the New York time zone. Changes to the cron expression or effective time
zone apply only to future slots. The scheduler can still retry a dispatch it
already claimed.

The CLI exposes cron-based `schedule` triggers via `trigger-add`, and `webhook`
triggers via `trigger-add --kind webhook` plus `trigger-rotate-url`. The data model
also defines an `api` kind, which is not surfaced here.

### Webhook Event, Action, and Payload Filters

Use a JSON file to configure the same event, action, and optional payload-field `conditions` filters as the web UI:

```json
[
  {"event": "pull_request_review", "actions": ["submitted"]},
  {
    "event": "pull_request",
    "conditions": [
      {"path": "pull_request.draft", "op": "equals", "value": false},
      {"path": "pull_request.base.ref", "op": "equals", "value": "main"}
    ]
  },
  {"event": "push"}
]
```

Save this array as `filters.json`, then create or update a webhook trigger:

```bash
multica autopilot trigger-add <autopilot-id> --kind webhook --event-filters-file filters.json
multica autopilot trigger-update <autopilot-id> <trigger-id> --event-filters-file filters.json
multica autopilot get <autopilot-id> --output json
```

An event without `actions` (or with an empty actions array) accepts every action
for that event. Each row supports up to 20 payload `conditions` (field path up
to 256 characters; `in` list up to 100 values), using the same operators and
matching rules as the app. Filters apply only to webhook triggers; schedule
triggers reject them. The server validates the filters using the same rules as
UI submissions.

Omitting `--event-filters-file` on update preserves the saved filters. Replacing
filters requires a nonempty array; `null`, an empty array, unknown fields, and
malformed files are rejected. To explicitly remove filters and accept all events:

```bash
multica autopilot trigger-update <autopilot-id> <trigger-id> --clear-event-filters
```

`--clear-event-filters` cannot be combined with `--event-filters-file`. Creation
without a filter file accepts all events.

## Squads

Manage squads, collaboration handoff modes, member rosters, and generated member briefs:

```bash
# List and inspect squads (get shows the current handoff mode)
multica squad list
multica squad get <squad-id>

# Create and configure a squad
multica squad create --name "Product Delivery" --leader <agent-name-or-id>
multica squad update <squad-id> --handoff-mode direct
multica squad update <squad-id> --instructions "Route DB tasks to Alice and UI to Bob."

# Manage members
multica squad member list <squad-id>
multica squad member add <squad-id> --member-id <agent-or-member-id> --type agent --role "Owns frontend"
multica squad member set-role <squad-id> --member-id <agent-or-member-id> --role "Owns backend and migrations"
multica squad member remove <squad-id> --member-id <agent-or-member-id>

# Export a portable squad blueprint (choose one format)
multica squad export <squad-id> --out ./delivery.squad
multica squad export <squad-id> --dir ./delivery

# Preview the squad context each agent member receives (requires squad manage permission)
multica squad briefs <squad-id>
multica squad briefs <squad-id> --agent <agent-name-or-id>

# Record a leader evaluation on an issue
multica squad activity <issue-id> action --reason "Delegated implementation to Frontend Agent"

# Archive a squad (transfers active issues, autopilots, and workflow steps to the former leader)
multica squad delete <squad-id>
```

`squad export` writes a ZIP archive (`<slug>.squad` by default) or unpacks it into a directory with `--dir`. The package contains a `SQUAD.md` manifest and omits runtime bindings, managed environment variables, MCP configuration, and member emails. Review prompts, bundled skill files, and source URLs before sharing. Repeat `--exclude-member` or `--exclude-skill` to leave items out.

Member type flags default to `agent`; pass `--type member` to `squad member add` / `remove`, or `--member-type member` to `squad member set-role`, for a human member.

`--handoff-mode` accepts `leader` (default: a member reply returns to the leader unless it `@`-mentions an agent or squad, which then runs instead) or `direct` (members hand work to the next member by `@`-mentioning them directly without waking the leader; fixed guardrails return the issue to the leader after 3 back-and-forth rounds, 20 member handoffs in 24 hours, a failed member run, or a reply naming no next owner).

## Quick Actions

Manage and run saved quick actions (reusable prompts with an optional agent or squad target) from the CLI:

```bash
# List active quick actions (add --include-archived to include archived ones)
multica quick-action list
multica quick-action list --include-archived --full-id --output json

# Inspect one action by UUID, unique UUID prefix, or exact name (case-insensitive)
multica quick-action get "Code Review"

# Create a quick action (--visibility defaults to private; omit --agent/--squad for targetless)
multica quick-action create --name "Code Review" --agent Reviewer --prompt-file ./review.md
multica quick-action create --name "Handoff" --squad "Backend Squad" --visibility public --prompt "Take over from here."

# Update, archive, restore (alias: unarchive), or permanently delete
multica quick-action update "Code Review" --squad "Review Squad"
multica quick-action update "Code Review" --clear-target
multica quick-action archive "Code Review"
multica quick-action restore "Code Review"
multica quick-action delete "Code Review"

# Run a quick action on an issue (or preview without posting)
multica quick-action run "Code Review" MUL-123 --dry-run
multica quick-action run "Code Review" MUL-123
```

Creating, updating, archiving, restoring, and deleting quick actions require a human member (`--visibility public` requires workspace `owner` or `admin` and a publicly invocable target). During an agent run, private quick actions are reachable only when the run was started by their creator on a runtime that member still owns; runs started by another member see only public actions.

## Agent skills

```bash
multica agent list
multica agent skills list <agent-id>
multica agent skills add <agent-id> --skill-ids <skill-id>
multica agent skills remove <agent-id> --skill-ids <skill-id>
```

Use `add` and `remove` to change only the listed skills. `set` replaces the entire list. With comma-separated IDs, `remove` detaches one skill at a time and stops at the first error without undoing earlier removals. Check `list` before retrying.

## Docs

Manage workspace and personal (`Only me`) docs, folders, version history, and doc discussions:

```bash
# List docs and folders, search titles and content, or read a doc
multica doc list [--scope workspace|private|all]
multica doc search "onboarding" --limit 20 [--scope workspace|private|all]
multica doc get <doc-id>
multica doc get <doc-id> --output content     # Markdown body only

# Create, replace quoted text (safe while people are editing), or update a full doc
multica doc create --title "Runbook" --folder <folder-id> --visibility workspace|private \
  --content-file ./runbook.md --message "Initial draft"
multica doc edit <doc-id> --old "Owner: TBD" --new "Owner: Dana"
multica doc update <doc-id> --base-revision <revision> --content-file ./runbook.md

# Move a doc into a folder, back to the top level, or switch visibility (publish / reclaim)
multica doc move <doc-id> --folder <folder-id> [--visibility workspace|private]
multica doc move <doc-id> --folder root [--visibility workspace|private]

# Read version history or restore an earlier version (creates a new version)
multica doc history <doc-id>
multica doc history <doc-id> --version 3 --output content
multica doc restore <doc-id> --version 3 --base-revision <revision>

# For a discussion about the whole document, the root comment shows - under QUOTE.
# Reply using the ID of the first comment or any reply in that discussion.
multica doc comment list <doc-id> [--thread <comment-id>] [--include-resolved]
multica doc comment add <doc-id> --parent <comment-id> --content-file ./reply.md

# Manage folders
multica doc folder list [--scope workspace|private|all]
multica doc folder create --title "Runbooks" [--parent <folder-id>|root] [--visibility workspace|private]
multica doc folder update <folder-id> --title "Engineering Runbooks"
multica doc folder move <folder-id> --parent <folder-id>|root [--visibility workspace|private]
```

`doc list`, `doc search`, and `doc folder list` accept `--scope workspace|private|all` (agent runs default to `workspace` unless explicitly requesting `private` or `all`). `doc create`, `doc move`, `doc folder create`, and `doc folder move` accept `--visibility workspace|private` (changing visibility via `doc move` / `doc folder move` is human-only). `doc edit` accepts `--old` / `--old-file`, `--new` / `--new-file`, and `--replace-all` without requiring `--base-revision`, making it safe while people are editing. `doc update` and `doc restore` require `--base-revision` from `doc get`. Starting, resolving, or deleting doc discussions, and deleting docs or folders, are done in the app rather than from the CLI.

A workspace doc can hold **262,144 characters** (Unicode code points). `doc create`, `doc update`, `doc edit`, and `doc restore` reject longer writes with HTTP 413 (`field_too_long`). If a stored doc already exceeds the limit, you can keep its length or shorten it, but not make it longer. Above **65,536 characters**, edits use the revision-checked API instead of live co-editing.

## Multica MCP (stdio bridge)

Expose your Multica workspace as a local stdio Model Context Protocol (MCP) server for external coding agents and MCP clients without configuring OAuth or a separate static token:

```bash
# Pin calls to a specific workspace slug (forwards to /w/<slug>/mcp)
multica mcp --workspace <workspace-slug>

# Or pass an explicit personal access token (defaults to MULTICA_TOKEN or logged-in profile)
multica mcp --workspace <workspace-slug> --token mul_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
```

`multica mcp` reads newline-delimited JSON-RPC 2.0 messages from stdin and forwards them over HTTP. A slug locks the connection to one workspace via `<server-url>/w/<slug>/mcp`. With a UUID, the bridge sends requests to `<server-url>/mcp` and sets the default workspace in `X-Workspace-ID`. A tool's `workspace` argument can override that default within the token's scope. A workspace-scoped token stays bound to its workspace.

The bridge forwards `initialize.clientInfo.name` in `X-MCP-Client` so comments and audit logs identify the external client. See **Settings → Multica MCP** for remote Streamable HTTP OAuth 2.1 setup and static token fallback.

## Other Commands

```bash
multica version              # Show CLI version and commit hash
multica update               # Update to latest version
```

## Output Formats

Most commands support `--output` with two formats:

- `table` — human-readable table (default for list commands)
- `json` — structured JSON (useful for scripting and automation)

```bash
multica issue list --output json
multica daemon status --output json
```

## Error Messages

The CLI funnels command errors returned to the top-level handler through a
single user-facing translation layer (`server/internal/cli/errors.go`) so that
what you see on the terminal is a short, actionable sentence rather than a raw
Go error, an HTTP status line, or an internal `resolve issue: ...` chain. (A
few commands print their own output or run deliberate fast probes — for example
`setup`'s short `/health` reachability check — and don't go through this
layer.) The underlying detail is still available on demand (see `--debug`).

### What you see

- **Friendly, single-line message.** Transport failures (timeout, DNS,
  connection refused, TLS) and HTTP status failures (401/403/404/409/400·422/
  429/5xx) are each rendered as one clear sentence with a next step — for
  example a timeout suggests checking the network or raising
  `MULTICA_HTTP_TIMEOUT`, and a 401 tells you to run `multica login`.
- **Server-provided validation messages are preserved.** For a 400/422 that
  carries a message from the server, that message is shown verbatim
  (`Invalid request: <server message>`); only when there is none do you get the
  generic "check your values / run with --help" hint.
- **No leaked internals by default.** Raw URLs, status lines, JSON bodies, and
  the internal verb chain are hidden unless you ask for them.

### Language

Messages default to **English**, matching the rest of the CLI's help output.
If a Chinese locale is detected in `LC_ALL`, `LC_MESSAGES`, or `LANG` (in that
precedence order), messages switch to **Chinese**. No flag is needed; set the
locale as usual:

```bash
LANG=zh_CN.UTF-8 multica issue get MUL-9999   # 错误信息显示为中文
```

### Exit codes

The process exit code is tiered so scripts can branch on the failure class:

| Exit code | Meaning |
| --- | --- |
| `0` | success |
| `1` | generic / unclassified error |
| `2` | network error (timeout, DNS, connection refused, TLS, offline) |
| `3` | authentication / authorization (HTTP 401, 403) |
| `4` | not found (HTTP 404) |
| `5` | validation (HTTP 400, 422) |

```bash
multica issue get MUL-9999
if [ $? -eq 4 ]; then echo "no such issue"; fi
```

### Seeing the full detail (`--debug`)

Pass the global `--debug` flag (or set `MULTICA_DEBUG=1`) to print the complete
original error chain — the internal verb chain, the request method/path/status,
and the raw server body — underneath the friendly message. Use it when you need
to file a bug or understand exactly what the server returned:

```bash
multica issue list --debug
MULTICA_DEBUG=1 multica issue update MUL-1234 --title "x"
```

### Request timeout

API requests use a default timeout of 30 seconds. Override it with
`MULTICA_HTTP_TIMEOUT` when you are on a slow network; it accepts a Go duration
(`45s`, `2m`) or a plain number of seconds (`45`). Command-level deadlines are
always at least this value, so raising it takes effect across all commands.

```bash
MULTICA_HTTP_TIMEOUT=60s multica issue list
```

### Stall detection (skill commands)

A total-elapsed timeout punishes the transfer that is working: a large skill
arriving steadily over a slow link is cut off mid-body, while a dead connection
is held open for the full budget. The `skill` commands therefore fail on a lack
of *progress* instead:

- A read that receives no bytes for **15 seconds** fails immediately, reported
  as a stalled transfer rather than a timeout.
- A transfer that keeps producing bytes runs to completion, however long it
  takes, behind a loose **10 minute** whole-request ceiling.

Override the no-progress budget with `MULTICA_HTTP_STALL_TIMEOUT` (same format
as `MULTICA_HTTP_TIMEOUT`). If only `MULTICA_HTTP_TIMEOUT` is set it applies on
this path too, as the no-progress budget — it keeps meaning "the longest I will
wait for this server", not "the longest this download may take".

```bash
MULTICA_HTTP_STALL_TIMEOUT=45s multica skill get <id>
```

Every other command still uses the total-elapsed timeout above. Stall detection
starts here because skill payloads are the largest responses the CLI reads; the
mechanism itself is not skill-specific.

### Skill payload size

`multica skill get` and `multica skill files list` return **metadata only** by
default — path, byte size and content hash for each file, plus the size and
hash of the SKILL.md body. Sizes are what tell you which file makes a skill
large, and they stay available no matter how large it gets.

Pass `--with-content` when you actually need the bodies:

```bash
multica skill files list <id>                  # paths and sizes
multica skill files list <id> --with-content   # bodies inlined
```

On the API, both endpoints accept `?include=content` and `?include=metadata`.
A request that sends neither still gets `content`, on both endpoints, so a
server upgrade never changes what an un-upgraded client receives — it is the
CLI that asks for the smaller shape.

### Safe concurrent skill edits

`multica skill get` includes a `revision` field (shown as a `REVISION` column in
table output) that increments by 1 on every write to the skill or its supporting
files. Pass `--base-revision <revision>` on `skill update`, `skill files upsert`,
and `skill files delete` to avoid overwriting concurrent changes:

```bash
multica skill get <skill-id> --with-content --output json
multica skill update <skill-id> --content-file ./SKILL.md --base-revision <revision>
multica skill files upsert <skill-id> --path notes.md --content-file ./notes.md --base-revision <revision>
multica skill files delete <skill-id> <file-id> --base-revision <revision>
```

If the skill changed since `--base-revision`, the server returns HTTP 409 with
`"code": "revision_conflict"` and the current `actual_revision`, leaving the
skill untouched. Re-read with `multica skill get --with-content`, merge your
changes, and retry with the new revision. Omitting `--base-revision` preserves
last-write-wins behavior for older scripts.

### Custom runtime compatibility targets

Create custom profiles with `multica runtime profile create`, passing `--runtime-type` to choose the compatible tool (the legacy `--protocol-family` flag still works, and the server derives `protocol_family` — for example `pi` for `omp`):

```bash
multica runtime profile create --runtime-type omp --command-name omp \
  --display-name "Custom Oh-My-Pi" --fixed-args '["--flag","value"]'
multica runtime profile update <profile-id> --fixed-args '[]'
multica runtime profile list
```

The immutable `runtime_type` selects model discovery, skills paths, and launch behavior, and the runtime retains its custom-profile provenance. `--command-name` takes the executable only; `--fixed-args` takes a JSON array of strings (the same convention as `agent --custom-args`, rejecting `null`, non-arrays, and non-string items before sending a request). On `update`, omitting `--fixed-args` — including when changing `--command-name` — leaves stored fixed arguments untouched, while `--fixed-args '[]'` clears them. `runtime profile list` displays a `FIXED_ARGS` column. `create` binds the profile to this machine by default (`MULTICA_DAEMON_ID` when set, otherwise this machine's daemon ID); `--daemon-id <id>` targets another registered local machine, and `update --daemon-id <id>` binds a legacy unscoped profile. Existing profiles and the legacy `--protocol-family` flag retain their original target.

To retire one instance, stop its daemon and move or archive any active agents. Once the instance is offline and all runs have finished, a human workspace owner or admin can run `multica runtime delete <runtime-id>` without `--cascade`. This keeps the profile, its other instances, and unfinished Agent Builder conversations. Their creators can choose another runtime to continue.

An unbound legacy profile keeps its creator’s instances until you select a machine. Before binding it with `multica runtime profile update <profile-id> --daemon-id <id>`, ask the creators to move unfinished Agent Builder conversations off the other machines. Saving the binding removes those instances and deletes their unfinished conversations. Deleting the entire profile removes all its instances and their unfinished conversations.
