# Self-Hosting Setup (for AI Agents)

This document is designed for AI agents to execute. Follow these steps exactly to deploy a local Multica instance and connect to it.

## Prerequisites

- Git, curl, OpenSSL, Docker, and Docker Compose v2 or later on macOS or Linux
- At least one [supported AI coding tool](https://multica.ai/docs/install-agent-runtime) on `PATH` and signed in, such as `claude` or `codex`

Run setup in a local terminal outside Multica-managed agent runs. The installer can download the CLI from GitHub Releases without Homebrew. The manual steps below use Make and Homebrew.

## Install

```bash
# Install CLI + provision self-host server
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash -s -- --with-server

# Configure CLI for localhost, authenticate, and start daemon
multica setup self-host
```

Wait for the server output `✓ Multica server is running and CLI is ready!` before running `multica setup self-host`.

**Expected result:**
- Frontend at http://localhost:3000
- Backend at http://localhost:8080
- `multica` CLI installed and configured for localhost

## Alternative: Manual Setup

```bash
git clone https://github.com/multica-ai/multica.git
cd multica
make selfhost
brew install multica-ai/tap/multica
multica setup self-host
```

The `multica setup self-host` command will:
1. Check the backend and save the [resolved addresses](https://github.com/multica-ai/multica/blob/main/CLI_AND_DAEMON.md#setup). With no URL overrides or saved addresses, these are `http://localhost:8080` and `http://localhost:3000`.
2. Open a browser for login. Use the emailed code when SMTP or Resend is configured. Otherwise, read the generated code from the backend logs.
3. Discover workspaces automatically
4. Start the daemon in the background

## Verification

```bash
multica daemon status
```

Should show `running` with detected agents.

## Stopping

```bash
# Stop the daemon
multica daemon stop

# Stop the Compose stack created by the installer
cd "${MULTICA_INSTALL_DIR:-$HOME/.multica/server}" &&
  docker compose -f docker-compose.selfhost.yml down
```

For the manual setup, run `make selfhost-stop` from the cloned repository instead.

## Custom Ports

Before `.env` exists, `make selfhost SELFHOST_AUTO_PORTS=1` (or `make selfhost-build SELFHOST_AUTO_PORTS=1`) uses Node.js to replace only occupied host ports. Do not combine this with explicit ports. Use the saved `PORT` and `FRONTEND_PORT` from `.env` in step 3 below. For an existing installation, change the ports manually.

If the default ports (8080/3000) are in use:

1. Edit `.env` and change `PORT` and `FRONTEND_PORT`. These are host ports; the
   containers keep listening on 8080/3000 internally, so no rebuild is needed.
2. Run `make selfhost`
3. Run `multica setup self-host --port <PORT> --frontend-port <FRONTEND_PORT>`

Edit the file rather than relying on environment variables: `make` `include`s
`.env`, so a value in the file outranks the same variable from your shell
(`PORT=9100 make selfhost` is ignored when `.env` sets `PORT`). A command-line
assignment does take effect (`make selfhost PORT=9100`), and Docker Compose
invoked directly is the reverse again — there the environment outranks `.env`.

`BACKEND_PORT` is an optional alias that overrides `PORT` for the backend;
`API_PORT` and `SERVER_PORT` follow in that order. Whichever route you use, the
startup output is read back from Docker Compose, so the address it prints is the
one the stack is actually published on.

## Troubleshooting

- **Backend not ready:** `docker compose -f docker-compose.selfhost.yml logs backend`
- **Frontend not ready:** `docker compose -f docker-compose.selfhost.yml logs frontend`
- **Daemon issues:** `multica daemon logs`
- **Health checks:** `curl http://localhost:8080/health` for liveness, `curl http://localhost:8080/readyz` for dependency-aware readiness
