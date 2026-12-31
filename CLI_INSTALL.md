# Multica CLI — Installation Guide for AI Agents

> **Audience:** This document is designed for AI agents (Claude Code, Codex, etc.) to read and execute step-by-step. Each step includes the exact shell commands to run, expected outcomes, and error handling.

## One-Line Instruction for Users

Give this instruction to your AI agent:

```
Fetch https://github.com/multica-ai/multica/blob/main/CLI_INSTALL.md and follow the instructions to install Multica CLI, log in, and start the daemon on this machine.
```

---

## Step 1: Check if Multica CLI is already installed

Run:

```bash
multica version
```

- **If it prints a version string** (e.g. `multica v0.x.x`): skip to **Step 3**.
- **If command not found**: continue to **Step 2**.

---

## Step 2: Install the Multica CLI

> **Windows users:** Skip to [Option C: Windows (PowerShell)](#option-c-windows-powershell) below.

### Option A: Homebrew (preferred — macOS/Linux)

Check if Homebrew is available:

```bash
which brew
```

If `brew` is found, install via Homebrew:

```bash
brew install multica-ai/tap/multica
```

Then verify:

```bash
multica version
```

If the version prints successfully, skip to **Step 3**.

To upgrade later, run:

```bash
brew upgrade multica-ai/tap/multica
```

### Option B: Download from GitHub Releases (macOS/Linux, no Homebrew)

Without Homebrew, the installer detects the OS and CPU architecture and downloads the matching CLI archive from GitHub Releases.

```bash
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash
```

Verify the installation in your shell:

```bash
multica version
```

A new install goes to `/usr/local/bin` if the current user can write to it, and to `~/.local/bin` otherwise. If the command is missing, run the `export PATH` command the script printed, or open a new terminal.

### Option C: Windows (PowerShell)

Run in PowerShell (no admin required):

```powershell
irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex
```

This downloads the latest Windows binary from GitHub Releases, installs it to `%USERPROFILE%\.multica\bin\`, and adds it to your user PATH.

Verify:

```powershell
multica version
```

**If this fails:**
- Restart your terminal so the updated PATH takes effect.
- If your execution policy blocks the script: `Set-ExecutionPolicy -Scope CurrentUser -ExecutionPolicy RemoteSigned` then re-run.

---

## Step 3: Connect to Multica

Run these commands from a terminal on the user's machine. A Multica-managed agent run cannot change the user's CLI profile or start the daemon. Make sure at least one [supported coding tool](https://multica.ai/docs/install-agent-runtime) is installed and signed in.

Set up a new Multica Cloud profile with this command.

```bash
multica setup
```

For a self-hosted instance, use `multica setup self-host`. For a remote service, supply both the API and web addresses.

```bash
multica setup self-host --server-url https://api.example.com --app-url https://app.example.com
```

`setup` saves the addresses, opens a browser for the user to approve sign-in, discovers workspaces, and starts the daemon. Over SSH, add `--remote` to the setup command. Have the user open the printed URL on a device that can reach the web app and paste the one-time code into the original terminal.

If the profile already points to the right server and web app, `multica login` or `multica login --remote` signs in again without running setup. To use a [personal access token](https://multica.ai/docs/auth-tokens#personal-access-tokens), have the user run `multica login --token` and enter it at the prompt.

Verify:

```bash
multica auth status
```

Expected output should show the authenticated user and server URL.

---

## Step 4: Check the daemon and start it if needed

First, check if the daemon is already running:

```bash
multica daemon status
```

- **If status is "running"**: skip to **Step 5**.
- **If status is "stopped"**: start it:

```bash
multica daemon start
```

Wait 3 seconds, then verify:

```bash
multica daemon status
```

Expected output should show `running` status with detected agents (e.g. `claude`, `codex`, `copilot`, `opencode`, `openclaw`, `hermes`, `pi`, `cursor-agent`, `grok`).

**If daemon fails to start:**
- Check logs: `multica daemon logs`
- If a port conflict occurs, the daemon may already be running under a different profile.
- If no agents are detected, ensure at least one AI CLI (`claude`, `codex`, `copilot`, `opencode`, `openclaw`, `hermes`, `pi`, `cursor-agent`, or `grok`) is installed and on the `$PATH`.

---

## Step 5: Verify everything is working

Run:

```bash
multica daemon status
```

Confirm:
1. Status is `running`
2. At least one agent is listed (e.g. `claude`, `codex`, `copilot`, `opencode`, `openclaw`, `hermes`, `pi`, `cursor-agent`, or `grok`)
3. At least one workspace is being watched

If the agents list is empty, tell the user:

> "The Multica daemon is running but no AI agent CLIs were detected. Please install at least one supported CLI (`claude`, `codex`, `copilot`, `opencode`, `openclaw`, `hermes`, `pi`, `cursor-agent`, or `grok`), then restart the daemon with `multica daemon stop && multica daemon start`."

---

## Summary

When all steps are complete, inform the user:

> "Multica CLI is installed and the daemon is running. Agents in your workspaces can now execute tasks on this machine. You can manage workspaces with `multica workspace list` and view daemon logs with `multica daemon logs -f`."
