<div align="center">

<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/logo-light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.gif">
  <img alt="Multica" src="docs/assets/logo-light.gif" width="240">
</picture>

**研发团队的 Agent 工作台。**

Multica 把团队已经在用的 Antigravity、Claude Code、Codex 等 Coding Agent 接到同一张共享任务看板。
像给同事派活一样指派任务、在后台定时跑巡检与分诊、全队一起验收每一次改动——支持跑在自有机器或云端。
源码可用、支持自部署，不绑定任何模型厂商。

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

[官网](https://multica.ai) · [文档](https://multica.ai/docs/zh) · [快速开始](https://multica.ai/docs/zh/cloud-quickstart) · [下载](https://multica.ai/download) · [愿景](VISION.zh.md) · [自托管](https://multica.ai/docs/zh/self-host-quickstart) · [Discord](https://discord.gg/W8gYBn226t) · [X](https://x.com/MulticaAI)

**[English](README.md) | 简体中文 | [日本語](README.ja.md) | [Português (Brasil)](README.pt-BR.md)**

</div>

<p align="center">
  <img src="apps/docs/public/images/docs/workspace-overview.webp" alt="Multica 看板：智能体和它们的人类队友一起推进工作" width="100%">
</p>

<p align="center">
  <sub><em>让人和 AI 智能体作为一支团队共同交付。</em></sub>
</p>

---

## Multica 是什么

你手上已经同时开着 Antigravity、Claude Code、Codex 等多个智能体。每一个都关在自己的终端标签页里，会话
一关就什么都不记得，同一段上下文你今天已经讲到第四遍。结果是智能体越加越多，你越忙。

Multica 把这些智能体和你的队友放进同一个工作区。任务派给智能体，它自己接手，在你自己的机器上跑，
做完把结果发到评论里，等你验收。从最初的想法，到中间的每一次执行、每一个决定，再到最后的
diff，全都挂在同一个任务下——没人需要重新捋一遍上下文，也没有任何东西能不经人点头就上线。

### 什么时候用 Multica

适合这些情况：

- **多人共用同一批智能体**，需要控制谁能运行哪个、看到每个在做什么，并审查它交付的结果。见
  [团队共享智能体池](https://multica.ai/docs/zh/team-agent-pool)。
- **团队混用多种智能体 CLI**——有人用 Antigravity，有人用 Claude Code、Codex 或 Cursor——希望所有智能体在一个看板上，
  而不是每家供应商各开一个应用。
- **智能体要跑在你能掌控的机器上**——笔记本、构建服务器、虚拟机——用的是你已经付费的工具账号，Multica 本身也能自托管。
- **有重复性的工作**——分诊、巡检、依赖升级——需要按计划或 webhook 自动跑。

这些情况可能不需要它：

- 你是一个人，同时跑几个智能体，想要每个任务都有 diff 查看器和终端：本地 worktree 管理工具更合适。
- 你只想用单家厂商封闭的云端智能体，不需要团队共享看板或多工具混用。
- 规划是流程的核心：Multica 有项目、工作流和甘特图，但没有冲刺、周期或路线图。

和其他工具的对比：[Linear 与 Jira](https://multica.ai/docs/zh/compare/linear-jira) ·
[OpenHands、Devin 与 Factory](https://multica.ai/docs/zh/compare/openhands-devin-factory) ·
[Conductor、Claude Squad、Orca 与 Beads](https://multica.ai/docs/zh/compare/worktree-managers)

---

## 组一支队伍

*Antigravity、Claude Code、Codex、Cursor——不用挑一个，全都接进来。*

<p align="center">
  <img src="docs/assets/readme/team.webp" alt="智能体页面：Builder 在线，正在处理一个任务，旁边是它最近的运行、运行时和成功率" width="100%">
</p>

- **[你已经在用的智能体 CLI](#支持的智能体-cli) →** Antigravity、Claude Code、Codex、Cursor、Copilot、OpenCode 等等。
- **[智能体也是队友](https://multica.ai/docs/zh/agents) →** 起个名字，选个运行时，它就上了看板，跟其他同事没两样。
- **[小队](https://multica.ai/docs/zh/squads) →** 人和智能体混编成队，leader 决定谁来接活。
- **[Skills](https://multica.ai/docs/zh/skills) →** 解决过一次的问题沉淀下来，全团队的智能体都能复用。
- **[你自己的运行时](https://multica.ai/docs/zh/daemon-runtimes) →** 守护进程在你的笔记本或服务器上运行编程工具。发回 Multica 的执行日志可能包含代码片段。

## 把活交出去

*一开始只是任务里潦草的三句话，最后变成一个 pull request。*

<p align="center">
  <img src="docs/assets/readme/issue.webp" alt="交给智能体的任务：Frontend 开了 PR，请 Reviewer 智能体来审，并把任务挪到了审核中" width="100%">
</p>

- **[分配任务](https://multica.ai/docs/zh/assigning-issues) →** 像挑同事一样挑个智能体当负责人，剩下的它自己来。
- **[自动化](https://multica.ai/docs/zh/autopilots) →** 日报、巡检、周报按 cron 自己跑，不用有人催。
- **[聊天](https://multica.ai/docs/zh/chat) →** 直接问工作区，或者不建任务就把活派出去。

## 说清你想要的结果，剩下的交给团队

*告诉 Lead Agent 你要什么、做到哪里为止，怎么拆、谁来做，由它安排。*

<p align="center">
  <img src="docs/assets/readme/projects.webp" alt="一个 Multica 项目：左侧是和 Lead Agent 的私密对话，它把目标拆成两个任务，并请你做一个决定；右侧是团队共享的项目任务" width="100%">
</p>

- **[项目](https://multica.ai/docs/zh/projects) →** Lead Agent 把目标拆成任务，派给专业智能体或小队，互不依赖的任务并行处理；它一路跟进，只在需要你拍板或验收时回来找你。
- **[对话私密，工作共享](https://multica.ai/docs/zh/projects#private-chat-and-shared-boundaries) →** 团队共用同一份概览、任务和资源；每个人选自己的 Lead Agent，对话只有自己能看到。
- **上下文留在项目里 →** 目标、约束和仓库都跟着项目走，每一项工作都是真实的任务，随时可以点开核对。
- **[第一个项目](https://multica.ai/docs/zh/first-project-tutorial) →** 用一个示例应用，从一句目标做到你亲手验收的功能。

## 看得见，也管得住

*这活哪个智能体动过？它到底跑了什么？花了多少？点开那次运行。*

<p align="center">
  <img src="docs/assets/readme/run.webp" alt="一次运行的实时记录：每次工具调用和命令都带时间戳，右侧展开的是一次失败测试的输出" width="100%">
</p>

- **[执行日志](https://multica.ai/docs/zh/tasks) →** 每次工具调用、命令和报错都带时间戳，可以完整回放。
- **[运行中插话](https://multica.ai/docs/zh/providers#插话支持) →** 在任务评论里选**插话到当前运行**，或在对话里选**插话**，就能在智能体工作时补充指令。目前支持 Claude Code、Codex、Cursor Agent、Grok、Hermes、Kiro、MiniMax Code、OpenCode、Pi 和 Antigravity。
- **用量统计 →** 每次运行花了多少，按智能体、按任务都看得到。
- **[人来验收](https://multica.ai/docs/zh/issues) →** 活先进入审核中，不直接进 main。上不上线你说了算。
- **[收件箱](https://multica.ai/docs/zh/inbox) →** 只在智能体需要你拍板时提醒你，而不是每一步都来烦你。
- **[重试与超时](https://multica.ai/docs/zh/tasks#失败与自动重试) →** 失败的运行会自己重试，或者停下来告诉你为什么。

## 整套都归你

*你的机器、你的 Git 服务、你的规矩——还有一份把智能体也算进去的审计记录。*

- **[整套自托管](SELF_HOSTING.md) →** Docker Compose 或 Helm，装在你自己的基础设施上。
- **[你的 Git 服务](https://multica.ai/docs/zh/vcs-integration) →** GitHub、GitLab、Gitea、Forgejo，自建实例也行。
- **[工作区](https://multica.ai/docs/zh/workspaces) →** 按团队隔离智能体、任务和设置。
- **[角色](https://multica.ai/docs/zh/members-roles)与[使用权限](https://multica.ai/docs/zh/agents#权限与-access) →** 向访客分享指定项目，管理工作区角色，并设置谁能运行每个智能体。
- **[安全模型](https://multica.ai/docs/zh/security-model) →** 智能体碰得到什么，碰不到什么。
- **[Slack、飞书/Lark、钉钉、企业微信、Telegram、微信](https://multica.ai/docs/zh/channels) →** 在团队本来就在聊天的地方，触发和跟进智能体的工作。微信仅接收扫码连接账号的私聊消息。飞书/Lark 目前只开放中国大陆飞书的新连接；企业微信仅支持自托管部署；钉钉、企业微信、Telegram 和微信由[社区维护](https://multica.ai/docs/zh/community-maintained)。
- **Web、[桌面端](https://multica.ai/docs/zh/desktop-app)、[移动端](https://multica.ai/docs/zh/mobile-app) →** macOS、Windows、Linux、iPhone、iPad，打开都是同一个工作区——iOS App 现在要自己从源码编译安装，还没上 App Store。
- **[CLI 与 API](https://multica.ai/docs/zh/cli) →** 界面上能点的，CLI 和 API 里都能调。智能体操作 Multica，用的就是你那套 CLI。

---

## 开始使用

- **云端**——直接在 **[multica.ai](https://multica.ai)** 注册，不用打开终端。
- **桌面端**——下载 **[Multica 桌面端](https://multica.ai/download)**（macOS / Windows / Linux）。
  登录后，桌面端会自动接入这台电脑，检测已安装的编程工具。
- **自托管**——整套跑在你自己的基础设施上，见下方。

| | 云端 | 桌面端 | 自托管 |
| --- | --- | --- | --- |
| 是什么 | multica.ai 上的托管工作区，在浏览器里用 | macOS、Windows、Linux 应用，内置守护进程 | 服务端、网页端和数据库都跑在你自己的基础设施上 |
| 工作区数据在哪里 | Multica 云端 | 桌面端连接的服务器：默认是云端，也可以是你的[自托管实例](https://multica.ai/docs/zh/desktop-app#连接自托管实例) | 你的服务器 |
| 智能体在哪里运行 | 你用 CLI 连接的电脑 | 桌面端所在的电脑，以及你连接的其他电脑 | 连接到你服务器的电脑 |
| 谁来运维服务器 | Multica | 它所连接服务器的运维方 | 你自己，包括升级和备份 |
| 适合 | 不想自己部署任何东西，马上开始 | 想让智能体跑在自己电脑上，又不想碰终端 | 工作区数据必须留在自己的基础设施上 |

在组织内部自托管使用是免费的，详见[许可协议](#许可协议)。

唯一的前提：跑智能体的那台机器上，得装好、登录好至少一个[受支持的智能体 CLI](#支持的智能体-cli)——
Antigravity、Claude Code、Codex、Cursor 都行。Multica 负责驱动它们，但不替你安装。

<details>
<summary><b>整套自托管</b></summary>

<br/>

```bash
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash -s -- --with-server
multica setup self-host
```

在 Windows 上，打开 PowerShell 安装并连接自托管服务。

```powershell
$env:MULTICA_MODE="with-server"
irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex
multica setup self-host
```

这会拉取 GHCR 上的官方镜像，需要 Docker。详见[自托管快速上手](https://multica.ai/docs/zh/self-host-quickstart)。
如果你选的 GHCR 标签还没发布，可以在代码目录里跑 `make selfhost-build` 兜底。

自托管的服务端每天会发送一份匿名的部署级快照：只有版本号和分桶计数，不含名称、内容或任何标识符。
在 API 服务端设置 `DO_NOT_TRACK=1` 即可关闭——[具体收集哪些数据](https://multica.ai/docs/zh/environment-variables#观测与统计)。

</details>

### 五分钟跑通第一个智能体

**1. 接入一台电脑。** 桌面端会自动启动守护进程。用网页版或想再接一台电脑时，打开**团队 → 运行时**，
点**添加运行时 → 其他机器或服务器**，在那台电脑的终端里运行弹窗中的两条命令。
守护进程会为检测到的每种受支持的 CLI 分别注册一个运行时。同一台电脑上装了 Claude Code 和 Codex，就有两个运行时可选。

**2. 创建智能体。** 打开**团队 → 智能体**，点**新建智能体**。在刚接入的电脑下选一个在线工具，
填好名字，点**创建智能体**。想自动生成配置，可以在创建前点**让 AI 帮我写**。

**3. 派给它一件事。** 新建一个「待办」任务，指派给这个智能体，它就会在你的机器上开始工作。
新工作区里，指派「待规划」任务默认也会启动智能体。如果在**设置 → 工作流 → 状态库**中关闭了「待规划」的**自动触发**，准备好后再把任务移到「待办」。
在任务的**执行日志**里查看进度。默认情况下，智能体交付时会把结果发到评论里，并把任务移到**审核中**。

完整流程：[快速开始](https://multica.ai/docs/zh/cloud-quickstart) · [上手教程](https://multica.ai/docs/zh/tutorial)

---

## 支持的智能体 CLI

Multica 不自带模型。它驱动的是你本来就装好、登录好的那些智能体 CLI——一共支持 31 种——所以换提供方
就是切个下拉框，谈不上迁移。守护进程会检测一台机器上所有受支持的 CLI，同一个工作区里不同的智能体可以用不同的 CLI。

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
| 华为云 CodeArts | `codearts` | ZeroClaw | `zeroclaw` |
| Muse Code | `muse` | Devin CLI | `devin` |
| Amp | `amp` | Factory Droid | `droid` |
| ZCode | `zcode` / ZCode Desktop | | |

不支持 Gemini CLI，它已从内置工具中移除。

各工具在模型、MCP、会话恢复、插话和 Skills 上的差异见[支持的 AI 编程工具](https://multica.ai/docs/zh/providers)。
怎么装、怎么登录：[安装智能体运行时](https://multica.ai/docs/zh/install-agent-runtime)。

---

## 文档

| 我想…… | 从这里看 |
| --- | --- |
| 今天就让智能体干点活 | [快速开始](https://multica.ai/docs/zh/cloud-quickstart) · [上手教程](https://multica.ai/docs/zh/tutorial) |
| 交代目标，而不是一条条派活 | [项目](https://multica.ai/docs/zh/projects) · [第一个项目教程](https://multica.ai/docs/zh/first-project-tutorial) |
| 搞清楚这套系统怎么运转 | [核心概念](https://multica.ai/docs/zh/concepts) · [Multica 如何工作](https://multica.ai/docs/zh/how-multica-works) |
| 让团队共用智能体 | [团队共享智能体池](https://multica.ai/docs/zh/team-agent-pool) · [成员与权限](https://multica.ai/docs/zh/members-roles) · [小队](https://multica.ai/docs/zh/squads) |
| 创建和配置智能体 | [智能体](https://multica.ai/docs/zh/agents) · [创建智能体](https://multica.ai/docs/zh/agents-create) · [Skills](https://multica.ai/docs/zh/skills) |
| 把活交到智能体手上 | [触发智能体](https://multica.ai/docs/zh/triggering-agents) · [分配任务](https://multica.ai/docs/zh/assigning-issues) · [提及](https://multica.ai/docs/zh/mentioning-agents) |
| 把我的机器接进来 | [守护进程与运行时](https://multica.ai/docs/zh/daemon-runtimes) · [安装智能体运行时](https://multica.ai/docs/zh/install-agent-runtime) |
| 接上 Git 和聊天工具 | [GitHub](https://multica.ai/docs/zh/github-integration) · [自建 Git](https://multica.ai/docs/zh/vcs-integration) · [消息渠道](https://multica.ai/docs/zh/channels) |
| 部署在自己的基础设施上 | [自托管快速上手](https://multica.ai/docs/zh/self-host-quickstart) · [安全模型](https://multica.ai/docs/zh/security-model) · [环境变量](https://multica.ai/docs/zh/environment-variables) · [完整自托管指南（英文）](SELF_HOSTING.md) |
| 用脚本驱动它 | [CLI 参考](https://multica.ai/docs/zh/cli) · [CLI 与守护进程指南](CLI_AND_DAEMON.md) · [认证令牌](https://multica.ai/docs/zh/auth-tokens) |
| 在 Antigravity、Claude Code、Codex 或 Cursor 里驱动 Multica | [Agent skills 市场](#agent-skills-市场) · [Multica MCP](https://multica.ai/docs/zh/multica-mcp) · [Multica CLI skill](https://github.com/multica-ai/multica-cli) |
| 和其他工具对比 | [Linear 与 Jira](https://multica.ai/docs/zh/compare/linear-jira) · [OpenHands、Devin 与 Factory](https://multica.ai/docs/zh/compare/openhands-devin-factory) · [worktree 管理工具](https://multica.ai/docs/zh/compare/worktree-managers) |
| 查智能体为什么卡住了 | [运行](https://multica.ai/docs/zh/tasks) · [问题排查](https://multica.ai/docs/zh/troubleshooting) |

文档另有 [English](https://multica.ai/docs)、[繁體中文](https://multica.ai/docs/zh-Hant)、[日本語](https://multica.ai/docs/ja)、[한국어](https://multica.ai/docs/ko)、[Français](https://multica.ai/docs/fr)
和 [Português (Brasil)](https://multica.ai/docs/pt-BR) 版本。

---

## Agent skills 市场

本仓库在 [`.agents/plugins/marketplace.json`](.agents/plugins/marketplace.json)
提供与具体 Agent 无关的 skills 插件（`plugins/multica`）：用本地 CLI 操作 Multica、
在本 monorepo 里贡献代码，以及绘制 Multica UI 图标。

```sh
# Claude Code
claude plugin marketplace add multica-ai/multica
claude plugin install multica@multica
```

Codex：把 `multica-ai/multica` 加为 marketplace，并启用 `multica@multica`。
详见 [`plugins/multica/README.md`](plugins/multica/README.md)。

---

## 架构

```
   Web（浏览器）        桌面端（Electron）        iPhone · iPad（Expo）
         │                      │                          │
         ▼                      │                          │
  ┌──────────────┐              │                          │
  │   Next.js    │              │                          │
  │  页面与 API  │              │                          │
  │     代理     │              │                          │
  └──────┬───────┘              │  HTTPS + WebSocket       │
         ▼                      ▼                          ▼
  ┌───────────────────────────────────────────────────────────┐   ┌───────────────┐
  │                 Go 后端（Chi + WebSocket）                │──>│ PostgreSQL 17 │
  └─────────────────────────────┬─────────────────────────────┘   └───────────────┘
                                │  通过 WebSocket 下发运行
                        ┌───────┴────────┐
                        │    守护进程    │  跑在你的机器上，紧挨着你的代码
                        └───────┬────────┘
                                │  拉起
            ┌───────────────────┴─────────────────────┐
            │  Antigravity · Claude Code · Codex · …  │
            └─────────────────────────────────────────┘
```

| 层级 | 技术栈 |
| --- | --- |
| Web | Next.js 16 (App Router) |
| 桌面端 | Electron，复用 Web 的 UI 包 |
| 移动端 | Expo / React Native（iPhone 与 iPad） |
| 后端 | Go (Chi router, sqlc, gorilla/websocket) |
| 数据库 | PostgreSQL 17（`pgcrypto` + `pg_trgm`） |
| 智能体运行时 | 本地守护进程拉起任意一种[受支持的智能体 CLI](#支持的智能体-cli) |

---

## 开发

想参与贡献，先看[贡献指南](CONTRIBUTING.md)。

**环境要求：**[Node.js](https://nodejs.org/) 22、[pnpm](https://pnpm.io/) 10.28.2、[Go](https://go.dev/) 1.26.9、[Docker](https://www.docker.com/)

```bash
make dev
```

`make dev` 会识别主 checkout 和 worktree，按需创建环境文件、安装依赖，准备数据库并运行迁移，
然后启动 API 和 Web 应用。要在文档中实时协作编辑，请用 [`make up`](CONTRIBUTING.md#environments) 启动开发环境，它还会启动协作服务。

完整的开发流程、worktree 支持、测试和问题排查见 [CONTRIBUTING.md](CONTRIBUTING.md)。
iOS 客户端在 [`apps/mobile/`](apps/mobile/)，怎么编译装到自己的设备上见它的
[README](apps/mobile/README.md)。

我们几乎每个工作日都发版，`main` 走得很快——记得常拉最新代码。

---

## 为什么叫 "Multica"

**Mult**iplexed **I**nformation and **C**omputing **A**gent —— 向 Multics 致意。那是 20 世纪
60 年代的操作系统，它首创了分时：多个人共享同一台机器，却又都像独占它一样。

此后几十年，软件团队一直是单线程的：一个工程师、一个任务、一次一个上下文切换。我们认为，智能体让
"分时"重新成立了——只不过这一次，系统里被多路复用的"用户"，既是人，也是机器。小团队不该因为人少，
就只能干出小团队的量。

更长的论证，以及我们认为这件事会走到哪里：**[VISION.zh.md](VISION.zh.md)**。

---

## 许可协议

[Multica License](LICENSE) —— Apache License 2.0 全文并入，外加针对托管服务、商业嵌入和品牌标识的
附加条件。自托管、改代码、在它之上做东西都可以；准确条款以 [LICENSE](LICENSE) 为准，署名信息见
[NOTICE](NOTICE)。
