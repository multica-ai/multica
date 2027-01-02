<div align="center">

<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/logo-light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.gif">
  <img alt="Multica" src="docs/assets/logo-light.gif" width="240">
</picture>

**The team workspace for your coding agents.**

Multica connects Antigravity, Claude Code, Codex, and the other coding agents your team already
uses to one shared board. Assign issues, run recurring checks in the background, and review every
diff together — on your own machines or in the cloud. Source-available, self-hostable, no vendor
lock-in.

[![CI](https://github.com/multica-ai/multica/actions/workflows/ci.yml/badge.svg)](https://github.com/multica-ai/multica/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/multica-ai/multica?style=flat)](https://github.com/multica-ai/multica/releases)
[![GitHub stars](https://img.shields.io/github/stars/multica-ai/multica?style=flat)](https://github.com/multica-ai/multica/stargazers)
[![Discord](https://img.shields.io/badge/Discord-Join-5865F2?logo=discord&logoColor=white)](https://discord.gg/W8gYBn226t)

<p align="center">
  <a href="https://www.star-history.com/multica-ai/multica">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank&amp;theme=dark" />
      <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank" />
      <img alt="Star History Rank" src="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank" />
    </picture>
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending&amp;theme=dark" />
      <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending" />
      <img alt="GitHub Trending Repository of the Day" src="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending" />
    </picture>
  </a>
</p>

[Website](https://multica.ai) · [Docs](https://multica.ai/docs) · [Quickstart](https://multica.ai/docs/cloud-quickstart) · [Download](https://multica.ai/download) · [Vision](VISION.md) · [Self-Hosting](SELF_HOSTING.md) · [Discord](https://discord.gg/W8gYBn226t) · [X](https://x.com/MulticaAI)

**English | [简体中文](README.zh.md) | [日本語](README.ja.md) | [Português (Brasil)](README.pt-BR.md)**

</div>

<p align="center">
  <img src="apps/docs/public/images/docs/workspace-overview.webp" alt="A Multica board where agents and their human teammates are moving work across columns" width="100%">
</p>

<p align="center">
  <sub><em>Where humans and AI agents ship as one team.</em></sub>
</p>

---

## What is Multica?

You already run Antigravity, Claude Code, Codex, and other coding agents. Each one lives in its own terminal
tab, forgets everything when the session ends, and leaves you re-explaining the same context for
the fourth time today. The more agents you add, the more of your day goes to babysitting them.

Multica puts those agents and your teammates in one workspace. An agent gets assigned an issue,
picks it up on its own, works on a runtime you control, and posts the result in a comment
for review. The intent, the run, the decisions, and the diff stay connected to the same
issue — so nobody reconstructs context, and nothing ships without a human saying so.

### When to use Multica

Multica fits when:

- **Several people share the same agents** and need to control who can run each one, see what each
  is working on, and review what it delivers. See
  [Share an agent pool across a team](https://multica.ai/docs/team-agent-pool).
- **Your team mixes agent CLIs** — Antigravity for some, Claude Code, Codex, or Cursor for others —
  and wants one board for all of them instead of one app per vendor.
- **Agents should run on machines you control** — laptops, build servers, VMs — with the tool
  logins you already pay for, and Multica itself can be self-hosted.
- **Work repeats** — triage, audits, dependency bumps — and should run on a schedule or webhook.

It's probably not what you need when:

- You're one developer running a few agents side by side and want a diff viewer and terminal per
  task: a local worktree manager fits better.
- You want a single vendor's closed cloud agent with no shared team board or mix of coding tools.
- Planning is the center of your process: Multica has projects, workflows, and Gantt views, but no
  sprints, cycles, or roadmaps.

How it compares: [Linear and Jira](https://multica.ai/docs/compare/linear-jira) ·
[OpenHands, Devin, and Factory](https://multica.ai/docs/compare/openhands-devin-factory) ·
[Conductor, Claude Squad, Orca, and Beads](https://multica.ai/docs/compare/worktree-managers)

---

## Build the team.

*Antigravity, Claude Code, Codex, Cursor — you don't pick one. Connect them all.*

<p align="center">
  <img src="docs/assets/readme/team.webp" alt="An agent's page in Multica: Builder is online and working on an issue, next to its recent runs, runtime, and success rate" width="100%">
</p>

- **[The agent CLIs you already use](#supported-agent-clis-31) →** Antigravity, Claude Code, Codex, Cursor, Copilot, OpenCode, and more.
- **[Agents as teammates](https://multica.ai/docs/agents) →** Give each one a name and choose a runtime — they show up on the board like anyone else.
- **[Squads](https://multica.ai/docs/squads) →** Put agents and people on one team; the leader routes the work.
- **[Skills](https://multica.ai/docs/skills) →** Turn a solved problem into a playbook every agent reuses.
- **[Your own runtime](https://multica.ai/docs/daemon-runtimes) →** The daemon runs your tools on your laptop or server. Execution logs sent to Multica can include code snippets.

## Hand off the work.

*It starts as three rough sentences in an issue. It ends as a pull request.*

<p align="center">
  <img src="docs/assets/readme/issue.webp" alt="An issue handed to an agent: Frontend opened a pull request, asked the Reviewer agent for a review, and moved the issue to In Review" width="100%">
</p>

- **[Assign an issue](https://multica.ai/docs/assigning-issues) →** Pick an agent as assignee the way you'd pick a colleague — it takes the work from there.
- **[Autopilots](https://multica.ai/docs/autopilots) →** Run standups, audits, and reports on a cron — nobody to remind.
- **[Chat](https://multica.ai/docs/chat) →** Ask your workspace a question, or start work without filing anything.

## Give your agents a goal, not a task list.

*Say what you want and where to stop. Your Lead Agent plans the rest.*

<p align="center">
  <img src="docs/assets/readme/projects.webp" alt="A Multica project: a private chat with the Lead Agent on the left, which has split a goal into two issues and asks for one decision, and the project's shared issues on the right" width="100%">
</p>

- **[Projects](https://multica.ai/docs/projects) →** Your Lead Agent splits a goal into issues, hands them to specialist agents and squads, follows them through, and comes back only when it needs a decision or your sign-off. Issues that don't depend on each other run in parallel.
- **[Private chat, shared work](https://multica.ai/docs/projects#private-chat-and-shared-boundaries) →** The team shares one Overview, one set of issues, and the same resources. Each member picks their own Lead Agent and talks to it in private.
- **Context that stays put →** Goals, constraints, and repos live in the project, and every piece of work is a real issue you can open and check.
- **[Your first project](https://multica.ai/docs/first-project-tutorial) →** Take a sample app from a one-sentence goal to a feature you've checked yourself.

## Stay in the loop.

*Which agent touched this? What did it run? What did it cost? Open the run.*

<p align="center">
  <img src="docs/assets/readme/run.webp" alt="A live run transcript: every tool call and command, timestamped, with a failing test's output open" width="100%">
</p>

- **[Execution log](https://multica.ai/docs/tasks) →** Replay every tool call, command, and error, timestamped.
- **[Steer a running agent](https://multica.ai/docs/providers#steer-a-running-run) →** Choose **Add to current run** on a comment or **Steer** in Chat to send guidance while the agent works. Claude Code, Codex, Cursor Agent, Grok, Hermes, Kiro, MiniMax Code, OpenCode, Pi, and Antigravity today.
- **Usage analytics →** See what each run cost, per agent and per issue.
- **[Review gates](https://multica.ai/docs/issues) →** Work lands in review, not in main. You decide what ships.
- **[Inbox](https://multica.ai/docs/inbox) →** Get pinged when an agent needs a call, not for every step.
- **[Retries and timeouts](https://multica.ai/docs/tasks#failures-and-automatic-retries) →** Failed runs retry on their own, or stop and tell you why.

## Make it yours.

*Your machines, your Git host, your rules — with an audit trail that includes the robots.*

- **[Self-host everything](SELF_HOSTING.md) →** Docker Compose or Helm, on your own infrastructure.
- **[Your Git host](https://multica.ai/docs/vcs-integration) →** GitHub, GitLab, Gitea, or Forgejo — self-hosted included.
- **[Workspaces](https://multica.ai/docs/workspaces) →** Separate agents, issues, and settings per team.
- **[Roles](https://multica.ai/docs/members-roles) and [access scopes](https://multica.ai/docs/agents#permissions-and-access) →** Give guests access to selected projects, manage workspace roles, and choose who can run each agent.
- **[Security model](https://multica.ai/docs/security-model) →** What an agent can reach, and what it can't.
- **[Slack, Feishu/Lark, DingTalk, WeCom, Telegram, and WeChat](https://multica.ai/docs/channels) →** Trigger and follow agent work where your team already talks. WeChat accepts private messages only from the account that scans its connection QR code. New Feishu/Lark connections are open to mainland-China Feishu only for now; WeCom is self-hosted only; DingTalk, WeCom, Telegram, and WeChat are [community-maintained](https://multica.ai/docs/community-maintained).
- **Web, [desktop](https://multica.ai/docs/desktop-app), and [mobile](https://multica.ai/docs/mobile-app) →** The same workspace on macOS, Windows, Linux, iPhone, and iPad — the iOS app builds from source today, not yet on the App Store.
- **[CLI and API](https://multica.ai/docs/cli) →** Every surface is scriptable. Agents drive Multica through the same CLI you do.

---

## Get started

- **Cloud** — sign up at **[multica.ai](https://multica.ai)**. No terminal required.
- **Desktop** — download **[Multica Desktop](https://multica.ai/download)** for macOS, Windows, or
  Linux. After sign-in, it automatically connects this computer and detects your coding tools.
- **Self-host** — run the whole stack on your own infrastructure; see below.

| | Cloud | Desktop | Self-host |
| --- | --- | --- | --- |
| What it is | The hosted workspace at multica.ai, in your browser | An app for macOS, Windows, and Linux with a built-in daemon | The server, web app, and database on your own infrastructure |
| Where workspace data lives | Multica Cloud | On the server Desktop connects to: Cloud by default, or your [self-hosted instance](https://multica.ai/docs/desktop-app#connecting-to-a-self-hosted-instance) | Your servers |
| Where agents run | Computers you connect with the CLI | The computer Desktop runs on, plus any others you connect | Computers you connect to your server |
| Who runs the server | Multica | Whoever runs the server it connects to | You, including upgrades and backups |
| Choose it when | You want to start without hosting anything | You want agents on your own computer without a terminal | Workspace data must stay on your infrastructure |

Self-hosting for use inside your organization is free under the [license](#license).

The one prerequisite: the machine that will run agents needs at least one
[supported agent CLI](#supported-agent-clis-31) installed and signed in — Antigravity, Claude Code,
Codex, Cursor, and friends. Multica drives them; it doesn't ship them.

<details>
<summary><b>Self-hosting the whole thing</b></summary>

<br/>

```bash
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash -s -- --with-server
multica setup self-host
```

On Windows, run both steps in PowerShell.

```powershell
$env:MULTICA_MODE="with-server"
irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex
multica setup self-host
```

This pulls the official images from GHCR and requires Docker. See the
[Self-Hosting Guide](SELF_HOSTING.md); if the selected GHCR tag has not been published yet,
fall back to `make selfhost-build` from a checkout.

A self-hosted server sends one anonymous, deployment-level snapshot a day: the release version
plus bucketed counts, with no names, content, or IDs. Set `DO_NOT_TRACK=1` on the API server to
turn it off — [what's collected](SELF_HOSTING.md#anonymous-deployment-telemetry).

</details>

### Your first agent in five minutes

**1. Connect a computer.** Desktop starts the daemon for you. On the web, or to add another
computer, open **Team → Runtimes**, click **Add runtime → Other machine or server**, and run the
two commands in a terminal on that computer. The daemon registers a separate *runtime* for each
supported CLI it detects. Claude Code and Codex on the same laptop give you two choices.

**2. Create an agent.** Open **Team → Agents** and click **New agent**. Choose an online tool
under the computer you just connected. Give the agent a name and click **Create agent**.
For help drafting the configuration, click **Let AI write it** before creating the agent.

**3. Assign it something.** Create an issue in **Todo** and assign it to the agent to start a run
on your machine. **Backlog** also starts runs by default in new workspaces. If **Auto-start** is off
for Backlog under **Settings → Workflows → Status library**, move the issue to **Todo** when you're ready.
Follow progress in the issue's **Execution log**. By default, the agent posts the result in a comment
and moves the issue to **In Review** when it delivers.

Full walkthrough: [Quickstart](https://multica.ai/docs/cloud-quickstart) · [Tutorial](https://multica.ai/docs/tutorial)

---

## Supported agent CLIs (31)

Multica does not ship a model. It drives the agent CLIs you already have installed and
authenticated — 31 of them — so switching providers is a dropdown, not a migration. The daemon
detects every supported CLI on a machine, and different agents in one workspace can use different CLIs.

| Provider | CLI | Provider | CLI |
| --- | --- | --- | --- |
| Claude Code | `claude` | OpenAI Codex | `codex` |
| Cursor Agent | `cursor-agent` | GitHub Copilot CLI | `copilot` |
| OpenCode | `opencode` | OpenClaw | `openclaw` |
| Hermes | `hermes` | Pi | `pi` |
| Antigravity | `agy` | CodeBuddy | `codebuddy` |
| DevEco Code | `deveco` | Grok | `grok` |
| Kimi | `kimi` | Kiro CLI | `kiro-cli` |
| Qoder CLI | `qodercli` | Qoder CN | `qoderclicn` |
| Qwen Code | `qwen` | QwenPaw | `qwenpaw` |
| Reasonix | `reasonix` | Trae CLI | `traecli` |
| DeepSeek Harness | `dsh` | Oh-My-Pi | `omp` |
| MiniMax Code | `mcode` | Dim | `dim` |
| Huawei Cloud CodeArts | `codearts` | ZeroClaw | `zeroclaw` |
| Muse Code | `muse` | Devin CLI | `devin` |
| Amp | `amp` | Factory Droid | `droid` |
| ZCode | `zcode` / ZCode Desktop | | |

Gemini CLI is not supported; it was removed from the built-in tools.

How they differ — models, MCP, session resume, steering, and skills — is in
[Supported AI coding tools](https://multica.ai/docs/providers). Installing and authenticating them:
[Install an agent runtime](https://multica.ai/docs/install-agent-runtime).

---

## Documentation

| I want to… | Start here |
| --- | --- |
| Get an agent doing something today | [Quickstart](https://multica.ai/docs/cloud-quickstart) · [Tutorial](https://multica.ai/docs/tutorial) |
| Hand over a goal instead of tasks | [Projects](https://multica.ai/docs/projects) · [First project tutorial](https://multica.ai/docs/first-project-tutorial) |
| Understand how the pieces fit | [Core concepts](https://multica.ai/docs/concepts) · [How Multica works](https://multica.ai/docs/how-multica-works) |
| Share agents across a team | [Team agent pool](https://multica.ai/docs/team-agent-pool) · [Members and roles](https://multica.ai/docs/members-roles) · [Squads](https://multica.ai/docs/squads) |
| Create and configure agents | [Agents](https://multica.ai/docs/agents) · [Create an agent](https://multica.ai/docs/agents-create) · [Skills](https://multica.ai/docs/skills) |
| Get work to an agent | [Triggering agents](https://multica.ai/docs/triggering-agents) · [Assigning issues](https://multica.ai/docs/assigning-issues) · [Mentions](https://multica.ai/docs/mentioning-agents) |
| Connect my machines | [Daemon and runtimes](https://multica.ai/docs/daemon-runtimes) · [Install an agent runtime](https://multica.ai/docs/install-agent-runtime) |
| Connect Git and chat tools | [GitHub](https://multica.ai/docs/github-integration) · [Self-hosted Git](https://multica.ai/docs/vcs-integration) · [Channels](https://multica.ai/docs/channels) |
| Run it on my own infrastructure | [Self-hosting](SELF_HOSTING.md) · [Security model](https://multica.ai/docs/security-model) · [Environment variables](https://multica.ai/docs/environment-variables) |
| Script it | [CLI reference](https://multica.ai/docs/cli) · [CLI and daemon guide](CLI_AND_DAEMON.md) · [Auth tokens](https://multica.ai/docs/auth-tokens) |
| Drive Multica from Antigravity, Claude Code, Codex, or Cursor | [Agent skills marketplace](#agent-skills-marketplace) · [Multica MCP](https://multica.ai/docs/multica-mcp) · [Multica CLI skill](https://github.com/multica-ai/multica-cli) |
| Compare Multica with other tools | [Linear and Jira](https://multica.ai/docs/compare/linear-jira) · [OpenHands, Devin, Factory](https://multica.ai/docs/compare/openhands-devin-factory) · [Worktree managers](https://multica.ai/docs/compare/worktree-managers) |
| Work out why an agent is stuck | [Runs](https://multica.ai/docs/tasks) · [Troubleshooting](https://multica.ai/docs/troubleshooting) |

The docs are also available in [简体中文](https://multica.ai/docs/zh), [繁體中文](https://multica.ai/docs/zh-Hant),
[日本語](https://multica.ai/docs/ja), [한국어](https://multica.ai/docs/ko), [Français](https://multica.ai/docs/fr),
and [Português (Brasil)](https://multica.ai/docs/pt-BR).

---

## Agent skills marketplace

This repository ships an agent-agnostic skills plugin at
[`.agents/plugins/marketplace.json`](.agents/plugins/marketplace.json)
(`plugins/multica`): operate Multica through the local CLI, contribute to this
monorepo, and draw Multica UI icons.

```sh
# Claude Code
claude plugin marketplace add multica-ai/multica
claude plugin install multica@multica
```

Codex: add `multica-ai/multica` as a marketplace and enable `multica@multica`.
Details: [`plugins/multica/README.md`](plugins/multica/README.md).

---

## Architecture

```
   Web (browser)        Desktop (Electron)        iPhone · iPad (Expo)
         │                      │                          │
         ▼                      │                          │
  ┌──────────────┐              │                          │
  │   Next.js    │              │                          │
  │ pages + API  │              │                          │
  │    proxy     │              │                          │
  └──────┬───────┘              │  HTTPS + WebSocket       │
         ▼                      ▼                          ▼
  ┌───────────────────────────────────────────────────────────┐   ┌───────────────┐
  │                Go backend  (Chi + WebSocket)              │──>│ PostgreSQL 17 │
  └─────────────────────────────┬─────────────────────────────┘   └───────────────┘
                                │  runs over WebSocket
                        ┌───────┴────────┐
                        │  Agent daemon  │  runs on your machine, next to your code
                        └───────┬────────┘
                                │  spawns
            ┌───────────────────┴─────────────────────┐
            │  Antigravity · Claude Code · Codex · …  │
            └─────────────────────────────────────────┘
```

| Layer | Stack |
| --- | --- |
| Web | Next.js 16 (App Router) |
| Desktop | Electron, sharing the web UI packages |
| Mobile | Expo / React Native (iPhone and iPad) |
| Backend | Go (Chi router, sqlc, gorilla/websocket) |
| Database | PostgreSQL 17 (`pgcrypto` + `pg_trgm`) |
| Agent runtime | Local daemon executing any [supported agent CLI](#supported-agent-clis-31) |

---

## Development

Contributors: start with the [Contributing Guide](CONTRIBUTING.md).

**Prerequisites:** [Node.js](https://nodejs.org/) 22, [pnpm](https://pnpm.io/) 10.28.2, [Go](https://go.dev/) 1.26.9, [Docker](https://www.docker.com/)

```bash
make dev
```

`make dev` detects the main checkout or worktree, creates the env file and installs dependencies
as needed, prepares the database, runs migrations, and starts the API and web app.
For live co-editing in Docs, start with [`make up`](CONTRIBUTING.md#environments), which also
runs the collaboration service.

See [CONTRIBUTING.md](CONTRIBUTING.md) for the full workflow, worktree support, testing, and
troubleshooting. The iOS client lives in [`apps/mobile/`](apps/mobile/) — its
[README](apps/mobile/README.md) covers building it onto your own device.

We release most weekdays, so `main` moves quickly — pull often.

---

## Why "Multica"?

**Mult**iplexed **I**nformation and **C**omputing **A**gent — a nod to Multics, the 1960s
operating system that introduced time-sharing so several people could use one machine as if each
had it to themselves.

Software teams have been single-threaded ever since: one engineer, one task, one context switch
at a time. We think agents make time-sharing relevant again, except the users multiplexing the
system are now both humans and machines. A small team shouldn't feel small.

The longer argument, and where we think this goes: **[VISION.md](VISION.md)**.

---

## License

[Multica License](LICENSE) — the complete Apache License 2.0 text plus additional conditions
covering hosted services, commercial embedding, and branding. Self-host it, modify it, build on
it; the exact terms are in the [LICENSE](LICENSE), attribution notices in [NOTICE](NOTICE).
